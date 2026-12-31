package main

import (
	"context"
	"regexp"
	"testing"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/middleware"
)

func resourceByName(t *testing.T, name string) *crud.Resource {
	t.Helper()
	for _, r := range resources {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("未找到 %s 资源定义", name)
	return nil
}

// 工单与账单的唯一键都是编号本身，而创建表单不传编号：
// 编号必须由服务端生成且互不相同，否则第二条记录会因唯一键都是空串而创建失败。
func TestTicketBeforeCreateGeneratesUniqueID(t *testing.T) {
	r := resourceByName(t, "tickets")
	ctx := middleware.WithIdentity(context.Background(), "alice", nil)
	pattern := regexp.MustCompile(`^TK-[0-9]{8}-[0-9]{6}-[0-9a-f]{8}$`)

	ids := map[string]bool{}
	for i := 0; i < 50; i++ {
		body := map[string]any{"title": "申请扩容", "tenant": "team-a", "status": "已解决", "reporter": "伪造者", "closedAt": "2026-01-01 00:00:00"}
		if err := r.BeforeCreate(ctx, body); err != nil {
			t.Fatalf("BeforeCreate 返回错误: %v", err)
		}
		id, _ := body["id"].(string)
		if !pattern.MatchString(id) {
			t.Fatalf("生成的工单号 %q 不符合 TK-日期-时间-随机后缀 的格式", id)
		}
		if ids[id] {
			t.Fatalf("工单号 %q 重复生成", id)
		}
		ids[id] = true
		// 状态、提出人由服务端决定，不能由请求体伪造；已解决的工单不应带关闭时间。
		if body["status"] != "待处理" || body["reporter"] != "alice" {
			t.Fatalf("状态与提出人应由服务端填写，得到 status=%v reporter=%v", body["status"], body["reporter"])
		}
		if _, has := body["closedAt"]; has {
			t.Fatal("新建工单不应带关闭时间")
		}
		if crud.TextField(body, "created") == "" {
			t.Fatal("新建工单应记录创建时间")
		}
	}

	for _, bad := range []map[string]any{{"tenant": "team-a"}, {"title": "有标题"}, {}} {
		if err := r.BeforeCreate(ctx, bad); err == nil {
			t.Errorf("缺少标题或租户时应拒绝创建: %v", bad)
		}
	}
}

func TestInvoiceBeforeCreateGeneratesUniqueID(t *testing.T) {
	r := resourceByName(t, "invoices")
	ctx := context.Background()
	pattern := regexp.MustCompile(`^INV-[0-9]{8}-[0-9]{6}-[0-9a-f]{8}$`)

	ids := map[string]bool{}
	for i := 0; i < 50; i++ {
		body := map[string]any{"tenant": "team-a", "period": "2026-12", "amount": "¥ 1,200.00", "invoiceStatus": "已申请"}
		if err := r.BeforeCreate(ctx, body); err != nil {
			t.Fatalf("BeforeCreate 返回错误: %v", err)
		}
		id, _ := body["id"].(string)
		if !pattern.MatchString(id) {
			t.Fatalf("生成的账单号 %q 不符合 INV-日期-时间-随机后缀 的格式", id)
		}
		if ids[id] {
			t.Fatalf("账单号 %q 重复生成", id)
		}
		ids[id] = true
		if body["status"] != "待支付" {
			t.Fatalf("未指定状态时应为待支付，得到 %v", body["status"])
		}
		if _, has := body["invoiceStatus"]; has {
			t.Fatal("新建账单不应带入开票申请状态")
		}
	}

	custom := map[string]any{"id": "INV-2026-001", "tenant": "team-a", "period": "2026-12"}
	if err := r.BeforeCreate(ctx, custom); err != nil {
		t.Fatalf("BeforeCreate 返回错误: %v", err)
	}
	if crud.TextField(custom, "id") != "INV-2026-001" {
		t.Fatalf("用户自带的账单号应保留，得到 %q", custom["id"])
	}

	for _, bad := range []map[string]any{{"tenant": "team-a"}, {"period": "2026-12"}, {}} {
		if err := r.BeforeCreate(ctx, bad); err == nil {
			t.Errorf("缺少租户或账期时应拒绝创建: %v", bad)
		}
	}
}
