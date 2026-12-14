package controller

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/asyncimage"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// RelaySyncImageAsTask 把「同步上游的生图请求」包装成任务。
//
// 背景:有些同步图片渠道出图要 2–5 分钟。请求一路阻塞在源站,Cloudflare 等不到
// 100 秒就回 524 —— 客户端拿到网关错误,而上游随后其实生成成功了,结果谁也拿不到。
//
// 这里的做法:只要客户端声明 async(画布的图片契约 relay_image_async_v1 一直这么
// 发),而渠道上游只有同步接口,就立刻建任务行并返回 task_id,把原来的同步中转丢到
// 后台跑,跑完把结果写回任务行;客户端照常轮询 GET /v1/images/{task_id}。请求耗时
// 降到毫秒级,100 秒上限再也碰不到。这不是按渠道开关的黑名单:新加一个模型不需要
// 谁记得补配置,否则「漏配→复发」就会一直循环。
//
// 计费不在这里做:后台跑的仍然是标准同步链路(controller.Relay),预扣/结算/退款
// 全部沿用它的逻辑,任务行只承载状态与结果。
func RelaySyncImageAsTask(c *gin.Context) {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{
			"message": "读取请求体失败: " + err.Error(),
			"type":    "invalid_request_error",
			"code":    "read_request_body_failed",
		}})
		return
	}
	body, err := storage.Bytes()
	if err != nil || len(body) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{
			"message": "请求体为空,无法提交图片生成任务",
			"type":    "invalid_request_error",
			"code":    "empty_request_body",
		}})
		return
	}

	modelName := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
	now := time.Now().Unix()
	task := &model.Task{
		TaskID:     model.GenerateTaskID(),
		UserId:     c.GetInt("id"),
		Group:      common.GetContextKeyString(c, constant.ContextKeyUsingGroup),
		ChannelId:  common.GetContextKeyInt(c, constant.ContextKeyChannelId),
		Platform:   constant.TaskPlatformSyncImage,
		Status:     model.TaskStatusInProgress,
		Progress:   "10%",
		SubmitTime: now,
		StartTime:  now,
		ModelName:  modelName,
		Properties: model.Properties{OriginModelName: modelName},
	}
	if err := task.Insert(); err != nil {
		common.SysError("insert sync image task error: " + err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{
			"message": "创建图片任务失败,请稍后重试",
			"type":    "server_error",
			"code":    "create_task_failed",
		}})
		return
	}

	// 先把 task_id 交出去,再开始后台执行 —— 顺序反了就会重新踩 524。
	c.JSON(http.StatusOK, gin.H{
		"task_id":    task.TaskID,
		"id":         task.TaskID,
		"object":     "generation.task",
		"model":      modelName,
		"status":     "queued",
		"created_at": now,
	})

	// 交接给后台前把需要的东西拷出来:handler 返回后 gin 会复用这个 Context,
	// 而原始请求的 context 会随连接关闭被取消(后台任务不能挂在它上面)。
	keys := handoffKeysForBackground(c.Keys)
	params := c.Params

	// 后台不能挂在请求 context 上(连接关闭即取消),但也不能没有上限:
	// 上游永不回包时,一个没有 deadline 的 goroutine 会让任务行永远停在
	// in_progress —— 客户端轮询到超时,任务表里也一直挂着一条"进行中"。
	ctx, cancel := context.WithTimeout(context.Background(), syncImageTaskTimeout)
	req := c.Request.Clone(ctx)
	if q := req.URL.Query(); q.Has("async") {
		// 上游同步接口不认这个客户端侧开关,别把它转发出去
		q.Del("async")
		req.URL.RawQuery = q.Encode()
	}

	go runSyncImageTask(cancel, req, keys, params, body, task)
}

// syncImageTaskTimeout 是一次后台同步生图调用的总上限。
//
// 慢生图上游 2–5 分钟出图是常态,留足余量;超过这个时间仍无结果的基本是上游
// 卡死,让任务落到失败态(客户端能看到原因、能重试)好过一直 in_progress。
const syncImageTaskTimeout = 20 * time.Minute

