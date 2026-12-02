package asyncimage

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

const rightapiChannelName = "Right Code 异步生图"

// RightapiAdaptor talks to rightapi.ai's two asynchronous image routes:
//
//	POST /v1/images/generations                  (requires "async": true) → {task_id, status}
//	POST /v1beta/models/{model}:generateContent  (Gemini models)          → {task_id, status}
//	GET  /v1/tasks/{task_id}                     → {status, progress} while running,
//	                                               {data[].url} on the OpenAI route /
//	                                               {candidates[].content.parts[].text}
//	                                               on the Gemini route when finished
//
// The "finished payload has no status field" quirk is why completion cannot be
// derived from a status word alone.
type RightapiAdaptor struct {
	taskcommon.BaseBilling
	adaptorBase
}

func (a *RightapiAdaptor) Init(info *relaycommon.RelayInfo) {
	a.initBase(info)
}

func (a *RightapiAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	if _, taskErr := parseTaskSubmitReq(c); taskErr != nil {
		return taskErr
	}
	body, _, err := readJSONBody(c)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	if taskErr := rejectMultipleImages(body); taskErr != nil {
		return taskErr
	}
	info.Action = constant.TaskActionGenerate
	return nil
}

func (a *RightapiAdaptor) BuildRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if rightapiGeminiModel(info.UpstreamModelName) {
		return a.baseURL + "/v1beta/models/" + strings.TrimSpace(info.UpstreamModelName) + ":generateContent", nil
	}
	return a.baseURL + "/v1/images/generations", nil
}

func (a *RightapiAdaptor) BuildRequestHeader(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo) error {
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	return nil
}

func (a *RightapiAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	body, raw, err := readJSONBody(c)
	if err != nil {
		return nil, err
	}
	// The Gemini route carries the model in the URL, takes its payload as
	// contents/generationConfig and rejects the flat OpenAI-shaped body, so it
	// needs its own reshape instead of the pass-through below.
	if rightapiGeminiModel(info.UpstreamModelName) {
		geminiBody, buildErr := buildRightapiGeminiBody(body)
		if buildErr != nil {
			return nil, buildErr
		}
		encoded, marshalErr := common.Marshal(geminiBody)
		if marshalErr != nil {
			return nil, marshalErr
		}
		return bytes.NewReader(encoded), nil
	}
	body["model"] = info.UpstreamModelName
	// This upstream refuses to return a task id unless async is explicitly set.
	body["async"] = true
	// Keep whatever reference fields the client used: rightapi documents
	// `image` for edits and does not normalise aliases, so a rewrite here would
	// silently drop references.
	encoded, err := common.Marshal(body)
	if err != nil {
		return bytes.NewReader(raw), nil
	}
	return bytes.NewReader(encoded), nil
}

// rightapiGeminiModel reports whether this upstream model is served by
// rightapi's Gemini route (gemini-3-pro-image-preview, gemini-nano-banana-2.1).
// Model mapping runs before this, so the check looks at the upstream name.
func rightapiGeminiModel(model string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "gemini-")
}

// buildRightapiGeminiBody reshapes the flat image request the canvas sends
// ({prompt, images, aspectRatio/resolution}) into rightapi's Gemini
// generateContent payload:
//
//	{"async": true,
//	 "contents":[{"role":"user","parts":[{"text":prompt},{"inline_data":{...}}]}],
//	 "generationConfig":{"imageConfig":{"aspectRatio":"16:9","imageSize":"2K"}}}
//
// Reference images must travel as base64 inline_data (the route has no URL
// form), and imageSize is the documented resolution knob — pixel `size` has no
// Gemini counterpart and is intentionally dropped.
func buildRightapiGeminiBody(body map[string]interface{}) (map[string]interface{}, error) {
	prompt, _ := body["prompt"].(string)
	if strings.TrimSpace(prompt) == "" {
		return nil, fmt.Errorf("field prompt is required")
	}
	parts := []map[string]interface{}{{"text": prompt}}
	for _, ref := range rightapiReferenceImages(body) {
		part, err := rightapiInlineImagePart(ref)
		if err != nil {
			return nil, err
		}
		parts = append(parts, part)
	}

	imageConfig := map[string]interface{}{}
	if aspectRatio := rightapiFirstString(body["aspectRatio"], body["aspect_ratio"]); aspectRatio != "" {
		imageConfig["aspectRatio"] = aspectRatio
	}
	if imageSize := rightapiFirstString(body["imageSize"], body["resolution"]); imageSize != "" {
		imageConfig["imageSize"] = strings.ToUpper(imageSize)
	}

	request := map[string]interface{}{
		"async":    true,
		"contents": []map[string]interface{}{{"role": "user", "parts": parts}},
	}
	if len(imageConfig) > 0 {
		request["generationConfig"] = map[string]interface{}{"imageConfig": imageConfig}
	}
	return request, nil
}

