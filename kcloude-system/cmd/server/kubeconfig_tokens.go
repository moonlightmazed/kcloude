package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/response"
)

const (
	kubeconfigTokenPrefix = "kc_"
	defaultKubeconfigTTL  = 30 * 24 * time.Hour
	maxKubeconfigTTL      = 90 * 24 * time.Hour
)

var kubeconfigDaysPattern = regexp.MustCompile(`^(\d+)\s*d$`)

type kubeconfigTokenRequest struct {
	Name        string `json:"name"`
	Username    string `json:"username"`
	ClusterID   string `json:"clusterId"`
	ClusterName string `json:"clusterName"`
	TTL         string `json:"ttl"`
	CreatedBy   string `json:"createdBy"`
}

func kubeconfigTokenTTL(raw string) (time.Duration, error) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return defaultKubeconfigTTL, nil
	}
	if raw == "永不" || raw == "never" || raw == "-" {
		return 0, fmt.Errorf("kubeconfig Token 不允许永不过期")
	}
	var duration time.Duration
	if match := kubeconfigDaysPattern.FindStringSubmatch(raw); match != nil {
		days, err := strconv.Atoi(match[1])
		if err != nil {
			return 0, fmt.Errorf("kubeconfig Token 有效期无效")
		}
		duration = time.Duration(days) * 24 * time.Hour
	} else {
		parsed, err := time.ParseDuration(raw)
		if err != nil {
			return 0, fmt.Errorf("有效期格式应为 N d 或 Go duration（如 720h）")
		}
		duration = parsed
	}
	if duration <= 0 || duration > maxKubeconfigTTL {
		return 0, fmt.Errorf("kubeconfig Token 有效期必须大于 0 且不超过 90 天")
	}
	return duration, nil
}

func uint64Value(v any) uint64 {
	switch value := v.(type) {
	case uint64:
		return value
	case int64:
		return uint64(value)
	case int:
		if value < 0 {
			return 0
		}
		return uint64(value)
	case float64:
		if value < 0 {
			return 0
		}
		return uint64(value)
	case string:
		n, _ := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
		return n
	default:
		return 0
	}
}

func createKubeconfigToken(ctx context.Context, conn *sql.DB, req kubeconfigTokenRequest) (string, map[string]any, error) {
	req.Username = strings.TrimSpace(req.Username)
	req.ClusterID = strings.TrimSpace(req.ClusterID)
	if req.Username == "" || req.ClusterID == "" {
		return "", nil, fmt.Errorf("缺少用户名或 clusterId")
	}
	if _, data, err := settingData(ctx, conn, "kubeconfig-generate-token"); err == nil && data != nil {
		if enabled, ok := settingBool(data["value"]); ok && !enabled {
			return "", nil, fmt.Errorf("平台已禁用 kubeconfig 内嵌 Token（kubeconfig-generate-token=false）")
		}
	}
	rawTTL := strings.TrimSpace(req.TTL)
	if rawTTL == "" {
		if _, data, err := settingData(ctx, conn, "kubeconfig-default-token-ttl-minutes"); err == nil && data != nil {
			if minutes, ok := settingInt(data["value"]); ok && minutes > 0 {
				rawTTL = fmt.Sprintf("%dm", minutes)
			}
		}
	}
	ttl, err := kubeconfigTokenTTL(rawTTL)
	if err != nil {
		return "", nil, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = fmt.Sprintf("%s-%s", req.Username, req.ClusterID)
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", nil, err
	}
	rawToken := kubeconfigTokenPrefix + hex.EncodeToString(buf)
	now := time.Now().UTC()
	entry := map[string]any{
		"name":        name,
		"kind":        "kubeconfig",
		"scope":       "kubeconfig",
		"token":       "kc_****_" + rawToken[len(rawToken)-8:],
		"username":    req.Username,
		"clusterId":   req.ClusterID,
		"clusterName": strings.TrimSpace(req.ClusterName),
		"createdBy":   strings.TrimSpace(req.CreatedBy),
		"createdAt":   now.Format(time.RFC3339),
		"expiresAt":   now.Add(ttl).Format(time.RFC3339),
		"expires":     now.Add(ttl).Format("2006-01-02"),
		"ttl":         ttl.String(),
		"status":      "Active",
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return "", nil, err
	}
	res, err := conn.ExecContext(ctx,
		"INSERT INTO `system_token_secrets` (name, data) VALUES (?, ?)", hashToken(rawToken), raw,
	)
	if err != nil {
		return "", nil, fmt.Errorf("保存 kubeconfig Token 失败: %w", err)
	}
	id, _ := res.LastInsertId()
	entry["_id"] = uint64(id)
	return rawToken, entry, nil
}

func listKubeconfigTokens(ctx context.Context, conn *sql.DB, clusterID string) ([]map[string]any, error) {
	rows, err := conn.QueryContext(ctx,
		"SELECT id, data FROM `system_token_secrets` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.clusterId')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.kind')) = 'kubeconfig' ORDER BY id DESC",
		strings.TrimSpace(clusterID),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id uint64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			continue
		}
		entry := map[string]any{}
		if json.Unmarshal(raw, &entry) != nil {
			continue
		}
		delete(entry, "tokenHash")
		entry["_id"] = id
		out = append(out, entry)
	}
	return out, rows.Err()
}