// handoffKeysForBackground 挑出可以交给后台 goroutine 的 context 键。
//
// 请求体存储(key_body_storage / key_request_body)必须排除:它是**请求级**资源,
// handler 一返回,middleware.BodyStorageCleanup 就会把它 Close 掉。把指针原样交给
// 后台,后台第一次 Seek 拿到的就是 ErrStorageClosed,任务刚建好就以
//
//	failed to seek body storage: body storage is closed
//
// 失败。2026-12-02 的事故就是这么来的:async 生图请求默认走任务之后,这条路径
// 每一单都失败,而同模型时好时坏,看起来像上游不稳定。
//
// 后台不需要这两个键:调用方已经把请求体字节拷进 body,并挂在 req.Body 上,
// common.GetRequestBody 在没有缓存时会自己从 req.Body 重建一份新存储。
func handoffKeysForBackground(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		switch k {
		case common.KeyBodyStorage, common.KeyRequestBody:
			continue
		}
		out[k] = v
	}
	return out
}

// runSyncImageTask 在后台跑一次标准同步中转,把结果写回任务行。
func runSyncImageTask(cancel context.CancelFunc, req *http.Request, keys map[string]any, params gin.Params, body []byte, task *model.Task) {
	capture := &syncImageSettleCapture{}
	defer cancel() // 这一单结束(含 panic)就释放后台 context,别让 deadline 计时器空转
	defer func() {
		if r := recover(); r != nil {
			common.SysError(fmt.Sprintf("sync image task %s panic: %v", task.TaskID, r))
			refundSyncImageCharge(task, capture)
			recordSyncImageRefundLog(task, capture, fmt.Sprintf("内部错误: %v", r))
			finishSyncImageTask(task, model.TaskStatusFailure, fmt.Sprintf("内部错误: %v", r), nil)
		}
	}()

	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))

	cw := newCaptureResponseWriter()
	inner, _ := gin.CreateTestContext(cw)
	inner.Request = req
	inner.Params = params
	for k, v := range keys {
		inner.Set(k, v)
	}
	// 后台这一份请求体存储由 Relay 首次读取时从 req.Body 重建,生命周期归这里:
	// 大请求体会落到磁盘临时文件,不关就是每单漏一个文件。
	defer common.CleanupBodyStorage(inner)

	startedAt := time.Now()
	registerSyncImageBillingObservers(inner, capture)
	Relay(inner, types.RelayFormatOpenAIImage)

	respBody := cw.Body()
	statusCode := cw.Status()
	urls := asyncimage.ResultURLsFromRaw(respBody)
	succeeded := statusCode >= 200 && statusCode < 300 && len(urls) > 0

	// 失败原因只在失败时算:成功单也算一遍会把整个响应体(含签名 URL)打进日志,
	// 既淹没有用信息,也可能把带签名的链接写进日志文件。
	result := "failure"
	failReason := ""
	if !succeeded {
		failReason = syncImageFailReason(statusCode, respBody)
		result = "failure"
	} else {
		result = "success"
	}
	// 每单一行,字段固定,便于按 model / result 聚合统计「哪类模型成功率多少」——
	// 任务表只有终态,失败原因散在 fail_reason 里,没有这行日志就只能靠猜。
	logger.LogInfo(req.Context(), fmt.Sprintf(
		"[SYNC_IMAGE_TASK] task=%s model=%s result=%s duration_ms=%d upstream_status=%d urls=%d reason=%q",
		task.TaskID, task.ModelName, result, time.Since(startedAt).Milliseconds(),
		statusCode, len(urls), truncateForLog(failReason)))

	if succeeded {
		finishSyncImageTask(task, model.TaskStatusSuccess, "", urls)
		return
	}
	// 内层 Relay 已经按 2xx 结算过；这次却拿不到任何图片地址，用户既没结果
	// 也不该付钱，先把刚才的实扣原路退回，再把任务落成失败态。
	refundSyncImageCharge(task, capture)
	// 结算前就失败（4xx/5xx/524）的单，钱由内层 Relay 静默退回；补一条退款
	// 日志，用户才能在「使用日志」里看到这笔退回。
	recordSyncImageRefundLog(task, capture, failReason)
	finishSyncImageTask(task, model.TaskStatusFailure, failReason, nil)
}

