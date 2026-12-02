package relay

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/asyncimage"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	hosttypes "github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

type TaskSubmitResult struct {
	UpstreamTaskID string
	TaskData       []byte
	Platform       constant.TaskPlatform
	Quota          int
	//PerCallPrice   types.PriceData
}

// ResolveOriginTask 处理基于已有任务的提交（remix / continuation）：
// 查找原始任务、从中提取模型名称、将渠道锁定到原始任务的渠道
// （通过 info.LockedChannel，重试时复用同一渠道并轮换 key），
// 以及提取 OtherRatios（时长、分辨率）。
// 该函数在控制器的重试循环之前调用一次，其结果通过 info 字段和上下文持久化。
func ResolveOriginTask(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	// 检测 remix action
	path := c.Request.URL.Path
	if strings.Contains(path, "/v1/videos/") && strings.HasSuffix(path, "/remix") {
		info.Action = constant.TaskActionRemix
	}

	// 提取 remix 任务的 video_id
	if info.Action == constant.TaskActionRemix {
		videoID := c.Param("video_id")
		if strings.TrimSpace(videoID) == "" {
			return service.TaskErrorWrapperLocal(fmt.Errorf("video_id is required"), "invalid_request", http.StatusBadRequest)
		}
		info.OriginTaskID = videoID
	}

	if info.OriginTaskID == "" {
		return nil
	}

	// 查找原始任务
	originTask, exist, err := model.GetByTaskId(info.UserId, info.OriginTaskID)
	if err != nil {
		return service.TaskErrorWrapper(err, "get_origin_task_failed", http.StatusInternalServerError)
	}
	if !exist {
		return service.TaskErrorWrapperLocal(errors.New("task_origin_not_exist"), "task_not_exist", http.StatusBadRequest)
	}

	// 从原始任务推导模型名称
	if info.OriginModelName == "" {
		if originTask.Properties.OriginModelName != "" {
			info.OriginModelName = originTask.Properties.OriginModelName
		} else if originTask.Properties.UpstreamModelName != "" {
			info.OriginModelName = originTask.Properties.UpstreamModelName
		} else {
			var taskData map[string]interface{}
			_ = common.Unmarshal(originTask.Data, &taskData)
			if m, ok := taskData["model"].(string); ok && m != "" {
				info.OriginModelName = m
			}
		}
	}

	// 锁定到原始任务的渠道（重试时复用同一渠道，轮换 key）
	ch, err := model.GetChannelById(originTask.ChannelId, true)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "channel_not_found", http.StatusBadRequest)
	}
	if ch.Status != common.ChannelStatusEnabled {
		return service.TaskErrorWrapperLocal(errors.New("the channel of the origin task is disabled"), "task_channel_disable", http.StatusBadRequest)
	}
	info.LockedChannel = ch

	if originTask.ChannelId != info.ChannelId {
		key, _, newAPIError := ch.GetNextEnabledKey()
		if newAPIError != nil {
			return service.TaskErrorWrapper(newAPIError, "channel_no_available_key", newAPIError.StatusCode)
		}
		common.SetContextKey(c, constant.ContextKeyChannelKey, key)
		common.SetContextKey(c, constant.ContextKeyChannelType, ch.Type)
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, ch.GetBaseURL())
		common.SetContextKey(c, constant.ContextKeyChannelId, originTask.ChannelId)

		info.ChannelBaseUrl = ch.GetBaseURL()
		info.ChannelId = originTask.ChannelId
		info.ChannelType = ch.Type
		info.ApiKey = key
	}

	// 提取 remix 参数（时长、分辨率 → OtherRatios）
	if info.Action == constant.TaskActionRemix {
		if originTask.PrivateData.BillingContext != nil {
			// 新的 remix 逻辑：直接从原始任务的 BillingContext 中提取 OtherRatios（如果存在）
			for s, f := range originTask.PrivateData.BillingContext.OtherRatios {
				info.PriceData.AddOtherRatio(s, f)
			}
		} else {
			// 旧的 remix 逻辑：直接从 task data 解析 seconds 和 size（如果存在）
			var taskData map[string]interface{}
			_ = common.Unmarshal(originTask.Data, &taskData)
			secondsStr, _ := taskData["seconds"].(string)
			seconds, _ := strconv.Atoi(secondsStr)
			if seconds <= 0 {
				seconds = 4
			}
			// 历史任务数据可能包含未经校验的时长，作为计费乘数前必须钳制
			if seconds > relaycommon.MaxTaskDurationSeconds {
				seconds = relaycommon.MaxTaskDurationSeconds
			}
			sizeStr, _ := taskData["size"].(string)
			info.PriceData.AddOtherRatio("seconds", float64(seconds))
			info.PriceData.AddOtherRatio("size", 1)
			if sizeStr == "1792x1024" || sizeStr == "1024x1792" {
				info.PriceData.AddOtherRatio("size", 1.666667)
			}
		}
	}

	return nil
}

