package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
)

type provisioningApp struct {
	db *sql.DB
}

type apiError struct {
	status int
	msg    string
}

func (e *apiError) Error() string { return e.msg }

func errBadRequest(format string, args ...any) error {
	return &apiError{status: http.StatusBadRequest, msg: fmt.Sprintf(format, args...)}
}

func errNotFound(format string, args ...any) error {
	return &apiError{status: http.StatusNotFound, msg: fmt.Sprintf(format, args...)}
}

func errConflict(format string, args ...any) error {
	return &apiError{status: http.StatusConflict, msg: fmt.Sprintf(format, args...)}
}

func errForbidden(format string, args ...any) error {
	return &apiError{status: http.StatusForbidden, msg: fmt.Sprintf(format, args...)}
}

func errUnprocessable(format string, args ...any) error {
	return &apiError{status: http.StatusUnprocessableEntity, msg: fmt.Sprintf(format, args...)}
}

func errPrecondition(format string, args ...any) error {
	return &apiError{status: http.StatusPreconditionFailed, msg: fmt.Sprintf(format, args...)}
}

func errServiceUnavailable(format string, args ...any) error {
	return &apiError{status: http.StatusServiceUnavailable, msg: fmt.Sprintf(format, args...)}
}

func nowRFC() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func nowLocal() string {
	return crud.Now()
}

func asMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok && m != nil {
		return m
	}
	return map[string]any{}
}

func asList(v any) []any {
	switch list := v.(type) {
	case []any:
		return list
	case []map[string]any:
		out := make([]any, 0, len(list))
		for _, item := range list {
			out = append(out, item)
		}
		return out
	case []string:
		out := make([]any, 0, len(list))
		for _, item := range list {
			out = append(out, item)
		}
		return out
	default:
		return []any{}
	}
}

func asStringList(v any) []string {
	out := make([]string, 0)
	switch list := v.(type) {
	case []any:
		for _, item := range list {
			if text := strings.TrimSpace(fmt.Sprint(item)); text != "" && text != "<nil>" {
				out = append(out, text)
			}
		}
	case []string:
		out = append(out, list...)
	case string:
		for _, item := range strings.Split(list, ",") {
			if text := strings.TrimSpace(item); text != "" {
				out = append(out, text)
			}
		}
	}
	return out
}

func asBool(v any, fallback bool) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "true", "1", "yes", "on":
			return true
		case "false", "0", "no", "off":
			return false
		}
	}
	return fallback
}

func asInt(v any, fallback int) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case int64:
		return int(t)
	case json.Number:
		if n, err := t.Int64(); err == nil {
			return int(n)
		}
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(t)); err == nil {
			return n
		}
	}
	return fallback
}

func asUint64(v any) uint64 {
	switch t := v.(type) {
	case float64:
		if t > 0 {
			return uint64(t)
		}
	case int:
		if t > 0 {
			return uint64(t)
		}
	case int64:
		if t > 0 {
			return uint64(t)
		}
	case uint64:
		return t
	case string:
		if n, err := strconv.ParseUint(strings.TrimSpace(t), 10, 64); err == nil {
			return n
		}
	}
	return 0
}