// syncImageSettleCapture 记录内层 Relay 本次实际结算的额度与上下文。
// 只在响应体没有可用图片、需要回滚扣费时使用。
type syncImageSettleCapture struct {
	mu     sync.Mutex
	quota  int
	info   *relaycommon.RelayInfo
	refund refundLogCapture
}

// registerSyncImageBillingObservers 把同一个捕获器同时挂到结算与退款两个钩子上：
// 结算后判失败要退款，结算前失败要补退款日志，缺一个就会漏账。
func registerSyncImageBillingObservers(c *gin.Context, capture *syncImageSettleCapture) {
	c.Set(service.ContextKeySettleObserver, capture)
	c.Set(service.ContextKeyRefundObserver, capture)
}

// ObserveSettle 实现 service.SettleObserver。
func (c *syncImageSettleCapture) ObserveSettle(quota int, info *relaycommon.RelayInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.quota = quota
	c.info = info
}

// take 取走本次结算结果并清空，保证同一个任务最多只退款一次
// （finishSyncImageTask 若 panic，recover 分支会再调一次退款）。
func (c *syncImageSettleCapture) take() (int, *relaycommon.RelayInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	quota, info := c.quota, c.info
	c.quota, c.info = 0, nil
	return quota, info
}

// ObserveRefund 实现 service.RefundObserver：结算前失败时记录退回的额度。
func (c *syncImageSettleCapture) ObserveRefund(quota int, info *relaycommon.RelayInfo) {
	c.refund.ObserveRefund(quota, info)
}

func (c *syncImageSettleCapture) takeRefund() (int, *relaycommon.RelayInfo) {
	return c.refund.take()
}

// refundSyncImageCharge 把「已结算但最终判定失败」的扣费退回。
//
// 复用异步任务的退款逻辑（RefundTaskQuota）：退回钱包/订阅与令牌额度、回减
// 用户和渠道用量，并写一条带 task_id 的退款日志，让用户在使用日志里能看到
// 这笔退回。
func refundSyncImageCharge(task *model.Task, capture *syncImageSettleCapture) {
	quota, info := capture.take()
	if task == nil || info == nil || quota <= 0 {
		return
	}
	refundTask := syncImageRefundTask(task, info, quota)
	if !service.RefundTaskQuota(context.Background(), refundTask, "同步生图响应无可用图片，自动退款") {
		common.SysError(fmt.Sprintf("sync image task %s refund failed, quota=%d", task.TaskID, quota))
	}
}

// recordSyncImageRefundLog 把「结算前失败、已静默退款」的单补进使用日志。
func recordSyncImageRefundLog(task *model.Task, capture *syncImageSettleCapture, reason string) {
	quota, info := capture.takeRefund()
	if task == nil || info == nil || quota <= 0 {
		return
	}
	recordTaskRefundLog(task.TaskID, info, quota, reason)
}

// syncImageRefundTask 复制一份任务行并补齐退款所需的计费上下文。
//
// 同步生图任务建行时没有 token/billing_source（扣费发生在外层包装器看不到的
// 内层 Relay 里），这里从结算上下文补上，退款才能同时退回令牌额度并走对
// 钱包/订阅两种资金来源。
func syncImageRefundTask(task *model.Task, info *relaycommon.RelayInfo, quota int) *model.Task {
	refund := *task
	refund.Quota = quota
	refund.PrivateData.TokenId = info.TokenId
	refund.PrivateData.BillingSource = info.BillingSource
	refund.PrivateData.SubscriptionId = info.SubscriptionId
	if info.UsingGroup != "" {
		refund.Group = info.UsingGroup
	}
	if refund.PrivateData.BillingContext == nil {
		refund.PrivateData.BillingContext = &model.TaskBillingContext{
			ModelPrice:      info.PriceData.ModelPrice,
			GroupRatio:      info.PriceData.GroupRatioInfo.GroupRatio,
			OriginModelName: info.OriginModelName,
			OtherRatios:     info.PriceData.OtherRatios(),
		}
	}
	return &refund
}