// RelayTaskSubmit 完成 task 提交的全部流程（每次尝试调用一次）：
// 刷新渠道元数据 → 确定 platform/adaptor → 验证请求 →
// 估算计费(EstimateBilling) → 计算价格 → 预扣费（仅首次）→
// 构建/发送/解析上游请求 → 提交后计费调整(AdjustBillingOnSubmit)。
// 控制器负责 defer Refund 和成功后 Settle。
func RelayTaskSubmit(c *gin.Context, info *relaycommon.RelayInfo) (*TaskSubmitResult, *dto.TaskError) {
	info.InitChannelMeta(c)

	// 0. 异步生图必须能解析出上游协议。解析不出来时不能退回 channel_type：
	// OpenAI 类型（1）会落到 sora 视频适配器，图片提交会被打到 /v1/videos，
	// 上游报 404，排查时完全看不出是「渠道少配了一个字段」。
	if c.GetInt("relay_mode") == relayconstant.RelayModeImageSubmit {
		if _, ok := AsyncImagePlatformForRequest(c); !ok {
			return nil, service.TaskErrorWrapperLocal(
				fmt.Errorf("未识别到异步生图上游：请把渠道 base_url 指向 toapis.cn / rightapi.ai，或在渠道设置里配置 async_image_provider"),
				"async_image_provider_missing", http.StatusBadRequest)
		}
	}

	// 1. 确定 platform → 创建适配器 → 验证请求
	platform := constant.TaskPlatform(c.GetString("platform"))
	if platform == "" {
		platform = GetTaskPlatform(c)
	}
	adaptor := GetTaskAdaptor(platform)
	if adaptor == nil {
		return nil, service.TaskErrorWrapperLocal(fmt.Errorf("invalid api platform: %s", platform), "invalid_api_platform", http.StatusBadRequest)
	}
	adaptor.Init(info)
	if taskErr := adaptor.ValidateRequestAndSetAction(c, info); taskErr != nil {
		return nil, taskErr
	}

	// 2. 确定模型名称
	modelName := info.OriginModelName
	if modelName == "" {
		modelName = service.CoverTaskActionToModelName(platform, info.Action)
	}

	// 2.5 应用渠道的模型映射（与同步任务对齐）
	info.OriginModelName = modelName
	info.UpstreamModelName = modelName
	if err := helper.ModelMappedHelper(c, info, nil); err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "model_mapping_failed", http.StatusBadRequest)
	}

	// 3. 预生成公开 task ID（仅首次）
	if info.PublicTaskID == "" {
		info.PublicTaskID = model.GenerateTaskID()
	}

	// 4. 价格计算：基础模型价格
	info.OriginModelName = modelName
	priceData, err := helper.ModelPriceHelperPerCall(c, info)
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "model_price_error", http.StatusBadRequest)
	}
	info.PriceData = priceData

	// 5. 计费估算：让适配器根据用户请求提供 OtherRatios（时长、分辨率等）
	//    必须在 ModelPriceHelperPerCall 之后调用（它会重建 PriceData）。
	//    ResolveOriginTask 可能已在 remix 路径中预设了 OtherRatios，此处合并。
	if estimatedRatios := adaptor.EstimateBilling(c, info); len(estimatedRatios) > 0 {
		for k, v := range estimatedRatios {
			info.PriceData.AddOtherRatio(k, v)
		}
	}

	// 5.5 视频按秒计费：基础额度已是「1 秒的额度」，这里把时长写入 seconds 倍率
	//     （同 key 覆盖适配器的取值，避免与其硬编码按秒逻辑重复计费）。
	perSecondBilling := applyVideoSecondPricing(c, info)

	// 5.6 档位计费维度倍率剔除：档价本身已按分辨率分档，适配器注入的
	//    分辨率维度倍率（sora 的 size=1.666、gemini/vertex 的 resolution=
	//    1.5/2.333）再乘一次就是双计。保留 seconds（计费时长）与 video_input
	//    等正交成本维度。
	if info.PriceData.TierBilling {
		for _, key := range hosttypes.TierDimensionRatioKeys {
			info.PriceData.RemoveOtherRatio(key)
		}
	}

	// 5.7 输入素材计费：素材费是加法维度，不进 OtherRatios。素材价已由
	//     ModelPriceHelperPerCall 解析到 PriceData.MaterialPrices；此处定稿素材
	//     清单（时长探测）并算出素材费。素材视频价配置生效时剔除豆包 video_input
	//     倍率——素材费已按条计价，再乘该倍率即双计（与 applyVideoSecondPricing
	//     覆盖 seconds 同手法；未配置素材价时维持旧行为）。
	if len(info.PriceData.MaterialPrices) > 0 {
		explicitSeconds := func(material hosttypes.ResolvedInputMaterial) int {
			if material.MaterialType != hosttypes.MaterialTypeVideo {
				return 0
			}
			return relaycommon.ResolveTaskExplicitDuration(c)
		}
		applyMaterialBilling(c, info, explicitSeconds)
	}

	// 6. 将 OtherRatios 应用到基础额度（饱和转换，防止溢出成负数）
	//    按秒计费是管理员显式配置，优先级高于 TaskPricePatches 环境变量。
	//    按次档位计费（request 档）是固定价：适配器恒注入的 seconds/size 等
	//    倍率与按次语义无关，必须跳过应用 —— 否则固定价被放大数倍且
	//    PerCallBilling 跳过结算、超扣永不纠偏。
	//    按次固定价（model_price 全包价）同理，且同样跳过结算无法纠偏 ——
	//    自动识别，不再依赖 TaskPricePatches 手工名单。
	tierRequestBilling := taskIsTierRequestBilling(info.PriceData)
	perCallFixedBilling := taskIsPerCallFixedBilling(info.PriceData)
	// 表达式计费（tiered_expr）的预扣额度已经是表达式按预留 token 算出的
	// 最终金额（含分组倍率），不能再乘适配器注入的时长/尺寸倍率。
	// 它与按次固定价的区别在于结算：完成时按上游回报的真实 token 重算，
	// 所以不走 PerCallBilling。
	tieredExprBilling := info.TieredBillingSnapshot != nil
	if !tierRequestBilling && !perCallFixedBilling && !tieredExprBilling && (perSecondBilling || !common.StringsContains(constant.TaskPricePatches, modelName)) {
		quotaWithRatios := info.PriceData.ApplyOtherRatiosToFloat(float64(info.PriceData.Quota))
		quota, clamp := common.QuotaFromFloatChecked(quotaWithRatios)
		info.PriceData.Quota = quota
		noteTaskQuotaClamp(info, clamp)
	}

	// 7. 预扣费（仅首次 — 重试时 info.Billing 已存在，跳过）。
	//    饱和守卫必须位于 FreeModel 判定之外：免费模型跳过 PreConsumeBilling
	//    时无人检查 QuotaClamp，饱和额度会经结算无余额检查实扣，一律拒绝。
	if info.QuotaClamp != nil {
		return nil, service.TaskErrorWrapperLocal(fmt.Errorf("素材费或计费额度饱和,已拒绝该请求"), "quota_saturated", http.StatusBadRequest)
	}
	if info.Billing == nil && !info.PriceData.FreeModel {
		info.ForcePreConsume = true
		if apiErr := service.PreConsumeBilling(c, common.AddQuotaSaturating(info.PriceData.Quota, info.PriceData.MaterialQuota), info); apiErr != nil {
			return nil, service.TaskErrorFromAPIError(apiErr)
		}
	}

	// 8. 构建请求体
	requestBody, err := adaptor.BuildRequestBody(c, info)
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "build_request_failed", http.StatusInternalServerError)
	}

	// 9. 发送请求
	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "do_request_failed", http.StatusInternalServerError)
	}
	if resp != nil && resp.StatusCode != http.StatusOK {
		responseBody, _ := io.ReadAll(resp.Body)
		// 下游(下一跳中转)的失败 body 里往往还套着自己的信封:
		//   {"code":"upstream_task_submit_failed","message":"任务提交失败（HTTP 400）：…"}
		// 原样塞进 message 会让用户看到的是一坨 JSON、读不出到底哪一步错了。
		// 交给 service 统一拆到最内层的人话(拿得到具体码就换掉 fail_to_fetch_task)。
		return nil, service.TaskErrorFromUpstreamBody(resp.StatusCode, responseBody)
	}

	// 10. 返回 OtherRatios 给下游（header 必须在 DoResponse 写 body 之前设置）
	otherRatios := info.PriceData.OtherRatios()
	if otherRatios == nil {
		otherRatios = map[string]float64{}
	}
	ratiosJSON, _ := common.Marshal(otherRatios)
	c.Header("X-New-Api-Other-Ratios", string(ratiosJSON))

	// 11. 解析响应
	upstreamTaskID, taskData, taskErr := adaptor.DoResponse(c, resp, info)
	if taskErr != nil {
		return nil, taskErr
	}

	// 11. 提交后计费调整：让适配器根据上游实际返回调整 OtherRatios
	//    按次档位计费（request 档）是固定价，跳过（同步骤 6 的护栏：适配器
	//    注入的倍率会把固定价放大且没有结算纠偏）。
	finalQuota := info.PriceData.Quota
	if tierRequestBilling {
		totalQuota, clamp := common.AddQuotaSaturatingChecked(finalQuota, info.PriceData.MaterialQuota)
		noteTaskQuotaClamp(info, clamp)
		return &TaskSubmitResult{
			UpstreamTaskID: upstreamTaskID,
			TaskData:       taskData,
			Platform:       platform,
			Quota:          totalQuota,
		}, nil
	}
	if adjustedRatios := adaptor.AdjustBillingOnSubmit(info, taskData); len(adjustedRatios) > 0 {
		// 按秒计费的基础额度是「每秒单价」，seconds 倍率是计费的必要组成部分。
		// 适配器若未在调整结果里带上 seconds，直接替换会丢掉时长导致少扣费。
		// 不改动适配器返回的 map（可能被其内部复用），这里按需复制。
		if perSecondBilling {
			if _, exists := adjustedRatios["seconds"]; !exists {
				if seconds := info.PriceData.OtherRatios()["seconds"]; seconds > 0 {
					merged := make(map[string]float64, len(adjustedRatios)+1)
					for key, ratio := range adjustedRatios {
						merged[key] = ratio
					}
					merged["seconds"] = seconds
					adjustedRatios = merged
				}
			}
		}
		if adjustedQuota, ok := recalcQuotaFromRatios(info, adjustedRatios); ok {
			// 基于调整后的 ratios 重新计算 quota
			finalQuota = adjustedQuota
			info.PriceData.ReplaceOtherRatios(adjustedRatios)
			info.PriceData.Quota = finalQuota
		}
	}

	totalQuota, clamp := common.AddQuotaSaturatingChecked(finalQuota, info.PriceData.MaterialQuota)
	noteTaskQuotaClamp(info, clamp)
	return &TaskSubmitResult{
		UpstreamTaskID: upstreamTaskID,
		TaskData:       taskData,
		Platform:       platform,
		Quota:          totalQuota,
	}, nil
}