func text(v any) string {
	if v == nil {
		return ""
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	if s == "<nil>" {
		return ""
	}
	return s
}

func mapString(m map[string]any, key, fallback string) string {
	if value := text(m[key]); value != "" {
		return value
	}
	return fallback
}

func mapBool(m map[string]any, key string, fallback bool) bool {
	if v, ok := m[key]; ok && v != nil {
		return asBool(v, fallback)
	}
	return fallback
}

func mapInt(m map[string]any, key string, fallback int) int {
	if v, ok := m[key]; ok && v != nil {
		return asInt(v, fallback)
	}
	return fallback
}

func mapList(m map[string]any, key string) []any {
	return asList(m[key])
}

func mapMap(m map[string]any, key string) map[string]any {
	return asMap(m[key])
}

func mapStrings(m map[string]any, key string) []string {
	return asStringList(m[key])
}

func tableDDL(table, identityExpr string) string {
	identityColumn := ""
	identityKey := ""
	if strings.TrimSpace(identityExpr) != "" {
		identityColumn = fmt.Sprintf(",\n  identity_key VARCHAR(768) GENERATED ALWAYS AS (%s) STORED", identityExpr)
		identityKey = ",\n  UNIQUE KEY uniq_identity (identity_key)"
	}
	return fmt.Sprintf("CREATE TABLE IF NOT EXISTS `%s` ("+
		"id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,"+
		"name VARCHAR(255) NOT NULL DEFAULT '',"+
		"data JSON NOT NULL,"+
		"created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,"+
		"updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP"+
		"%s,"+
		"PRIMARY KEY (id),"+
		"KEY idx_name (name)%s"+
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci", table, identityColumn, identityKey)
}

func (a *provisioningApp) ensureSchema(ctx context.Context) error {
	ddls := []string{
		tableDDL("provisioning_cloud_credentials", "name"),
		tableDDL("provisioning_node_drivers", "name"),
		tableDDL("provisioning_kontainer_drivers", "name"),
		tableDDL("provisioning_kdm_cache", "name"),
		tableDDL("provisioning_machine_configs", "CONCAT_WS('/', COALESCE(JSON_UNQUOTE(JSON_EXTRACT(data, '$.provider')), ''), name)"),
		tableDDL("provisioning_clusters", "name"),
		tableDDL("provisioning_cluster_logs", ""),
		tableDDL("provisioning_registration_tokens", "name"),
		tableDDL("provisioning_machines", "CONCAT_WS('/', COALESCE(JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')), ''), name)"),
		tableDDL("provisioning_node_plans", "CONCAT_WS('/', COALESCE(JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')), ''), COALESCE(JSON_UNQUOTE(JSON_EXTRACT(data, '$.nodeName')), ''))"),
		tableDDL("provisioning_etcd_snapshots", "CONCAT_WS('/', COALESCE(JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')), ''), name)"),
		tableDDL("provisioning_cluster_templates", "name"),
		tableDDL("provisioning_cluster_template_revisions", "name"),
	}
	for _, ddl := range ddls {
		if _, err := a.db.ExecContext(ctx, ddl); err != nil {
			return fmt.Errorf("初始化 provisioning 表失败: %w", err)
		}
	}
	return nil
}

func (a *provisioningApp) insert(ctx context.Context, table, name string, data map[string]any) (uint64, error) {
	raw, err := json.Marshal(withoutID(data))
	if err != nil {
		return 0, err
	}
	res, err := a.db.ExecContext(ctx, fmt.Sprintf("INSERT INTO `%s` (name, data) VALUES (?, ?)", table), name, raw)
	if err != nil {
		if crud.IsDuplicateKeyError(err) {
			return 0, errConflict("资源已存在")
		}
		return 0, err
	}
	id, _ := res.LastInsertId()
	return uint64(id), nil
}

func withoutID(data map[string]any) map[string]any {
	out := make(map[string]any, len(data))
	for k, v := range data {
		if k == "_id" {
			continue
		}
		out[k] = v
	}
	return out
}

func (a *provisioningApp) update(ctx context.Context, table string, id uint64, name string, data map[string]any) error {
	raw, err := json.Marshal(withoutID(data))
	if err != nil {
		return err
	}
	_, err = a.db.ExecContext(ctx, fmt.Sprintf("UPDATE `%s` SET name = ?, data = ? WHERE id = ?", table), name, raw, id)
	if err != nil {
		if crud.IsDuplicateKeyError(err) {
			return errConflict("更新后与现有资源冲突")
		}
		return err
	}
	return nil
}

func (a *provisioningApp) deleteRow(ctx context.Context, table string, id uint64) error {
	_, err := a.db.ExecContext(ctx, fmt.Sprintf("DELETE FROM `%s` WHERE id = ?", table), id)
	return err
}

func (a *provisioningApp) loadByID(ctx context.Context, table string, id uint64) (map[string]any, error) {
	var raw []byte
	err := a.db.QueryRowContext(ctx, fmt.Sprintf("SELECT data FROM `%s` WHERE id = ?", table), id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound("记录不存在")
	}
	if err != nil {
		return nil, err
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, fmt.Errorf("数据格式错误")
	}
	data["_id"] = id
	return data, nil
}

func (a *provisioningApp) loadByName(ctx context.Context, table, name string) (uint64, map[string]any, error) {
	var id uint64
	var raw []byte
	err := a.db.QueryRowContext(ctx, fmt.Sprintf("SELECT id, data FROM `%s` WHERE name = ? ORDER BY id LIMIT 1", table), name).Scan(&id, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, sql.ErrNoRows
	}
	if err != nil {
		return 0, nil, err
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return 0, nil, fmt.Errorf("数据格式错误")
	}
	data["_id"] = id
	return id, data, nil
}

func (a *provisioningApp) loadByField(ctx context.Context, table, field, value string) (uint64, map[string]any, error) {
	var id uint64
	var raw []byte
	query := fmt.Sprintf("SELECT id, data FROM `%s` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.%s')) = ? ORDER BY id LIMIT 1", table, field)
	err := a.db.QueryRowContext(ctx, query, value).Scan(&id, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, sql.ErrNoRows
	}
	if err != nil {
		return 0, nil, err
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return 0, nil, fmt.Errorf("数据格式错误")
	}
	data["_id"] = id
	return id, data, nil
}

func (a *provisioningApp) listRows(ctx context.Context, table, where string, args ...any) ([]map[string]any, error) {
	query := fmt.Sprintf("SELECT id, data FROM `%s`", table)
	if strings.TrimSpace(where) != "" {
		query += " WHERE " + where
	}
	query += " ORDER BY id ASC"
	rows, err := a.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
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
		data["_id"] = id
		out = append(out, data)
	}
	return out, rows.Err()
}

func (a *provisioningApp) listClusterRows(ctx context.Context, table, cluster string) ([]map[string]any, error) {
	return a.listRows(ctx, table, "JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ?", cluster)
}

func (a *provisioningApp) findProvisionedCluster(ctx context.Context, ref string) (uint64, map[string]any, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return 0, nil, errBadRequest("缺少集群标识")
	}
	if id, err := strconv.ParseUint(ref, 10, 64); err == nil && id > 0 {
		data, err := a.loadByID(ctx, "provisioning_clusters", id)
		if err == nil {
			return id, data, nil
		}
	}
	id, data, err := a.loadByName(ctx, "provisioning_clusters", ref)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, errNotFound("供给集群不存在")
	}
	return id, data, err
}

