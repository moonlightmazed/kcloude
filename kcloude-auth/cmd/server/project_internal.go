package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-auth/internal/rbac"
	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeutil "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/response"
)

func projectInternalView(ctx context.Context, conn *sql.DB, projectID uint64) (map[string]any, []string, error) {
	project, err := rbac.ProjectByID(ctx, conn, projectID)
	if err != nil {
		return nil, nil, err
	}
	records, err := projectNamespaceRecords(ctx, conn, projectID)
	if err != nil {
		return nil, nil, err
	}
	namespaces := make([]string, 0, len(records))
	for _, record := range records {
		if name := crud.TextField(record, "namespace"); name != "" {
			namespaces = append(namespaces, name)
		}
	}
	sort.Strings(namespaces)
	code := crud.TextField(project, "code")
	name := crud.TextField(project, "name")
	if name == "" {
		name = code
	}
	displayName := crud.TextField(project, "displayName")
	if displayName == "" {
		displayName = name
	}
	view := map[string]any{
		"id":          projectID,
		"name":        name,
		"code":        code,
		"cluster":     crud.TextField(project, "cluster"),
		"displayName": displayName,
		"conditions":  normalizeProjectConditions(project["conditions"]),
		"namespaces":  namespaces,
	}
	return view, namespaces, nil
}

func insertProjectInternalAudit(ctx context.Context, conn *sql.DB, actor, action, cluster, detail, result string) {
	now := time.Now()
	name := fmt.Sprintf("audit-%d", now.UnixNano())
	entry := map[string]any{
		"id": name, "actor": actor, "user": actor, "action": action, "resource": "projects",
		"cluster": cluster, "detail": detail, "result": result,
		"time": now.Format("2006-01-02 15:04:05"),
	}
	raw, _ := json.Marshal(entry)
	if _, err := conn.ExecContext(ctx, "INSERT INTO `security_audit_logs` (name, data) VALUES (?, ?)", name, raw); err != nil {
		logger.Printf("[auth] 写入 Project 内部接口审计失败: %v", err)
		return
	}
	cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0).Bump(ctx, "kcloudde:crud:security_audit_logs:ver")
}

func insertSystemAccountAudit(ctx context.Context, conn *sql.DB, actor, action, cluster, detail, result string) {
	now := time.Now()
	name := fmt.Sprintf("audit-%d", now.UnixNano())
	entry := map[string]any{
		"id": name, "actor": actor, "user": actor, "action": action, "resource": "systemaccount",
		"cluster": cluster, "detail": detail, "result": result,
		"time": now.Format("2006-01-02 15:04:05"),
	}
	raw, _ := json.Marshal(entry)
	if _, err := conn.ExecContext(ctx, "INSERT INTO `security_audit_logs` (name, data) VALUES (?, ?)", name, raw); err != nil {
		logger.Printf("[auth] 写入系统账号审计失败: %v", err)
		return
	}
	cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0).Bump(ctx, "kcloudde:crud:security_audit_logs:ver")
}