// applyMaterialBilling 定稿输入素材清单并把素材费写进 PriceData，是素材计费
// 在任务提交链路的落点。素材费是加法维度：预扣与最终额度在生成费之上叠加
// PriceData.MaterialQuota，不进 OtherRatios 乘法体系；素材视频价生效时剔除
// 豆包 video_input 倍率——素材已按条计价，再乘该倍率即双计。返回素材费额度。
func applyMaterialBilling(c *gin.Context, info *relaycommon.RelayInfo, explicitSeconds func(material hosttypes.ResolvedInputMaterial) int) int {
	req, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return 0
	}
	for _, p := range info.PriceData.MaterialPrices {
		if p.MaterialType == hosttypes.MaterialTypeVideo {
			info.PriceData.RemoveOtherRatio("video_input")
			break
		}
	}
	materials := relaycommon.DetectInputMaterials(req)
	resolved, materialQuota, clamp := service.ResolveInputMaterials(
		c, materials, info.PriceData.MaterialPrices, info.PriceData.GroupRatioInfo.GroupRatio, explicitSeconds)
	info.PriceData.Materials = resolved
	info.PriceData.MaterialQuota = materialQuota
	noteTaskQuotaClamp(info, clamp)
	return materialQuota
}

// taskIsTierRequestBilling 判断任务是否为"按次档位计费"（request 档）。
// 按次档位是固定价：提交阶段不得应用适配器注入的 OtherRatios，结算阶段
// 也经 PerCallBilling 跳过 —— 两处护栏共用这一个判定，防止口径漂移。
func taskIsTierRequestBilling(priceData hosttypes.PriceData) bool {
	return priceData.TierBilling && priceData.TierBillingUnit == hosttypes.BillingUnitRequest
}