func (a *provisioningApp) logCluster(ctx context.Context, cluster, level, message string, generation int) {
	record := map[string]any{
		"cluster": cluster, "level": level, "message": message,
		"generation": generation, "timestamp": nowRFC(),
	}
	_, _ = a.insert(ctx, "provisioning_cluster_logs", crud.GenerateID("log"), record)
}

func (a *provisioningApp) setting(ctx context.Context, key, fallback string) string {
	var out struct {
		Value any `json:"value"`
	}
	if err := callServiceInternal(ctx, "SVC_SYSTEM", "http://127.0.0.1:9011", http.MethodGet, "/internal/settings?key="+url.QueryEscape(key), nil, &out); err != nil {
		return fallback
	}
	if out.Value == nil {
		return fallback
	}
	value := strings.TrimSpace(fmt.Sprint(out.Value))
	if value == "" || value == "<nil>" {
		return fallback
	}
	return value
}

func (a *provisioningApp) feature(ctx context.Context, name string, fallback bool) bool {
	var out struct {
		Value bool `json:"value"`
	}
	if err := callServiceInternal(ctx, "SVC_SYSTEM", "http://127.0.0.1:9011", http.MethodGet, "/internal/features?name="+url.QueryEscape(name), nil, &out); err != nil {
		return fallback
	}
	return out.Value
}

func callServiceInternal(ctx context.Context, envKey, fallbackURL, method, path string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	target := strings.TrimRight(config.Get(envKey, fallbackURL), "/") + path
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	var envelope struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("解析服务响应失败: %w", err)
	}
	if resp.StatusCode >= 300 || envelope.Code != 0 {
		msg := strings.TrimSpace(envelope.Message)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return fmt.Errorf("%s", msg)
	}
	if out != nil && len(envelope.Data) > 0 {
		if err := json.Unmarshal(envelope.Data, out); err != nil {
			return fmt.Errorf("解析服务数据失败: %w", err)
		}
	}
	return nil
}

