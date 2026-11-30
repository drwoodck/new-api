package canvas_setting

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
)

// providerIDPattern 约束供应商 id 的形态。
//
// 只允许字母/数字开头、后续字母数字与 . _ -:画布客户端的内置 id 都是这个形态
// (builtin-kungai、builtin-jinlin-seedance25、sslip-seedance-2-5-480p)。
// 这条校验挡的是「手填时混进中文、空格、逗号」这类必然不生效的值 —— 未在
// 内置清单里的自定义 id 仍然允许(客户端可以自建供应商)。
var providerIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// CanvasCatalogProviderID 是画布客户端里承载远程模型目录的供应商 id。
//
// 这个值必须与画布客户端的两处常量保持一致:
//   - src-tauri/src/sync/catalog.rs 的 CATALOG_PROVIDER_ID
//   - src/lib/commercialScope.ts 的 COMMERCIAL_PROVIDER_ID
//
// 服务端不保存客户端的供应商清单(那是客户端预置的本地数据),但需要知道
// 「目录供应商」是谁:分组策略里只要允许/禁止它,就能决定整份目录的模型
// 是否对用户可见。
const CanvasCatalogProviderID = "builtin-kungai"

// 分组供应商可见性模式。
const (
	// ProviderModeAll:不按供应商收窄(默认)。
	ProviderModeAll = "all"
	// ProviderModeOnly:只允许 Providers 里的供应商。
	ProviderModeOnly = "only"
	// ProviderModeExcept:允许除 Providers 以外的供应商。
	ProviderModeExcept = "except"
)

// GroupProviderPolicy 是单个分组的供应商可见性策略。
//
// 语义与「模型授权(abilities)」正交:授权决定该分组能用哪些**目录模型**,
// 本策略决定画布客户端里能看到哪些**供应商**(以及它们的本地预置模型)。
type GroupProviderPolicy struct {
	Mode      string   `json:"mode"`
	Providers []string `json:"providers,omitempty"`
}

// Allows 报告 providerID 在该策略下是否可见。
//
// 未知 mode 一律按 all 处理:策略解析在写入侧已经校验过,这里只是容错 ——
// 把一条脏配置解读成「全部可见」比解读成「全部不可见」安全(后者会让用户的
// 画布突然一个模型都没有)。
func (p GroupProviderPolicy) Allows(providerID string) bool {
	switch p.Mode {
	case ProviderModeOnly:
		return containsString(p.Providers, providerID)
	case ProviderModeExcept:
		return !containsString(p.Providers, providerID)
	default:
		return true
	}
}

var (
	groupProviderPolicies     = map[string]GroupProviderPolicy{}
	groupProviderPoliciesLock sync.RWMutex
)

// GroupProviderPolicies2JSONString 返回当前策略的 JSON 字符串,供 option 下发。
func GroupProviderPolicies2JSONString() string {
	groupProviderPoliciesLock.RLock()
	defer groupProviderPoliciesLock.RUnlock()

	if len(groupProviderPolicies) == 0 {
		return "{}"
	}
	data, err := common.Marshal(groupProviderPolicies)
	if err != nil {
		// map[string]GroupProviderPolicy 只含字符串与字符串切片,序列化不会失败;
		// 真失败时返回空策略(等价于「全部可见」),不让一次序列化异常把配置吞掉。
		return "{}"
	}
	return string(data)
}

// UpdateGroupProviderPoliciesByJSONString 解析并整体替换内存里的分组策略。
// 调用方(model.updateOptionMap)在写库前已经用 ValidateGroupProviderPoliciesJSON
// 校验过一次;这里再解析一次以保证内存与落库值同源。
func UpdateGroupProviderPoliciesByJSONString(value string) error {
	policies, err := ParseGroupProviderPolicies(value)
	if err != nil {
		return err
	}
	groupProviderPoliciesLock.Lock()
	groupProviderPolicies = policies
	groupProviderPoliciesLock.Unlock()
	return nil
}

// ValidateGroupProviderPoliciesJSON 是 option 写入前的校验入口。
func ValidateGroupProviderPoliciesJSON(value string) error {
	_, err := ParseGroupProviderPolicies(value)
	return err
}

