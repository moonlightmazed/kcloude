package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/kitex/pkg/rpcinfo"
	kitexserver "github.com/cloudwego/kitex/server"
	"golang.org/x/crypto/bcrypt"

	"kcloude/kcloude-api/kitex_gen/security/securityservice"
	"kcloude/kcloude-auth/internal/rpc"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/mq"
	"kcloude/kcloude-common/response"
)

// 安全模块：用户、角色、租户、审计日志、安全检查（HTTP 端口 9006），
// 同时通过 Kitex RPC（端口 8881）提供 Login / VerifyToken / WriteAudit。
var resources = []*crud.Resource{
	{
		Name:      "users",
		Table:     "security_users",
		NameField: "username",
		Search:    []string{"username", "name", "email", "clusters"},
		Filter:    []string{"status"},
		Sort:      []string{"username", "lastLogin", "status"},
		Hidden:    []string{"passwordHash"},
		Actions: map[string]crud.ActionFunc{
			"disable": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				a.Current["status"] = "Disabled"
				return a.Save(ctx)
			},
			"enable": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				a.Current["status"] = "Active"
				return a.Save(ctx)
			},
			"resetPassword": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				pwd, _ := a.Body["password"].(string)
				if pwd == "" {
					pwd = "KubeMan@123"
				}
				hash, err := bcrypt.GenerateFromPassword([]byte(pwd), bcrypt.DefaultCost)
				if err != nil {
					return nil, err
				}
				a.Current["passwordHash"] = string(hash)
				return a.Save(ctx)
			},
		},
		BeforeWrite: func(body map[string]any) {
			pwd, ok := body["password"].(string)
			if !ok || pwd == "" {
				delete(body, "password")
				return
			}
			hash, err := bcrypt.GenerateFromPassword([]byte(pwd), bcrypt.DefaultCost)
			if err == nil {
				body["passwordHash"] = string(hash)
			}
			delete(body, "password")
		},
	},
	{
		Name:      "roles",
		Table:     "security_roles",
		NameField: "role",
		Search:    []string{"role", "desc", "permissions"},
		Filter:    []string{"builtin"},
		Sort:      []string{"role", "users"},
		Numeric:   []string{"users"},
	},
	{
		Name:      "tenants",
		Table:     "security_tenants",
		NameField: "name",
		Search:    []string{"name", "code", "owner"},
		Filter:    []string{"status"},
		Sort:      []string{"name", "code"},
	},
	{
		Name:      "audit-logs",
		Table:     "security_audit_logs",
		NameField: "id",
		Search:    []string{"user", "action", "resource", "cluster", "detail", "result"},
		Filter:    []string{"user", "cluster", "result", "action"},
		Sort:      []string{"time", "id", "user"},
		Numeric:   []string{"id"},
	},
	{
		Name:      "checks",
		Table:     "security_checks",
		NameField: "item",
		Search:    []string{"category", "item", "target", "severity", "status", "finding"},
		Filter:    []string{"category", "severity", "status"},
		Sort:      []string{"category", "item", "severity"},
	},
}

func main() {
	if err := crud.Serve("security", "127.0.0.1:9006", resources, startRPC); err != nil {
		logger.Fatal(err)
	}
}

// scanChecks 重新扫描全部安全检查项：更新 scannedAt 并返回统计结果。
func scanChecks(ctx context.Context, conn *sql.DB) (map[string]any, error) {
	rows, err := conn.QueryContext(ctx, "SELECT id, data FROM security_checks")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type item struct {
		id   uint64
		data map[string]any
	}
	items := make([]item, 0)
	for rows.Next() {
		var id uint64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		data := map[string]any{}
		if err := json.Unmarshal(raw, &data); err != nil {
			continue
		}
		items = append(items, item{id: id, data: data})
	}
	now := time.Now().Format("2006-01-02 15:04:05")
	pass, warn, fail := 0, 0, 0
	for _, it := range items {
		it.data["scannedAt"] = now
		switch it.data["status"] {
		case "Pass":
			pass++
		case "Warn":
			warn++
		case "Fail":
			fail++
		}
		raw, _ := json.Marshal(it.data)
		if _, err := conn.ExecContext(ctx, "UPDATE security_checks SET data = ? WHERE id = ?", raw, it.id); err != nil {
			return nil, err
		}
	}
	return map[string]any{
		"total":     len(items),
		"pass":      pass,
		"warn":      warn,
		"fail":      fail,
		"scannedAt": now,
	}, nil
}

func startRPC(h *server.Hertz, _ *crud.Registry, conn *sql.DB) error {
	h.POST("/api/security/scan", func(ctx context.Context, c *app.RequestContext) {
		res, err := scanChecks(ctx, conn)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "安全扫描失败")
			logger.Printf("[security] scan: %v", err)
			return
		}
		response.OK(c, res)
	})
	addr := config.Get("SECURITY_RPC_LISTEN", "127.0.0.1:8881")
	tcpAddr, err := net.ResolveTCPAddr("tcp", addr)
	if err != nil {
		return err
	}
	producer := mq.New(config.GetList("KAFKA_BROKERS"), config.Get("KAFKA_AUDIT_TOPIC", "kcloudde.audit"))
	handler := &rpc.Handler{
		DB:       conn,
		Secret:   config.JWTSecret(),
		Producer: producer,
	}
	svr := securityservice.NewServer(
		handler,
		kitexserver.WithServiceAddr(tcpAddr),
		kitexserver.WithServerBasicInfo(&rpcinfo.EndpointBasicInfo{ServiceName: "SecurityService"}),
	)
	go func() {
		logger.Printf("[security] Kitex RPC 启动: %s", addr)
		if err := svr.Run(); err != nil {
			logger.Printf("[security] Kitex RPC 退出: %v", err)
		}
	}()
	return nil
}
