package errs

import "fmt"

/*
 * 业务错误统一定义：code 为业务错误码（非 HTTP 状态码）。
 * 约定：
 *   - code == 0            成功
 *   - code == 401          未登录/过期（HTTP 层也返回 401）
 *   - 其余非 0             业务失败（HTTP 200 + code 携带错误信息）
 */

type BusinessError struct {
	Code    int
	Message string
}

func (e *BusinessError) Error() string {
	return fmt.Sprintf("[%d] %s", e.Code, e.Message)
}

func New(code int, message string) *BusinessError {
	return &BusinessError{Code: code, Message: message}
}

func BadRequest(message string) *BusinessError   { return New(400, message) }
func Unauthorized(message string) *BusinessError { return New(401, message) }
func Forbidden(message string) *BusinessError    { return New(403, message) }
func NotFound(message string) *BusinessError     { return New(404, message) }
func Internal(message string) *BusinessError     { return New(500, message) }
