package relay

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/gin-gonic/gin"
)

// 上游明确拒绝 response_format 时的自愈。
//
// 背景:OpenAI 兼容图片接口的调用方普遍把 response_format 当成"必需字段"一直发
// (画布契约把 response_format=url 写进了固定字段,各类 SDK 也常默认带 url)。
// 但少数上游根本没声明这个参数,收到就 400:
//
//	response_format is not supported for lec-ty-seedream-5-5
//
// 这类拒绝只可能来自这一个字段,重发一次"去掉该字段"的请求即可,比要求每个
// 客户端按模型裁剪参数更省事,也不会改变任何成功路径的行为 —— 只有上游亲口说
// 它不支持时才会发生第二次请求。

// maxImageErrorPeekBytes 是我们为判断是否重试而读取的上游错误体上限。
// 400/422 的错误体很小,64KiB 足够;超出的部分不读,原样留给后续处理。
const maxImageErrorPeekBytes = 64 << 10

// retryImageWithoutResponseFormat 在"上游 400/422 且报错点名 response_format"
// 时,把请求体里的 response_format 摘掉重发一次。
//
// 返回最终应该交给上层的响应:重试成功返回新响应,其它情况(不需要重试、请求体
// 里本来就没有该字段、重发在网络层失败)原样返回旧响应,上层的行为与不重试时
// 完全一致 —— 包括原始错误体仍可被 RelayErrorHandler 完整读取。
func retryImageWithoutResponseFormat(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	doRequest func(io.Reader) (any, error),
	resp *http.Response,
	jsonBody []byte,
) *http.Response {
	if resp == nil || resp.Body == nil || len(jsonBody) == 0 {
		return resp
	}
	if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusUnprocessableEntity {
		return resp
	}
	preview := peekHTTPBody(resp, maxImageErrorPeekBytes)
	if !isResponseFormatRejection(resp.StatusCode, preview) {
		return resp
	}
	stripped, ok := stripJSONField(jsonBody, "response_format")
	if !ok {
		return resp
	}

	modelName := ""
	if info != nil {
		modelName = info.OriginModelName
	}
	logger.LogInfo(c.Request.Context(), "上游拒绝了 response_format(模型 "+modelName+"),去掉该字段重试一次")

	retried, err := doRequest(bytes.NewReader(stripped))
	if err != nil {
		// 重发失败:保留原始响应,让上层按原本的错误路径处理
		return resp
	}
	newResp, ok := retried.(*http.Response)
	if !ok || newResp == nil {
		return resp
	}
	_ = resp.Body.Close()
	return newResp
}

// isResponseFormatRejection 判断这条上游错误是不是"不认 response_format"。
//
// 只认 400/422 + 报错文本同时出现字段名与"不支持"语义的组合:只命中其中一个
// 的情况(比如别的参数不合法)一律不重试,避免把一次正常失败变成两次请求。
func isResponseFormatRejection(statusCode int, body []byte) bool {
	if statusCode != http.StatusBadRequest && statusCode != http.StatusUnprocessableEntity {
		return false
	}
	lower := strings.ToLower(string(body))
	if !strings.Contains(lower, "response_format") {
		return false
	}
	for _, marker := range []string{"not supported", "unsupported", "not allowed", "unrecognized", "unknown parameter"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// stripJSONField 从顶层 JSON 对象里删掉一个字段,返回新请求体。
//
// 走 map 而不是改结构体:response_format 可能来自结构体字段、Extra 透传,也可能
// 是 param override 注入的,按 JSON 层删除才能一次覆盖全部来源。
func stripJSONField(payload []byte, field string) ([]byte, bool) {
	if len(payload) == 0 {
		return nil, false
	}
	var doc map[string]json.RawMessage
	if err := common.Unmarshal(payload, &doc); err != nil {
		return nil, false
	}
	if _, ok := doc[field]; !ok {
		return nil, false
	}
	delete(doc, field)
	stripped, err := common.Marshal(doc)
	if err != nil {
		return nil, false
	}
	return stripped, true
}

// peekHTTPBody 读取响应体开头,并把响应体恢复成"还能被完整读一遍"。
//
// 需要它是因为判断要不要重试必须先看错误体,而原始响应体在决定不重试时仍要交给
// RelayErrorHandler 解析,不能读一半就丢。
func peekHTTPBody(resp *http.Response, limit int64) []byte {
	if resp == nil || resp.Body == nil {
		return nil
	}
	original := resp.Body
	head, err := io.ReadAll(io.LimitReader(original, limit))
	if err != nil {
		resp.Body = original
		return nil
	}
	resp.Body = &replayableBody{head: bytes.NewReader(head), rest: original}
	return head
}

// replayableBody 先吐已经读出来的字节,吐完再接着读原始响应体。
type replayableBody struct {
	head *bytes.Reader
	rest io.ReadCloser
}

func (b *replayableBody) Read(p []byte) (int, error) {
	n, err := b.head.Read(p)
	if err == io.EOF {
		return b.rest.Read(p)
	}
	return n, err
}

func (b *replayableBody) Close() error {
	return b.rest.Close()
}
