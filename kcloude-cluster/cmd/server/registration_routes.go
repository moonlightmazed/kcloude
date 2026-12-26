package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

func publicManifestBaseURL() string {
	raw := strings.TrimRight(strings.TrimSpace(config.Get("PUBLIC_URL", "")), "/")
	if raw == "" {
		raw = agentServerURL()
	}
	if strings.HasPrefix(strings.ToLower(raw), "wss://") {
		raw = "https://" + raw[len("wss://"):]
	} else if strings.HasPrefix(strings.ToLower(raw), "ws://") {
		raw = "http://" + raw[len("ws://"):]
	}
	return strings.TrimRight(raw, "/")
}

func registrationManifestPayload(clusterID, clusterName, rawToken, expiresAt string) (string, string, error) {
	manifest, err := renderAgentManifest(agentManifestOptions{
		ServerURL:         agentServerURL(),
		Image:             agentManifestImage(),
		ClusterID:         clusterID,
		ClusterName:       clusterName,
		RegistrationToken: rawToken,
		Production:        config.IsProd(),
	})
	if err != nil {
		return "", "", err
	}
	base := publicManifestBaseURL()
	if base == "" {
		return "", "", fmt.Errorf("未配置 PUBLIC_URL 或 KCLOUDE_AGENT_SERVER_URL")
	}
	return manifest, base + "/v1/import/" + clusterID + "/" + rawToken + ".yaml", nil
}

func validateRegistrationRuntimeConfig() error {
	if _, err := agentWebSocketURL(agentServerURL(), config.IsProd()); err != nil {
		return err
	}
	if strings.TrimSpace(publicManifestBaseURL()) == "" {
		return fmt.Errorf("未配置 PUBLIC_URL 或 KCLOUDE_AGENT_SERVER_URL")
	}
	return nil
}

func agentImportHandler(conn *sql.DB, invalidate func()) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		body := map[string]any{}
		if raw, err := c.Body(); err != nil {
			response.Fail(c, http.StatusBadRequest, "读取请求体失败")
			return
		} else if len(raw) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil || body == nil {
				response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
				return
			}
		}
		// The caller identity always comes from the signed gateway header.
		body["createdBy"] = strings.TrimSpace(string(c.GetHeader(middleware.HeaderAuthUser)))
		if err := validateRegistrationRuntimeConfig(); err != nil {
			response.Fail(c, http.StatusServiceUnavailable, err.Error())
			return
		}
		result, err := createAgentImport(ctx, conn, body)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		clusterID := targetName(result["clusterId"])
		rawToken := targetName(result["registrationToken"])
		cluster, _ := result["cluster"].(map[string]any)
		manifest, manifestURL, err := registrationManifestPayload(clusterID, targetName(cluster["name"]), rawToken, targetName(result["registrationExpiresAt"]))
		if err != nil {
			if invalidate != nil {
				invalidate()
			}
			response.Fail(c, http.StatusServiceUnavailable, err.Error())
			return
		}
		result["manifest"] = manifest
		result["manifestUrl"] = manifestURL
		c.Response.Header.Set("Cache-Control", manifestNoCacheHeader)
		c.Response.Header.Set("Pragma", "no-cache")
		invalidate()
		response.Created(c, result)
	}
}

func resetRegistrationAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	clusterID := crud.TextField(a.Current, "clusterId")
	actor := middleware.ActorFromContext(ctx)
	if err := validateRegistrationRuntimeConfig(); err != nil {
		return nil, err
	}
	result, err := resetClusterRegistration(ctx, a.DB, clusterID, actor, crud.TextField(a.Body, "ttl"))
	if err != nil {
		return nil, err
	}
	disconnectAgentSession(clusterAgentRegistry, clusterID)
	cluster, _ := result["cluster"].(map[string]any)
	manifest, manifestURL, err := registrationManifestPayload(
		clusterID, targetName(cluster["name"]), targetName(result["registrationToken"]), targetName(result["registrationExpiresAt"]),
	)
	if err != nil {
		return nil, err
	}
	result["manifest"] = manifest
	result["manifestUrl"] = manifestURL
	if a.Request != nil {
		a.Request.Response.Header.Set("Cache-Control", manifestNoCacheHeader)
		a.Request.Response.Header.Set("Pragma", "no-cache")
	}
	return result, nil
}

// publicRegistrationManifest serves the one-time bootstrap manifest. The
// unguessable registration token in the path is the capability; the endpoint
// never logs it, never caches it and never returns any persisted credential.
func publicRegistrationManifest(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		c.Response.Header.Set("Cache-Control", manifestNoCacheHeader)
		c.Response.Header.Set("Pragma", "no-cache")
		c.Response.Header.Set("X-Content-Type-Options", "nosniff")
		clusterID := strings.TrimSpace(c.Param("clusterId"))
		file := strings.TrimSpace(c.Param("file"))
		if clusterID == "" || !strings.HasSuffix(file, ".yaml") {
			c.String(http.StatusNotFound, "manifest not found")
			return
		}
		rawToken := strings.TrimSuffix(file, ".yaml")
		record, err := validateRegistrationToken(ctx, conn, clusterID, rawToken)
		if err != nil {
			c.String(http.StatusNotFound, "manifest not found")
			return
		}
		_, cluster, err := clusterRecordByClusterID(ctx, conn, clusterID)
		if err != nil {
			c.String(http.StatusNotFound, "manifest not found")
			return
		}
		manifest, err := renderAgentManifest(agentManifestOptions{
			ServerURL:         agentServerURL(),
			Image:             agentManifestImage(),
			ClusterID:         clusterID,
			ClusterName:       targetName(cluster["name"]),
			RegistrationToken: rawToken,
			Production:        config.IsProd(),
		})
		if err != nil {
			logger.Printf("[cluster] 生成注册 manifest 失败: %v", err)
			c.String(http.StatusServiceUnavailable, "manifest unavailable")
			return
		}
		_ = record
		c.Data(http.StatusOK, manifestContentType, []byte(manifest))
	}
}
