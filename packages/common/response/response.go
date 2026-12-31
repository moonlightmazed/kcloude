package response

import (
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/errcode"
)

type Envelope struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// ListEnvelope 的 data 固定为数组，total/page/pageSize 放顶层，直接对接前端 DataTablePage。
type ListEnvelope struct {
	Code     int              `json:"code"`
	Message  string           `json:"message"`
	Data     []map[string]any `json:"data"`
	Total    int64            `json:"total"`
	Page     int              `json:"page"`
	PageSize int              `json:"pageSize"`
	Fallback string           `json:"fallback,omitempty"`
}

func OK(c *app.RequestContext, data any) {
	c.JSON(http.StatusOK, Envelope{Code: errcode.OK, Message: "ok", Data: data})
}

func Created(c *app.RequestContext, data any) {
	c.JSON(http.StatusCreated, Envelope{Code: errcode.OK, Message: "ok", Data: data})
}

func List(c *app.RequestContext, rows []map[string]any, total int64, page, pageSize int) {
	ListWithFallback(c, rows, total, page, pageSize, "")
}

// ListWithFallback 在分页响应中标记外置检索失败后的存储回退（例如 ES -> MySQL）。
func ListWithFallback(c *app.RequestContext, rows []map[string]any, total int64, page, pageSize int, fallback string) {
	if rows == nil {
		rows = []map[string]any{}
	}
	c.JSON(http.StatusOK, ListEnvelope{
		Code: errcode.OK, Message: "ok", Data: rows, Total: total, Page: page, PageSize: pageSize,
		Fallback: strings.TrimSpace(fallback),
	})
}

func Fail(c *app.RequestContext, status int, msg string) {
	c.JSON(status, Envelope{Code: status, Message: msg})
}