func (a *provisioningApp) createClusterRecord(ctx context.Context, payload map[string]any) (map[string]any, error) {
	var out map[string]any
	if err := callServiceInternal(ctx, "SVC_CLUSTER", "http://127.0.0.1:9001", http.MethodPost, "/internal/provisioning/clusters", payload, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (a *provisioningApp) updateClusterRecord(ctx context.Context, name string, payload map[string]any) (map[string]any, error) {
	var out map[string]any
	if err := callServiceInternal(ctx, "SVC_CLUSTER", "http://127.0.0.1:9001", http.MethodPut, "/internal/provisioning/clusters/"+url.PathEscape(name), payload, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (a *provisioningApp) deleteClusterRecord(ctx context.Context, name string) error {
	return callServiceInternal(ctx, "SVC_CLUSTER", "http://127.0.0.1:9001", http.MethodDelete, "/internal/provisioning/clusters/"+url.PathEscape(name), nil, nil)
}

func (a *provisioningApp) ensureClusterOwner(ctx context.Context, clusterName, username string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil
	}
	payload := map[string]any{
		"clusterName":      clusterName,
		"roleTemplateName": "cluster-owner",
		"userName":         username,
		"status":           "Active",
	}
	err := callServiceInternal(ctx, "SVC_SECURITY", "http://127.0.0.1:9006", http.MethodPost, "/api/security/cluster-role-template-bindings", payload, nil)
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "重复") {
		return nil
	}
	return err
}

func (a *provisioningApp) ensureClusterMember(ctx context.Context, clusterName, roleTemplateName, username, group string) error {
	if strings.TrimSpace(username) == "" && strings.TrimSpace(group) == "" {
		return nil
	}
	payload := map[string]any{
		"clusterName":        clusterName,
		"roleTemplateName":   roleTemplateName,
		"userName":           username,
		"groupPrincipalName": group,
		"status":             "Active",
	}
	err := callServiceInternal(ctx, "SVC_SECURITY", "http://127.0.0.1:9006", http.MethodPost, "/api/security/cluster-role-template-bindings", payload, nil)
	if err != nil && (strings.Contains(strings.ToLower(err.Error()), "重复") || strings.Contains(strings.ToLower(err.Error()), "duplicate")) {
		return nil
	}
	return err
}

func (a *provisioningApp) hasClusterOwnerBinding(ctx context.Context, clusterName, actor string) bool {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return false
	}
	var out []map[string]any
	path := "/api/security/cluster-role-template-bindings?clusterName=" + url.QueryEscape(clusterName) + "&pageSize=100"
	if err := callServiceInternal(ctx, "SVC_SECURITY", "http://127.0.0.1:9006", http.MethodGet, path, nil, &out); err != nil {
		return false
	}
	for _, row := range out {
		if text(row["userName"]) == actor && text(row["roleTemplateName"]) == "cluster-owner" {
			return true
		}
	}
	return false
}

func (a *provisioningApp) clusterNodeAction(ctx context.Context, cluster, nodeName, action string, body map[string]any) error {
	var nodes []map[string]any
	path := "/api/cluster/nodes?cluster=" + url.QueryEscape(cluster) + "&pageSize=100&keyword=" + url.QueryEscape(nodeName)
	if err := callServiceInternal(ctx, "SVC_CLUSTER", "http://127.0.0.1:9001", http.MethodGet, path, nil, &nodes); err != nil {
		return err
	}
	var nodeID uint64
	for _, node := range nodes {
		if text(node["name"]) == nodeName {
			nodeID = asUint64(node["_id"])
			break
		}
	}
	if nodeID == 0 {
		return fmt.Errorf("节点 %s 未在集群 %s 中同步", nodeName, cluster)
	}
	payload := body
	if payload == nil {
		payload = map[string]any{}
	}
	return callServiceInternal(ctx, "SVC_CLUSTER", "http://127.0.0.1:9001", http.MethodPost, fmt.Sprintf("/api/cluster/nodes/%d/%s", nodeID, action), payload, nil)
}

func (a *provisioningApp) notify(ctx context.Context, title, message, cluster string, level string) {
	payload := map[string]any{
		"type": "provisioning", "title": title, "message": message,
		"cluster": cluster, "level": level,
	}
	if err := callServiceInternal(ctx, "SVC_SYSTEM", "http://127.0.0.1:9011", http.MethodPost, "/internal/notify", payload, nil); err != nil {
		logger.Printf("[provisioning] 发送通知失败: %v", err)
	}
}
