package controller

import (
	"sort"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

// deriveContractIfEmpty 按 capabilities 的第一个已知 capability 推出 contract,
// 但只在管理员没填时才推 —— 手填永远优先(逃生舱,新契约/新 capability 上线前
// 靠人先兜底)。取不到已知映射就原样留空,交给既有的「contract 不能为空」校验
// 报错,而不是猜一个可能错的值。
func deriveContractIfEmpty(m *model.CanvasCatalogModel) {
	if m.Contract != "" {
		return
	}
	for _, cap := range parseCapabilities(m.Capabilities) {
		if contract, ok := constant.ContractForCapability(cap); ok {
			m.Contract = contract
			return
		}
	}
}

// GetAllCanvasCatalogModelsAdmin 管理端获取全部目录条目(含禁用),不分页。
func GetAllCanvasCatalogModelsAdmin(c *gin.Context) {
	models, err := model.GetAllCanvasCatalogModelsAdmin()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, models)
}

// GetCanvasCatalogModelAdmin 按 ID 获取单条目录条目。
func GetCanvasCatalogModelAdmin(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	m, err := model.GetCanvasCatalogModelByID(id)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	// 填充 models 表的说明和显示名称（2026-09-09）
	metaDescriptions, err := model.GetModelMetaDescriptionMap([]string{m.RemoteID})
	if err == nil && len(metaDescriptions) > 0 {
		if desc, ok := metaDescriptions[m.RemoteID]; ok && desc != "" {
			m.Description = desc
		}
	}
	metaDisplayNames, err := model.GetModelMetaDisplayNameMap([]string{m.RemoteID})
	if err == nil && len(metaDisplayNames) > 0 {
		if displayName, ok := metaDisplayNames[m.RemoteID]; ok && displayName != "" {
			m.DisplayName = displayName
		}
	}

	common.ApiSuccess(c, m)
}

// CreateCanvasCatalogModelAdmin 新建目录条目。
func CreateCanvasCatalogModelAdmin(c *gin.Context) {
	var m model.CanvasCatalogModel
	if err := c.ShouldBindJSON(&m); err != nil {
		common.ApiError(c, err)
		return
	}
	if m.RemoteID == "" {
		common.ApiErrorMsg(c, "remote_id 不能为空")
		return
	}
	if m.DisplayName == "" {
		common.ApiErrorMsg(c, "display_name 不能为空")
		return
	}
	// 说明真源在 models 表(2026-09-04 spec 3.7):目录侧不接受 description 入参,
	// 旧客户端带来的值一律丢弃,防止绕过前端重新制造第二份说明。
	m.Description = ""
	deriveContractIfEmpty(&m)
	if m.Contract == "" {
		common.ApiErrorMsg(c, "contract 不能为空,且无法从 capabilities 推导(未知 capability),请手填")
		return
	}
	if dup, err := model.IsCanvasCatalogRemoteIDDuplicated(0, m.RemoteID); err != nil {
		common.ApiError(c, err)
		return
	} else if dup {
		common.ApiErrorMsg(c, "remote_id 已存在")
		return
	}

	if err := m.Insert(); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, &m)
}

// UpdateCanvasCatalogModelAdmin 更新目录条目。
func UpdateCanvasCatalogModelAdmin(c *gin.Context) {
	var m model.CanvasCatalogModel
	if err := c.ShouldBindJSON(&m); err != nil {
		common.ApiError(c, err)
		return
	}
	if m.Id == 0 {
		common.ApiErrorMsg(c, "缺少目录条目 ID")
		return
	}
	if m.RemoteID == "" {
		common.ApiErrorMsg(c, "remote_id 不能为空")
		return
	}
	if m.DisplayName == "" {
		common.ApiErrorMsg(c, "display_name 不能为空")
		return
	}
	deriveContractIfEmpty(&m)
	if m.Contract == "" {
		common.ApiErrorMsg(c, "contract 不能为空")
		return
	}
	if dup, err := model.IsCanvasCatalogRemoteIDDuplicated(m.Id, m.RemoteID); err != nil {
		common.ApiError(c, err)
		return
	} else if dup {
		common.ApiErrorMsg(c, "remote_id 已存在")
		return
	}

	if err := m.Update(); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, &m)
}