func lookupKubeconfigToken(ctx context.Context, conn *sql.DB, rawToken, clusterID string) (uint64, map[string]any, error) {
	rawToken = strings.TrimSpace(rawToken)
	clusterID = strings.TrimSpace(clusterID)
	if !strings.HasPrefix(rawToken, kubeconfigTokenPrefix) || len(rawToken) < 32 || clusterID == "" {
		return 0, nil, fmt.Errorf("kubeconfig Token 无效")
	}
	var id uint64
	var raw []byte
	err := conn.QueryRowContext(ctx,
		"SELECT id, data FROM `system_token_secrets` WHERE name = ? LIMIT 1", hashToken(rawToken),
	).Scan(&id, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, fmt.Errorf("kubeconfig Token 无效")
	}
	if err != nil {
		return 0, nil, err
	}
	entry := map[string]any{}
	if err := json.Unmarshal(raw, &entry); err != nil {
		return 0, nil, fmt.Errorf("kubeconfig Token 数据异常")
	}
	if valueString(entry["kind"]) != "kubeconfig" || valueString(entry["clusterId"]) != clusterID {
		return 0, nil, fmt.Errorf("kubeconfig Token 与集群不匹配")
	}
	entry["_id"] = id
	return id, entry, nil
}

func verifyKubeconfigToken(ctx context.Context, conn *sql.DB, rawToken, clusterID string) (map[string]any, error) {
	_, entry, err := lookupKubeconfigToken(ctx, conn, rawToken, clusterID)
	if err != nil {
		return nil, err
	}
	if valueString(entry["status"]) != "Active" {
		return nil, fmt.Errorf("kubeconfig Token 已吊销")
	}
	expiresAt := valueString(entry["expiresAt"])
	expires, err := time.Parse(time.RFC3339, expiresAt)
	if err != nil || !time.Now().UTC().Before(expires) {
		return nil, fmt.Errorf("kubeconfig Token 已过期")
	}
	return entry, nil
}

func kubeconfigTokenAccessible(entry map[string]any, actor string, admin bool) bool {
	if admin {
		return true
	}
	actor = strings.TrimSpace(actor)
	return actor != "" && valueString(entry["username"]) == actor
}

func kubeconfigTokenByID(ctx context.Context, conn *sql.DB, clusterID string, id uint64) (map[string]any, error) {
	var raw []byte
	err := conn.QueryRowContext(ctx,
		"SELECT data FROM `system_token_secrets` WHERE id = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.kind')) = 'kubeconfig' AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.clusterId')) = ?",
		id, strings.TrimSpace(clusterID),
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("kubeconfig Token 不存在")
	}
	if err != nil {
		return nil, err
	}
	entry := map[string]any{}
	if err := json.Unmarshal(raw, &entry); err != nil {
		return nil, fmt.Errorf("kubeconfig Token 数据异常")
	}
	entry["_id"] = id
	return entry, nil
}

func revokeKubeconfigToken(ctx context.Context, conn *sql.DB, clusterID string, id uint64, actor string) (map[string]any, error) {
	var raw []byte
	err := conn.QueryRowContext(ctx,
		"SELECT data FROM `system_token_secrets` WHERE id = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.kind')) = 'kubeconfig' AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.clusterId')) = ?",
		id, strings.TrimSpace(clusterID),
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("kubeconfig Token 不存在")
	}
	if err != nil {
		return nil, err
	}
	entry := map[string]any{}
	if err := json.Unmarshal(raw, &entry); err != nil {
		return nil, fmt.Errorf("kubeconfig Token 数据异常")
	}
	entry["status"] = "Revoked"
	entry["revokedAt"] = time.Now().UTC().Format(time.RFC3339)
	if strings.TrimSpace(actor) != "" {
		entry["revokedBy"] = strings.TrimSpace(actor)
	}
	updated, _ := json.Marshal(entry)
	if _, err := conn.ExecContext(ctx, "UPDATE `system_token_secrets` SET data = ? WHERE id = ?", updated, id); err != nil {
		return nil, err
	}
	entry["_id"] = id
	return entry, nil
}