// rightapiReferenceImages collects the reference images under either documented
// field name (`image` accepts a single value or a list, `images` is a list).
func rightapiReferenceImages(body map[string]interface{}) []string {
	refs := make([]string, 0, 4)
	appendValue := func(raw interface{}) {
		switch value := raw.(type) {
		case string:
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				refs = append(refs, trimmed)
			}
		case []interface{}:
			for _, item := range value {
				if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
					refs = append(refs, strings.TrimSpace(text))
				}
			}
		case []string:
			for _, item := range value {
				if trimmed := strings.TrimSpace(item); trimmed != "" {
					refs = append(refs, trimmed)
				}
			}
		}
	}
	appendValue(body["images"])
	appendValue(body["image"])
	return refs
}

// rightapiInlineImagePart turns one reference image (public URL or data URL)
// into a Gemini inline_data part.
func rightapiInlineImagePart(ref string) (map[string]interface{}, error) {
	var (
		mimeType string
		data     string
		err      error
	)
	if strings.HasPrefix(strings.ToLower(ref), "data:") {
		mimeType, data, err = service.DecodeBase64FileData(ref)
	} else {
		mimeType, data, err = service.GetImageFromUrl(ref)
	}
	if err != nil {
		return nil, fmt.Errorf("reference image %q is not usable: %w", ref, err)
	}
	return map[string]interface{}{
		"inline_data": map[string]interface{}{"mime_type": mimeType, "data": data},
	}, nil
}

// rightapiFirstString returns the first non-empty string among the candidates.
func rightapiFirstString(values ...interface{}) string {
	for _, raw := range values {
		if text, ok := raw.(string); ok {
			if trimmed := strings.TrimSpace(text); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func (a *RightapiAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	return channel.DoTaskApiRequest(a, c, info, requestBody)
}

func (a *RightapiAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (string, []byte, *dto.TaskError) {
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", nil, service.TaskErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
	}
	_ = resp.Body.Close()

	var payload taskPayload
	if err := common.Unmarshal(responseBody, &payload); err != nil {
		return "", nil, service.TaskErrorWrapper(fmt.Errorf("body: %s", responseBody), "unmarshal_response_body_failed", http.StatusInternalServerError)
	}
	upstreamTaskID := payload.upstreamTaskID()
	if upstreamTaskID == "" {
		return "", nil, service.TaskErrorWrapper(fmt.Errorf("upstream returned no task id: %s", responseBody), "invalid_response", http.StatusInternalServerError)
	}

	writePublicSubmitResponse(c, info, info.PublicTaskID)
	return upstreamTaskID, responseBody, nil
}

func (a *RightapiAdaptor) FetchTask(baseUrl, key string, body map[string]any, proxy string) (*http.Response, error) {
	taskID, ok := body["task_id"].(string)
	if !ok || strings.TrimSpace(taskID) == "" {
		return nil, fmt.Errorf("invalid task_id")
	}
	uri := fmt.Sprintf("%s/v1/tasks/%s", strings.TrimSuffix(baseUrl, "/"), taskID)
	return a.fetchTask(uri, key, proxy)
}

func (a *RightapiAdaptor) ParseTaskResult(respBody []byte) (*relaycommon.TaskInfo, error) {
	var payload taskPayload
	if err := common.Unmarshal(respBody, &payload); err != nil {
		return nil, fmt.Errorf("unmarshal task result failed: %w", err)
	}
	// requiredStatus=false: a finished rightapi payload has no status field at
	// all — presence of data[].url / candidates[].… is the completion signal.
	return buildTaskInfo(&payload, true, false)
}

func (a *RightapiAdaptor) GetModelList() []string {
	return RightapiModelList
}

func (a *RightapiAdaptor) GetChannelName() string {
	return rightapiChannelName
}

var _ channel.TaskAdaptor = (*RightapiAdaptor)(nil)
