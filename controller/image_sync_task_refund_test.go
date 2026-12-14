package controller

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gin-gonic/gin"
)

// 同步生图任务建行时没有 token 与计费来源，退款必须从结算上下文补齐；
// 否则退钱时会漏掉令牌额度，订阅单还会走到钱包分支。
func TestSyncImageRefundTaskCarriesSettlementContext(t *testing.T) {
	task := &model.Task{
		TaskID:    "task_refund_ctx",
		UserId:    11,
		ChannelId: 54,
		Group:     "内部特惠",
		ModelName: "muse-image",
	}
	info := &relaycommon.RelayInfo{
		TokenId:         43,
		BillingSource:   service.BillingSourceWallet,
		SubscriptionId:  0,
		UsingGroup:      "内部特惠",
		OriginModelName: "muse-image",
	}
	info.PriceData = types.PriceData{ModelPrice: 0.06}
	info.PriceData.GroupRatioInfo.GroupRatio = 1

	refund := syncImageRefundTask(task, info, 30000)
	require.NotNil(t, refund)
	assert.Equal(t, 30000, refund.Quota)
	assert.Equal(t, 43, refund.PrivateData.TokenId)
	assert.Equal(t, service.BillingSourceWallet, refund.PrivateData.BillingSource)
	assert.Equal(t, "内部特惠", refund.Group)
	require.NotNil(t, refund.PrivateData.BillingContext)
	assert.Equal(t, 0.06, refund.PrivateData.BillingContext.ModelPrice)
	assert.Equal(t, "muse-image", refund.PrivateData.BillingContext.OriginModelName)

	// 原任务保持干净，终态由 finishSyncImageTask 写入
	assert.Zero(t, task.Quota)
	assert.Zero(t, task.PrivateData.TokenId)
}

// 退款只能拿一次结算结果：finish 阶段 panic 时 recover 会再调一次退款，
// 第二次必须拿不到额度。
func TestSyncImageSettleCaptureTakeOnce(t *testing.T) {
	capture := &syncImageSettleCapture{}
	info := &relaycommon.RelayInfo{TokenId: 7}
	capture.ObserveSettle(30000, info)

	quota, got := capture.take()
	assert.Equal(t, 30000, quota)
	assert.Same(t, info, got)

	quota, got = capture.take()
	assert.Zero(t, quota)
	assert.Nil(t, got)
}

// 结算前失败的单由内层 Relay 静默退款，捕获到的退款额度同样只能取一次，
// 否则 recover 分支会把同一笔退款记两条日志。
func TestSyncImageRefundCaptureTakeOnce(t *testing.T) {
	capture := &syncImageSettleCapture{}
	info := &relaycommon.RelayInfo{TokenId: 9}
	capture.ObserveRefund(75000, info)

	quota, got := capture.takeRefund()
	assert.Equal(t, 75000, quota)
	assert.Same(t, info, got)

	quota, got = capture.takeRefund()
	assert.Zero(t, quota)
	assert.Nil(t, got)
}

// 同步生图必须同时挂结算与退款两个观察者：只挂结算，结算前失败的单就没有
// 退款日志（钱退了但使用日志里看不到）。
func TestRegisterSyncImageBillingObservers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	capture := &syncImageSettleCapture{}

	registerSyncImageBillingObservers(c, capture)

	settle, ok := c.Get(service.ContextKeySettleObserver)
	require.True(t, ok)
	assert.Same(t, capture, settle)
	refund, ok := c.Get(service.ContextKeyRefundObserver)
	require.True(t, ok)
	assert.Same(t, capture, refund)
}
