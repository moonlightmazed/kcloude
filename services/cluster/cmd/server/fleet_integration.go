package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

const (
	fleetDefaultWorkspaceSetting = "fleet-default-workspace-name"
	fleetWorkspaceFeatureSetting = "provisioningv2-fleet-workspace-back-population"
	fleetWorkspaceAnnotation     = "provisioning.cattle.io/fleet-workspace-name"
)

var fleetRegistrationMu sync.Mutex

type fleetInternalError struct {
	status  int
	message string
}

func (e *fleetInternalError) Error() string { return e.message }

func fleetInternalStatus(err error) int {
	if typed, ok := err.(*fleetInternalError); ok {
		return typed.status
	}
	return 0
}

func systemSettingValue(ctx context.Context, key string) (string, bool) {
	var out struct {
		Value any `json:"value"`
	}
	if err := callSystemInternal(ctx, http.MethodGet, "/internal/settings?key="+url.QueryEscape(key), nil, &out); err != nil {
		return "", false
	}
	if out.Value == nil {
		return "", false
	}
	return strings.TrimSpace(fmt.Sprint(out.Value)), true
}

func fleetDefaultWorkspace(ctx context.Context) string {
	if value, ok := systemSettingValue(ctx, fleetDefaultWorkspaceSetting); ok && value != "" && value != "<nil>" {
		return value
	}
	return "fleet-default"
}

func fleetWorkspaceFeatureEnabled(ctx context.Context) bool {
	value, ok := systemSettingValue(ctx, fleetWorkspaceFeatureSetting)
	return ok && strings.EqualFold(value, "true")
}