// taskIsPerCallFixedBilling 判定是否按次固定价计费：管理员配置了 model_price
// （每次全包价）且未启用按秒价/档位计费。全包价不吃适配器注入的时长等倍率 ——
// 放大后的超扣会因 PerCallBilling 跳过结算而永不纠偏（实测:0.9 元/次被乘出
// 0.9×8 秒），所以固定价必须在步骤 6 跳过倍率应用。
func taskIsPerCallFixedBilling(priceData hosttypes.PriceData) bool {
	return !priceData.TierBilling && priceData.UsePrice && priceData.VideoSecondPrice <= 0
}

// applyVideoSecondPricing 为按秒计费的模型解析并注入时长倍率。
//
// 基础额度（1 秒的额度 = 每秒单价 × QuotaPerUnit × 分组倍率）已由
// ModelPriceHelperPerCall 算好，这里只负责把时长写进 seconds 倍率，
// 最终额度由步骤 6 统一算成：1 秒额度 × 时长 × 其他倍率（分辨率等）。
//
// 返回 true 表示该模型走按秒计费。未配置每秒单价时不做任何改动并返回 false，
// 保证存量部署行为不变。
func applyVideoSecondPricing(c *gin.Context, info *relaycommon.RelayInfo) bool {
	// 以 PriceData 为唯一判据：基础额度必须由 ModelPriceHelperPerCall 按
	// 每秒单价算出，否则乘上时长会得到错误金额。两者查的是同一个模型名。
	if info.PriceData.VideoSecondPrice <= 0 {
		return false
	}

	// 时长优先取适配器在 EstimateBilling 中给出的 seconds（已按各渠道语义钳制），
	// 缺失时回退到通用解析（请求字段 → metadata → 渠道默认值）。
	duration := info.PriceData.OtherRatios()["seconds"]
	if duration <= 0 {
		duration = float64(relaycommon.ResolveTaskVideoDuration(c, info.ChannelType))
	}
	if duration <= 0 {
		return false
	}

	// 同 key 覆盖适配器的 seconds，避免与硬编码按秒逻辑重复计费
	info.PriceData.AddOtherRatio("seconds", duration)
	return true
}

