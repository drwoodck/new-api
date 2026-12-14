package controller

import (
	"sync"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

// refundLogCapture 收集 BillingSession.Refund 退回的额度，供调用方补一条
// 使用日志（BillingSession 本身只退钱、不写库）。
type refundLogCapture struct {
	mu    sync.Mutex
	quota int
	info  *relaycommon.RelayInfo
}

// ObserveRefund 实现 service.RefundObserver。
func (c *refundLogCapture) ObserveRefund(quota int, info *relaycommon.RelayInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.quota = quota
	c.info = info
}

// take 取走退款结果并清空，保证同一单只补一次日志。
func (c *refundLogCapture) take() (int, *relaycommon.RelayInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	quota, info := c.quota, c.info
	c.quota, c.info = 0, nil
	return quota, info
}

// recordTaskRefundLog 在使用日志里补一条任务退款记录。
//
// 钱已经由 BillingSession.Refund 退回，这里只负责留痕；带 task_id 才能和
// 任务日志里的失败单对上账。
func recordTaskRefundLog(taskID string, info *relaycommon.RelayInfo, quota int, reason string) {
	if taskID == "" || info == nil || quota <= 0 {
		return
	}
	channelID := 0
	if info.ChannelMeta != nil {
		channelID = info.ChannelId
	}
	model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
		UserId:    info.UserId,
		LogType:   model.LogTypeRefund,
		ChannelId: channelID,
		ModelName: info.OriginModelName,
		Quota:     quota,
		TokenId:   info.TokenId,
		Group:     info.UsingGroup,
		Other: map[string]any{
			"task_id":     taskID,
			"reason":      truncateForLog(reason),
			"is_task":     true,
			"model_price": info.PriceData.ModelPrice,
			"group_ratio": info.PriceData.GroupRatioInfo.GroupRatio,
		},
	})
}
