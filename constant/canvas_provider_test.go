package constant

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 管理端「分组供应商」直接拿这份清单做勾选,清单本身的正确性就是产品行为:
// 重复 id 会渲染出两个同值选项,空 name 会显示成一个只有 id 的怪选项,
// 非法 id 则会被服务端策略校验拒掉 —— 保存时才发现已经太晚。
func TestCanvasPresetProvidersAreUsable(t *testing.T) {
	providers := CanvasPresetProviders()
	require.NotEmpty(t, providers)

	pattern := regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	seen := make(map[string]struct{}, len(providers))
	for _, provider := range providers {
		assert.NotEmpty(t, provider.ID)
		assert.NotEmpty(t, provider.Name, "供应商 %s 缺少展示名", provider.ID)
		assert.Regexp(t, pattern, provider.ID, "供应商 id 必须是客户端可用的形态")
		_, duplicated := seen[provider.ID]
		assert.False(t, duplicated, "供应商 id 重复: %s", provider.ID)
		seen[provider.ID] = struct{}{}
	}

	// 目录供应商必须始终在清单里:策略要能单独「只允许/排除」它。
	assert.Contains(t, seen, "builtin-kungai")
	assert.Equal(t, "练功堂", providers[0].Name, "目录供应商排在最前,便于默认勾选")
}

// 返回的必须是副本:调用方(管理端响应)不该能改写包级清单。
func TestCanvasPresetProvidersReturnsCopy(t *testing.T) {
	first := CanvasPresetProviders()
	require.NotEmpty(t, first)
	original := first[0].Name
	first[0].Name = "被改坏的名字"

	assert.Equal(t, original, CanvasPresetProviders()[0].Name)
}
