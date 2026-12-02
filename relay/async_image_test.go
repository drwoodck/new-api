package relay

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newImageRequestContext(t *testing.T, query, contentType, body string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	target := "/v1/images/generations"
	if query != "" {
		target += "?" + query
	}
	c.Request = httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	if contentType != "" {
		c.Request.Header.Set("Content-Type", contentType)
	}
	return c
}

func TestIsAsyncImageRequest(t *testing.T) {
	cases := []struct {
		name        string
		query       string
		contentType string
		body        string
		want        bool
	}{
		{name: "query async=true", query: "async=true", contentType: "application/json", body: `{"prompt":"cat"}`, want: true},
		{name: "query async=1", query: "async=1", contentType: "application/json", body: `{"prompt":"cat"}`, want: true},
		{name: "body async true", contentType: "application/json", body: `{"prompt":"cat","async":true}`, want: true},
		{name: "body async false", contentType: "application/json", body: `{"prompt":"cat","async":false}`, want: false},
		{name: "plain sync request", contentType: "application/json", body: `{"prompt":"cat"}`, want: false},
		{name: "multipart is never async", contentType: "multipart/form-data; boundary=x", body: "", want: false},
		{name: "query async=0", query: "async=0", contentType: "application/json", body: `{"prompt":"cat"}`, want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newImageRequestContext(t, tc.query, tc.contentType, tc.body)
			assert.Equal(t, tc.want, IsAsyncImageRequest(c))
		})
	}
}

