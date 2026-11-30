package controller

import (
	"crypto/md5"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/canvas_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

// canvasCatalogWireModel 是画布客户端契约(docs/superpowers/specs
// 2026-08-17-remote-model-catalog-design.md 第 1 节)的线上格式,与
// model.CanvasCatalogModel(管理端存储格式)刻意分开:存储层 capabilities /
// param_schema / schema_override 是后台文本框的原样字符串,而客户端要求
// capabilities 是数组、param_schema 是 JSON 对象。直接把 GORM 模型 marshal
// 出去,客户端整份目录都会解析失败(reqwest "error decoding response body"),
// 必须在这里做一次存储格式 → 契约格式的转换。
type canvasCatalogWireModel struct {
	RemoteID     string   `json:"remote_id"`
	DisplayName  string   `json:"display_name"`
	Capabilities []string `json:"capabilities"`
	Enabled      bool     `json:"enabled"`
	Description  *string  `json:"description"`
	Pricing      *string  `json:"pricing"`
	// PricingSource 标记 pricing 文案来源:auto = 按计费真源自动生成,
	// custom = 管理员手填覆盖。空 = 旧响应(本字段引入前的缓存)不下发,
	// 客户端 serde 忽略未知字段,向后兼容。
	PricingSource  string          `json:"pricing_source,omitempty"`
	Limitations    *string         `json:"limitations"`
	Contract       string          `json:"contract"`
	ParamSchema    json.RawMessage `json:"param_schema"`
	SchemaOverride *string         `json:"schema_override"`
	RequiresVocab  int             `json:"requires_vocab"`
	// MediaConfig 是参考素材形态(对应画布 profile 的 request_shape.media)。
	// 决定画布把参考图/视频/音频放进请求的哪个字段、用什么形态 —— 各上游
	// 供应商差异极大,而 Sora 渠道是透传的,只能靠这里配准。
	//
	// omitempty + 老客户端忽略未知字段:不下发时画布继续用契约模板的默认形态,
	// 行为与本次改动前完全一致。
	MediaConfig json.RawMessage `json:"media_config,omitempty"`

	// GroupVisible 表示该条目是否在调用者分组的可用模型集里(派生自 abilities,
	// 不是目录自己的列)。它是**唯一**的分组可见性信号:条目永远全量下发,
	// 不可见的只是把这一位标成 false —— 画布据此把本地已有的行翻成隐藏并停用
	// 选型开关(见画布客户端 sync/catalog.rs 的 mark_group_hidden)。
	//
	// 为什么是独立字段、而不是复用 Enabled:画布把 Enabled 直接写进本地
	// models.enabled 列(sync/catalog.rs 的 apply_entry),而那一列**同时**是
	// 用户自己的模型勾选开关(ProviderDetailPanel 的启用/停用),且冲突时
	// 无条件覆写(model_repo.rs 的 `enabled = excluded.enabled`)。从目录侧
	// 写 Enabled 表达「分组不可见」,会在每次同步静默清掉用户的选择。
	//
	// 也不能用「从响应里删掉行」来表达:删行会让客户端拿不到「这条已不可见」
	// 的信号,上一轮同步进来的行会带着旧的 group_visible=true 永远留在下拉里;
	// 而 payload 为空/大幅缩水还会触发客户端的目录收缩保护,整轮同步被拒。
	GroupVisible bool `json:"group_visible"`

	// GroupPrice 是已经按调用者分组算好的价格 —— 只下发调用者自己那一个分组的
	// 数字,不下发其它分组的价格(用户的分组只能看到自己分组的价)。
	// nil 表示"没有价格信息":取不到有效分组(fail-open,与 GroupVisible 同一
	// 处理原则)、或分别定价模式下这个分组没有配置价格。**刻意不用 0 表示
	// 不可用**——0 会被画布当"免费"处理并放过余额闸门,而"没有价格信息"与
	// "免费"是两件完全不同的事。
	GroupPrice *canvasGroupPrice `json:"group_price"`
}

// canvasGroupPrice 字段命名与形状对齐画布已有的 relay/pricing.rs 的
// PricingItem,让画布侧能直接复用已有的预估公式(src/lib/costEstimate.ts),
// 不需要为这个新字段单独写一套。
type canvasGroupPrice struct {
	// QuotaType: 0 = 按 token 倍率计费,1 = 按次/按量固定价。
	QuotaType        int      `json:"quota_type"`
	ModelPrice       float64  `json:"model_price"`
	ModelRatio       float64  `json:"model_ratio"`
	CompletionRatio  float64  `json:"completion_ratio"`
	VideoSecondPrice *float64 `json:"video_second_price,omitempty"`
	// PriceTiers 档位计费的档表(统一模式为已 ×分组倍率的终价、分别定价为
	// 行内终价 —— 与 ModelPrice 同语义:目录下发"已按调用者分组算好的数字",
	// 画布侧不再叠乘)。非 nil 时画布以档表为准选档计价,
	// ModelPrice/VideoSecondPrice 等旧字段不再参与。
	PriceTiers *types.PriceTierList `json:"price_tiers,omitempty"`
	// GroupRatioApplied:统一模式下是该分组的 GroupRatio;分别定价模式下恒为 1
	// (分别定价的数字本身就是最终价,不再叠乘倍率——ResolveGroupPrice 的既有约定)。
	GroupRatioApplied float64 `json:"group_ratio_applied"`
}

// parseCapabilities 兼容管理员在文本框里的几种写法:JSON 数组
// `["video_gen","image_gen"]`、逗号分隔 `video_gen,image_gen`,以及顿号 /
// 分号 / 空白分隔。解析结果为空时返回空数组而非 null,保持契约形状稳定。
func parseCapabilities(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{}
	}
	if strings.HasPrefix(trimmed, "[") {
		var arr []string
		if err := json.Unmarshal([]byte(trimmed), &arr); err == nil && arr != nil {
			return arr
		}
	}
	out := make([]string, 0, 4)
	for _, p := range strings.FieldsFunc(trimmed, func(r rune) bool {
		switch r {
		case ',', '，', '、', ';', '；', '\n', '\t', ' ':
			return true
		}
		return false
	}) {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// resolveCanvasGroupPrice 算出某个 remote_id(= 计费用的字面模型名,两者
// 本就是同一个字符串,已核实)在给定分组下的价格,供目录下发使用。
// group 为空表示"没有分组信息"(取不到有效分组),此时 fail-open 返回 nil ——
// 与 GroupVisible 同一处理原则:宁可不下发价格,也不能下发一个错误的 0。
// groupPrices 是调用方已按模型预载好的分组价格行(本模型各分组 → 行,可能为空
// map)——目录下发循环零逐条点查 model_group_prices(见 GetCanvasCatalog)。
func resolveCanvasGroupPrice(remoteID, group string, groupPrices map[string]model.ModelGroupPrice) *canvasGroupPrice {
	if group == "" {
		return nil
	}
	// 阶梯表达式计费的模型没有单一标价:价格由表达式按上下文长度/缓存/图片等
	// 维度现算。这类模型的 models.model_ratio 只是个与计费无关的占位值(线上是
	// 37.5),照它下发分组价,画布会显示「$75/M 输入 · $150/M 输出」—— 一个任何
	// 用户都不会被收取的价格。宁可不下发,让画布回退到 pricing 文案
	// (DescribeBillingExpr 生成的阶梯说明,或管理员手填的说明)。
	if model.UsesTieredExprBilling(remoteID) {
		return nil
	}
	groupPricingEnabled := model.IsGroupPricingEnabled(remoteID)
	// 档位计费最优先：模型配了档表(全局或行内)时下发档表(原价)。
	// 与 ModelPriceHelperPerCall 的档位分支同序 —— 优先级矩阵见
	// model/model_group_price.go 的 ResolveTierPrice 注释。
	// 用预载行版:分别定价模式只认预载的行内档表,统一模式走全局档表(内存缓存),
	// 都不再查库。
	if tierTable := model.ResolveGroupTierTableFromPreloaded(remoteID, group, groupPricingEnabled, groupPrices); tierTable != nil {
		return &canvasGroupPrice{
			QuotaType:         1,
			PriceTiers:        tierTable.PriceTiers,
			GroupRatioApplied: tierTable.GroupRatioApplied,
		}
	}
	// 分别定价模式的行内秒价:行是唯一价格权威,与 ModelPriceHelperPerCall
	// 的秒价分支同序 —— 行内 VideoSecondPrice(nil/≤0 视为未启用)是最终价,
	// 不叠乘分组倍率(GroupRatioApplied=1);行内没有秒价列时也不回退全局秒价
	// (计费侧同样不回退,直接落到行内标量),否则目录会下发一个计费根本
	// 不会收取的按秒价。
	if groupPricingEnabled {
		row, ok := groupPrices[group]
		if !ok {
			// 该分组没有价格行 = 分组不可用(与计费侧同判),不下发价格。
			return nil
		}
		if _, ok := model.ResolveVideoSecondPriceForGroup(remoteID, group, true, &row); ok {
			// 只填 VideoSecondPrice,别把秒价再塞进 ModelPrice —— 后者在契约里是
			// 「按次/按量固定价」,填秒价会让只读 ModelPrice 的客户端(以及旧版画布)
			// 把按秒计费的模型显示成「$x/次」。2026-10-26 修。
			return &canvasGroupPrice{
				QuotaType:         1,
				VideoSecondPrice:  row.VideoSecondPrice,
				GroupRatioApplied: 1,
			}
		}
		resolved := model.ResolveGroupPriceFromRow(&row)
		if !resolved.Available {
			return nil
		}
		return &canvasGroupPrice{
			QuotaType:         resolved.QuotaType,
			ModelPrice:        resolved.ModelPrice,
			ModelRatio:        resolved.ModelRatio,
			CompletionRatio:   resolved.CompletionRatio,
			GroupRatioApplied: resolved.GroupRatioApplied,
		}
	}
	// 统一模式的视频按秒计费。口径修复(2026-09-04 spec 3.3):与档表/按次
	// 同口径,下发**已乘分组倍率的终价**——旧版下发原价+分离倍率,固定
	// ratio=1 的客户端会低估(0.1×3 分组实收 0.3,客户端按 0.1 估算)。
	if secondPrice, ok := ratio_setting.GetVideoSecondPrice(remoteID); ok {
		groupRatio := ratio_setting.GetGroupRatio(group)
		finalPrice := secondPrice * groupRatio
		// 同上:秒价只走 VideoSecondPrice,ModelPrice 留 0(= 没有按次价)。
		return &canvasGroupPrice{
			QuotaType:         1,
			VideoSecondPrice:  &finalPrice,
			GroupRatioApplied: groupRatio,
		}
	}
	resolved, err := model.ResolveGroupPrice(remoteID, group)
	if err != nil {
		// 与 abilities 查询失败同一处理:查询失败不等于"这个分组真的不可用",
		// 判成不可用会让画布把它当成免费/不可用来源,宁可不下发。
		common.SysError(fmt.Sprintf("解析模型 %s 在分组 %s 下的价格失败,本次目录不下发该条目的价格: %v", remoteID, group, err))
		return nil
	}
	if !resolved.Available {
		return nil
	}
	return &canvasGroupPrice{
		QuotaType:         resolved.QuotaType,
		ModelPrice:        resolved.ModelPrice,
		ModelRatio:        resolved.ModelRatio,
		CompletionRatio:   resolved.CompletionRatio,
		GroupRatioApplied: resolved.GroupRatioApplied,
	}
}

// toWireModel 把存储格式转成客户端契约格式。
//
// grantedModels 是调用者分组在 abilities 里被授权的模型集合(始终非 nil,
// 无授权时是空集合)。GroupVisible 只由它决定 —— 价格行、全局计费配置都不
// 参与:价格是「这个分组买这个模型要多少钱」,从来不是「这个分组有没有这个
// 模型」。
//
// catalogProviderVisible 是供应商策略的结果:目录供应商(kungai)对该分组
// 不可见时,整份目录都要标成不可见。
//
// group 是调用者的有效分组字符串,用于算 GroupPrice(空串 = 没有分组信息,
// 此时不下发价格)。groupPrices 是调用方按模型预载的分组价格行(本模型的
// group → 行,nil 表示该模型没有预载到任何行)——目录下发循环零逐条点查。
func toWireModel(m *model.CanvasCatalogModel, grantedModels map[string]struct{}, catalogProviderVisible bool, group string, metaDescriptions map[string]string, metaDisplayNames map[string]string, metadataMap map[string]*model.ModelMetadata, groupPrices map[string]model.ModelGroupPrice) canvasCatalogWireModel {
	w := canvasCatalogWireModel{
		RemoteID:      m.RemoteID,
		DisplayName:   m.DisplayName,
		Capabilities:  parseCapabilities(m.Capabilities),
		Enabled:       m.IsEnabled(),
		Contract:      m.Contract,
		RequiresVocab: m.RequiresVocab,
		GroupVisible:  false,
		GroupPrice:    resolveCanvasGroupPrice(m.RemoteID, group, groupPrices),
	}
	if catalogProviderVisible {
		_, w.GroupVisible = grantedModels[m.RemoteID]
	}
	// 显示名称统一真源：优先 models 表的 display_name，没有该行或显示名称为空时
	// 回退目录的 display_name（存量兼容）
	if displayName := metaDisplayNames[m.RemoteID]; displayName != "" {
		w.DisplayName = displayName
	}
	// 说明统一真源(2026-09-04 spec 3.7):优先 models 表的说明,没有该行或
	// 说明为空时回退目录存量文字(列已冻结,仅旧数据兜底)。
	if desc := metaDescriptions[m.RemoteID]; desc != "" {
		w.Description = &desc
	} else if m.Description != "" {
		w.Description = &m.Description
	}
	if m.Pricing != "" {
		w.Pricing = &m.Pricing
		w.PricingSource = "custom"
	} else {
		// 自动文案(2026-09-04 spec 3.3):与计费同一套解析,管理端未手填时
		// 由后端生成,保证「目录宣传 = 实际计费」。走 Preloaded 版,复用
		// GetCanvasCatalog 预载的分组价格行,循环内零逐条点查。
		row, ok := groupPrices[group]
		var rowPtr *model.ModelGroupPrice
		if ok {
			rowPtr = &row // map 值是值类型,取本地拷贝的指针,不指向 map 内部
		}
		if summary := model.GeneratePricingSummaryPreloaded(m.RemoteID, group, model.IsGroupPricingEnabled(m.RemoteID), rowPtr); summary != "" {
			w.Pricing = &summary
			w.PricingSource = "auto"
		}
	}
	if m.Limitations != "" {
		w.Limitations = &m.Limitations
	}
	if m.SchemaOverride != "" {
		// 契约即 JSON 文本(客户端拿到后原样做 ResolvedProfile 反序列化),
		// 存储格式一致,原样透传。
		w.SchemaOverride = &m.SchemaOverride
	}
	// 填充 param_schema: 优先从 model_metadata 表,回退到目录存量列
	if meta, ok := metadataMap[m.RemoteID]; ok && meta.ParamSchema != nil {
		// model_metadata 表的 param_schema 已是 JSON 字符串,直接解析为对象
		if json.Valid([]byte(*meta.ParamSchema)) {
			w.ParamSchema = json.RawMessage(*meta.ParamSchema)
		} else {
			common.SysLog(fmt.Sprintf("Failed to parse param_schema for %s: invalid JSON", m.RemoteID))
		}
	} else if s := strings.TrimSpace(m.ParamSchema); s != "" && json.Valid([]byte(s)) {
		// 回退到目录存量列(兼容旧数据)
		w.ParamSchema = json.RawMessage(s)
	}
	// 填充 media_config:只在 model_metadata 表里(目录表没有对应列,故无回退)。
	// 与 param_schema 同一套校验:非法 JSON 记日志并当作没配 —— 宁可用契约
	// 模板的默认形态,也不能把一份坏配置下发给画布。
	if meta, ok := metadataMap[m.RemoteID]; ok && meta.MediaConfig != nil {
		if json.Valid([]byte(*meta.MediaConfig)) {
			w.MediaConfig = json.RawMessage(*meta.MediaConfig)
		} else {
			common.SysLog(fmt.Sprintf("Failed to parse media_config for %s: invalid JSON", m.RemoteID))
		}
	}
	return w
}

func GetCanvasCatalog(c *gin.Context) {
	// TokenAuthReadOnly 已经算好并写入了有效分组(token.Group 覆盖 userCache.Group,
	// 与完整 TokenAuth 同一优先级),这里直接读,不重新查库。
	effectiveGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)

	// grantedModels 是「该分组在 abilities 里被授权的模型集合」—— 唯一的授权源。
	//
	// 这里刻意没有任何 fail-open 分支:取不到分组、查询失败、查出来为空,一律按
	// 「没有授权」处理。2026-11-30 之前,空结果被当成「分组配置漏了」而把整份
	// 目录标记成可见,直接导致「新建分组还没在渠道里授权,用户却能看到全网模型」;
	// 一次瞬时 DB 故障同样会把整份目录放大给所有人。可见性判断的正确失败方向是
	// 「看不到」,不是「全给」—— 少给只会让用户少一个模型,多给是越权。
	var grantedModels map[string]struct{}
	if effectiveGroup == "" {
		common.SysError("画布目录请求缺少有效分组,本次按无授权下发")
		grantedModels = map[string]struct{}{}
	} else {
		enabled, err := model.GetGroupEnabledModels(effectiveGroup)
		if err != nil {
			common.SysError(fmt.Sprintf(
				"读取分组 %s 的可用模型失败,本次按无授权下发: %v", effectiveGroup, err))
			grantedModels = map[string]struct{}{}
		} else {
			grantedModels = make(map[string]struct{}, len(enabled))
			for _, name := range enabled {
				grantedModels[name] = struct{}{}
			}
		}
	}

	// 供应商可见性策略(按分组配置):与模型授权正交。
	//
	// 目录供应商(kungai)被该分组禁止时,整份目录都不可见 —— 客户端据此隐藏
	// 这家供应商以及挂在它下面的模型;其它供应商是客户端本地预置的,服务端
	// 只能下发策略、由客户端执行(见 setting/canvas_setting)。
	providerPolicy := canvas_setting.GetGroupProviderPolicy(effectiveGroup)
	catalogProviderVisible := providerPolicy.Allows(canvas_setting.CanvasCatalogProviderID)

	// 模型层不参与分组过滤 —— 可见性在下面的 wire 转换里作为独立字段附加。
	//
	// 所有目录条目都会下发,不可见条目只带 group_visible=false:客户端据此把
	// 本地已有的行翻成隐藏(并自动停用选型开关),既不会残留上一轮的旧模型,
	// 也不会因为「payload 为空/大幅缩水」触发客户端的目录收缩保护。
	rows, version, err := model.GetCanvasCatalog()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}

	// 预载全部分组价格行(分别定价模式的逐分组价),目录下发循环零逐条点查。
	// 查询失败只影响价格字段(按未配置处理),不影响可见性 —— 可见性只看
	// abilities 授权,价格行永远不能把模型「送给」一个没有授权的分组。
	allGroupPrices, err := model.GetAllModelGroupPrices()
	if err != nil {
		common.SysError(fmt.Sprintf("读取分组价格失败,本次目录价格按未配置处理: %v", err))
		allGroupPrices = map[string]map[string]model.ModelGroupPrice{}
	}

	// 批量取 models 表说明和显示名称;查询失败按 fail-open 处理(回退目录存量文字),
	// 不让一次 meta 查询故障弄垮整份目录。
	remoteIDs := make([]string, 0, len(rows))
	for i := range rows {
		remoteIDs = append(remoteIDs, rows[i].RemoteID)
	}
	metaDescriptions, err := model.GetModelMetaDescriptionMap(remoteIDs)
	if err != nil {
		common.SysError(fmt.Sprintf("读取模型说明失败,目录说明回退存量文字: %v", err))
		metaDescriptions = map[string]string{}
	}
	metaDisplayNames, err := model.GetModelMetaDisplayNameMap(remoteIDs)
	if err != nil {
		common.SysError(fmt.Sprintf("读取模型显示名称失败,目录显示名称回退 remote_id: %v", err))
		metaDisplayNames = map[string]string{}
	}

	// 预载元数据
	metadataMap, err := model.GetModelMetadataMap(remoteIDs)
	if err != nil {
		// Fail-open: 查询失败按空 map 处理，不影响目录下发
		common.SysLog(fmt.Sprintf("GetModelMetadataMap failed: %v", err))
		metadataMap = make(map[string]*model.ModelMetadata)
	}

	baseURL := os.Getenv("RELAY_BASE_URL")
	if baseURL == "" {
		baseURL = "https://your-relay.com"
	}

	models := make([]canvasCatalogWireModel, 0, len(rows))
	for i := range rows {
		models = append(models, toWireModel(
			&rows[i], grantedModels, catalogProviderVisible, effectiveGroup,
			metaDescriptions, metaDisplayNames, metadataMap,
			allGroupPrices[rows[i].RemoteID],
		))
	}

	response := gin.H{
		"catalog_version": version,
		"min_client":      "0.1.17",
		"schema_vocab":    1,
		// 调用者的有效分组:客户端用来判断「分组是否变了」—— 变了就必须
		// 忽略本地缓存、按本轮 payload 重新对账可见性。
		"group": effectiveGroup,
		// 该分组的供应商可见性策略。服务端只下发声明,客户端负责执行
		// (本地预置供应商不在服务端的数据里,服务端无从替它过滤)。
		"provider_policy": providerPolicy,
		"provider": gin.H{
			"base_url": baseURL,
			"kind":     "openai_compatible",
		},
		"models": models,
	}

	bodyBytes, err := json.Marshal(response)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "failed to encode catalog: " + err.Error()})
		return
	}
	etag := fmt.Sprintf(`"%x"`, md5.Sum(bodyBytes))

	// ETag / Cache-Control 对 304 与 200 一并给出:304 按规范也应携带 ETag,
	// 便于客户端与中间层正确处理协商缓存。
	c.Header("ETag", etag)
	c.Header("Cache-Control", "private, no-store")
	// If-None-Match 按 RFC 9110 §13.1.2 用**弱比较** —— 不能按字节比,原因见
	// etagMatchesWeak 的注释(Cloudflare 会把强 ETag 降级成 W/"...")。
	if etagMatchesWeak(c.GetHeader("If-None-Match"), etag) {
		c.Status(http.StatusNotModified)
		return
	}

	// 写入的就是参与 etag 计算的那份 body,保证协商缓存与响应内容严格一致
	c.Data(http.StatusOK, "application/json; charset=utf-8", bodyBytes)
}