// recalcQuotaFromRatios 根据 adjustedRatios 重新计算 quota。
// 公式: baseQuota × ∏(ratio) — 其中 baseQuota 是不含 OtherRatios 的基础额度。
func recalcQuotaFromRatios(info *relaycommon.RelayInfo, ratios map[string]float64) (int, bool) {
	// 从 PriceData 获取不含 OtherRatios 的基础价格
	baseQuota := info.PriceData.RemoveOtherRatiosFromFloat(float64(info.PriceData.Quota))
	priceData := info.PriceData
	if !priceData.ReplaceOtherRatios(ratios) {
		return 0, false
	}
	// 应用新的 ratios
	result := priceData.ApplyOtherRatiosToFloat(baseQuota)
	quota, clamp := common.QuotaFromFloatChecked(result)
	noteTaskQuotaClamp(info, clamp)
	return quota, true
}

// noteTaskQuotaClamp records the first quota saturation event onto the task's
// RelayInfo so LogTaskConsumption can surface it on the submit log's
// admin_info. First non-nil clamp wins.
func noteTaskQuotaClamp(info *relaycommon.RelayInfo, clamp *common.QuotaClamp) {
	if clamp == nil || info == nil {
		return
	}
	if info.QuotaClamp == nil {
		info.QuotaClamp = clamp
	}
}

var fetchRespBuilders = map[int]func(c *gin.Context) (respBody []byte, taskResp *dto.TaskError){
	relayconstant.RelayModeSunoFetchByID:  sunoFetchByIDRespBodyBuilder,
	relayconstant.RelayModeSunoFetch:      sunoFetchRespBodyBuilder,
	relayconstant.RelayModeVideoFetchByID: videoFetchByIDRespBodyBuilder,
	relayconstant.RelayModeImageFetchByID: imageFetchByIDRespBodyBuilder,
}

// imageTaskFetchResponse is the async image polling shape. It matches what the
// canvas client reads (status / progress / data[0].url) and stays close enough
// to the OpenAI task convention that API users can poll it with the same code
// they use for /v1/videos.
type imageTaskFetchResponse struct {
	TaskID      string                 `json:"task_id"`
	ID          string                 `json:"id"`
	Object      string                 `json:"object"`
	Model       string                 `json:"model"`
	Status      string                 `json:"status"`
	Progress    int                    `json:"progress,omitempty"`
	CreatedAt   int64                  `json:"created_at,omitempty"`
	CompletedAt int64                  `json:"completed_at,omitempty"`
	Data        []imageTaskFetchResult `json:"data,omitempty"`
	Error       *imageTaskFetchError   `json:"error,omitempty"`
}

type imageTaskFetchResult struct {
	URL string `json:"url"`
}

type imageTaskFetchError struct {
	Message string `json:"message"`
	Code    string `json:"code,omitempty"`
}