func registerProjectInternalRoutes(h *server.Hertz, conn *sql.DB) {
	h.GET("/internal/projects/:id", func(ctx context.Context, c *app.RequestContext) {
		id, ok := parseProjectInternalID(c)
		if !ok {
			response.Fail(c, http.StatusBadRequest, "无效的 Project ID")
			return
		}
		view, _, err := projectInternalView(ctx, conn, id)
		if errors.Is(err, sql.ErrNoRows) {
			response.Fail(c, http.StatusNotFound, "Project 不存在")
			return
		}
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取 Project 失败")
			return
		}
		response.OK(c, view)
	})
	h.GET("/internal/projects/:id/namespaces", func(ctx context.Context, c *app.RequestContext) {
		id, ok := parseProjectInternalID(c)
		if !ok {
			response.Fail(c, http.StatusBadRequest, "无效的 Project ID")
			return
		}
		view, namespaces, err := projectInternalView(ctx, conn, id)
		if errors.Is(err, sql.ErrNoRows) {
			response.Fail(c, http.StatusNotFound, "Project 不存在")
			return
		}
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取 Project 失败")
			return
		}
		response.OK(c, map[string]any{"cluster": view["cluster"], "namespaces": namespaces})
	})
	h.POST("/internal/projects/:id/namespaces/bind", func(ctx context.Context, c *app.RequestContext) {
		id, ok := parseProjectInternalID(c)
		if !ok {
			response.Fail(c, http.StatusBadRequest, "无效的 Project ID")
			return
		}
		body, err := decodeJSONBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		cluster := strings.TrimSpace(crud.TextField(body, "cluster"))
		namespace := strings.TrimSpace(crud.TextField(body, "namespace"))
		actor := strings.TrimSpace(crud.TextField(body, "actor"))
		if cluster == "" || namespace == "" || actor == "" {
			response.Fail(c, http.StatusBadRequest, "cluster、namespace、actor 不能为空")
			return
		}
		if err := validateNamespaceName(namespace); err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		project, err := rbac.ProjectByID(ctx, conn, id)
		if errors.Is(err, sql.ErrNoRows) {
			response.Fail(c, http.StatusNotFound, "Project 不存在")
			return
		}
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取 Project 失败")
			return
		}
		projectCluster := crud.TextField(project, "cluster")
		if projectCluster != cluster {
			response.Fail(c, http.StatusBadRequest, fmt.Sprintf("Project 属于集群 %s，与请求集群 %s 不一致", projectCluster, cluster))
			return
		}
		decision, err := rbac.Authorize(ctx, conn, rbac.AuthorizeRequest{
			Actor: actor, Method: http.MethodPost, Path: "/api/workload/helm-operations",
			Cluster: cluster, Namespace: namespace, ProjectID: id,
		})
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "权限评估失败")
			return
		}
		if !decision.Allowed {
			reason := strings.TrimSpace(decision.Reason)
			if reason == "" {
				reason = "当前用户无权在该 Project 命名空间安装 Helm 应用"
			}
			response.Fail(c, http.StatusForbidden, reason)
			return
		}
		clients, err := kubeutil.ClientsForCluster(ctx, cluster)
		if err != nil {
			response.Fail(c, http.StatusBadGateway, "连接集群失败: "+err.Error())
			return
		}
		if _, err := clients.Kube.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{}); err != nil {
			if apierrors.IsNotFound(err) {
				response.Fail(c, http.StatusNotFound, fmt.Sprintf("命名空间 %s 不存在", namespace))
				return
			}
			response.Fail(c, http.StatusBadGateway, "读取命名空间失败: "+err.Error())
			return
		}
		existing, existingErr := namespaceBindingByCluster(ctx, conn, cluster, namespace)
		if existingErr == nil && existing != nil {
			if uint64ValueAny(existing["projectId"]) != id {
				response.Fail(c, http.StatusBadRequest, fmt.Sprintf("命名空间 %s 已属于其他 Project", namespace))
				return
			}
		} else if existingErr != nil && !errors.Is(existingErr, sql.ErrNoRows) {
			response.Fail(c, http.StatusInternalServerError, "读取命名空间绑定失败")
			return
		}
		if err := assignExistingProjectNamespace(ctx, cluster, namespace, project, false); err != nil {
			status := http.StatusBadGateway
			if strings.Contains(err.Error(), "已归属") {
				status = http.StatusBadRequest
			}
			response.Fail(c, status, err.Error())
			return
		}
		if existing == nil {
			now := crud.Now()
			record := map[string]any{
				"cluster": cluster, "namespace": namespace, "projectId": id,
				"projectCode": crud.TextField(project, "code"), "status": "Active",
				"createdAt": now, "updatedAt": now,
			}
			raw, _ := json.Marshal(record)
			if _, err := conn.ExecContext(ctx, "INSERT INTO `security_project_namespaces` (name, data) VALUES (?, ?)", namespace, raw); err != nil {
				response.Fail(c, http.StatusInternalServerError, "写入命名空间绑定失败: "+err.Error())
				return
			}
			cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0).Bump(ctx, "kcloudde:crud:security_project_namespaces:ver")
		}
		if err := syncProjectRoleBindingsForNamespace(ctx, conn, id, namespace); err != nil {
			response.Fail(c, http.StatusInternalServerError, "同步 Project RBAC 失败: "+err.Error())
			return
		}
		if err := reconcileProjectQuotasForNamespace(ctx, conn, id, cluster, namespace); err != nil {
			response.Fail(c, http.StatusInternalServerError, "同步 Project 配额失败: "+err.Error())
			return
		}
		if policyErr := ensureProjectNetworkPolicy(ctx, cluster, namespace, project); policyErr != nil {
			logger.Printf("[auth] 同步 Project %d/%s 默认 NetworkPolicy 失败: %v", id, namespace, policyErr)
		}
		if err := refreshProjectQuotaUsed(ctx, conn, id); err != nil {
			logger.Printf("[auth] 刷新 Project %d 配额用量失败: %v", id, err)
		}
		view, namespaces, err := projectInternalView(ctx, conn, id)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取 Project 失败")
			return
		}
		insertProjectInternalAudit(ctx, conn, actor, "project.namespace.bind", cluster, fmt.Sprintf("project=%d namespace=%s", id, namespace), "成功")
		response.OK(c, map[string]any{
			"project": view, "conditions": view["conditions"], "namespaces": namespaces,
		})
	})
}

func parseProjectInternalID(c *app.RequestContext) (uint64, bool) {
	raw := strings.TrimSpace(string(c.Param("id")))
	if raw == "" {
		return 0, false
	}
	var id uint64
	if _, err := fmt.Sscan(raw, &id); err != nil || id == 0 {
		return 0, false
	}
	return id, true
}
