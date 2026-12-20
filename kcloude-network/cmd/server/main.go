package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

func valueString(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// 网络模块：Service、Ingress、NetworkPolicy。默认端口 9003。
var resources = []*crud.Resource{
	{
		Name:          "services",
		Table:         "network_services",
		NameField:     "name",
		Search:        []string{"name", "namespace", "cluster", "type", "clusterIP", "selector"},
		Filter:        []string{"namespace", "cluster", "type"},
		Sort:          []string{"name", "namespace", "cluster"},
		ClusterScoped: true,
		BeforeCreate:  serviceBeforeCreate,
		BeforeUpdate:  serviceBeforeUpdate,
		BeforeDelete:  serviceBeforeDelete,
	},
	{
		Name:          "ingresses",
		Table:         "network_ingresses",
		NameField:     "name",
		Search:        []string{"name", "namespace", "cluster", "hosts", "class", "backend"},
		Filter:        []string{"namespace", "cluster", "class"},
		Sort:          []string{"name", "namespace", "cluster"},
		ClusterScoped: true,
		BeforeCreate:  ingressBeforeCreate,
		BeforeUpdate:  ingressBeforeUpdate,
		BeforeDelete:  ingressBeforeDelete,
		Actions: map[string]crud.ActionFunc{
			"tls": ingressTLSAction,
		},
	},
	{
		Name:          "policies",
		Table:         "network_policies",
		NameField:     "name",
		Search:        []string{"name", "namespace", "cluster", "podSelector", "policyTypes"},
		Filter:        []string{"namespace", "cluster"},
		Sort:          []string{"name", "namespace", "cluster"},
		ClusterScoped: true,
		BeforeCreate:  policyBeforeCreate,
		BeforeUpdate:  policyBeforeUpdate,
		BeforeDelete:  policyBeforeDelete,
	},
}

func start(h *server.Hertz, _ *crud.Registry, conn *sql.DB) error {
	h.GET("/api/network/controllers", func(ctx context.Context, c *app.RequestContext) {
		cluster := strings.TrimSpace(string(c.Query("cluster")))
		allowed, restricted := middleware.ClusterScopeFromRequest(c)
		if restricted && (cluster == "" || !allowed[cluster]) {
			response.Fail(c, http.StatusForbidden, "当前账号无权访问该集群控制器")
			return
		}
		rows, err := conn.QueryContext(ctx, "SELECT data FROM `network_ingresses`")
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取 Ingress 失败")
			logger.Printf("[network] controllers: %v", err)
			return
		}
		defer rows.Close()
		type controller struct {
			Name      string   `json:"name"`
			Ingresses int      `json:"ingresses"`
			Clusters  []string `json:"clusters"`
			Addresses []string `json:"addresses"`
		}
		byClass := map[string]*controller{}
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				continue
			}
			data := map[string]any{}
			if err := json.Unmarshal(raw, &data); err != nil {
				continue
			}
			if cluster != "" && valueString(data["cluster"]) != cluster {
				continue
			}
			class := valueString(data["class"])
			if class == "" {
				class = "未指定"
			}
			ctrl := byClass[class]
			if ctrl == nil {
				ctrl = &controller{Name: class}
				byClass[class] = ctrl
			}
			ctrl.Ingresses++
			seen := func(list []string, v string) bool {
				for _, item := range list {
					if item == v {
						return true
					}
				}
				return false
			}
			if cluster := valueString(data["cluster"]); cluster != "" && !seen(ctrl.Clusters, cluster) {
				ctrl.Clusters = append(ctrl.Clusters, cluster)
			}
			if addr := valueString(data["addresses"]); addr != "" && !seen(ctrl.Addresses, addr) {
				ctrl.Addresses = append(ctrl.Addresses, addr)
			}
		}
		out := make([]*controller, 0, len(byClass))
		for _, ctrl := range byClass {
			sort.Strings(ctrl.Clusters)
			sort.Strings(ctrl.Addresses)
			out = append(out, ctrl)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		response.OK(c, out)
	})
	return nil
}

func main() {
	if err := crud.Serve("network", "127.0.0.1:9003", resources, start); err != nil {
		logger.Fatal(err)
	}
}
