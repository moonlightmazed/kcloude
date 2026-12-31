package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/adaptor"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
	"kcloude/kcloude-common/tunnel"
)

func agentRegisterHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		var body struct {
			ClusterID         string   `json:"clusterId"`
			Token             string   `json:"token"`
			AgentVersion      string   `json:"agentVersion"`
			KubernetesVersion string   `json:"kubernetesVersion"`
			Capabilities      []string `json:"capabilities"`
			APIServerURL      string   `json:"apiServerURL"`
			CAData            string   `json:"caData"`
		}
		raw, err := c.Body()
		if err != nil || json.Unmarshal(raw, &body) != nil {
			response.Fail(c, http.StatusBadRequest, "请求体格式错误")
			return
		}
		body.ClusterID = strings.TrimSpace(body.ClusterID)
		body.Token = strings.TrimSpace(body.Token)
		if body.ClusterID == "" || body.Token == "" {
			response.Fail(c, http.StatusBadRequest, "缺少 clusterId 或注册 Token")
			return
		}
		credential, cluster, err := registerAgent(ctx, conn, body.ClusterID, body.Token, agentRegistrationRequest{
			AgentVersion: body.AgentVersion, KubernetesVersion: body.KubernetesVersion, Capabilities: body.Capabilities,
			APIServerURL: body.APIServerURL, CAData: body.CAData,
		})
		if err != nil {
			response.Fail(c, http.StatusUnauthorized, err.Error())
			return
		}
		if owner := strings.TrimSpace(targetName(cluster["owner"])); owner != "" {
			go ensureInitialClusterOwner(context.Background(), targetName(cluster["name"]), owner)
		}
		c.Response.Header.Set("Cache-Control", manifestNoCacheHeader)
		c.Response.Header.Set("Pragma", "no-cache")
		response.OK(c, map[string]any{
			"clusterId":  body.ClusterID,
			"credential": credential,
			"cluster":    cluster,
		})
	}
}

func agentConnectHandler(conn *sql.DB, registry *agentRegistry) app.HandlerFunc {
	return adaptor.HertzHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clusterID := strings.TrimSpace(r.URL.Query().Get("clusterId"))
		credential := bearerToken(r.Header.Get("Authorization"))
		if clusterID == "" || credential == "" {
			http.Error(w, "缺少 clusterId 或 Agent 凭据", http.StatusUnauthorized)
			return
		}
		cluster, err := authenticateAgentCredential(r.Context(), conn, clusterID, credential)
		if err != nil {
			http.Error(w, "Agent 凭据无效", http.StatusUnauthorized)
			return
		}
		session, err := tunnel.Accept(w, r)
		if err != nil {
			return
		}
		info := agentConnectionInfo{
			AgentVersion:      targetName(cluster["agentVersion"]),
			KubernetesVersion: targetName(cluster["kubernetesVersion"]),
			Capabilities:      stringSliceValue(cluster["agentCapabilities"]),
		}
		clusterName := targetName(cluster["name"])
		previous := registry.Replace(clusterID, session, clusterName, info)
		if previous != nil && previous.session != nil {
			_ = previous.session.Close()
		}
		if err := markAgentConnected(r.Context(), conn, clusterID, clusterName, info); err != nil {
			logger.Printf("[cluster] 更新 Agent %s 连接状态失败: %v", clusterID, err)
		}
		go ensureFleetRegistration(context.Background(), conn, clusterName)
		session.ServeHTTP(agentControlHandler(conn, registry, clusterID, clusterName, session))
		connection := registry.Get(clusterID)
		if connection != nil && connection.session == session {
			startAgentSessionWatcher(conn, registry, connection)
			if owner := strings.TrimSpace(targetName(cluster["owner"])); owner != "" {
				go ensureInitialClusterOwner(context.Background(), clusterName, owner)
			}
			go func() {
				time.Sleep(200 * time.Millisecond)
				triggerClusterSync(conn, clusterName)
			}()
		}
	}))
}

func agentControlHandler(conn *sql.DB, registry *agentRegistry, clusterID, clusterName string, session *tunnel.Session) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/__kcloude/heartbeat":
			var info agentConnectionInfo
			if err := json.NewDecoder(r.Body).Decode(&info); err != nil {
				http.Error(w, "invalid heartbeat", http.StatusBadRequest)
				return
			}
			if !registry.Touch(clusterID, session, time.Now()) {
				http.Error(w, "stale session", http.StatusGone)
				return
			}
			registry.UpdateInfo(clusterID, session, info)
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			err := markAgentHeartbeat(ctx, conn, clusterID, info)
			cancel()
			if err != nil {
				http.Error(w, "heartbeat update failed", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case "/__kcloude/event":
			var event struct {
				Reason   string `json:"reason"`
				Resource string `json:"resource"`
			}
			_ = json.NewDecoder(r.Body).Decode(&event)
			if !registry.Touch(clusterID, session, time.Now()) {
				http.Error(w, "stale session", http.StatusGone)
				return
			}
			if strings.EqualFold(event.Reason, "resync") || strings.EqualFold(event.Reason, "watch-error") {
				go triggerClusterSync(conn, clusterName)
			} else {
				scheduleClusterSync(conn, clusterName)
			}
			clusterEventHubInstance.Publish(clusterID, event.Reason, event.Resource)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	})
}

func stringSliceValue(value any) []string {
	switch list := value.(type) {
	case []string:
		return append([]string(nil), list...)
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			if text := strings.TrimSpace(targetName(item)); text != "" {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

// ensureInitialClusterOwner creates the Rancher-equivalent cluster-owner
// binding after registration. It is idempotent and deliberately best effort:
// the cluster can still connect while the security service is restarting, and
// the binding is retried on the next connect/reconcile.
func ensureInitialClusterOwner(ctx context.Context, clusterName, username string) error {
	clusterName = strings.TrimSpace(clusterName)
	username = strings.TrimSpace(username)
	if clusterName == "" || username == "" {
		return nil
	}
	target := strings.TrimRight(config.Get("SVC_SECURITY", "http://127.0.0.1:9006"), "/")
	payload, _ := json.Marshal(map[string]any{
		"clusterName":      clusterName,
		"roleTemplateName": "cluster-owner",
		"userName":         username,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target+"/api/security/cluster-role-template-bindings", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		logger.Printf("[cluster] 初始化集群 %s 的 cluster-owner 失败: %v", clusterName, err)
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusConflict {
		return fmt.Errorf("初始化 cluster-owner 返回 HTTP %d", resp.StatusCode)
	}
	return nil
}
