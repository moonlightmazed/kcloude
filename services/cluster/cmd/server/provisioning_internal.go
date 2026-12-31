package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"

	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

func registerProvisioningInternalRoutes(h *server.Hertz, conn *sql.DB) {
	h.POST("/internal/provisioning/clusters", provisioningCreateClusterHandler(conn))
	h.PUT("/internal/provisioning/clusters/:name", provisioningUpdateClusterHandler(conn))
	h.DELETE("/internal/provisioning/clusters/:name", provisioningDeleteClusterHandler(conn))
	h.POST("/internal/provisioning/clusters/:name/registration-token", provisioningRegistrationTokenHandler(conn))
}

func provisioningInvalidateCache() {
	c := cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0)
	invalidateResourceCache(c)
}

func provisioningCreateClusterHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		body := map[string]any{}
		raw, err := c.Body()
		if err != nil || len(raw) == 0 || json.Unmarshal(raw, &body) != nil || body == nil {
			response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
			return
		}
		name := strings.TrimSpace(targetName(body["name"]))
		if name == "" {
			response.Fail(c, http.StatusBadRequest, "集群名称不能为空")
			return
		}
		var existing int
		if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM `cluster_clusters` WHERE name = ?", name).Scan(&existing); err != nil {
			response.Fail(c, http.StatusInternalServerError, "检查集群失败")
			return
		}
		if existing > 0 {
			response.Fail(c, http.StatusConflict, "集群已存在")
			return
		}
		clusterID := strings.TrimSpace(targetName(body["clusterId"]))
		if clusterID == "" {
			clusterID, err = newClusterID()
			if err != nil {
				response.Fail(c, http.StatusInternalServerError, "生成集群标识失败")
				return
			}
		}
		now := crud.Now()
		importMode := defaultIfBlank(targetName(body["importMode"]), "provisioned")
		provider := defaultIfBlank(targetName(body["provider"]), "custom")
		driver := targetName(body["driver"])
		if driver == "" {
			if importMode == "provisioned" {
				driver = "provisioned"
			} else {
				driver = defaultIfBlank(provider, "hosted")
			}
		}
		cluster := map[string]any{
			"id": name, "name": name, "clusterId": clusterID,
			"importMode": importMode, "driver": driver,
			"description": targetName(body["description"]),
			"provider":    provider,
			"region":      targetName(body["region"]), "env": defaultIfBlank(targetName(body["env"]), "开发"),
			"fleetWorkspaceName": defaultIfBlank(targetName(body["fleetWorkspaceName"]), "fleet-default"),
			"kubernetesVersion":  targetName(body["kubernetesVersion"]),
			"owner":              targetName(body["owner"]),
			"status":             defaultIfBlank(targetName(body["status"]), "Provisioning"),
			"syncStatus":         defaultIfBlank(targetName(body["syncStatus"]), "Pending"),
			"agentStatus":        "Waiting", "nodes": 0, "readyNodes": 0, "pods": 0, "cpu": 0, "mem": 0, "disk": 0,
			"createdAt": now, "updatedAt": now,
		}
		if apiServer := targetName(body["apiServer"]); apiServer != "" {
			cluster["apiServer"] = apiServer
		}
		if version := targetName(body["version"]); version != "" {
			cluster["version"] = version
		}
		if kubeconfigEnc := targetName(body["kubeconfigEnc"]); kubeconfigEnc != "" {
			cluster["kubeconfigEnc"] = kubeconfigEnc
		}
		if labels, ok := body["labels"].(map[string]any); ok {
			cluster["labels"] = labels
		}
		if annotations, ok := body["annotations"].(map[string]any); ok {
			cluster["annotations"] = annotations
		}
		if conditions, ok := body["conditions"]; ok {
			cluster["conditions"] = conditions
		}
		if paused, ok := body["paused"].(bool); ok {
			cluster["paused"] = paused
		}
		if enableNetworkPolicy, ok := body["enableNetworkPolicy"].(bool); ok {
			cluster["enableNetworkPolicy"] = enableNetworkPolicy
		}
		if agentEnvVars, ok := body["agentEnvVars"]; ok {
			cluster["agentEnvVars"] = agentEnvVars
		}
		if customization, ok := body["agentDeploymentCustomization"]; ok {
			cluster["agentDeploymentCustomization"] = customization
		}
		if psa := targetName(body["defaultPodSecurityAdmissionConfigurationTemplateName"]); psa != "" {
			cluster["defaultPodSecurityAdmissionConfigurationTemplateName"] = psa
		}
		encoded, err := json.Marshal(cluster)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "序列化集群失败")
			return
		}
		res, err := conn.ExecContext(ctx,
			"INSERT INTO `cluster_clusters` (name, cluster_id, data) VALUES (?, ?, ?)", name, clusterID, encoded,
		)
		if err != nil {
			if crud.IsDuplicateKeyError(err) {
				response.Fail(c, http.StatusConflict, "集群已存在")
				return
			}
			response.Fail(c, http.StatusInternalServerError, "创建集群失败")
			return
		}
		id, _ := res.LastInsertId()
		cluster["_id"] = uint64(id)
		delete(cluster, "kubeconfigEnc")
		provisioningInvalidateCache()
		response.Created(c, cluster)
	}
}

func provisioningUpdateClusterHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		name := strings.TrimSpace(string(c.Param("name")))
		body := map[string]any{}
		raw, err := c.Body()
		if err != nil || len(raw) == 0 || json.Unmarshal(raw, &body) != nil || body == nil {
			response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
			return
		}
		_, cluster, err := loadClusterRecordByName(ctx, conn, name)
		if errors.Is(err, sql.ErrNoRows) {
			response.Fail(c, http.StatusNotFound, "集群不存在")
			return
		}
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取集群失败")
			return
		}
		allowed := []string{
			"description", "labels", "annotations", "kubernetesVersion", "fleetWorkspaceName",
			"status", "conditions", "nodes", "readyNodes", "paused", "apiServer", "caData",
			"observedGeneration", "upgrade", "defaultPodSecurityAdmissionConfigurationTemplateName",
			"enableNetworkPolicy", "agentEnvVars", "agentDeploymentCustomization",
			"kubeconfigEnc", "version", "syncStatus", "syncError", "lastSyncAt", "agentStatus",
			"provider", "driver", "region",
		}
		for _, key := range allowed {
			if value, ok := body[key]; ok {
				cluster[key] = value
			}
		}
		cluster["updatedAt"] = crud.Now()
		delete(cluster, "_id")
		encoded, err := json.Marshal(cluster)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "序列化集群失败")
			return
		}
		if _, err := conn.ExecContext(ctx, "UPDATE `cluster_clusters` SET data = ? WHERE name = ?", encoded, name); err != nil {
			response.Fail(c, http.StatusInternalServerError, "更新集群失败")
			return
		}
		provisioningInvalidateCache()
		response.OK(c, cluster)
	}
}

func provisioningDeleteClusterHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		name := strings.TrimSpace(string(c.Param("name")))
		_, cluster, err := loadClusterRecordByName(ctx, conn, name)
		if errors.Is(err, sql.ErrNoRows) {
			response.Fail(c, http.StatusNotFound, "集群不存在")
			return
		}
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取集群失败")
			return
		}
		if err := cleanupClusterData(ctx, conn, cluster); err != nil {
			response.Fail(c, http.StatusInternalServerError, err.Error())
			return
		}
		if _, err := conn.ExecContext(ctx, "DELETE FROM `cluster_clusters` WHERE name = ?", name); err != nil {
			response.Fail(c, http.StatusInternalServerError, "删除集群失败")
			return
		}
		provisioningInvalidateCache()
		response.OK(c, map[string]any{"deleted": true, "cluster": name})
	}
}

func provisioningRegistrationTokenHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		name := strings.TrimSpace(string(c.Param("name")))
		_, cluster, err := loadClusterRecordByName(ctx, conn, name)
		if errors.Is(err, sql.ErrNoRows) {
			response.Fail(c, http.StatusNotFound, "集群不存在")
			return
		}
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取集群失败")
			return
		}
		clusterID := targetName(cluster["clusterId"])
		if clusterID == "" {
			clusterID, err = newClusterID()
			if err != nil {
				response.Fail(c, http.StatusInternalServerError, "生成集群标识失败")
				return
			}
			cluster["clusterId"] = clusterID
			if raw, marshalErr := json.Marshal(cluster); marshalErr == nil {
				_, _ = conn.ExecContext(ctx, "UPDATE `cluster_clusters` SET cluster_id = ?, data = ? WHERE name = ?", clusterID, raw, name)
			}
		}
		rawToken, tokenRecord, err := issueRegistrationToken(ctx, conn, clusterID, name, "provisioning", 24*time.Hour)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "生成注册 Token 失败")
			return
		}
		manifest, err := renderAgentManifest(agentManifestOptionsFromSettings(ctx, cluster, clusterID, name, rawToken))
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "生成 Agent manifest 失败: "+err.Error())
			return
		}
		base := publicManifestBaseURL()
		manifestURL := base + "/v1/import/" + clusterID + "/" + rawToken + ".yaml"
		response.OK(c, map[string]any{
			"clusterId": clusterID, "registrationToken": rawToken,
			"registrationExpiresAt": tokenRecord["expiresAt"],
			"manifest":              manifest, "manifestUrl": manifestURL,
		})
	}
}

var _ = fmt.Sprintf
var _ = middleware.ActorFromContext