// ParseGroupProviderPolicies 把 JSON 解析成归一化后的策略表。
//
// 空串与 "null" 都按空策略处理(等价于所有分组「全部可见」),这样清空输入框
// 就能回到默认行为,不需要管理员手填 {}。
func ParseGroupProviderPolicies(value string) (map[string]GroupProviderPolicy, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || trimmed == "null" {
		return map[string]GroupProviderPolicy{}, nil
	}

	var raw map[string]GroupProviderPolicy
	if err := common.UnmarshalJsonStr(trimmed, &raw); err != nil {
		return nil, fmt.Errorf("分组供应商可见性必须是 JSON 对象: %w", err)
	}

	policies := make(map[string]GroupProviderPolicy, len(raw))
	for group, policy := range raw {
		groupName := strings.TrimSpace(group)
		if groupName == "" {
			return nil, errors.New("分组供应商可见性里存在空分组名")
		}
		normalized, err := normalizeGroupProviderPolicy(policy)
		if err != nil {
			return nil, fmt.Errorf("分组 %q: %w", groupName, err)
		}
		policies[groupName] = normalized
	}
	return policies, nil
}

func normalizeGroupProviderPolicy(policy GroupProviderPolicy) (GroupProviderPolicy, error) {
	mode := strings.ToLower(strings.TrimSpace(policy.Mode))
	if mode == "" {
		mode = ProviderModeAll
	}
	switch mode {
	case ProviderModeAll:
		// all 下 providers 没有语义,直接丢掉,避免管理员改了 mode 之后
		// 残留的 id 列表在切换回 only/except 时意外生效。
		return GroupProviderPolicy{Mode: ProviderModeAll}, nil
	case ProviderModeOnly, ProviderModeExcept:
	default:
		return GroupProviderPolicy{}, fmt.Errorf(
			"未知的可见性模式 %q(只支持 all / only / except)", policy.Mode)
	}

	providers := make([]string, 0, len(policy.Providers))
	seen := make(map[string]struct{}, len(policy.Providers))
	for _, provider := range policy.Providers {
		id := strings.TrimSpace(provider)
		if id == "" {
			continue
		}
		if !providerIDPattern.MatchString(id) {
			return GroupProviderPolicy{}, fmt.Errorf(
				"供应商 id %q 不合法:只允许字母、数字与 . _ -,且不超过 64 个字符", id)
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		providers = append(providers, id)
	}
	if len(providers) == 0 {
		return GroupProviderPolicy{}, fmt.Errorf("mode=%s 时必须至少配置一个供应商 id", mode)
	}
	// 排序只为让落库/下发稳定(diff 友好),不影响语义。
	sort.Strings(providers)
	return GroupProviderPolicy{Mode: mode, Providers: providers}, nil
}

// GetGroupProviderPolicy 返回某个分组生效的策略。未配置的分组一律「全部可见」。
func GetGroupProviderPolicy(group string) GroupProviderPolicy {
	groupProviderPoliciesLock.RLock()
	defer groupProviderPoliciesLock.RUnlock()

	policy, ok := groupProviderPolicies[group]
	if !ok {
		return GroupProviderPolicy{Mode: ProviderModeAll}
	}
	// 拷贝一份:调用方可能长期持有,不能让它读到被整体替换前的旧切片。
	if len(policy.Providers) > 0 {
		providers := make([]string, len(policy.Providers))
		copy(providers, policy.Providers)
		policy.Providers = providers
	}
	return policy
}

// GetAllGroupProviderPolicies 返回策略表副本,管理端展示用。
func GetAllGroupProviderPolicies() map[string]GroupProviderPolicy {
	groupProviderPoliciesLock.RLock()
	defer groupProviderPoliciesLock.RUnlock()

	out := make(map[string]GroupProviderPolicy, len(groupProviderPolicies))
	for group, policy := range groupProviderPolicies {
		if len(policy.Providers) > 0 {
			providers := make([]string, len(policy.Providers))
			copy(providers, policy.Providers)
			policy.Providers = providers
		}
		out[group] = policy
	}
	return out
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