func TestIsAsyncImageRequestLeavesBodyReadable(t *testing.T) {
	c := newImageRequestContext(t, "", "application/json", `{"prompt":"cat","async":true}`)
	require.True(t, IsAsyncImageRequest(c))

	storage, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	raw, err := storage.Bytes()
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"prompt":"cat"`,
		"probing the async flag must not consume the request body")
}

func TestShouldUseAsyncImageTask(t *testing.T) {
	t.Run("async channel plus async request goes to the task pipeline", func(t *testing.T) {
		c := newImageRequestContext(t, "async=true", "application/json", `{"prompt":"cat"}`)
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://toapis.cn")
		assert.True(t, ShouldUseAsyncImageTask(c))
	})

	t.Run("sync channel is not an async upstream", func(t *testing.T) {
		// 画布的图片契约对所有图片模型都带 ?async=true;同步渠道没有任务接口,
		// 所以这里必须为 false —— 它改走 ShouldWrapSyncImageAsTask 的后台包装。
		c := newImageRequestContext(t, "async=true", "application/json", `{"prompt":"cat"}`)
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://api.paipu.net")
		assert.False(t, ShouldUseAsyncImageTask(c))
	})

	t.Run("async channel without the flag is a sync call (and gets rejected later)", func(t *testing.T) {
		c := newImageRequestContext(t, "", "application/json", `{"prompt":"cat"}`)
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://rightapi.ai")
		assert.False(t, ShouldUseAsyncImageTask(c))
	})
}

// 慢同步渠道:客户端声明 async,而渠道没有原生异步上游时,必须走「后台跑同步
// 调用 + 立刻返回 task_id」的包装,否则 2–5 分钟的出图会被 Cloudflare 的
// 100 秒源站超时掐成 524。
func TestShouldWrapSyncImageAsTask(t *testing.T) {
	syncTaskSettings := dto.ChannelOtherSettings{AsyncImageProvider: constant.AsyncImageProviderSyncTask}

	t.Run("sync channel wraps an async request with no channel config at all", func(t *testing.T) {
		// 画布的图片契约一直带 ?async=true。旧规则只在「有人给这个渠道/模型配过
		// sync_task」时才认这个参数,于是每加一个慢模型就复发一次 524。
		c := newImageRequestContext(t, "async=true", "application/json", `{"prompt":"cat"}`)
		c.Set("original_model", "lec-ty-seedream-5-5")
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://api.lecapi.net")
		require.True(t, ShouldWrapSyncImageAsTask(c))
	})

	t.Run("body async flag is enough", func(t *testing.T) {
		c := newImageRequestContext(t, "", "application/json", `{"prompt":"cat","async":true}`)
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://api.lecapi.net")
		assert.True(t, ShouldWrapSyncImageAsTask(c))
	})

	t.Run("explicit sync_task channel still wraps", func(t *testing.T) {
		c := newImageRequestContext(t, "async=true", "application/json", `{"prompt":"cat"}`)
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://mirror.example.com")
		common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, syncTaskSettings)
		require.True(t, ShouldWrapSyncImageAsTask(c))
		// 判定已收敛成单一的 mode:同一个请求不会同时是「后台包装」和「上游任务」。
		// 老实现里两个谓词会同时为真,正确性靠路由的 if 顺序,这个断言把新契约钉死。
		assert.False(t, ShouldUseAsyncImageTask(c))
	})

	t.Run("plain sync client keeps the inline path", func(t *testing.T) {
		// 第三方 OpenAI 客户端不带 async,行为不能变。
		c := newImageRequestContext(t, "", "application/json", `{"prompt":"cat"}`)
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://mirror.example.com")
		common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, syncTaskSettings)
		assert.False(t, ShouldWrapSyncImageAsTask(c))
	})

	t.Run("per-model opt-out pins a model back to sync", func(t *testing.T) {
		c := newImageRequestContext(t, "async=true", "application/json", `{"prompt":"cat"}`)
		c.Set("original_model", "gpt-image-1-mini")
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://api.kungai.cc")
		common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, dto.ChannelOtherSettings{
			AsyncImageProviderModels: map[string]string{"gpt-image-1-mini": "sync"},
		})
		assert.False(t, ShouldWrapSyncImageAsTask(c))

		// 同渠道其它模型不受影响,照常包装
		other := newImageRequestContext(t, "async=true", "application/json", `{"prompt":"cat"}`)
		other.Set("original_model", "lec-ty-seedream-5-5")
		common.SetContextKey(other, constant.ContextKeyChannelBaseUrl, "https://api.kungai.cc")
		common.SetContextKey(other, constant.ContextKeyChannelOtherSetting, dto.ChannelOtherSettings{
			AsyncImageProviderModels: map[string]string{"gpt-image-1-mini": "sync"},
		})
		assert.True(t, ShouldWrapSyncImageAsTask(other))
	})

	t.Run("channel-level sync opt-out is honoured", func(t *testing.T) {
		c := newImageRequestContext(t, "async=true", "application/json", `{"prompt":"cat"}`)
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://mirror.example.com")
		common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, dto.ChannelOtherSettings{AsyncImageProvider: "none"})
		assert.False(t, ShouldWrapSyncImageAsTask(c))
	})

	t.Run("native async upstream is not wrapped", func(t *testing.T) {
		c := newImageRequestContext(t, "async=true", "application/json", `{"prompt":"cat"}`)
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://toapis.cn")
		assert.False(t, ShouldWrapSyncImageAsTask(c))
	})

	t.Run("platform resolves for sync_task", func(t *testing.T) {
		c := newImageRequestContext(t, "async=true", "application/json", `{"prompt":"cat"}`)
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://mirror.example.com")
		common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, syncTaskSettings)
		platform, ok := AsyncImagePlatformForRequest(c)
		require.True(t, ok)
		assert.Equal(t, constant.TaskPlatformSyncImage, platform)
	})
}

func TestAsyncImagePlatformForRequest(t *testing.T) {
	c := newImageRequestContext(t, "", "application/json", `{}`)

	_, ok := AsyncImagePlatformForRequest(c)
	assert.False(t, ok, "a channel without a recognisable upstream must not resolve to a platform")

	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://toapis.cn")
	platform, ok := AsyncImagePlatformForRequest(c)
	require.True(t, ok)
	assert.Equal(t, constant.TaskPlatformToapisImage, platform)

	c.Set("original_model", "TO-midjourney")
	platform, ok = AsyncImagePlatformForRequest(c)
	require.True(t, ok)
	assert.Equal(t, constant.TaskPlatformToapisMJImage, platform)
}

func TestAsyncImageProviderForRequest(t *testing.T) {
	cases := []struct {
		name     string
		baseURL  string
		model    string
		settings *dto.ChannelOtherSettings
		want     string
	}{
		{
			name: "unknown plain channel stays synchronous",
			want: "",
		},
		{
			name:    "toapis host is recognised without any setting",
			baseURL: "https://toapis.cn",
			want:    "toapis",
		},
		{
			name:    "toapis subdomain with path and port",
			baseURL: "https://api.toapis.com:443/v1",
			want:    "toapis",
		},
		{
			name:    "rightapi host is recognised without any setting",
			baseURL: "https://rightapi.ai",
			want:    "rightapi",
		},
		{
			name:    "midjourney model on toapis uses the mj protocol",
			baseURL: "https://toapis.cn",
			model:   "TO-midjourney",
			want:    "toapis_mj",
		},
		{
			name:    "ordinary image model on toapis stays on the images api",
			baseURL: "https://toapis.cn",
			model:   "TO-gpt-image-2",
			want:    "toapis",
		},
		{
			name:     "explicit channel setting wins over the host",
			baseURL:  "https://mirror.example.com",
			settings: &dto.ChannelOtherSettings{AsyncImageProvider: "  toapis  "},
			want:     "toapis",
		},
		{
			name:     "per-model override wins over the channel default",
			baseURL:  "https://toapis.cn",
			model:    "TO-midjourney",
			settings: &dto.ChannelOtherSettings{AsyncImageProvider: "toapis", AsyncImageProviderModels: map[string]string{"TO-midjourney": "toapis_mj"}},
			want:     "toapis_mj",
		},
		{
			name:     "a model marked sync opts out of the inferred channel",
			baseURL:  "https://toapis.cn",
			model:    "TO-legacy-sync-model",
			settings: &dto.ChannelOtherSettings{AsyncImageProviderModels: map[string]string{"TO-legacy-sync-model": "sync"}},
			want:     "",
		},
		{
			name:    "lookalike domain is not mistaken for toapis",
			baseURL: "https://eviltoapis.com",
			want:    "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newImageRequestContext(t, "", "application/json", `{}`)
			if tc.baseURL != "" {
				common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, tc.baseURL)
			}
			if tc.model != "" {
				c.Set("original_model", tc.model)
			}
			if tc.settings != nil {
				common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, *tc.settings)
			}
			assert.Equal(t, tc.want, AsyncImageProviderForRequest(c))
		})
	}
}