func revokeKubeconfigTokensForCluster(ctx context.Context, conn *sql.DB, clusterID, actor string) (int, error) {
	clusterID = strings.TrimSpace(clusterID)
	if clusterID == "" {
		return 0, fmt.Errorf("缺少 clusterId")
	}
	rows, err := conn.QueryContext(ctx,
		"SELECT id, data FROM `system_token_secrets` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.clusterId')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.kind')) = 'kubeconfig' AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.status')) = 'Active'",
		clusterID,
	)
	if err != nil {
		return 0, err
	}
	type pendingToken struct {
		id   uint64
		data map[string]any
	}
	pending := make([]pendingToken, 0)
	for rows.Next() {
		var id uint64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			_ = rows.Close()
			return 0, err
		}
		data := map[string]any{}
		if err := json.Unmarshal(raw, &data); err != nil {
			_ = rows.Close()
			return 0, err
		}
		data["status"] = "Revoked"
		data["revokedAt"] = time.Now().UTC().Format(time.RFC3339)
		if strings.TrimSpace(actor) != "" {
			data["revokedBy"] = strings.TrimSpace(actor)
		}
		pending = append(pending, pendingToken{id: id, data: data})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	_ = rows.Close()
	for _, item := range pending {
		updated, _ := json.Marshal(item.data)
		if _, err := conn.ExecContext(ctx, "UPDATE `system_token_secrets` SET data = ? WHERE id = ?", updated, item.id); err != nil {
			return 0, err
		}
	}
	return len(pending), nil
}

func createKubeconfigTokenInternalHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		var req kubeconfigTokenRequest
		raw, err := c.Body()
		if err != nil || json.Unmarshal(raw, &req) != nil {
			response.Fail(c, http.StatusBadRequest, "请求体格式错误")
			return
		}
		rawToken, entry, err := createKubeconfigToken(ctx, conn, req)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		c.Response.Header.Set("Cache-Control", "no-store")
		response.OK(c, map[string]any{"rawToken": rawToken, "token": entry})
	}
}

func verifyKubeconfigTokenInternalHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		var body struct {
			Token     string `json:"token"`
			ClusterID string `json:"clusterId"`
		}
		raw, err := c.Body()
		if err != nil || json.Unmarshal(raw, &body) != nil {
			response.Fail(c, http.StatusBadRequest, "请求体格式错误")
			return
		}
		entry, err := verifyKubeconfigToken(ctx, conn, body.Token, body.ClusterID)
		if err != nil {
			response.Fail(c, http.StatusUnauthorized, err.Error())
			return
		}
		response.OK(c, map[string]any{
			"username":    valueString(entry["username"]),
			"clusterId":   valueString(entry["clusterId"]),
			"clusterName": valueString(entry["clusterName"]),
			"kind":        "kubeconfig",
			"status":      "Active",
		})
	}
}

func listKubeconfigTokensInternalHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		clusterID := strings.TrimSpace(string(c.Query("clusterId")))
		username := strings.TrimSpace(string(c.Query("username")))
		if clusterID == "" {
			response.Fail(c, http.StatusBadRequest, "缺少 clusterId")
			return
		}
		tokens, err := listKubeconfigTokens(ctx, conn, clusterID)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取 kubeconfig Token 失败")
			return
		}
		if username != "" {
			filtered := make([]map[string]any, 0, len(tokens))
			for _, token := range tokens {
				if valueString(token["username"]) == username {
					filtered = append(filtered, token)
				}
			}
			tokens = filtered
		}
		response.OK(c, map[string]any{"tokens": tokens})
	}
}

func revokeKubeconfigTokenInternalHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		var body struct {
			ClusterID string `json:"clusterId"`
			ID        any    `json:"id"`
			Actor     string `json:"actor"`
			Admin     bool   `json:"admin"`
		}
		raw, err := c.Body()
		if err != nil || json.Unmarshal(raw, &body) != nil {
			response.Fail(c, http.StatusBadRequest, "请求体格式错误")
			return
		}
		id := uint64Value(body.ID)
		if id == 0 || strings.TrimSpace(body.ClusterID) == "" {
			response.Fail(c, http.StatusBadRequest, "缺少 clusterId 或 Token id")
			return
		}
		entry, err := kubeconfigTokenByID(ctx, conn, body.ClusterID, id)
		if err != nil {
			status := http.StatusInternalServerError
			if strings.Contains(err.Error(), "不存在") {
				status = http.StatusNotFound
			}
			response.Fail(c, status, err.Error())
			return
		}
		if !kubeconfigTokenAccessible(entry, body.Actor, body.Admin) {
			response.Fail(c, http.StatusForbidden, "只能吊销自己的 kubeconfig Token")
			return
		}
		entry, err = revokeKubeconfigToken(ctx, conn, body.ClusterID, id, body.Actor)
		if err != nil {
			status := http.StatusInternalServerError
			if strings.Contains(err.Error(), "不存在") {
				status = http.StatusNotFound
			}
			response.Fail(c, status, err.Error())
			return
		}
		response.OK(c, map[string]any{"token": entry})
	}
}

func revokeClusterKubeconfigTokensInternalHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		var body struct {
			ClusterID string `json:"clusterId"`
			Actor     string `json:"actor"`
		}
		raw, err := c.Body()
		if err != nil || json.Unmarshal(raw, &body) != nil {
			response.Fail(c, http.StatusBadRequest, "请求体格式错误")
			return
		}
		count, err := revokeKubeconfigTokensForCluster(ctx, conn, body.ClusterID, body.Actor)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		response.OK(c, map[string]any{"clusterId": body.ClusterID, "revoked": count})
	}
}
