package jm

import (
	"errors"
	"strings"

	"github.com/nowen-reader/nowen-reader/internal/proxyguard"
)

// errDataNotEncrypted 上游响应信封的 data 不是「加密字符串」。
//
// 正常端点的 data 恒为 base64(AES) 字符串;个别端点(列表类)会给 JSON 数组,
// 这类由 doAPIRequest 直接放行。真正落到这里的,是上游给出的**降级响应**:
// 需要登录的端点在上游会话(AVS)失效时会回 {"code":200,"data":[]} ——
// 既不是业务错误码,也不是加密载荷。此时若按普通上游错误上报,
// 用户只会看到「JM 服务端返回错误」加一句 Go 内部报错,
// 所以由调用方按语义翻译(账号类端点 → 1002 让用户重新登录)。
var errDataNotEncrypted = errors.New("上游响应 data 非加密字符串")

// JM 错误码(MOBILE_API.md §0.3,与 Python 版 core/errors.py 对齐)
const (
	CodeOK              = 0
	CodeBadCredentials  = 1001 // 用户名或密码错误
	CodeUnauthorized    = 1002 // token 无效/过期(HTTP 401)
	CodeCaptchaRequired = 1003 // 需要验证码
	CodeUpstream        = 2001 // JM 服务端返回错误(data.upstream)
	CodeNetwork         = 2002 // 网络不可达/超时(data.reason)
	CodeNotFound        = 3001 // 资源不存在
	CodeInternal        = 4000 // 内部错误(data=null)
)

// APIError 是本包对外统一的业务错误,由 HTTP 层转成 {code,msg,data} 包装。
// 业务失败 HTTP 仍为 200;仅 1002 映射 HTTP 401(由 handler 处理)。
type APIError struct {
	Code int
	Msg  string
	Data map[string]any
}

func (e *APIError) Error() string { return e.Msg }

func errBadCredentials() *APIError {
	return &APIError{Code: CodeBadCredentials, Msg: "用户名或密码错误"}
}

func errCaptchaRequired() *APIError {
	return &APIError{Code: CodeCaptchaRequired, Msg: "需要验证码", Data: map[string]any{"captchaRequired": true}}
}

func errNotFound(msg string) *APIError {
	if msg == "" {
		msg = "资源不存在"
	}
	return &APIError{Code: CodeNotFound, Msg: msg}
}

func errUpstream(defaultMsg string, upstream string) *APIError {
	if defaultMsg == "" {
		defaultMsg = "JM 服务端返回错误"
	}
	return &APIError{Code: CodeUpstream, Msg: defaultMsg, Data: map[string]any{"upstream": upstream}}
}

func errNetwork(reason string) *APIError {
	return &APIError{Code: CodeNetwork, Msg: "网络不可达,请检查代理设置", Data: map[string]any{"reason": reason}}
}

func errUnauthorized() *APIError {
	return &APIError{Code: CodeUnauthorized, Msg: "登录已失效,请重新登录"}
}

// errUnauthorizedMsg 1002 自定义文案(签到静默失效等场景,给出比「登录已失效」更精确的指引)。
func errUnauthorizedMsg(msg string) *APIError {
	if msg == "" {
		return errUnauthorized()
	}
	return &APIError{Code: CodeUnauthorized, Msg: msg}
}

// errProxyRequired 上游代理缺失/不可用。JM 与哔咔一律不允许直连(见 internal/proxyguard),
// 未配置代理时用 2002 报出可操作的提示,而不是让它退化成一堆笼统的网络错误。
func errProxyRequired(err error) *APIError {
	msg := proxyguard.ErrMissing.Error()
	if m := proxyguard.Message(err); m != "" {
		msg = m
	}
	return &APIError{
		Code: CodeNetwork,
		Msg:  msg,
		Data: map[string]any{"reason": err.Error(), "proxyRequired": true},
	}
}

// UpstreamDetail 提取上游错误详情(2001 的 data.upstream 字段),供服务端日志诊断;
// 非上游错误或无详情返回空串。
func UpstreamDetail(err error) string {
	if apiErr, ok := err.(*APIError); ok {
		if v, ok := apiErr.Data["upstream"].(string); ok {
			return v
		}
	}
	return ""
}

// ClassifyError 将任意错误映射为 APIError(handler 层入口)。
func ClassifyError(err error, defaultMsg string) *APIError {
	return classifyUpstreamError(err, defaultMsg)
}

// loginMarkers 上游「登录态无效」语义关键字(繁/简),client.go 信封路径与本分类器共用。
// 只匹配中文词:ASCII 的 login 会误伤含登录域名的网络错误(dial tcp login.xxx refused)。
var loginMarkers = []string{"登入", "登录"}

// hasLoginSemantics 判断上游错误文本是否表达「需要登录/登录态无效」。
func hasLoginSemantics(text string) bool {
	for _, marker := range loginMarkers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// classifyUpstreamError 将任意错误映射为 APIError(live.py _map_live_error 同序):
// 代理拦截 → *APIError 直通 → 资源不存在语义 → 登录语义 → 网络关键字 → 上游兜底。
func classifyUpstreamError(err error, defaultMsg string) *APIError {
	if err == nil {
		return nil
	}
	if apiErr, ok := err.(*APIError); ok {
		return apiErr
	}
	// 代理缺失/不可用优先判定:这类错误的文本里常含 "proxy" 等网络关键字,
	// 若落到下面的关键字分支会被报成笼统的「网络不可达」,用户不知道该去填代理。
	if proxyguard.IsBlocked(err) {
		return errProxyRequired(err)
	}
	text := err.Error()
	if strings.Contains(text, "MissingAlbumPhoto") || strings.Contains(text, "album/photo 不存在") {
		return errNotFound("")
	}
	// 上游「未登录」语义(如 HTTP 403 + 「請先登入會員」裸文本,不经信封解析)
	// → 1002:让前端走「清会话→跳登录」闭环,而非笼统的「JM 服务端返回错误」。
	// 网络关键字刻意排在其后:登录语义优先级更高,且中文标记不会误伤 ASCII 的网络报错。
	if hasLoginSemantics(text) {
		return errUnauthorized()
	}
	for _, marker := range networkMarkers {
		if strings.Contains(strings.ToLower(text), strings.ToLower(marker)) {
			reason := text
			if len(reason) > 300 {
				reason = reason[:300]
			}
			return errNetwork(reason)
		}
	}
	upstream := text
	if len(upstream) > 500 {
		upstream = upstream[:500]
	}
	return errUpstream(defaultMsg, upstream)
}
