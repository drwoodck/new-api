package relay

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"

	"github.com/gin-gonic/gin"
)

// 图片请求的路径判定。
//
// 背景:图片有三条完全不同的落地方式(同步转发 / 同步调用包成后台任务 / 原生
// 异步任务),外加一种必须拒绝的组合(客户端在异步上游上却没要任务)。改之前,
// 每条图片路由各写一遍 if 链,三个谓词(ShouldWrapSyncImageAsTask /
// ShouldUseAsyncImageTask / rejectSyncImageOnAsyncChannel)各自独立求值、还会
// 同时为真,正确性依赖「谁写在前面」。
//
// 2026-12-02 的事故之后统一成一次判定:ResolveImageMode 返回**唯一**的路径和一句
// 人话理由,路由只 switch 它。好处有三:
//   - 不可能出现两个谓词同时为真、靠 if 顺序决定行为的局面;
//   - 客户端要 async 时不再需要「有人记得给渠道配置」,新上游默认按同步包装走;
//   - 决策可选地写进 X-Relay-Image-Mode 响应头并落一条日志,线上任何一单都能
//     直接看出它为什么走了某条路径 —— 这正是排查「一部分模型不正常」最费时间的
//     那一步。
type ImageMode string

const (
	// ImageModeSync 直接同步转发。第三方 OpenAI 客户端(不带 async)的默认路径。
	ImageModeSync ImageMode = "sync"
	// ImageModeSyncAsTask 上游只有同步接口,把同步调用包成后台任务,先回 task_id。
	// 目的是不把 2–5 分钟的出图挂在源站连接上(Cloudflare 100 秒会回 524)。
	ImageModeSyncAsTask ImageMode = "sync_as_task"
	// ImageModeUpstreamTask 上游自己就是异步任务接口(toapis / rightapi),交给任务管线。
	ImageModeUpstreamTask ImageMode = "upstream_task"
	// ImageModeAsyncRequired 客户端在异步上游上却没要任务,直接 400。
	// 否则同步链路会把上游的任务对象当图片响应透传给用户,并且照样计费。
	ImageModeAsyncRequired ImageMode = "async_required"
)

// ImageRoute 区分不同图片路由的能力差异。
//
// 只有 /images/generations 有「原生异步任务」分支(/edits 与 /edits 别名都没有),
// 所以判定必须知道自己在哪条路由上,不能只看请求本身。
type ImageRoute string

const (
	ImageRouteGenerations ImageRoute = "images/generations"
	ImageRouteEdits       ImageRoute = "images/edits"
	ImageRouteEditAlias   ImageRoute = "edits"
)

// supportsUpstreamTask 该路由是否有「把请求交给上游任务管线」的分支。
func (r ImageRoute) supportsUpstreamTask() bool {
	return r == ImageRouteGenerations
}

// ImageModeDecision 是一次图片请求的完整判定结果。
type ImageModeDecision struct {
	Mode           ImageMode
	Route          ImageRoute
	AsyncRequested bool
	Provider       string
	Model          string
	// Reason 是给运维看的一句话依据,写进日志;不返回给客户端。
	Reason string
}

// ResolveImageMode 判定这次图片请求该走哪条路径。纯函数(只读 gin.Context)。
//
// 判定顺序即优先级:
//  1. 客户端要任务 + 渠道显式标了 sync_task → 后台包装同步调用;
//  2. 客户端要任务 + 渠道没有原生异步上游(且没被 opt-out) → 后台包装;
//  3. 客户端要任务 + 原生异步上游 + 本路由支持任务管线 → 上游任务;
//  4. 客户端没要任务 + 原生异步上游 → 400(别把任务对象当图片透传还收费);
//  5. 客户端要任务 + 原生异步上游 + 本路由不支持任务管线 → 400(与 4 同款提示);
//  6. 其余 → 同步转发。
func ResolveImageMode(c *gin.Context, route ImageRoute) ImageModeDecision {
	asyncRequested := IsAsyncImageRequest(c)
	provider := AsyncImageProviderForRequest(c)

	decision := ImageModeDecision{
		Route:          route,
		AsyncRequested: asyncRequested,
		Provider:       provider,
		Model:          modelNameForImageMode(c),
	}
	// nativeAsync:渠道确实有异步任务接口(排除 sync_task 这个「只是慢」的标记)。
	nativeAsync := provider != "" && provider != constant.AsyncImageProviderSyncTask

	switch {
	case asyncRequested && provider == constant.AsyncImageProviderSyncTask:
		decision.Mode = ImageModeSyncAsTask
		decision.Reason = "客户端要任务 + 渠道显式标记 sync_task"

	case asyncRequested && provider == "" && !asyncImageSyncOptOut(c):
		decision.Mode = ImageModeSyncAsTask
		decision.Reason = "客户端要任务 + 上游只有同步接口,后台包装避免源站超时"

	case asyncRequested && nativeAsync && route.supportsUpstreamTask():
		decision.Mode = ImageModeUpstreamTask
		decision.Reason = "客户端要任务 + 原生异步上游(" + provider + ")"

	case !asyncRequested && nativeAsync:
		decision.Mode = ImageModeAsyncRequired
		decision.Reason = "客户端没要任务,但渠道是原生异步上游(" + provider + ")"

	case asyncRequested && nativeAsync:
		decision.Mode = ImageModeAsyncRequired
		decision.Reason = "该路由没有原生异步任务分支,要求客户端改走任务化提交"

	default:
		decision.Mode = ImageModeSync
		if asyncRequested {
			decision.Reason = "客户端要任务但渠道被显式 opt-out 为同步"
		} else {
			decision.Reason = "普通同步调用"
		}
	}

	return decision
}

// ResolveAndNoteImageMode 判定并留下痕迹:响应头 + 一条日志。
//
// 路由只调这个;测试里调纯函数 ResolveImageMode。
func ResolveAndNoteImageMode(c *gin.Context, route ImageRoute) ImageModeDecision {
	decision := ResolveImageMode(c, route)
	NoteImageMode(c, decision)
	return decision
}

// NoteImageMode 把决策写进响应头和日志。
//
// 响应头只是便利(X-Relay-Image-Mode 便于抓包一眼看出路径),真正对账靠日志:
// 每一单都有一行 [IMAGE_MODE],按 mode/model 聚合就能看出「哪类模型走了哪条路、
// 占比多少」。
func NoteImageMode(c *gin.Context, decision ImageModeDecision) {
	if c.Writer != nil {
		c.Header("X-Relay-Image-Mode", string(decision.Mode))
	}
	if c.Request == nil {
		return
	}
	logger.LogInfo(c.Request.Context(), fmt.Sprintf(
		"[IMAGE_MODE] route=%s mode=%s async=%t provider=%q model=%q why=%s",
		decision.Route, decision.Mode, decision.AsyncRequested, decision.Provider, decision.Model, decision.Reason))
}

// modelNameForImageMode 取「客户端原始模型名」,只用于标识与日志。
func modelNameForImageMode(c *gin.Context) string {
	if c == nil {
		return ""
	}
	return strings.TrimSpace(c.GetString("original_model"))
}
