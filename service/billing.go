package service

import (
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

const (
	BillingSourceWallet       = "wallet"
	BillingSourceSubscription = "subscription"
)

// SettleObserver 观察一次真实结算的结果。
//
// 同步生图任务包装器（controller.RelaySyncImageAsTask）先让内层 Relay 完成
// 标准扣费，再根据响应体判断这单算不算成功；如果判定失败，它必须知道刚才
// 实际扣了多少才能原路退回。普通中转请求不注册观察者，这里就是空操作。
type SettleObserver interface {
	ObserveSettle(quota int, relayInfo *relaycommon.RelayInfo)
}

// ContextKeySettleObserver 是 gin.Context 里存放 SettleObserver 的键。
const ContextKeySettleObserver = "settle_observer"

// RefundObserver 观察一次「预扣费已退回」的结果。
//
// 请求在结算前就失败时，BillingSession.Refund 只把钱退回、不写数据库日志；
// 任务类请求（同步生图、异步任务提交失败）需要在使用日志里留下一条退款，
// 才能和失败任务对上账。
type RefundObserver interface {
	ObserveRefund(quota int, relayInfo *relaycommon.RelayInfo)
}

// ContextKeyRefundObserver 是 gin.Context 里存放 RefundObserver 的键。
const ContextKeyRefundObserver = "refund_observer"

func notifySettleObserver(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, quota int) {
	if ctx == nil || relayInfo == nil || quota <= 0 {
		return
	}
	value, ok := ctx.Get(ContextKeySettleObserver)
	if !ok {
		return
	}
	if observer, ok := value.(SettleObserver); ok {
		observer.ObserveSettle(quota, relayInfo)
	}
}

func notifyRefundObserver(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, quota int) {
	if ctx == nil || relayInfo == nil || quota <= 0 {
		return
	}
	value, ok := ctx.Get(ContextKeyRefundObserver)
	if !ok {
		return
	}
	if observer, ok := value.(RefundObserver); ok {
		observer.ObserveRefund(quota, relayInfo)
	}
}

// PreConsumeBilling 根据用户计费偏好创建 BillingSession 并执行预扣费。
// 会话存储在 relayInfo.Billing 上，供后续 Settle / Refund 使用。
func PreConsumeBilling(c *gin.Context, preConsumedQuota int, relayInfo *relaycommon.RelayInfo) *types.NewAPIError {
	if relayInfo != nil && relayInfo.QuotaClamp != nil {
		return types.NewErrorWithStatusCode(
			relayInfo.QuotaClamp,
			types.ErrorCodeModelPriceError,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	if preConsumedQuota < 0 {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("pre-consume quota cannot be negative: %d", preConsumedQuota),
			types.ErrorCodeModelPriceError,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	session, apiErr := NewBillingSession(c, relayInfo, preConsumedQuota)
	if apiErr != nil {
		return apiErr
	}
	relayInfo.Billing = session
	return nil
}

// ---------------------------------------------------------------------------
// SettleBilling — 后结算辅助函数
// ---------------------------------------------------------------------------

// SettleBilling 执行计费结算。如果 RelayInfo 上有 BillingSession 则通过 session 结算，
// 否则回退到旧的 PostConsumeQuota 路径（兼容按次计费等场景）。
func SettleBilling(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, actualQuota int) error {
	if relayInfo.Billing != nil {
		preConsumed := relayInfo.Billing.GetPreConsumedQuota()
		delta := actualQuota - preConsumed

		if delta > 0 {
			logger.LogInfo(ctx, fmt.Sprintf("预扣费后补扣费：%s（实际消耗：%s，预扣费：%s）",
				logger.FormatQuota(delta),
				logger.FormatQuota(actualQuota),
				logger.FormatQuota(preConsumed),
			))
		} else if delta < 0 {
			logger.LogInfo(ctx, fmt.Sprintf("预扣费后返还扣费：%s（实际消耗：%s，预扣费：%s）",
				logger.FormatQuota(-delta),
				logger.FormatQuota(actualQuota),
				logger.FormatQuota(preConsumed),
			))
		} else {
			logger.LogInfo(ctx, fmt.Sprintf("预扣费与实际消耗一致，无需调整：%s（按次计费）",
				logger.FormatQuota(actualQuota),
			))
		}

		if err := relayInfo.Billing.Settle(actualQuota); err != nil {
			return err
		}
		notifySettleObserver(ctx, relayInfo, actualQuota)

		// 发送额度通知（订阅计费使用订阅剩余额度）
		if actualQuota != 0 {
			if relayInfo.BillingSource == BillingSourceSubscription {
				checkAndSendSubscriptionQuotaNotify(relayInfo)
			} else {
				checkAndSendQuotaNotify(relayInfo, actualQuota-preConsumed, preConsumed)
			}
		}
		return nil
	}

	// 回退：无 BillingSession 时使用旧路径
	quotaDelta := actualQuota - relayInfo.FinalPreConsumedQuota
	if quotaDelta != 0 {
		if err := PostConsumeQuota(relayInfo, quotaDelta, relayInfo.FinalPreConsumedQuota, true); err != nil {
			return err
		}
		if quotaDelta > 0 {
			notifySettleObserver(ctx, relayInfo, actualQuota)
		}
	}
	return nil
}
