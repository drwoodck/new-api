package service

import (
	"net/http/httptest"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingSettleObserver struct {
	quota       int
	info        *relaycommon.RelayInfo
	refundQuota int
	refundInfo  *relaycommon.RelayInfo
}

func (o *recordingSettleObserver) ObserveSettle(quota int, info *relaycommon.RelayInfo) {
	o.quota = quota
	o.info = info
}

func (o *recordingSettleObserver) ObserveRefund(quota int, info *relaycommon.RelayInfo) {
	o.refundQuota = quota
	o.refundInfo = info
}

func TestNotifySettleObserver(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{}
	observer := &recordingSettleObserver{}
	c.Set(ContextKeySettleObserver, observer)

	notifySettleObserver(c, info, 30000)
	require.Same(t, info, observer.info)
	assert.Equal(t, 30000, observer.quota)

	// 非正额度不是一次扣费，不通知
	observer.quota = 0
	notifySettleObserver(c, info, 0)
	assert.Equal(t, 0, observer.quota)

	// 未注册观察者 / nil 上下文时保持静默
	plain, _ := gin.CreateTestContext(httptest.NewRecorder())
	notifySettleObserver(plain, info, 30000)
	notifySettleObserver(nil, info, 30000)
}

func TestNotifyRefundObserver(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{}
	observer := &recordingSettleObserver{}
	c.Set(ContextKeyRefundObserver, observer)

	notifyRefundObserver(c, info, 75000)
	require.Same(t, info, observer.refundInfo)
	assert.Equal(t, 75000, observer.refundQuota)

	// 没有退款额度（未预扣）时不通知
	observer.refundQuota = 0
	notifyRefundObserver(c, info, 0)
	assert.Equal(t, 0, observer.refundQuota)

	// 未注册观察者 / nil 上下文时保持静默
	plain, _ := gin.CreateTestContext(httptest.NewRecorder())
	notifyRefundObserver(plain, info, 75000)
	notifyRefundObserver(nil, info, 75000)
}

type stubFunding struct {
	refunded bool
}

func (f *stubFunding) Source() string       { return BillingSourceWallet }
func (f *stubFunding) PreConsume(int) error { return nil }
func (f *stubFunding) Settle(int) error     { return nil }
func (f *stubFunding) Refund() error        { f.refunded = true; return nil }

// 请求在结算前失败时，Refund 要把「退了多少」交给观察者，任务类请求才能补日志。
func TestBillingSessionRefundNotifiesObserver(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	observer := &recordingSettleObserver{}
	c.Set(ContextKeyRefundObserver, observer)

	info := &relaycommon.RelayInfo{UserId: 25, IsPlayground: true}
	session := &BillingSession{
		relayInfo:        info,
		funding:          &stubFunding{},
		preConsumedQuota: 30000,
		tokenConsumed:    30000,
	}
	session.Refund(c)

	assert.Equal(t, 30000, observer.refundQuota)
	require.Same(t, info, observer.refundInfo)
}
