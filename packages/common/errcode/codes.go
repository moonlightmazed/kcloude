// Package errcode 定义统一的业务错误码，数值与 HTTP 状态码保持一致。
package errcode

const (
	OK                 = 0
	BadRequest         = 400
	Unauthorized       = 401
	Forbidden          = 403
	NotFound           = 404
	InternalError      = 500
	ServiceUnavailable = 503
)