func callFleetInternal(ctx context.Context, method, path string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	target := strings.TrimRight(config.Get("SVC_FLEET", "http://127.0.0.1:9012"), "/") + path
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("Fleet 服务不可用: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var envelope struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return &fleetInternalError{status: resp.StatusCode, message: "解析 Fleet 服务响应失败"}
	}
	if resp.StatusCode >= 300 || envelope.Code != 0 {
		message := strings.TrimSpace(envelope.Message)
		if message == "" {
			message = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return &fleetInternalError{status: resp.StatusCode, message: message}
	}
	if out != nil && len(envelope.Data) > 0 {
		if err := json.Unmarshal(envelope.Data, out); err != nil {
			return fmt.Errorf("解析 Fleet 服务数据失败: %w", err)
		}
	}
	return nil
}

func loadClusterRecordByName(ctx context.Context, conn *sql.DB, name string) (uint64, map[string]any, error) {
	var id uint64
	var raw []byte
	if err := conn.QueryRowContext(ctx, "SELECT id, data FROM `cluster_clusters` WHERE name = ? ORDER BY id LIMIT 1", name).Scan(&id, &raw); err != nil {
		return 0, nil, err
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return 0, nil, err
	}
	data["_id"] = id
	return id, data, nil
}

func updateClusterRecordByName(ctx context.Context, conn *sql.DB, name string, mutate func(map[string]any)) (map[string]any, error) {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var id uint64
	var raw []byte
	if err := tx.QueryRowContext(ctx,
		"SELECT id, data FROM `cluster_clusters` WHERE name = ? ORDER BY id LIMIT 1 FOR UPDATE", name,
	).Scan(&id, &raw); err != nil {
		return nil, err
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	mutate(data)
	delete(data, "_id")
	updated, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE `cluster_clusters` SET data = ? WHERE id = ?", updated, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	data["_id"] = id
	return data, nil
}

func auditClusterFleet(actor, action, cluster, detail, result string) {
	go func() {
		payload, _ := json.Marshal(map[string]any{
			"actor": actor, "action": action, "resource": "clusters", "cluster": cluster,
			"detail": detail, "result": result,
		})
		target := strings.TrimRight(config.Get("SVC_SECURITY", "http://127.0.0.1:9006"), "/") + "/internal/audit"
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(payload))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
		resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
		if err != nil {
			logger.Printf("[cluster] 写入 Fleet 审计失败: %v", err)
			return
		}
		_ = resp.Body.Close()
	}()
}

func ensureFleetRegistration(ctx context.Context, conn *sql.DB, clusterName string) {
	clusterName = strings.TrimSpace(clusterName)
	if clusterName == "" {
		return
	}
	fleetRegistrationMu.Lock()
	defer fleetRegistrationMu.Unlock()
	_, cluster, err := loadClusterRecordByName(ctx, conn, clusterName)
	if err != nil {
		return
	}
	workspace := strings.TrimSpace(targetName(cluster["fleetWorkspaceName"]))
	if workspace == "" {
		workspace = fleetDefaultWorkspace(ctx)
	}
	if strings.TrimSpace(targetName(cluster["fleetRegistrationStatus"])) != "Registered" {
		if _, updateErr := updateClusterRecordByName(ctx, conn, clusterName, func(record map[string]any) {
			record["fleetRegistrationStatus"] = "Pending"
			record["fleetRegistrationError"] = ""
			record["updatedAt"] = crud.Now()
		}); updateErr != nil {
			logger.Printf("[cluster] 标记集群 %s Fleet 注册为 Pending 失败: %v", clusterName, updateErr)
		}
	}
	var result map[string]any
	err = callFleetInternal(ctx, http.MethodPost, "/internal/fleet/register-cluster", map[string]any{
		"cluster": clusterName, "workspace": workspace,
	}, &result)
	if err != nil {
		status := fleetInternalStatus(err)
		nextStatus := "Pending"
		if status == http.StatusConflict || status == http.StatusBadRequest {
			nextStatus = "Failed"
		}
		if _, updateErr := updateClusterRecordByName(ctx, conn, clusterName, func(record map[string]any) {
			record["fleetRegistrationStatus"] = nextStatus
			record["fleetRegistrationError"] = err.Error()
			record["updatedAt"] = crud.Now()
		}); updateErr != nil {
			logger.Printf("[cluster] 更新集群 %s Fleet 注册失败状态失败: %v", clusterName, updateErr)
		}
		auditClusterFleet("system", "fleet.register", clusterName, "workspace="+workspace, "失败: "+err.Error())
		return
	}
	registeredWorkspace := mapStringValue(result, "workspace", workspace)
	fleetClusterName := mapStringValue(result, "fleetClusterName", "")
	var updateErr error
	for attempt := 0; attempt < 3; attempt++ {
		_, updateErr = updateClusterRecordByName(ctx, conn, clusterName, func(record map[string]any) {
			record["fleetWorkspaceName"] = registeredWorkspace
			record["fleetRegistrationStatus"] = "Registered"
			record["fleetRegistrationError"] = ""
			record["fleetRegisteredAt"] = crud.Now()
			if fleetClusterName != "" {
				record["fleetClusterName"] = fleetClusterName
			}
			record["updatedAt"] = crud.Now()
		})
		if updateErr == nil {
			break
		}
		time.Sleep(time.Duration(attempt+1) * 200 * time.Millisecond)
	}
	if updateErr != nil {
		logger.Printf("[cluster] 更新集群 %s Fleet 注册状态失败: %v", clusterName, updateErr)
	}
	auditClusterFleet("system", "fleet.register", clusterName, "workspace="+registeredWorkspace, "成功")
}

func mapStringValue(values map[string]any, key, fallback string) string {
	if values == nil {
		return fallback
	}
	if value, ok := values[key]; ok && value != nil {
		text := strings.TrimSpace(fmt.Sprint(value))
		if text != "" && text != "<nil>" {
			return text
		}
	}
	return fallback
}

func retryPendingFleetRegistrations(ctx context.Context, conn *sql.DB) {
	rows, err := conn.QueryContext(ctx,
		"SELECT name FROM `cluster_clusters` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.fleetRegistrationStatus')) = 'Pending' OR (COALESCE(JSON_UNQUOTE(JSON_EXTRACT(data, '$.fleetRegistrationStatus')), '') = '' AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.agentStatus')) = 'Connected') ORDER BY id")
	if err != nil {
		return
	}
	names := make([]string, 0)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err == nil && strings.TrimSpace(name) != "" {
			names = append(names, name)
		}
	}
	_ = rows.Close()
	for _, name := range names {
		if ctx.Err() != nil {
			return
		}
		ensureFleetRegistration(ctx, conn, name)
	}
}

