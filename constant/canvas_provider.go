package constant

// CanvasPresetProvider 是画布客户端内置的一家供应商(id + 展示名)。
//
// 服务端不参与这些供应商的调用,也不需要它们的密钥;这里维护一份清单,
// 只是为了让管理端「分组供应商可见性」能做成勾选而不是手填 id ——
// 手填 23 个形如 builtin-jinlin-seedance25 的字符串,拼错一个就是一条
// 永远不生效的策略。
type CanvasPresetProvider struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// canvasPresetProviders 与画布客户端 src-tauri/profiles/providers/*.toml 的
// [provider] 段一一对应(id / name 逐字取自 TOML)。
//
// 注意 id 不都遵循 builtin-<文件名>:sslip-seedance-2-5-480p、xiaopei-sd-2-5-rotate、
// yunwu-grok-video-3 这三家是模型专属供应商,没有 builtin- 前缀;有些文件名
// 与 id 之间是连字符而不是下划线(cangyuansuanli-image、jinlin-sd-limited)。
// 以文件名推断 id 会得到错误清单 —— 必须照 TOML 的 [provider] id 抄。
//
// 新增/删除画布内置供应商时同步这张表;服务端不认识的自定义供应商 id 仍然
// 允许写进策略(管理端会标成「未识别」提醒),不会被这里挡住。
var canvasPresetProviders = []CanvasPresetProvider{
	// 目录供应商排在最前:它同时是 /api/canvas/catalog 的提供方,最常被单独配置。
	{ID: "builtin-kungai", Name: "练功堂"},
	{ID: "builtin-apilio", Name: "Apilio"},
	{ID: "builtin-bandianwa", Name: "斑点蛙 Bandianwa"},
	{ID: "builtin-cangyuansuanli", Name: "沧元算力"},
	{ID: "builtin-cangyuansuanli-image", Name: "沧元算力生图模型"},
	{ID: "builtin-comfly", Name: "Comfly"},
	{ID: "builtin-fdai", Name: "发达ai Fdai"},
	{ID: "builtin-geeknow", Name: "GeekAI Geeknow"},
	{ID: "builtin-jinlin-sd-limited", Name: "金麟SD限时活动分组"},
	{ID: "builtin-jinlin-sd-stable", Name: "金麟稳定SD视频分组"},
	{ID: "builtin-jinlin-seedance25", Name: "金麟seedance-2.5分组"},
	{ID: "builtin-jukeai", Name: "聚客AI"},
	{ID: "builtin-megabyai", Name: "megabyai"},
	{ID: "builtin-omegaai", Name: "Omega AI"},
	{ID: "builtin-packyapi", Name: "Packyapi"},
	{ID: "builtin-paipu", Name: "Paipu"},
	{ID: "builtin-rightcode", Name: "Right Code"},
	{ID: "builtin-sora2u", Name: "sora2u"},
	{ID: "builtin-yijiarj", Name: "一加 Yijiarj"},
	{ID: "builtin-zhi168", Name: "zhi168"},
	{ID: "sslip-seedance-2-5-480p", Name: "Sslip"},
	{ID: "xiaopei-sd-2-5-rotate", Name: "小裴API"},
	{ID: "yunwu-grok-video-3", Name: "云雾 Yunwu"},
}

// CanvasPresetProviders 返回内置供应商清单的副本。
// 返回副本防止调用方改写包级变量(管理端会把结果直接塞进 JSON 响应)。
func CanvasPresetProviders() []CanvasPresetProvider {
	out := make([]CanvasPresetProvider, len(canvasPresetProviders))
	copy(out, canvasPresetProviders)
	return out
}