// etagMatchesWeak 按 RFC 9110 §13.1.2 的**弱比较**语义判定 If-None-Match 是否命中:
// 比较前两侧都去掉 W/ 前缀,并允许逗号分隔的多值列表与通配符 *。
//
// 为什么必须弱比较(这里踩过坑):本服务挂在 Cloudflare 后,边缘节点对响应做压缩/
// 改写时会依 RFC 把强 ETag 降级成弱 ETag(W/"...")再下发。客户端按规范原样存下、
// 原样回传,而 W/"x" != "x" 在字节比较下恒成立 —— 协商缓存彻底失效,每次目录请求
// 都返回 200。画布把「200」当作「内容变了」(src-tauri/src/sync/catalog.rs 的
// check_catalog_updates 只看状态码,不看内容),结果就是反复弹「有更新可用」,
// 连点过应用更新之后,下一轮轮询也会把它弹回来。所以这一处不能按字节比。
func etagMatchesWeak(ifNoneMatch, etag string) bool {
	ifNoneMatch = strings.TrimSpace(ifNoneMatch)
	if ifNoneMatch == "" {
		return false
	}
	// "*" 表示「只要资源存在就命中」
	if ifNoneMatch == "*" {
		return true
	}
	// 弱前缀 W/ 按 RFC 的 ABNF(%s"W/")是大小写敏感的,不做小写化
	stripWeak := func(s string) string {
		return strings.TrimPrefix(strings.TrimSpace(s), "W/")
	}
	target := stripWeak(etag)
	for _, candidate := range strings.Split(ifNoneMatch, ",") {
		if stripWeak(candidate) == target {
			return true
		}
	}
	return false
}

// filterCatalogForGroup 已删除(2026-11-30)。
//
// 旧实现把「该分组在 abilities 里一行都没有」解释成「分组模型集合由价格行
// 表达」,于是给某个分组配过价的模型会绕过渠道授权直接对用户可见 —— 新建的
// 外部vip3 没有任何渠道授权,却因为配置了 31 个模型的分组价而看到了全部模型。
//
// 现在的口径:授权只认 abilities(见 GetCanvasCatalog 的 grantedModels),
// 价格只参与算价与展示;目录条目全量下发、可见性用 group_visible 标记表达。
