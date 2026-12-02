package relay

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsResponseFormatRejection(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{
			name:   "paipu 拒绝 seedream 5.5 的原文",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"response_format is not supported for lec-ty-seedream-5-5","type":"new_api_error","param":"","code":"invalid_request"}}`,
			want:   true,
		},
		{
			name:   "422 unsupported parameter",
			status: http.StatusUnprocessableEntity,
			body:   `{"error":{"message":"Unsupported parameter: response_format"}}`,
			want:   true,
		},
		{
			name:   "字段被禁",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"response_format is not allowed for this model"}}`,
			want:   true,
		},
		{
			name:   "提到字段但不是不支持",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"response_format must be url or b64_json"}}`,
			want:   false,
		},
		{
			name:   "无关的 400",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"prompt is required"}}`,
			want:   false,
		},
		{
			name:   "5xx 不重试",
			status: http.StatusInternalServerError,
			body:   `{"error":{"message":"response_format is not supported"}}`,
			want:   false,
		},
		{
			name:   "200 不重试",
			status: http.StatusOK,
			body:   `{"data":[{"url":"https://example.com/a.png"}]}`,
			want:   false,
		},
		{
			name:   "空错误体",
			status: http.StatusBadRequest,
			body:   "",
			want:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, isResponseFormatRejection(tc.status, []byte(tc.body)))
		})
	}
}

func TestStripJSONField(t *testing.T) {
	t.Run("删掉字段且保留其余参数", func(t *testing.T) {
		stripped, ok := stripJSONField([]byte(`{"model":"m","prompt":"p","response_format":"url","resolution":"1K","aspect_ratio":"1:1"}`), "response_format")
		require.True(t, ok)
		var doc map[string]any
		require.NoError(t, json.Unmarshal(stripped, &doc))
		assert.NotContains(t, doc, "response_format")
		assert.Equal(t, "1K", doc["resolution"])
		assert.Equal(t, "1:1", doc["aspect_ratio"])
		assert.Equal(t, "p", doc["prompt"])
	})

	t.Run("没有该字段时不重写", func(t *testing.T) {
		stripped, ok := stripJSONField([]byte(`{"model":"m","prompt":"p"}`), "response_format")
		assert.False(t, ok)
		assert.Nil(t, stripped)
	})

	t.Run("非法 JSON 不重写", func(t *testing.T) {
		_, ok := stripJSONField([]byte(`{"model":`), "response_format")
		assert.False(t, ok)
	})

	t.Run("非对象不重写", func(t *testing.T) {
		_, ok := stripJSONField([]byte(`["response_format"]`), "response_format")
		assert.False(t, ok)
	})
}

func TestPeekHTTPBodyKeepsOriginalReadable(t *testing.T) {
	resp := &http.Response{
		StatusCode: http.StatusBadRequest,
		Body:       io.NopCloser(bytes.NewBufferString("response_format is not supported")),
	}

	head := peekHTTPBody(resp, 8)
	assert.Equal(t, "response", string(head))

	rest, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, "response_format is not supported", string(rest))
	require.NoError(t, resp.Body.Close())
}

func newImageRetryContext(t *testing.T) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	return c, &relaycommon.RelayInfo{OriginModelName: "lec-ty-seedream-5-5"}
}

func TestRetryImageWithoutResponseFormat(t *testing.T) {
	const upstreamRejection = `{"error":{"message":"response_format is not supported for lec-ty-seedream-5-5","type":"new_api_error","param":"","code":"invalid_request"}}`

	t.Run("命中后去掉字段重发一次", func(t *testing.T) {
		c, info := newImageRetryContext(t)
		original := &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{},
			Body:       io.NopCloser(bytes.NewBufferString(upstreamRejection)),
		}
		var sentBodies [][]byte
		doRequest := func(reader io.Reader) (any, error) {
			body, err := io.ReadAll(reader)
			require.NoError(t, err)
			sentBodies = append(sentBodies, body)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{},
				Body:       io.NopCloser(bytes.NewBufferString(`{"data":[{"url":"https://example.com/a.png"}]}`)),
			}, nil
		}

		resp := retryImageWithoutResponseFormat(c, info, doRequest, original, []byte(`{"model":"lec-ty-seedream-5-5","prompt":"p","response_format":"url"}`))

		require.Len(t, sentBodies, 1)
		assert.NotContains(t, string(sentBodies[0]), "response_format")
		assert.Contains(t, string(sentBodies[0]), `"prompt":"p"`)
		require.NotNil(t, resp)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
	})

	t.Run("无关错误不重发且原响应体仍可完整读取", func(t *testing.T) {
		c, info := newImageRetryContext(t)
		const otherError = `{"error":{"message":"prompt is required"}}`
		original := &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{},
			Body:       io.NopCloser(bytes.NewBufferString(otherError)),
		}
		doRequest := func(io.Reader) (any, error) {
			t.Fatal("不该发生重发")
			return nil, nil
		}

		resp := retryImageWithoutResponseFormat(c, info, doRequest, original, []byte(`{"model":"m","prompt":"p","response_format":"url"}`))

		assert.Same(t, original, resp)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		assert.Equal(t, otherError, string(body))
	})

	t.Run("请求体里没有该字段时不重发", func(t *testing.T) {
		c, info := newImageRetryContext(t)
		original := &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{},
			Body:       io.NopCloser(bytes.NewBufferString(upstreamRejection)),
		}
		doRequest := func(io.Reader) (any, error) {
			t.Fatal("不该发生重发")
			return nil, nil
		}

		resp := retryImageWithoutResponseFormat(c, info, doRequest, original, []byte(`{"model":"m","prompt":"p"}`))
		assert.Same(t, original, resp)
	})

	t.Run("重发失败时保留原响应", func(t *testing.T) {
		c, info := newImageRetryContext(t)
		original := &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{},
			Body:       io.NopCloser(bytes.NewBufferString(upstreamRejection)),
		}
		doRequest := func(io.Reader) (any, error) {
			return nil, assert.AnError
		}

		resp := retryImageWithoutResponseFormat(c, info, doRequest, original, []byte(`{"model":"m","prompt":"p","response_format":"url"}`))
		assert.Same(t, original, resp)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		assert.Equal(t, upstreamRejection, string(body))
	})
}