func startFleetRegistrationRetryLoop(conn *sql.DB) {
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			retryPendingFleetRegistrations(ctx, conn)
			cancel()
		}
	}()
}

func clusterFleetMetadataHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		name := strings.TrimSpace(string(c.Param("name")))
		if name == "" {
			response.Fail(c, http.StatusBadRequest, "缺少集群名称")
			return
		}
		_, cluster, err := loadClusterRecordByName(ctx, conn, name)
		if err == sql.ErrNoRows {
			response.Fail(c, http.StatusNotFound, "集群不存在")
			return
		}
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取集群失败")
			return
		}
		annotations, _ := cluster["annotations"].(map[string]any)
		if annotations == nil {
			annotations = map[string]any{}
		}
		response.OK(c, map[string]any{
			"name":                    name,
			"clusterId":               targetName(cluster["clusterId"]),
			"importMode":              targetName(cluster["importMode"]),
			"apiServer":               targetName(cluster["apiServer"]),
			"caData":                  targetName(cluster["caData"]),
			"owner":                   targetName(cluster["owner"]),
			"fleetWorkspaceName":      targetName(cluster["fleetWorkspaceName"]),
			"fleetRegistrationStatus": targetName(cluster["fleetRegistrationStatus"]),
			"fleetRegistrationError":  targetName(cluster["fleetRegistrationError"]),
			"fleetClusterName":        targetName(cluster["fleetClusterName"]),
			"defaultPodSecurityAdmissionConfigurationTemplateName": targetName(cluster["defaultPodSecurityAdmissionConfigurationTemplateName"]),
			"enableNetworkPolicy": cluster["enableNetworkPolicy"],
			"annotations":         annotations,
			"status":            targetName(cluster["status"]),
			"agentStatus":       targetName(cluster["agentStatus"]),
			"kubernetesVersion": targetName(cluster["kubernetesVersion"]),
			"nodes":             cluster["nodes"],
			"readyNodes":        cluster["readyNodes"],
			"conditions":        cluster["conditions"],
			"paused":            cluster["paused"],
		})
	}
}

func clusterFleetRegistrationUpdateHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		name := strings.TrimSpace(string(c.Param("name")))
		body := map[string]any{}
		if raw, err := c.Body(); err == nil && len(raw) > 0 {
			if json.Unmarshal(raw, &body) != nil || body == nil {
				response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
				return
			}
		}
		status := strings.TrimSpace(mapStringValue(body, "status", ""))
		switch status {
		case "Pending", "Registered", "Failed":
		default:
			response.Fail(c, http.StatusBadRequest, "无效的 fleetRegistrationStatus")
			return
		}
		updated, err := updateClusterRecordByName(ctx, conn, name, func(record map[string]any) {
			if workspace := strings.TrimSpace(mapStringValue(body, "workspace", "")); workspace != "" {
				record["fleetWorkspaceName"] = workspace
			}
			record["fleetRegistrationStatus"] = status
			record["fleetRegistrationError"] = strings.TrimSpace(mapStringValue(body, "error", ""))
			if fleetClusterName := strings.TrimSpace(mapStringValue(body, "fleetClusterName", "")); fleetClusterName != "" {
				record["fleetClusterName"] = fleetClusterName
			}
			if status == "Registered" {
				record["fleetRegisteredAt"] = crud.Now()
			}
			record["updatedAt"] = crud.Now()
		})
		if err == sql.ErrNoRows {
			response.Fail(c, http.StatusNotFound, "集群不存在")
			return
		}
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "更新集群 Fleet 注册状态失败")
			return
		}
		response.OK(c, map[string]any{
			"name":                    name,
			"fleetWorkspaceName":      targetName(updated["fleetWorkspaceName"]),
			"fleetRegistrationStatus": targetName(updated["fleetRegistrationStatus"]),
			"fleetRegistrationError":  targetName(updated["fleetRegistrationError"]),
			"fleetClusterName":        targetName(updated["fleetClusterName"]),
		})
	}
}

