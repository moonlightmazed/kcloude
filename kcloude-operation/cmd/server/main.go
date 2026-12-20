package main

import (
	"context"
	"fmt"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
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
		Name:      "invoices",
		Table:     "operation_invoices",
		NameField: "id",
		Search:    []string{"id", "tenant", "period", "status"},
		Filter:    []string{"status", "period", "tenant"},
		Sort:      []string{"id", "period", "due"},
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
