package canvas_setting

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// resetGroupProviderPolicies 让每个用例从空策略开始:包级变量是全局状态,
// 用例之间必须互不影响。
func resetGroupProviderPolicies(t *testing.T) {
	t.Helper()
	require.NoError(t, UpdateGroupProviderPoliciesByJSONString("{}"))
	t.Cleanup(func() {
		_ = UpdateGroupProviderPoliciesByJSONString("{}")
	})
}

func TestUnconfiguredGroupSeesEveryProvider(t *testing.T) {
	resetGroupProviderPolicies(t)

	policy := GetGroupProviderPolicy("外部vip9")
	assert.Equal(t, ProviderModeAll, policy.Mode)
	assert.True(t, policy.Allows(CanvasCatalogProviderID))
	assert.True(t, policy.Allows("builtin-paipu"))
}

func TestParseGroupProviderPoliciesNormalizesAndSorts(t *testing.T) {
	policies, err := ParseGroupProviderPolicies(`{
		" 外部vip3 ": {"mode": " ONLY ", "providers": [" builtin-paipu ", "builtin-kungai", "builtin-paipu", ""]},
		"外部vip2": {"mode": "except", "providers": ["builtin-kungai"]},
		"外部vip1": {"providers": ["builtin-kungai"]}
	}`)
	require.NoError(t, err)

	only, ok := policies["外部vip3"]
	require.True(t, ok, "分组名应被 TrimSpace 后保存")
	assert.Equal(t, ProviderModeOnly, only.Mode)
	assert.Equal(t, []string{"builtin-kungai", "builtin-paipu"}, only.Providers,
		"去空、去重并按字典序排序")

	except := policies["外部vip2"]
	assert.Equal(t, ProviderModeExcept, except.Mode)
	assert.False(t, except.Allows(CanvasCatalogProviderID))
	assert.True(t, except.Allows("builtin-paipu"))

	// 缺省 mode 归一为 all,providers 被丢弃
	implicit := policies["外部vip1"]
	assert.Equal(t, ProviderModeAll, implicit.Mode)
	assert.Empty(t, implicit.Providers)
	assert.True(t, implicit.Allows("builtin-kungai"))
}

func TestParseGroupProviderPoliciesRejectsInvalidValues(t *testing.T) {
	cases := map[string]string{
		"非法 JSON":       `{"外部vip3":`,
		"未知模式":          `{"外部vip3": {"mode": "deny", "providers": ["builtin-kungai"]}}`,
		"only 但没有供应商":   `{"外部vip3": {"mode": "only", "providers": ["  "]}}`,
		"except 但没有供应商": `{"外部vip3": {"mode": "except"}}`,
		"空分组名":          `{"  ": {"mode": "all"}}`,
		"供应商不是字符串数组":    `{"外部vip3": {"mode": "only", "providers": [1]}}`,
		"供应商 id 含空格":    `{"外部vip3": {"mode": "only", "providers": ["builtin kungai"]}}`,
		"供应商 id 含中文":    `{"外部vip3": {"mode": "only", "providers": ["练功堂"]}}`,
		"供应商 id 超长":     `{"外部vip3": {"mode": "only", "providers": ["aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"]}}`,
		"供应商 id 以连字符开头": `{"外部vip3": {"mode": "only", "providers": ["-kungai"]}}`,
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseGroupProviderPolicies(value)
			assert.Error(t, err)
		})
	}
}

func TestEmptyValueMeansEveryProviderVisible(t *testing.T) {
	for _, value := range []string{"", "   ", "null", "{}"} {
		policies, err := ParseGroupProviderPolicies(value)
		require.NoError(t, err, "value=%q", value)
		assert.Empty(t, policies)
	}
}

func TestOnlyModeAllowsExactlyListedProviders(t *testing.T) {
	resetGroupProviderPolicies(t)
	require.NoError(t, UpdateGroupProviderPoliciesByJSONString(
		`{"外部vip3": {"mode": "only", "providers": ["builtin-kungai"]}}`))

	policy := GetGroupProviderPolicy("外部vip3")
	assert.True(t, policy.Allows(CanvasCatalogProviderID))
	assert.False(t, policy.Allows("builtin-paipu"))
}

func TestExceptModeDeniesListedProvidersOnly(t *testing.T) {
	resetGroupProviderPolicies(t)
	require.NoError(t, UpdateGroupProviderPoliciesByJSONString(
		`{"外部vip4": {"mode": "except", "providers": ["builtin-kungai"]}}`))

	policy := GetGroupProviderPolicy("外部vip4")
	assert.False(t, policy.Allows(CanvasCatalogProviderID))
	assert.True(t, policy.Allows("builtin-rightcode"))
}

func TestGroupPoliciesRoundTripThroughOptionString(t *testing.T) {
	resetGroupProviderPolicies(t)
	require.NoError(t, UpdateGroupProviderPoliciesByJSONString(
		`{"外部vip3": {"mode": "only", "providers": ["builtin-kungai"]}}`))

	serialized := GroupProviderPolicies2JSONString()
	parsed, err := ParseGroupProviderPolicies(serialized)
	require.NoError(t, err)
	require.Contains(t, parsed, "外部vip3")
	assert.True(t, parsed["外部vip3"].Allows(CanvasCatalogProviderID))
}

// 全局策略被整体替换后,之前取到的策略副本不能跟着变 —— 调用方可能跨请求持有它。
func TestReturnedPolicyIsACopy(t *testing.T) {
	resetGroupProviderPolicies(t)
	require.NoError(t, UpdateGroupProviderPoliciesByJSONString(
		`{"外部vip3": {"mode": "only", "providers": ["builtin-kungai"]}}`))

	policy := GetGroupProviderPolicy("外部vip3")
	require.NoError(t, UpdateGroupProviderPoliciesByJSONString("{}"))
	assert.Equal(t, []string{"builtin-kungai"}, policy.Providers)
}
