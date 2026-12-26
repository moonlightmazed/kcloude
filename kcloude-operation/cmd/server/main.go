package main

import (
	"context"
	"fmt"
	"strings"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
)

// 运营模块：成本分摊、账单与发票、工单。默认端口 9010。
var resources = []*crud.Resource{
	{
		Name:          "cost-rows",
		Table:         "operation_cost_rows",
		NameField:     "tenant",
		Search:        []string{"tenant", "cluster"},
		Filter:        []string{"cluster", "tenant"},
		Sort:          []string{"tenant", "budget"},
		ClusterScoped: true,
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			if budget, ok := body["budget"]; ok {
				var amount float64
				if _, err := fmt.Sscanf(fmt.Sprint(budget), "%f", &amount); err != nil || amount < 0 {
					return fmt.Errorf("预算必须是非负金额")
				}
			}
			return nil
		},
		Numeric: []string{"budget"},
	},
	{
		Name:         "invoices",
		Table:        "operation_invoices",
		NameField:    "id",
		Search:       []string{"id", "tenant", "period", "status"},
		Filter:       []string{"status", "period", "tenant"},
		Sort:         []string{"id", "period", "due"},
		DefaultSort:  "id",
		DefaultOrder: "descend",
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			if crud.TextField(body, "tenant") == "" || crud.TextField(body, "period") == "" {
				return fmt.Errorf("租户与账期不能为空")
			}
			// 账单编号由服务端生成：唯一键建立在编号上，而创建表单不要求填写。
			if crud.TextField(body, "id") == "" {
				body["id"] = crud.GenerateID("INV")
			}
			if crud.TextField(body, "status") == "" {
				body["status"] = "待支付"
			}
			body["createdAt"] = crud.Now()
			delete(body, "invoiceStatus")
			delete(body, "invoiceAppliedAt")
			return nil
		},
		Actions: map[string]crud.ActionFunc{
			"applyInvoice": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				a.Current["invoiceStatus"] = "已申请"
				a.Current["invoiceAppliedAt"] = crud.Now()
				return a.Save(ctx)
			},
		},
	},
	{
		Name:      "tickets",
		Table:     "operation_tickets",
		NameField: "id",
		Search:    []string{"id", "title", "tenant", "assignee", "priority"},
		Filter:    []string{"status", "priority", "tenant"},
		Sort:      []string{"id", "created", "priority"},
		// 工单按创建时间倒序，创建时间与提出人由服务端填写。
		DefaultSort:  "created",
		DefaultOrder: "descend",
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			if crud.TextField(body, "title") == "" {
				return fmt.Errorf("工单标题不能为空")
			}
			if crud.TextField(body, "tenant") == "" {
				return fmt.Errorf("所属租户不能为空")
			}
			// 工单号由服务端生成：唯一键建立在编号上，而创建表单不要求填写，
			// 缺失时所有工单的编号都是空串，第二张工单就会撞唯一键。
			if crud.TextField(body, "id") == "" {
				body["id"] = crud.GenerateID("TK")
			}
			body["created"] = crud.Now()
			body["status"] = "待处理"
			body["reporter"] = strings.TrimSpace(middleware.ActorFromContext(ctx))
			delete(body, "closedAt")
			return nil
		},
		Actions: map[string]crud.ActionFunc{
			"close": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				a.Current["status"] = "已解决"
				a.Current["closedAt"] = crud.Now()
				return a.Save(ctx)
			},
		},
	},
}

func main() {
	if err := crud.Serve("operation", "127.0.0.1:9010", resources, start); err != nil {
		logger.Fatal(err)
	}
}