// imageFetchByIDRespBodyBuilder serves GET /v1/images/{task_id}.
func imageFetchByIDRespBodyBuilder(c *gin.Context) (respBody []byte, taskResp *dto.TaskError) {
	taskID := c.Param("task_id")
	userId := c.GetInt("id")

	originTask, exist, err := model.GetByTaskId(userId, taskID)
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "get_task_failed", http.StatusInternalServerError)
	}
	if !exist {
		return nil, service.TaskErrorWrapperLocal(errors.New("task_not_exist"), "task_not_exist", http.StatusBadRequest)
	}

	respBody, err = buildImageTaskResponse(originTask)
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "marshal_response_body_failed", http.StatusInternalServerError)
	}
	return respBody, nil
}

// buildImageTaskResponse projects a stored task row onto the polling shape.
//
// The URLs come from the persisted upstream payload (which carries every image
// of a multi-image result); ResultURL is the fallback for providers whose
// payload was already reduced to a single link.
func buildImageTaskResponse(task *model.Task) ([]byte, error) {
	status := "queued"
	switch task.Status {
	case model.TaskStatusSuccess:
		status = "completed"
	case model.TaskStatusFailure:
		status = "failed"
	case model.TaskStatusInProgress:
		status = "in_progress"
	case model.TaskStatusSubmitted, model.TaskStatusQueued, model.TaskStatusNotStart:
		status = "queued"
	}

	response := imageTaskFetchResponse{
		TaskID:    task.TaskID,
		ID:        task.TaskID,
		Object:    "generation.task",
		Model:     task.Properties.OriginModelName,
		Status:    status,
		Progress:  progressPercent(task.Progress),
		CreatedAt: task.CreatedAt,
	}

	if status == "completed" {
		urls := asyncimage.ResultURLsFromRaw(task.Data)
		if len(urls) == 0 {
			if fallback := strings.TrimSpace(task.GetResultURL()); fallback != "" {
				urls = []string{fallback}
			}
		}
		for _, url := range urls {
			response.Data = append(response.Data, imageTaskFetchResult{URL: url})
		}
		response.CompletedAt = task.FinishTime
	}
	if status == "failed" {
		message := strings.TrimSpace(task.FailReason)
		if message == "" {
			message = "upstream task failed"
		}
		response.Error = &imageTaskFetchError{Message: message}
	}

	return common.Marshal(response)
}

// progressPercent turns the stored "45%"/"100%" progress string into a number.
func progressPercent(progress string) int {
	trimmed := strings.TrimSuffix(strings.TrimSpace(progress), "%")
	if trimmed == "" {
		return 0
	}
	value, err := strconv.Atoi(trimmed)
	if err != nil || value < 0 {
		return 0
	}
	if value > 100 {
		return 100
	}
	return value
}

func RelayTaskFetch(c *gin.Context, relayMode int) (taskResp *dto.TaskError) {
	respBuilder, ok := fetchRespBuilders[relayMode]
	if !ok {
		taskResp = service.TaskErrorWrapperLocal(errors.New("invalid_relay_mode"), "invalid_relay_mode", http.StatusBadRequest)
	}

	respBody, taskErr := respBuilder(c)
	if taskErr != nil {
		return taskErr
	}
	if len(respBody) == 0 {
		respBody = []byte("{\"code\":\"success\",\"data\":null}")
	}

	c.Writer.Header().Set("Content-Type", "application/json")
	_, err := io.Copy(c.Writer, bytes.NewBuffer(respBody))
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "copy_response_body_failed", http.StatusInternalServerError)
		return
	}
	return
}

func sunoFetchRespBodyBuilder(c *gin.Context) (respBody []byte, taskResp *dto.TaskError) {
	userId := c.GetInt("id")
	var condition = struct {
		IDs    []any  `json:"ids"`
		Action string `json:"action"`
	}{}
	err := c.BindJSON(&condition)
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "invalid_request", http.StatusBadRequest)
		return
	}
	var tasks []any
	if len(condition.IDs) > 0 {
		taskModels, err := model.GetByTaskIds(userId, condition.IDs)
		if err != nil {
			taskResp = service.TaskErrorWrapper(err, "get_tasks_failed", http.StatusInternalServerError)
			return
		}
		for _, task := range taskModels {
			tasks = append(tasks, TaskModel2Dto(task))
		}
	} else {
		tasks = make([]any, 0)
	}
	respBody, err = common.Marshal(dto.TaskResponse[[]any]{
		Code: "success",
		Data: tasks,
	})
	return
}

