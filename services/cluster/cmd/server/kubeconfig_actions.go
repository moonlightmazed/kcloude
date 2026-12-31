package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

type userKubeconfigOptions struct {
	ClusterID   string
	ClusterName string
	Username    string
	Token       string
	PublicURL   string
	CAData      string
}

func renderUserKubeconfig(options userKubeconfigOptions) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(options.PublicURL), "/")
	if base == "" || strings.TrimSpace(options.ClusterID) == "" || strings.TrimSpace(options.Username) == "" || strings.TrimSpace(options.Token) == "" {
		return "", fmt.Errorf("生成 kubeconfig 缺少必要参数")
	}
	contextName := strings.TrimSpace(options.ClusterName)
	if contextName == "" {
		contextName = options.ClusterID
	}
	clusterEntry := "cluster-" + options.ClusterID
	caLine := ""
	if strings.TrimSpace(options.CAData) != "" {
		caLine = "\n      certificate-authority-data: " + strings.TrimSpace(options.CAData)
	}
	return fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
  - name: %s
    cluster:
      server: %s/k8s/clusters/%s%s
contexts:
  - name: %s
    context:
      cluster: %s
      user: %s
current-context: %s
users:
  - name: %s
    user:
      token: %s
`,
		yamlScalar(clusterEntry),
		strings.TrimRight(base, "/"),
		url.PathEscape(options.ClusterID),
		caLine,
		yamlScalar(contextName),
		yamlScalar(clusterEntry),
		yamlScalar(options.Username),
		yamlScalar(contextName),
		yamlScalar(options.Username),
		yamlScalar(options.Token),
	), nil
}

func systemServiceURL() string {
	return strings.TrimRight(config.Get("SVC_SYSTEM", "http://127.0.0.1:9011"), "/")
}

func callSystemInternal(ctx context.Context, method, path string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, systemServiceURL()+path, body)
	if err != nil {
		return err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("系统服务不可用: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var envelope struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("解析系统服务响应失败: %w", err)
	}
	if resp.StatusCode >= 300 || envelope.Code != 0 {
		message := strings.TrimSpace(envelope.Message)
		if message == "" {
			message = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return fmt.Errorf("%s", message)
	}
	if out != nil && len(envelope.Data) > 0 {
		if err := json.Unmarshal(envelope.Data, out); err != nil {
			return fmt.Errorf("解析系统服务数据失败: %w", err)
		}
	}
	return nil
}

func generateKubeconfigAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	clusterID := crud.TextField(a.Current, "clusterId")
	clusterName := crud.TextField(a.Current, "name")
	username := middleware.ActorFromContext(ctx)
	if clusterID == "" {
		return nil, fmt.Errorf("集群缺少稳定 clusterId")
	}
	if username == "" {
		return nil, fmt.Errorf("缺少当前用户信息")
	}
	publicBase := publicManifestBaseURL()
	if publicBase == "" {
		return nil, fmt.Errorf("未配置 PUBLIC_URL")
	}
	caData := ""
	if caFile := strings.TrimSpace(os.Getenv("KCLOUDE_KUBECONFIG_CA_FILE")); caFile != "" {
		raw, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("读取 kubeconfig CA 文件失败: %w", err)
		}
		caData = base64.StdEncoding.EncodeToString(raw)
	}
	var created struct {
		RawToken string         `json:"rawToken"`
		Token    map[string]any `json:"token"`
	}
	err := callSystemInternal(ctx, http.MethodPost, "/internal/kubeconfig-tokens/create", map[string]any{
		"name":        crud.TextField(a.Body, "name"),
		"username":    username,
		"clusterId":   clusterID,
		"clusterName": clusterName,
		"ttl":         crud.TextField(a.Body, "ttl"),
		"createdBy":   username,
	}, &created)
	if err != nil {
		return nil, err
	}
	content, err := renderUserKubeconfig(userKubeconfigOptions{
		ClusterID: clusterID, ClusterName: clusterName, Username: username, Token: created.RawToken, PublicURL: publicBase, CAData: caData,
	})
	if err != nil {
		return nil, err
	}
	if a.Request != nil {
		a.Request.Response.Header.Set("Cache-Control", manifestNoCacheHeader)
		a.Request.Response.Header.Set("Pragma", "no-cache")
	}
	return map[string]any{
		"clusterId":  clusterID,
		"server":     strings.TrimRight(publicBase, "/") + "/k8s/clusters/" + clusterID,
		"rawToken":   created.RawToken,
		"token":      created.Token,
		"kubeconfig": content,
		"expiresAt":  created.Token["expiresAt"],
	}, nil
}

func revokeKubeconfigAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	clusterID := crud.TextField(a.Current, "clusterId")
	if clusterID == "" {
		return nil, fmt.Errorf("集群缺少稳定 clusterId")
	}
	id := a.Body["id"]
	if id == nil {
		id = a.Body["tokenId"]
	}
	if id == nil {
		return nil, fmt.Errorf("缺少 kubeconfig Token id")
	}
	var result struct {
		Token map[string]any `json:"token"`
	}
	if err := callSystemInternal(ctx, http.MethodPost, "/internal/kubeconfig-tokens/revoke", map[string]any{
		"clusterId": clusterID,
		"id":        id,
		"actor":     middleware.ActorFromContext(ctx),
		"admin":     middleware.IsAdminContext(ctx),
	}, &result); err != nil {
		return nil, err
	}
	return map[string]any{"clusterId": clusterID, "token": result.Token}, nil
}

func clusterKubeconfigsHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		id, err := strconv.ParseUint(string(c.Param("id")), 10, 64)
		if err != nil || id == 0 {
			response.Fail(c, http.StatusBadRequest, "无效的集群 ID")
			return
		}
		var raw []byte
		if err := conn.QueryRowContext(ctx, "SELECT data FROM `cluster_clusters` WHERE id = ?", id).Scan(&raw); err != nil {
			if err == sql.ErrNoRows {
				response.Fail(c, http.StatusNotFound, "集群不存在")
				return
			}
			response.Fail(c, http.StatusInternalServerError, "读取集群失败")
			return
		}
		cluster := map[string]any{}
		_ = json.Unmarshal(raw, &cluster)
		clusterID := targetName(cluster["clusterId"])
		actor := strings.TrimSpace(string(c.GetHeader(middleware.HeaderAuthUser)))
		admin := middleware.IsAdminRequest(c)
		if actor == "" && !admin {
			response.Fail(c, http.StatusUnauthorized, "缺少当前用户信息")
			return
		}
		var result struct {
			Tokens []map[string]any `json:"tokens"`
		}
		systemPath := "/internal/kubeconfig-tokens?clusterId=" + url.QueryEscape(clusterID)
		if !admin {
			systemPath += "&username=" + url.QueryEscape(actor)
		}
		if err := callSystemInternal(ctx, http.MethodGet, systemPath, nil, &result); err != nil {
			response.Fail(c, http.StatusBadGateway, err.Error())
			return
		}
		response.OK(c, map[string]any{"clusterId": clusterID, "tokens": result.Tokens})
	}
}