func authorizeClusterOwner(ctx context.Context, cluster string) error {
	identity := middleware.IdentityFromContext(ctx)
	if identity == nil || strings.TrimSpace(identity.Actor) == "" {
		return fmt.Errorf("缺少调用者身份")
	}
	payload, _ := json.Marshal(map[string]any{
		"actor": identity.Actor, "method": http.MethodPost,
		"path": "/api/cluster/clusters/1/fleetWorkspace", "cluster": cluster,
	})
	target := strings.TrimRight(config.Get("SVC_SECURITY", "http://127.0.0.1:9006"), "/") + "/internal/rbac/authorize"
	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("权限服务不可用: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	var parsed struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Allowed bool   `json:"allowed"`
			Reason  string `json:"reason"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || resp.StatusCode >= 300 || parsed.Code != 0 {
		return fmt.Errorf("权限评估失败")
	}
	if !parsed.Data.Allowed {
		reason := parsed.Data.Reason
		if reason == "" {
			reason = "只有 cluster-owner 可以修改集群 Fleet Workspace"
		}
		return fmt.Errorf("%s", reason)
	}
	return nil
}

func clusterFleetWorkspaceAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	clusterName := targetName(a.Current["name"])
	workspace := strings.TrimSpace(mapStringValue(a.Body, "workspace", ""))
	if workspace == "" {
		return nil, fmt.Errorf("缺少 workspace")
	}
	if !fleetWorkspaceFeatureEnabled(ctx) {
		return nil, fmt.Errorf("Feature %s 未开启，不能修改集群 Fleet Workspace", fleetWorkspaceFeatureSetting)
	}
	if err := authorizeClusterOwner(ctx, clusterName); err != nil {
		return nil, err
	}
	fromWorkspace := strings.TrimSpace(targetName(a.Current["fleetWorkspaceName"]))
	if fromWorkspace == "" {
		fromWorkspace = fleetDefaultWorkspace(ctx)
	}
	status := strings.TrimSpace(targetName(a.Current["fleetRegistrationStatus"]))
	if status == "Registered" {
		var result map[string]any
		err := callFleetInternal(ctx, http.MethodPost, "/internal/fleet/move-cluster", map[string]any{
			"cluster": clusterName, "fromWorkspace": fromWorkspace, "toWorkspace": workspace,
		}, &result)
		if err != nil && fleetInternalStatus(err) != http.StatusPreconditionFailed {
			auditClusterFleet(middleware.ActorFromContext(ctx), "fleet.workspace", clusterName, fromWorkspace+" -> "+workspace, "失败: "+err.Error())
			return nil, err
		}
	}
	annotations, _ := a.Current["annotations"].(map[string]any)
	if annotations == nil {
		annotations = map[string]any{}
	}
	if _, exists := annotations[fleetWorkspaceAnnotation]; exists {
		annotations[fleetWorkspaceAnnotation] = workspace
		a.Current["annotations"] = annotations
	}
	a.Current["fleetWorkspaceName"] = workspace
	a.Current["updatedAt"] = crud.Now()
	saved, err := a.Save(ctx)
	if err != nil {
		return nil, err
	}
	auditClusterFleet(middleware.ActorFromContext(ctx), "fleet.workspace", clusterName, fromWorkspace+" -> "+workspace, "成功")
	return saved, nil
}

func registerClusterFleetInternalRoutes(h *server.Hertz, conn *sql.DB) {
	h.GET("/internal/clusters/:name", clusterFleetMetadataHandler(conn))
	h.POST("/internal/clusters/:name/fleet-registration", clusterFleetRegistrationUpdateHandler(conn))
	h.POST("/internal/fleet/retry-pending", func(ctx context.Context, c *app.RequestContext) {
		go func() {
			retryCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			retryPendingFleetRegistrations(retryCtx, conn)
		}()
		response.OK(c, map[string]any{"triggered": true})
	})
}