func sunoFetchByIDRespBodyBuilder(c *gin.Context) (respBody []byte, taskResp *dto.TaskError) {
	taskId := c.Param("id")
	userId := c.GetInt("id")

	originTask, exist, err := model.GetByTaskId(userId, taskId)
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "get_task_failed", http.StatusInternalServerError)
		return
	}
	if !exist {
		taskResp = service.TaskErrorWrapperLocal(errors.New("task_not_exist"), "task_not_exist", http.StatusBadRequest)
		return
	}

	respBody, err = common.Marshal(dto.TaskResponse[any]{
		Code: "success",
		Data: TaskModel2Dto(originTask),
	})
	return
}

func videoFetchByIDRespBodyBuilder(c *gin.Context) (respBody []byte, taskResp *dto.TaskError) {
	taskId := c.Param("task_id")
	if taskId == "" {
		taskId = c.GetString("task_id")
	}
	userId := c.GetInt("id")

	originTask, exist, err := model.GetByTaskId(userId, taskId)
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "get_task_failed", http.StatusInternalServerError)
		return
	}
	if !exist {
		taskResp = service.TaskErrorWrapperLocal(errors.New("task_not_exist"), "task_not_exist", http.StatusBadRequest)
		return
	}

	isOpenAIVideoAPI := strings.HasPrefix(c.Request.RequestURI, "/v1/videos/")

	// Gemini/Vertex 支持实时查询：用户 fetch 时直接从上游拉取最新状态
	if realtimeResp := tryRealtimeFetch(originTask, isOpenAIVideoAPI); len(realtimeResp) > 0 {
		respBody = realtimeResp
		return
	}

	// OpenAI Video API 格式: 走各 adaptor 的 ConvertToOpenAIVideo
	if isOpenAIVideoAPI {
		adaptor := GetTaskAdaptor(originTask.Platform)
		if adaptor == nil {
			taskResp = service.TaskErrorWrapperLocal(fmt.Errorf("invalid channel id: %d", originTask.ChannelId), "invalid_channel_id", http.StatusBadRequest)
			return
		}
		if converter, ok := adaptor.(channel.OpenAIVideoConverter); ok {
			openAIVideoData, err := converter.ConvertToOpenAIVideo(originTask)
			if err != nil {
				taskResp = service.TaskErrorWrapper(err, "convert_to_openai_video_failed", http.StatusInternalServerError)
				return
			}
			respBody = openAIVideoData
			return
		}
		taskResp = service.TaskErrorWrapperLocal(fmt.Errorf("not_implemented:%s", originTask.Platform), "not_implemented", http.StatusNotImplemented)
		return
	}

	// 通用 TaskDto 格式
	respBody, err = common.Marshal(dto.TaskResponse[any]{
		Code: "success",
		Data: TaskModel2Dto(originTask),
	})
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "marshal_response_failed", http.StatusInternalServerError)
	}
	return
}

// tryRealtimeFetch 尝试从上游实时拉取 Gemini/Vertex 任务状态。
// 仅当渠道类型为 Gemini 或 Vertex 时触发；其他渠道或出错时返回 nil。
// 当非 OpenAI Video API 时，还会构建自定义格式的响应体。
func tryRealtimeFetch(task *model.Task, isOpenAIVideoAPI bool) []byte {
	channelModel, err := model.GetChannelById(task.ChannelId, true)
	if err != nil {
		return nil
	}
	if channelModel.Type != constant.ChannelTypeVertexAi && channelModel.Type != constant.ChannelTypeGemini {
		return nil
	}

	baseURL := constant.ChannelBaseURLs[channelModel.Type]
	if channelModel.GetBaseURL() != "" {
		baseURL = channelModel.GetBaseURL()
	}
	proxy := channelModel.GetSetting().Proxy
	adaptor := GetTaskAdaptor(constant.TaskPlatform(strconv.Itoa(channelModel.Type)))
	if adaptor == nil {
		return nil
	}

	resp, err := adaptor.FetchTask(baseURL, channelModel.Key, map[string]any{
		"task_id": task.GetUpstreamTaskID(),
		"action":  task.Action,
	}, proxy)
	if err != nil || resp == nil {
		return nil
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil
	}

	ti, err := adaptor.ParseTaskResult(body)
	if err != nil || ti == nil {
		return nil
	}

	snap := task.Snapshot()

	// 将上游最新状态更新到 task
	if ti.Status != "" {
		task.Status = model.TaskStatus(ti.Status)
	}
	if ti.Progress != "" {
		task.Progress = ti.Progress
	}
	if strings.HasPrefix(ti.Url, "data:") {
		// data: URI — kept in Data, not ResultURL
	} else if ti.Url != "" {
		task.PrivateData.ResultURL = ti.Url
	} else if task.Status == model.TaskStatusSuccess {
		// No URL from adaptor — construct proxy URL using public task ID
		task.PrivateData.ResultURL = taskcommon.BuildProxyURL(task.TaskID)
	}

	if !snap.Equal(task.Snapshot()) {
		_, _ = task.UpdateWithStatus(snap.Status)
	}

	// OpenAI Video API 由调用者的 ConvertToOpenAIVideo 分支处理
	if isOpenAIVideoAPI {
		return nil
	}

	// 非 OpenAI Video API: 构建自定义格式响应
	format := detectVideoFormat(body)
	out := map[string]any{
		"error":    nil,
		"format":   format,
		"metadata": nil,
		"status":   mapTaskStatusToSimple(task.Status),
		"task_id":  task.TaskID,
		"url":      task.GetResultURL(),
	}
	respBody, _ := common.Marshal(dto.TaskResponse[any]{
		Code: "success",
		Data: out,
	})
	return respBody
}

