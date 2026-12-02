package asyncimage

import (
	"encoding/json"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rightapi exposes two async image routes: the OpenAI one for gpt-image models
// and the Gemini generateContent one for gemini models. Picking the wrong route
// makes the upstream answer an empty success ({"data":[]}), which the task
// pipeline reports as a finished task without any image.
func TestRightapiBuildRequestURL(t *testing.T) {
	cases := []struct {
		name   string
		model  string
		expect string
	}{
		{name: "gpt image stays on the openai route", model: "gpt-image-2.5-flare", expect: "https://rightapi.ai/v1/images/generations"},
		{name: "gemini goes to generateContent", model: "gemini-3-pro-image-preview", expect: "https://rightapi.ai/v1beta/models/gemini-3-pro-image-preview:generateContent"},
		{name: "gemini nano banana goes to generateContent", model: "gemini-nano-banana-2.1", expect: "https://rightapi.ai/v1beta/models/gemini-nano-banana-2.1:generateContent"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			adaptor := &RightapiAdaptor{adaptorBase: adaptorBase{baseURL: "https://rightapi.ai"}}
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}
			info.UpstreamModelName = tc.model
			url, err := adaptor.BuildRequestURL(info)
			require.NoError(t, err)
			assert.Equal(t, tc.expect, url)
		})
	}
}

func TestBuildRightapiGeminiBody(t *testing.T) {
	// 1x1 transparent PNG, the smallest real data URL, so the reference-image
	// branch runs without touching the network.
	const dataURL = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="

	cases := []struct {
		name      string
		body      map[string]interface{}
		wantRatio string
		wantSize  string
		wantParts int
		wantErr   string
	}{
		{
			name:      "text only keeps prompt and sizes",
			body:      map[string]interface{}{"prompt": "a red apple", "aspectRatio": "16:9", "imageSize": "2K"},
			wantRatio: "16:9",
			wantSize:  "2K",
			wantParts: 1,
		},
		{
			name:      "resolution is accepted as the size alias",
			body:      map[string]interface{}{"prompt": "a red apple", "resolution": "4k"},
			wantSize:  "4K",
			wantParts: 1,
		},
		{
			name:      "data url reference becomes an inline part",
			body:      map[string]interface{}{"prompt": "edit this", "images": []interface{}{dataURL}},
			wantParts: 2,
		},
		{
			name:    "prompt is mandatory",
			body:    map[string]interface{}{"prompt": "  "},
			wantErr: "prompt is required",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body, err := buildRightapiGeminiBody(tc.body)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)

			encoded, err := json.Marshal(body)
			require.NoError(t, err)
			var decoded struct {
				Async    bool `json:"async"`
				Contents []struct {
					Role  string `json:"role"`
					Parts []struct {
						Text       string `json:"text"`
						InlineData *struct {
							MimeType string `json:"mime_type"`
							Data     string `json:"data"`
						} `json:"inline_data"`
					} `json:"parts"`
				} `json:"contents"`
				GenerationConfig struct {
					ImageConfig struct {
						AspectRatio string `json:"aspectRatio"`
						ImageSize   string `json:"imageSize"`
					} `json:"imageConfig"`
				} `json:"generationConfig"`
			}
			require.NoError(t, json.Unmarshal(encoded, &decoded))

			assert.True(t, decoded.Async, "the Gemini route is async only")
			require.Len(t, decoded.Contents, 1)
			assert.Equal(t, "user", decoded.Contents[0].Role)
			require.Len(t, decoded.Contents[0].Parts, tc.wantParts)
			assert.Equal(t, tc.body["prompt"], decoded.Contents[0].Parts[0].Text)
			if tc.wantParts > 1 {
				inline := decoded.Contents[0].Parts[1].InlineData
				require.NotNil(t, inline)
				assert.Equal(t, "image/png", inline.MimeType)
				assert.NotEmpty(t, inline.Data)
			}
			assert.Equal(t, tc.wantRatio, decoded.GenerationConfig.ImageConfig.AspectRatio)
			assert.Equal(t, tc.wantSize, decoded.GenerationConfig.ImageConfig.ImageSize)
		})
	}
}