// truncateForLog 截断失败原因,避免一整段 HTML 错误页把日志行撑爆。
func truncateForLog(reason string) string {
	const maxRunes = 200
	runes := []rune(reason)
	if len(runes) <= maxRunes {
		return reason
	}
	return string(runes[:maxRunes]) + "…"
}

// finishSyncImageTask 落定任务终态。失败原因保持上游原话(去掉 URL),便于对账。
func finishSyncImageTask(task *model.Task, status model.TaskStatus, failReason string, urls []string) {
	task.Status = status
	task.Progress = "100%"
	task.FinishTime = time.Now().Unix()
	if len(urls) > 0 {
		task.PrivateData.ResultURL = urls[0]
		payload, err := json.Marshal(map[string]any{
			"data": urlsToPayload(urls),
		})
		if err == nil {
			task.Data = json.RawMessage(payload)
		}
	}
	if status == model.TaskStatusFailure {
		task.FailReason = failReason
	} else {
		task.FailReason = ""
	}
	err := model.DB.Model(task).
		Select("status", "progress", "finish_time", "fail_reason", "data", "private_data").
		Updates(task).Error
	if err != nil {
		common.SysError(fmt.Sprintf("update sync image task %s error: %v", task.TaskID, err))
	}
}

func urlsToPayload(urls []string) []map[string]string {
	items := make([]map[string]string, 0, len(urls))
	for _, u := range urls {
		items = append(items, map[string]string{"url": u})
	}
	return items
}

// syncImageFailReason 把同步链路的失败响应转成一句可读原因。
func syncImageFailReason(statusCode int, body []byte) string {
	var payload struct {
		Error struct {
			Message string `json:"message"`
			Code    string `json:"code"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if err := common.Unmarshal(body, &payload); err == nil {
		if msg := strings.TrimSpace(payload.Error.Message); msg != "" {
			return msg
		}
		if msg := strings.TrimSpace(payload.Message); msg != "" {
			return msg
		}
	}
	preview := strings.TrimSpace(string(body))
	if len(preview) > 300 {
		preview = preview[:300]
	}
	if preview == "" {
		if statusCode >= 200 && statusCode < 300 {
			return "上游没有返回图片地址"
		}
		return fmt.Sprintf("上游返回 HTTP %d", statusCode)
	}
	return fmt.Sprintf("上游返回 HTTP %d: %s", statusCode, preview)
}

// captureResponseWriter 收集后台同步调用的响应体与状态码。
//
// 必须实现完整的 gin.ResponseWriter:中转链路会设置响应头、写 JSON,失败时还会
// 带状态码;拿不到这些就没法判断这一单到底成功没有。
type captureResponseWriter struct {
	header  http.Header
	body    bytes.Buffer
	status  int
	size    int
	written bool
}

func newCaptureResponseWriter() *captureResponseWriter {
	return &captureResponseWriter{header: http.Header{}, status: http.StatusOK}
}

func (w *captureResponseWriter) Header() http.Header { return w.header }

func (w *captureResponseWriter) WriteHeader(code int) {
	if w.written {
		return
	}
	w.status = code
	w.written = true
}

func (w *captureResponseWriter) WriteHeaderNow() { w.written = true }

func (w *captureResponseWriter) Write(data []byte) (int, error) {
	w.written = true
	n, err := w.body.Write(data)
	w.size += n
	return n, err
}

func (w *captureResponseWriter) WriteString(s string) (int, error) {
	w.written = true
	n, err := w.body.WriteString(s)
	w.size += n
	return n, err
}

func (w *captureResponseWriter) Status() int {
	if !w.written {
		return http.StatusOK
	}
	return w.status
}

func (w *captureResponseWriter) Size() int { return w.size }

func (w *captureResponseWriter) Written() bool { return w.written }

// Body 返回已经写下的响应体副本。
func (w *captureResponseWriter) Body() []byte {
	return append([]byte(nil), w.body.Bytes()...)
}

func (w *captureResponseWriter) Flush() {}

func (w *captureResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, errors.New("hijack not supported")
}

func (w *captureResponseWriter) CloseNotify() <-chan bool {
	return make(chan bool)
}

func (w *captureResponseWriter) Pusher() http.Pusher { return nil }