// detectVideoFormat 从 Gemini/Vertex 原始响应中探测视频格式
func detectVideoFormat(rawBody []byte) string {
	var raw map[string]any
	if err := common.Unmarshal(rawBody, &raw); err != nil {
		return "mp4"
	}
	respObj, ok := raw["response"].(map[string]any)
	if !ok {
		return "mp4"
	}
	vids, ok := respObj["videos"].([]any)
	if !ok || len(vids) == 0 {
		return "mp4"
	}
	v0, ok := vids[0].(map[string]any)
	if !ok {
		return "mp4"
	}
	mt, ok := v0["mimeType"].(string)
	if !ok || mt == "" || strings.Contains(mt, "mp4") {
		return "mp4"
	}
	return mt
}

// mapTaskStatusToSimple 将内部 TaskStatus 映射为简化状态字符串
func mapTaskStatusToSimple(status model.TaskStatus) string {
	switch status {
	case model.TaskStatusSuccess:
		return "succeeded"
	case model.TaskStatusFailure:
		return "failed"
	case model.TaskStatusQueued, model.TaskStatusSubmitted:
		return "queued"
	default:
		return "processing"
	}
}

func TaskModel2Dto(task *model.Task) *dto.TaskDto {
	return &dto.TaskDto{
		ID:         task.ID,
		CreatedAt:  task.CreatedAt,
		UpdatedAt:  task.UpdatedAt,
		TaskID:     task.TaskID,
		Platform:   string(task.Platform),
		UserId:     task.UserId,
		Group:      task.Group,
		ChannelId:  task.ChannelId,
		Quota:      task.Quota,
		Action:     task.Action,
		Status:     string(task.Status),
		FailReason: task.FailReason,
		ResultURL:  task.GetResultURL(),
		SubmitTime: task.SubmitTime,
		StartTime:  task.StartTime,
		FinishTime: task.FinishTime,
		Progress:   task.Progress,
		Properties: task.Properties,
		Username:   task.Username,
		Data:       task.Data,
		ModelName:  task.ModelName,
		// PrivateData 刻意不在这里填:同一个函数既服务管理员后台,也服务
		// 用户自己的任务查询接口(sunoFetchByIDRespBodyBuilder /
		// videoFetchByIDRespBodyBuilder),而其中 BillingContext 带着
		// model_price 与 group_ratio —— 发给用户等于把定价结构交出去。
		// 管理员路径在 controller 的 tasksToDto 里单独补(见 TaskPrivateData2Dto)。
	}
}

// TaskPrivateData2Dto 把任务的私有数据投影成对外 DTO。**只给管理员路径用** ——
// 里面含计费成本参数与上游任务 ID,不是给最终用户看的。
//
// 逐字段拷贝而非整体透传:源结构体的 Key 存的是上游渠道 API key,这里不碰它,
// 它在 dto.TaskPrivateDataDto 上也没有对应字段,从类型上就发不出去。
func TaskPrivateData2Dto(task *model.Task) *dto.TaskPrivateDataDto {
	pd := task.PrivateData
	return &dto.TaskPrivateDataDto{
		UpstreamTaskID: pd.UpstreamTaskID,
		ResultURL:      pd.ResultURL,
		BillingSource:  pd.BillingSource,
		TokenId:        pd.TokenId,
		NodeName:       pd.NodeName,
		BillingContext: pd.BillingContext,
		ArtifactPath:   pd.ArtifactPath,
		ArtifactNode:   pd.ArtifactNode,
	}
}