// GetModelMappingInconsistenciesAdmin 列出同一对外模型名在不同启用渠道上
// 映射到不同上游目标的情况,供管理后台展示告警。不阻断任何保存操作 ——
// 见 model.CheckModelMappingConsistency 的注释:多渠道映射不同是合法的
// 负载均衡场景,这里只是给运营方一个"看起来像手误"的提示。
func GetModelMappingInconsistenciesAdmin(c *gin.Context) {
	inconsistencies, err := model.CheckModelMappingConsistency()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, inconsistencies)
}

// DeleteCanvasCatalogModelAdmin 删除(软删除)目录条目。
func DeleteCanvasCatalogModelAdmin(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.DeleteCanvasCatalogModel(id); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}

// BatchUpdateCanvasCatalogEnabledAdmin 批量上架/下架目录条目。
// Enabled 用指针:false 必须与「未提供」区分开 —— 与 CanvasCatalogModel.Enabled
// 是同一个 GORM 零值坑,裸 bool 会让人传 false 被当成没传。
func BatchUpdateCanvasCatalogEnabledAdmin(c *gin.Context) {
	var req struct {
		IDs     []int `json:"ids"`
		Enabled *bool `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiError(c, err)
		return
	}
	if len(req.IDs) == 0 {
		common.ApiErrorMsg(c, "缺少要更新的目录条目")
		return
	}
	if req.Enabled == nil {
		common.ApiErrorMsg(c, "缺少 enabled 取值")
		return
	}
	affected, err := model.BatchSetCanvasCatalogEnabled(req.IDs, *req.Enabled)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"updated": affected})
}

// canvasCatalogOverviewRow 是目录总览视图的一行:一个中转站已启用模型,
// 关联它(可能没有的)models 行与(可能没有的)canvas_catalog_model 行。
type canvasCatalogOverviewRow struct {
	ModelName string `json:"model_name"`
	ModelID   int    `json:"model_id"`
	CatalogID int    `json:"catalog_id"`
	// DisplayName 是画布目录条目自己的显示名(目录侧可改);MetaDisplayName 是
	// models 表里元信息页维护的显示名。两者刻意分开 —— 未配置的模型只有后者,
	// 前端「配置画布参数」时用它预填表单,不让管理员重打一遍。
	DisplayName     string `json:"display_name"`
	MetaDisplayName string `json:"meta_display_name"`
	// Description 是 models 表的说明(元信息页维护,目录侧只读),与
	// GetCanvasCatalogModelAdmin 里回填的 m.Description 同源,直接取 models 行。
	Description string `json:"description"`
	// EnableGroups 与元信息页「启用分组」列同源(abilities 缓存,见
	// model.GetModelEnableGroups),两处必须一致 —— 它回答的是"哪些分组现在真的
	// 能调用这个模型",与画布目录是否已配置无关。
	EnableGroups []string `json:"enable_groups"`
	// Channels 回答的是"这个模型现在走哪些渠道",与 EnableGroups 是两个维度:
	// 同一批渠道可以只在一个分组里供能,同一个分组也可以由多条渠道供能。
	// 管理端「按渠道筛选」用它做行匹配,只回填启用中的渠道。
	Channels            []canvasCatalogOverviewChannel    `json:"channels"`
	Contract            string                            `json:"contract"`
	Capabilities        string                            `json:"capabilities"`
	CatalogEnabled      bool                              `json:"catalog_enabled"`
	ModelStatus         int                               `json:"model_status"`
	Ready               bool                              `json:"ready"`
	GroupPricingEnabled bool                              `json:"group_pricing_enabled"`
	GroupPrices         []canvasCatalogOverviewGroupPrice `json:"group_prices"`
}

// canvasCatalogOverviewChannel 是总览行里的一条「供能渠道」。
type canvasCatalogOverviewChannel struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type canvasCatalogOverviewGroupPrice struct {
	GroupName string `json:"group_name"`
	// BillingMode 说明这一行的价格来自哪条计费路径，前端据此决定怎么显示：
	//   per_call     按次固定价（models.model_price 或分组价行的 model_price）
	//   tier_table   档位计费（price_tiers）
	//   ratio        按 token 倍率（model_ratio / completion_ratio）
	//   tiered_expr  表达式计费（billing_setting.billing_mode = tiered_expr）
	// 空 = 未定价。
	BillingMode string   `json:"billing_mode"`
	QuotaType   int      `json:"quota_type"`
	Price       *float64 `json:"price"`
	// PriceTiers 档位计费的档表（原价）。非 nil 时该分组的计费以档表为准，
	// 展示层据此显示"档表 ×N"徽章而非单值价格。
	PriceTiers *types.PriceTierList `json:"price_tiers,omitempty"`
	// BillingExpr 表达式计费的原文（BillingMode=tiered_expr 时有值）。
	// 表达式与分组无关（分组只影响结算时的倍率），所以每个分组行都带同一份。
	BillingExpr string `json:"billing_expr,omitempty"`
	// InputPricePerM / OutputPricePerM 是按 token 倍率折算出的「每百万 token
	// 美元价」，让总览显示真实金额而不是裸倍率。仅 BillingMode=ratio 时有值。
	InputPricePerM  *float64 `json:"input_price_per_m,omitempty"`
	OutputPricePerM *float64 `json:"output_price_per_m,omitempty"`
}

// buildOverviewGroupPrices 对一个模型算出它在**全部**已知分组上的价格。
// 全局倍率/价格与分组价格表都已由调用方一次性拉好(见 GetCanvasCatalogOverviewAdmin),
// 这里只做纯内存换算 —— 不要在这个函数里查库,否则 N 个模型 × M 个分组就是
// N×M 次查询。
func buildOverviewGroupPrices(
	modelName string,
	groupPricingEnabled bool,
	groupPrices map[string]model.ModelGroupPrice,
	groupNames []string,
) []canvasCatalogOverviewGroupPrice {
	out := make([]canvasCatalogOverviewGroupPrice, 0, len(groupNames))
	// 表达式计费：价格既不在 models 表也不在分组价表里，四条价格来源全空。
	// 表达式本身与分组无关（分组只影响结算倍率），所以每个分组行都带上它。
	tieredExpr := ""
	if billing_setting.GetBillingMode(modelName) == billing_setting.BillingModeTieredExpr {
		tieredExpr, _ = billing_setting.GetBillingExpr(modelName)
	}
	for _, groupName := range groupNames {
		row := canvasCatalogOverviewGroupPrice{GroupName: groupName}
		if tieredExpr != "" {
			row.BillingMode = billing_setting.BillingModeTieredExpr
			row.BillingExpr = tieredExpr
			out = append(out, row)
			continue
		}
		// 档位计费优先：模型(对该分组)配了档表时，总览以档表为准展示。
		if tierTable := model.ResolveGroupTierTableFromPreloaded(modelName, groupName, groupPricingEnabled, groupPrices); tierTable != nil {
			row.QuotaType = 1
			row.BillingMode = "tier_table"
			row.PriceTiers = tierTable.PriceTiers
			out = append(out, row)
			continue
		}
		resolved := model.ResolveGroupPriceFromPreloaded(modelName, groupName, groupPricingEnabled, groupPrices)
		row.QuotaType = resolved.QuotaType
		if resolved.Available {
			price := resolved.ModelPrice
			if resolved.QuotaType == 0 {
				// 按 token 倍率计费没有一个"每次调用多少钱"的单一数字 —— 展示
				// ModelRatio(与「分组与模型定价」页面展示的口径一致),而不是编一个
				// 虚假的按次价格;同时给出折算后的每百万 token 金额,免得管理端
				// 把裸倍率当钱读。
				price = resolved.ModelRatio
				row.BillingMode = "ratio"
				if common.QuotaPerUnit > 0 && resolved.ModelRatio > 0 {
					inputPerM := resolved.ModelRatio * 1_000_000 / common.QuotaPerUnit * resolved.GroupRatioApplied
					row.InputPricePerM = &inputPerM
					if resolved.CompletionRatio > 0 {
						outputPerM := inputPerM * resolved.CompletionRatio
						row.OutputPricePerM = &outputPerM
					}
				}
			} else {
				row.BillingMode = "per_call"
			}
			row.Price = &price
		}
		out = append(out, row)
	}
	return out
}

// GetCanvasCatalogOverviewAdmin 返回中转站全部已启用模型与画布目录配置状态的
// 关联视图,供管理端"已配置完成 / 未配置"两页分类使用。
//
// 与 GetAllCanvasCatalogModelsAdmin(现有的目录行 CRUD 列表)刻意分开 ——
// 后者的响应形状被编辑表单直接消费,改它的形状会牵动那个表单;这个总览
// 视图是新的独立读接口,不复用也不改造现有接口。
//
// /api/canvas/catalog 的下发内容不受这个接口影响 —— 它仍然只读
// canvas_catalog_model 表,未配置模型只存在于这个管理端视图里。
func GetCanvasCatalogOverviewAdmin(c *gin.Context) {
	enabledNames := model.GetEnabledModels()

	// 「模型 → 启用渠道」一次取全量再按模型回填,不在循环里逐模型查库。
	channelRefs, err := model.GetEnabledModelChannelRefs()
	if err != nil {
		common.ApiError(c, err)
		return
	}

	var modelRows []model.Model
	if err := model.DB.Find(&modelRows).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	modelByName := make(map[string]model.Model, len(modelRows))
	for _, m := range modelRows {
		modelByName[m.ModelName] = m
	}

	catalogRows, err := model.GetAllCanvasCatalogModelsAdmin()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	catalogByRemoteID := make(map[string]model.CanvasCatalogModel, len(catalogRows))
	for _, cr := range catalogRows {
		catalogByRemoteID[cr.RemoteID] = cr
	}

	allGroupPrices, err := model.GetAllModelGroupPrices()
	if err != nil {
		common.ApiError(c, err)
		return
	}

	groupRatios := ratio_setting.GetGroupRatioCopy()
	groupNames := make([]string, 0, len(groupRatios))
	for name := range groupRatios {
		groupNames = append(groupNames, name)
	}
	sort.Strings(groupNames)

	// 行集是**三者并集**。任何一个来源缺失都会让运营方看到「我明明配过它,
	// 这里却找不到」:
	//
	//  1. abilities 里启用的 —— 常规来源,正在供能的模型;
	//  2. 已建目录条目的 —— 渠道停用/删除后 abilities 会消失,但配过的条目
	//     不该凭空不见;
	//  3. **models 表里的** —— 元信息页给一个模型配了显示名/说明(那是画布
	//     展示的真源),但该模型还没接渠道、也没建目录条目时,前两个来源都
	//     不含它,它会在本页整个消失。而元信息页显示的正是 models 表全量,
	//     两页数量就此对不上(实机:45 vs 31,差的 14 个全是这一类)。
	names := make(map[string]struct{}, len(enabledNames)+len(catalogRows)+len(modelRows))
	for _, n := range enabledNames {
		names[n] = struct{}{}
	}
	for _, cr := range catalogRows {
		names[cr.RemoteID] = struct{}{}
	}
	for _, m := range modelRows {
		names[m.ModelName] = struct{}{}
	}

	rows := make([]canvasCatalogOverviewRow, 0, len(names))
	for name := range names {
		mm, hasModel := modelByName[name]
		cr, hasCatalog := catalogByRemoteID[name]

		// 与元信息页同一个取值函数:两页的「启用分组」必须逐字一致,不能各算一遍。
		// Channels 显式初始化成空切片而不是留 nil:Go 把 nil 切片 marshal 成
		// null,前端拿到 null 再做 any(...) 会直接抛错、整页白屏(2026-12-03 事故)。
		row := canvasCatalogOverviewRow{
			ModelName:    name,
			EnableGroups: model.GetModelEnableGroups(name),
			Channels:     make([]canvasCatalogOverviewChannel, 0),
		}
		// 渠道按 ID 升序:同一模型的多条渠道来自 GROUP BY,不排序则每次刷新
		// 顺序都可能变,管理端筛选下拉里的选项也会跟着跳。
		for _, ref := range channelRefs[name] {
			row.Channels = append(row.Channels, canvasCatalogOverviewChannel{
				ID:   ref.ChannelId,
				Name: ref.ChannelName,
			})
		}
		sort.Slice(row.Channels, func(i, j int) bool { return row.Channels[i].ID < row.Channels[j].ID })
		if hasModel {
			row.ModelID = mm.Id
			row.ModelStatus = mm.Status
			row.MetaDisplayName = mm.DisplayName
			row.Description = mm.Description
		}
		if hasCatalog {
			row.CatalogID = cr.Id
			row.DisplayName = cr.DisplayName
			row.Contract = cr.Contract
			row.Capabilities = cr.Capabilities
			row.CatalogEnabled = cr.IsEnabled()
			row.Ready = model.IsCanvasReady(&cr)
		}

		groupPricingEnabled := hasModel && mm.GroupPricingEnabled
		row.GroupPricingEnabled = groupPricingEnabled
		row.GroupPrices = buildOverviewGroupPrices(name, groupPricingEnabled, allGroupPrices[name], groupNames)

		rows = append(rows, row)
	}

	sort.Slice(rows, func(i, j int) bool { return rows[i].ModelName < rows[j].ModelName })

	common.ApiSuccess(c, rows)
}
