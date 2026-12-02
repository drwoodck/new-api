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

// 图片请求的路径判定矩阵。
//
// 这张表就是「同步 / 同步包任务 / 上游任务 / 400」四种结局的完整契约:任何一次
// 改动都必须让这四列仍然落对格。历史上这里出过两次问题 ——
//   - 慢同步渠道不包装,2–5 分钟出图被 CDN 掐成 524;
//   - 包装路径继承了请求级请求体存储,任务刚建好就 "body storage is closed"。
func TestResolveImageMode(t *testing.T) {
	syncTask := dto.ChannelOtherSettings{AsyncImageProvider: constant.AsyncImageProviderSyncTask}
	channelOptOut := dto.ChannelOtherSettings{AsyncImageProvider: "none"}

	cases := []struct {
		name     string
		query    string
		baseURL  string
		model    string
		settings *dto.ChannelOtherSettings
		route    ImageRoute
		want     ImageMode
	}{
		// ── 同步上游(lecapi / 自建镜像等)──
		{name: "普通同步请求", baseURL: "https://api.lecapi.net", route: ImageRouteGenerations, want: ImageModeSync},
		{name: "同步上游 + async = 后台包装", query: "async=true", baseURL: "https://api.lecapi.net", route: ImageRouteGenerations, want: ImageModeSyncAsTask},
		{name: "无渠道配置 + async = 后台包装", query: "async=1", baseURL: "https://mirror.example.com", route: ImageRouteGenerations, want: ImageModeSyncAsTask},
		{name: "images/edits 也包装", query: "async=true", baseURL: "https://api.lecapi.net", route: ImageRouteEdits, want: ImageModeSyncAsTask},
		{name: "edits 别名也包装", query: "async=true", baseURL: "https://api.lecapi.net", route: ImageRouteEditAlias, want: ImageModeSyncAsTask},

		// ── 显式配置 ──
		{name: "渠道显式 sync_task 仍然包装", query: "async=true", baseURL: "https://mirror.example.com", settings: &syncTask, route: ImageRouteGenerations, want: ImageModeSyncAsTask},
		{name: "sync_task 渠道的同步请求不包装", baseURL: "https://mirror.example.com", settings: &syncTask, route: ImageRouteGenerations, want: ImageModeSync},
		{name: "渠道级 opt-out 回到同步", query: "async=true", baseURL: "https://mirror.example.com", settings: &channelOptOut, route: ImageRouteGenerations, want: ImageModeSync},

		// ── 原生异步上游(toapis / rightapi)──
		{name: "原生异步 + async = 上游任务", query: "async=true", baseURL: "https://toapis.cn", route: ImageRouteGenerations, want: ImageModeUpstreamTask},
		{name: "rightapi 同样是上游任务", query: "async=true", baseURL: "https://rightapi.ai", route: ImageRouteGenerations, want: ImageModeUpstreamTask},
		{name: "原生异步 + 没要任务 = 400", baseURL: "https://toapis.cn", route: ImageRouteGenerations, want: ImageModeAsyncRequired},
		{name: "原生异步 + edits 无任务分支 = 400", query: "async=true", baseURL: "https://toapis.cn", route: ImageRouteEdits, want: ImageModeAsyncRequired},

		// ── 模型级覆盖 ──
		{
			name: "模型级 opt-out 优先于渠道推断", query: "async=true", baseURL: "https://api.kungai.cc",
			model: "gpt-image-1-mini", settings: &dto.ChannelOtherSettings{
				AsyncImageProviderModels: map[string]string{"gpt-image-1-mini": "sync"},
			}, route: ImageRouteGenerations, want: ImageModeSync,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newImageRequestContext(t, tc.query, "application/json", `{"prompt":"cat"}`)
			if tc.baseURL != "" {
				common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, tc.baseURL)
			}
			if tc.model != "" {
				c.Set("original_model", tc.model)
			}
			if tc.settings != nil {
				common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, *tc.settings)
			}

			decision := ResolveImageMode(c, tc.route)

			assert.Equal(t, tc.want, decision.Mode)
			assert.Equal(t, tc.route, decision.Route)
			assert.NotEmpty(t, decision.Reason, "每个决策都必须能解释原因")
		})
	}
}

// 决策是互斥的:同一个请求不可能既要求「后台包装」又要求「上游任务」。
//
// 旧实现里两个谓词会同时为真,靠路由里的 if 顺序决定,这条断言把新契约固定下来。
func TestResolveImageModeIsMutuallyExclusive(t *testing.T) {
	c := newImageRequestContext(t, "async=true", "application/json", `{"prompt":"cat"}`)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://mirror.example.com")
	common.SetContextKey(c, constant.ContextKeyChannelOtherSetting,
		dto.ChannelOtherSettings{AsyncImageProvider: constant.AsyncImageProviderSyncTask})

	assert.True(t, ShouldWrapSyncImageAsTask(c))
	assert.False(t, ShouldUseAsyncImageTask(c), "同一个请求不能既是后台包装又是上游任务")
}

// 判定不能吃掉请求体:后面真正转发还要用它。
func TestResolveAndNoteImageModeKeepsBodyAndReportsMode(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations?async=true",
		strings.NewReader(`{"prompt":"cat","async":true}`))
	c.Request.Header.Set("Content-Type", "application/json")

	decision := ResolveAndNoteImageMode(c, ImageRouteGenerations)
	require.Equal(t, ImageModeSyncAsTask, decision.Mode)

	assert.Equal(t, string(ImageModeSyncAsTask), c.Writer.Header().Get("X-Relay-Image-Mode"),
		"响应头必须能一眼看出走的哪条路径")

	storage, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	raw, err := storage.Bytes()
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"prompt":"cat"`, "判定过程不能消费请求体")
}
