package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
)

const (
	registrationTokenPrefix = "crt_"
	agentCredentialPrefix   = "ka_"
	agentNamespace          = "kcloude-system"
	agentIdentitySecret     = "kcloude-agent-identity"
	agentDeploymentName     = "kcloude-agent"
	agentServiceAccount     = "kcloude-agent"
	minRegistrationTokenTTL = time.Minute
	maxRegistrationTokenTTL = 7 * 24 * time.Hour
	defaultRegistrationTTL  = time.Hour
	manifestContentType     = "application/yaml; charset=utf-8"
	manifestNoCacheHeader   = "no-store, no-cache, must-revalidate"
)

type agentManifestOptions struct {
	ServerURL               string
	Image                   string
	ImagePullPolicy         string
	TLSMode                 string
	CACerts                 string
	Affinity                string
	PriorityClassName       string
	PodDisruptionBudget     string
	SchedulingCustomization bool
	ClusterID               string
	ClusterName             string
	RegistrationToken       string
	Production              bool
	EnvVars                 []any
}

func parseRegistrationTTL(raw, configuredDefault string) (time.Duration, error) {
	if strings.TrimSpace(raw) == "" {
		raw = strings.TrimSpace(configuredDefault)
	}
	if raw == "" {
		raw = defaultRegistrationTTL.String()
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("注册 Token 有效期格式无效，应使用 Go duration（如 1h）")
	}
	if d < minRegistrationTokenTTL || d > maxRegistrationTokenTTL {
		return 0, fmt.Errorf("注册 Token 有效期必须在 1 分钟到 7 天之间")
	}
	return d, nil
}

func hashSecret(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func generateSecret(prefix string) (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(buf), nil
}

func ensureRegistrationSchema(ctx context.Context, conn *sql.DB) error {
	_, err := conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS cluster_registration_tokens (
		id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
		name VARCHAR(128) NOT NULL DEFAULT '',
		cluster_id VARCHAR(64) NOT NULL DEFAULT '',
		data JSON NOT NULL,
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
		PRIMARY KEY (id),
		UNIQUE KEY uniq_registration_token_hash (name),
		KEY idx_registration_cluster (cluster_id)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`)
	if err != nil {
		return fmt.Errorf("创建注册 Token 表失败: %w", err)
	}
	return nil
}

func issueRegistrationToken(ctx context.Context, conn *sql.DB, clusterID, clusterName, createdBy string, ttl time.Duration) (string, map[string]any, error) {
	if clusterID == "" || clusterName == "" {
		return "", nil, fmt.Errorf("缺少集群标识或名称")
	}
	raw, err := generateSecret(registrationTokenPrefix)
	if err != nil {
		return "", nil, fmt.Errorf("生成注册 Token 失败: %w", err)
	}
	now := time.Now().UTC()
	record := map[string]any{
		"clusterId":   clusterID,
		"clusterName": clusterName,
		"createdBy":   strings.TrimSpace(createdBy),
		"createdAt":   now.Format(time.RFC3339),
		"expiresAt":   now.Add(ttl).Format(time.RFC3339),
		"status":      "Active",
	}
	rawJSON, err := json.Marshal(record)
	if err != nil {
		return "", nil, err
	}
	res, err := conn.ExecContext(ctx,
		"INSERT INTO `cluster_registration_tokens` (name, cluster_id, data) VALUES (?, ?, ?)",
		hashSecret(raw), clusterID, rawJSON,
	)
	if err != nil {
		return "", nil, fmt.Errorf("保存注册 Token 失败: %w", err)
	}
	id, _ := res.LastInsertId()
	record["_id"] = uint64(id)
	return raw, record, nil
}

func registrationTokenExpired(record map[string]any) bool {
	expires := targetName(record["expiresAt"])
	t, err := time.Parse(time.RFC3339, expires)
	if err != nil {
		return true
	}
	return !time.Now().UTC().Before(t)
}

// consumeRegistrationToken atomically exchanges a one-time registration token
// for agent registration. The caller must immediately rotate the returned
// record into a long-lived agent credential.
func consumeRegistrationToken(ctx context.Context, conn *sql.DB, clusterID, rawToken string) (map[string]any, error) {
	if !strings.HasPrefix(rawToken, registrationTokenPrefix) || len(rawToken) < 32 {
		return nil, fmt.Errorf("注册 Token 无效")
	}
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var id uint64
	var raw []byte
	err = tx.QueryRowContext(ctx,
		"SELECT id, data FROM `cluster_registration_tokens` WHERE name = ? AND cluster_id = ? FOR UPDATE",
		hashSecret(rawToken), clusterID,
	).Scan(&id, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("注册 Token 无效")
	}
	if err != nil {
		return nil, err
	}
	record := map[string]any{}
	if err := json.Unmarshal(raw, &record); err != nil {
		return nil, fmt.Errorf("注册 Token 数据异常")
	}
	if targetName(record["status"]) != "Active" {
		return nil, fmt.Errorf("注册 Token 已使用或已撤销")
	}
	if registrationTokenExpired(record) {
		return nil, fmt.Errorf("注册 Token 已过期")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	record["status"] = "Used"
	record["usedAt"] = now
	updated, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE `cluster_registration_tokens` SET data = ? WHERE id = ?", updated, id,
	); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	record["_id"] = id
	return record, nil
}

func validateRegistrationToken(ctx context.Context, conn *sql.DB, clusterID, rawToken string) (map[string]any, error) {
	if !strings.HasPrefix(rawToken, registrationTokenPrefix) || len(rawToken) < 32 {
		return nil, fmt.Errorf("注册 Token 无效")
	}
	var raw []byte
	err := conn.QueryRowContext(ctx,
		"SELECT data FROM `cluster_registration_tokens` WHERE name = ? AND cluster_id = ?",
		hashSecret(rawToken), clusterID,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("注册 Token 无效")
	}
	if err != nil {
		return nil, err
	}
	record := map[string]any{}
	if err := json.Unmarshal(raw, &record); err != nil {
		return nil, fmt.Errorf("注册 Token 数据异常")
	}
	if targetName(record["status"]) != "Active" {
		return nil, fmt.Errorf("注册 Token 已使用或已撤销")
	}
	if registrationTokenExpired(record) {
		return nil, fmt.Errorf("注册 Token 已过期")
	}
	return record, nil
}

func revokeRegistrationTokens(ctx context.Context, conn *sql.DB, clusterID string) error {
	rows, err := conn.QueryContext(ctx,
		"SELECT id, data FROM `cluster_registration_tokens` WHERE cluster_id = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.status')) = 'Active'",
		clusterID,
	)
	if err != nil {
		return err
	}
	type tokenRow struct {
		id   uint64
		data map[string]any
	}
	pending := make([]tokenRow, 0)
	for rows.Next() {
		var id uint64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			_ = rows.Close()
			return err
		}
		data := map[string]any{}
		if err := json.Unmarshal(raw, &data); err != nil {
			_ = rows.Close()
			return err
		}
		data["status"] = "Revoked"
		data["revokedAt"] = time.Now().UTC().Format(time.RFC3339)
		pending = append(pending, tokenRow{id: id, data: data})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	for _, item := range pending {
		raw, _ := json.Marshal(item.data)
		if _, err := conn.ExecContext(ctx, "UPDATE `cluster_registration_tokens` SET data = ? WHERE id = ?", raw, item.id); err != nil {
			return err
		}
	}
	return nil
}

func configuredRegistrationTTL() string {
	return strings.TrimSpace(config.Get("KCLOUDE_REGISTRATION_TOKEN_TTL", defaultRegistrationTTL.String()))
}

func clusterRecordByClusterID(ctx context.Context, conn *sql.DB, clusterID string) (uint64, map[string]any, error) {
	var id uint64
	var raw []byte
	err := conn.QueryRowContext(ctx,
		"SELECT id, data FROM `cluster_clusters` WHERE cluster_id = ? ORDER BY id LIMIT 1", clusterID,
	).Scan(&id, &raw)
	if err != nil {
		return 0, nil, err
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return 0, nil, err
	}
	data["_id"] = id
	data["clusterId"] = clusterID
	return id, data, nil
}

func createAgentImport(ctx context.Context, conn *sql.DB, body map[string]any) (map[string]any, error) {
	name := strings.TrimSpace(targetName(body["name"]))
	if name == "" {
		return nil, fmt.Errorf("集群名称不能为空")
	}
	var existing int
	if err := conn.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM `cluster_clusters` WHERE name = ?", name,
	).Scan(&existing); err != nil {
		return nil, err
	}
	if existing > 0 {
		return nil, fmt.Errorf("集群 %s 已存在，请勿重复导入", name)
	}
	ttl, err := parseRegistrationTTL(targetName(body["ttl"]), configuredRegistrationTTL())
	if err != nil {
		return nil, err
	}
	clusterID, err := newClusterID()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	cluster := map[string]any{
		"id":                 name,
		"clusterId":          clusterID,
		"name":               name,
		"importMode":         "agent",
		"driver":             "imported",
		"fleetWorkspaceName": fleetDefaultWorkspace(ctx),
		"provider":           defaultIfBlank(targetName(body["provider"]), "Kcloude Agent"),
		"env":                defaultIfBlank(targetName(body["env"]), "开发"),
		"region":             defaultIfBlank(targetName(body["region"]), "本地"),
		"description":        targetName(body["description"]),
		"status":             "Pending",
		"syncStatus":         "Pending",
		"agentStatus":        "Waiting",
		"nodes":              0,
		"readyNodes":         0,
		"pods":               0,
		"cpu":                0,
		"mem":                0,
		"disk":               0,
		"createdAt":          now,
		"updatedAt":          now,
		"conditions": []map[string]any{
			{"type": "Ready", "status": "False", "reason": "WaitingForAgent", "message": "等待集群 Agent 注册并连接", "lastUpdateTime": now, "lastTransitionTime": now},
			{"type": "AgentConnected", "status": "False", "reason": "WaitingForAgent", "message": "Agent 尚未注册", "lastUpdateTime": now, "lastTransitionTime": now},
		},
	}
	if annotations, ok := body["annotations"].(map[string]any); ok && len(annotations) > 0 {
		cluster["annotations"] = annotations
	}
	raw, err := json.Marshal(cluster)
	if err != nil {
		return nil, err
	}
	res, err := conn.ExecContext(ctx,
		"INSERT INTO `cluster_clusters` (name, cluster_id, data) VALUES (?, ?, ?)", name, clusterID, raw,
	)
	if err != nil {
		if crud.IsDuplicateKeyError(err) {
			return nil, fmt.Errorf("集群 %s 已存在，请勿重复导入", name)
		}
		return nil, fmt.Errorf("创建导入集群失败: %w", err)
	}
	rowID, _ := res.LastInsertId()
	rawToken, tokenRecord, err := issueRegistrationToken(ctx, conn, clusterID, name, targetName(body["createdBy"]), ttl)
	if err != nil {
		_, _ = conn.ExecContext(ctx, "DELETE FROM `cluster_clusters` WHERE id = ?", rowID)
		return nil, err
	}
	cluster["_id"] = uint64(rowID)
	return map[string]any{
		"cluster":               cluster,
		"clusterId":             clusterID,
		"registrationToken":     rawToken,
		"registrationExpiresAt": tokenRecord["expiresAt"],
		"ttl":                   ttl.String(),
	}, nil
}

func resetClusterRegistration(ctx context.Context, conn *sql.DB, clusterID, actor, ttlRaw string) (map[string]any, error) {
	if strings.TrimSpace(clusterID) == "" {
		return nil, fmt.Errorf("缺少 clusterId")
	}
	ttl, err := parseRegistrationTTL(ttlRaw, configuredRegistrationTTL())
	if err != nil {
		return nil, err
	}
	if _, _, err := clusterRecordByClusterID(ctx, conn, clusterID); errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("集群不存在")
	} else if err != nil {
		return nil, err
	}
	if err := revokeRegistrationTokens(ctx, conn, clusterID); err != nil {
		return nil, fmt.Errorf("撤销旧注册 Token 失败: %w", err)
	}
	cluster, err := updateClusterRecord(ctx, conn, clusterID, func(record map[string]any) {
		delete(record, "agentCredentialHash")
		record["agentStatus"] = "Waiting"
		record["status"] = "Pending"
		record["syncStatus"] = "Pending"
		delete(record, "syncError")
		record["updatedAt"] = crud.Now()
		record["conditions"] = updateClusterConditionList(record["conditions"], map[string]any{
			"type": "AgentConnected", "status": "False", "reason": "RegistrationPending", "message": "已重置注册 Token，等待 Agent 重新注册",
		}, crud.Now())
	})
	if err != nil {
		return nil, err
	}
	rawToken, tokenRecord, err := issueRegistrationToken(ctx, conn, clusterID, targetName(cluster["name"]), actor, ttl)
	if err != nil {
		return nil, err
	}
	delete(cluster, "_id")
	return map[string]any{
		"cluster":               cluster,
		"clusterId":             clusterID,
		"registrationToken":     rawToken,
		"registrationExpiresAt": tokenRecord["expiresAt"],
		"ttl":                   ttl.String(),
	}, nil
}

type agentRegistrationRequest struct {
	AgentVersion      string   `json:"agentVersion"`
	KubernetesVersion string   `json:"kubernetesVersion"`
	Capabilities      []string `json:"capabilities"`
	APIServerURL      string   `json:"apiServerURL"`
	CAData            string   `json:"caData"`
}

func cleanCapabilities(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

// registerAgent consumes the one-time bootstrap token and replaces it with a
// long-lived, high-entropy credential whose hash is the only persisted value.
func registerAgent(ctx context.Context, conn *sql.DB, clusterID, rawToken string, request agentRegistrationRequest) (string, map[string]any, error) {
	record, err := consumeRegistrationToken(ctx, conn, clusterID, rawToken)
	if err != nil {
		return "", nil, err
	}
	_, _, err = clusterRecordByClusterID(ctx, conn, clusterID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, fmt.Errorf("注册 Token 对应的集群不存在")
	}
	if err != nil {
		return "", nil, err
	}
	credential, err := generateSecret(agentCredentialPrefix)
	if err != nil {
		return "", nil, fmt.Errorf("生成 Agent 凭据失败: %w", err)
	}
	now := crud.Now()
	updated, err := updateClusterRecord(ctx, conn, clusterID, func(cluster map[string]any) {
		cluster["agentCredentialHash"] = hashSecret(credential)
		cluster["agentStatus"] = "Registered"
		cluster["agentVersion"] = strings.TrimSpace(request.AgentVersion)
		cluster["kubernetesVersion"] = strings.TrimSpace(request.KubernetesVersion)
		cluster["agentCapabilities"] = cleanCapabilities(request.Capabilities)
		if apiServer := strings.TrimSpace(request.APIServerURL); apiServer != "" {
			cluster["apiServer"] = strings.TrimRight(apiServer, "/")
		}
		if caData := strings.TrimSpace(request.CAData); caData != "" {
			cluster["caData"] = caData
		}
		if owner := strings.TrimSpace(targetName(record["createdBy"])); owner != "" {
			cluster["owner"] = owner
		}
		cluster["agentRegisteredAt"] = now
		cluster["updatedAt"] = now
		cluster["conditions"] = updateClusterConditionList(cluster["conditions"], map[string]any{
			"type": "AgentConnected", "status": "False", "reason": "Registered",
			"message": "Agent 已完成注册，等待建立隧道连接",
		}, now)
	})
	if err != nil {
		return "", nil, err
	}
	delete(updated, "_id")
	return credential, updated, nil
}

func authenticateAgentCredential(ctx context.Context, conn *sql.DB, clusterID, credential string) (map[string]any, error) {
	if !strings.HasPrefix(credential, agentCredentialPrefix) || len(credential) < 40 {
		return nil, fmt.Errorf("Agent 凭据无效")
	}
	_, cluster, err := clusterRecordByClusterID(ctx, conn, clusterID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("Agent 凭据无效")
	}
	if err != nil {
		return nil, err
	}
	stored := targetName(cluster["agentCredentialHash"])
	actual := hashSecret(credential)
	if stored == "" || subtle.ConstantTimeCompare([]byte(stored), []byte(actual)) != 1 {
		return nil, fmt.Errorf("Agent 凭据无效")
	}
	return cluster, nil
}

func defaultIfBlank(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func agentManifestImage() string {
	return defaultIfBlank(config.Get("KCLOUDE_AGENT_IMAGE", "kcloude-agent:dev"), "kcloude-agent:dev")
}

func agentServerURL() string {
	return strings.TrimRight(defaultIfBlank(config.Get("KCLOUDE_AGENT_SERVER_URL", config.Get("PUBLIC_URL", "")), "http://127.0.0.1:8080"), "/")
}

func agentWebSocketURL(raw string, production bool) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", fmt.Errorf("未配置 PUBLIC_URL 或 KCLOUDE_AGENT_SERVER_URL")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("Agent 服务地址无效: %s", raw)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	case "wss", "ws":
	default:
		return "", fmt.Errorf("Agent 服务地址必须使用 http/https/ws/wss")
	}
	if production && u.Scheme != "wss" {
		return "", fmt.Errorf("生产环境 Agent 连接必须使用 wss://，请配置 HTTPS 的 PUBLIC_URL")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

var agentEnvNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func agentYAMLScalar(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case float64:
		if typed == float64(int64(typed)) {
			return strconv.FormatInt(int64(typed), 10)
		}
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		return yamlScalar(fmt.Sprint(typed))
	}
}

func renderAgentYAMLMap(value map[string]any, indent int) string {
	pad := strings.Repeat(" ", indent)
	keys := make([]string, 0, len(value))
	for k := range value {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, key := range keys {
		child := value[key]
		if nested, ok := child.(map[string]any); ok {
			if len(nested) == 0 {
				b.WriteString(pad + key + ": {}\n")
				continue
			}
			b.WriteString(pad + key + ":\n" + renderAgentYAMLMap(nested, indent+2))
			continue
		}
		b.WriteString(pad + key + ": " + agentYAMLScalar(child) + "\n")
	}
	return b.String()
}

func renderAgentEnvVars(vars []any) (string, error) {
	var b strings.Builder
	seen := map[string]bool{}
	for _, raw := range vars {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		name := strings.TrimSpace(fmt.Sprint(item["name"]))
		if name == "" || name == "<nil>" {
			continue
		}
		if !agentEnvNamePattern.MatchString(name) {
			return "", fmt.Errorf("agentEnvVars 名称不合法: %q", name)
		}
		if seen[name] {
			return "", fmt.Errorf("agentEnvVars 名称重复: %s", name)
		}
		seen[name] = true
		b.WriteString("            - name: " + yamlScalar(name) + "\n")
		if value, exists := item["value"]; exists && value != nil {
			b.WriteString("              value: " + agentYAMLScalar(value) + "\n")
			continue
		}
		valueFrom, _ := item["valueFrom"].(map[string]any)
		if len(valueFrom) == 0 {
			return "", fmt.Errorf("agentEnvVars %s 缺少 value 或 valueFrom", name)
		}
		b.WriteString("              valueFrom:\n" + renderAgentYAMLMap(valueFrom, 16))
	}
	return b.String(), nil
}

func renderAgentManifest(options agentManifestOptions) (string, error) {
	wsURL, err := agentWebSocketURL(options.ServerURL, options.Production)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(options.Image) == "" || strings.TrimSpace(options.ClusterID) == "" ||
		strings.TrimSpace(options.ClusterName) == "" || !strings.HasPrefix(options.RegistrationToken, registrationTokenPrefix) {
		return "", fmt.Errorf("生成 Agent manifest 缺少必要参数")
	}
	if err := validateAgentTLSMode(options); err != nil {
		return "", err
	}
	quoted := yamlScalar
	imagePullPolicy := strings.TrimSpace(options.ImagePullPolicy)
	if imagePullPolicy == "" {
		imagePullPolicy = "IfNotPresent"
	}
	extraSpec := ""
	if strings.TrimSpace(options.PriorityClassName) != "" {
		extraSpec += "      priorityClassName: " + quoted(strings.TrimSpace(options.PriorityClassName)) + "\n"
	}
	if strings.TrimSpace(options.Affinity) != "" {
		extraSpec += "      affinity:\n" + indentYAML(strings.TrimSpace(options.Affinity), 8)
	}
	extraEnv := ""
	if strings.TrimSpace(options.TLSMode) != "" {
		extraEnv += "            - name: KCLOUDE_TLS_MODE\n              value: " + quoted(strings.TrimSpace(options.TLSMode)) + "\n"
	}
	if strings.TrimSpace(options.CACerts) != "" {
		extraEnv += "            - name: KCLOUDE_CA_CERTS\n              value: " + quoted(strings.TrimSpace(options.CACerts)) + "\n"
	}
	customEnv, err := renderAgentEnvVars(options.EnvVars)
	if err != nil {
		return "", err
	}
	extraEnv += customEnv
	manifest := fmt.Sprintf(`apiVersion: v1
kind: Namespace
metadata:
  name: %s
  labels:
    kcloude.io/managed: "true"
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: %s
  namespace: %s
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: %s
  labels:
    kcloude.io/managed: "true"
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: cluster-admin
subjects:
  - kind: ServiceAccount
    name: %s
    namespace: %s
---
apiVersion: v1
kind: Secret
metadata:
  name: %s
  namespace: %s
type: Opaque
stringData:
  registrationToken: %s
  clusterId: %s
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: %s
  namespace: %s
  labels:
    app.kubernetes.io/name: kcloude-agent
    kcloude.io/cluster-id: %s
spec:
  replicas: 1
  selector:
    matchLabels:
      app.kubernetes.io/name: kcloude-agent
  template:
    metadata:
      labels:
        app.kubernetes.io/name: kcloude-agent
        kcloude.io/cluster-id: %s
    spec:
      serviceAccountName: %s
%s      containers:
        - name: agent
          image: %s
          imagePullPolicy: %s
          env:
            - name: KCLOUDE_CLUSTER_ID
              value: %s
            - name: KCLOUDE_SERVER_URL
              value: %s
            - name: KCLOUDE_POD_NAMESPACE
              valueFrom:
                fieldRef:
                  fieldPath: metadata.namespace
            - name: KCLOUDE_CLUSTER_NAME
              value: %s
%s`,
		quoted(agentNamespace),
		quoted(agentServiceAccount),
		quoted(agentNamespace),
		quoted(agentNamespace+"-"+options.ClusterID),
		quoted(agentServiceAccount),
		quoted(agentNamespace),
		quoted(agentIdentitySecret),
		quoted(agentNamespace),
		quoted(options.RegistrationToken),
		quoted(options.ClusterID),
		quoted(agentDeploymentName),
		quoted(agentNamespace),
		quoted(options.ClusterID),
		quoted(options.ClusterID),
		quoted(agentServiceAccount),
		extraSpec,
		quoted(options.Image),
		quoted(imagePullPolicy),
		quoted(options.ClusterID),
		quoted(wsURL),
		quoted(options.ClusterName),
		extraEnv,
	)
	if options.SchedulingCustomization && strings.TrimSpace(options.PriorityClassName) != "" {
		manifest += "---\napiVersion: scheduling.k8s.io/v1\nkind: PriorityClass\nmetadata:\n  name: " + quoted(strings.TrimSpace(options.PriorityClassName)) + "\n  labels:\n    kcloude.io/managed: \"true\"\nvalue: 1000000\nglobalDefault: false\ndescription: Kcloude Agent PriorityClass\n"
	}
	if options.SchedulingCustomization && strings.TrimSpace(options.PodDisruptionBudget) != "" {
		minAvailable := strings.TrimSpace(options.PodDisruptionBudget)
		manifest += "---\napiVersion: policy/v1\nkind: PodDisruptionBudget\nmetadata:\n  name: kcloude-agent\n  namespace: " + quoted(agentNamespace) + "\n  labels:\n    kcloude.io/managed: \"true\"\nspec:\n  minAvailable: " + quoted(minAvailable) + "\n  selector:\n    matchLabels:\n      app.kubernetes.io/name: kcloude-agent\n"
	}
	return manifest, nil
}

func validateAgentTLSMode(options agentManifestOptions) error {
	mode := strings.ToLower(strings.TrimSpace(options.TLSMode))
	if mode == "" {
		mode = "strict"
	}
	if mode != "strict" && mode != "system-store" {
		return fmt.Errorf("agent-tls-mode 只支持 strict 或 system-store")
	}
	if strings.TrimSpace(options.CACerts) != "" {
		rest := []byte(options.CACerts)
		parsed := 0
		for len(rest) > 0 {
			block, next := pem.Decode(rest)
			if block == nil {
				return fmt.Errorf("cacerts 不是有效的 PEM 证书")
			}
			if block.Type == "CERTIFICATE" {
				if _, err := x509.ParseCertificate(block.Bytes); err != nil {
					return fmt.Errorf("cacerts 证书解析失败: %v", err)
				}
				parsed++
			}
			rest = next
		}
		if parsed == 0 {
			return fmt.Errorf("cacerts 未包含有效 CERTIFICATE")
		}
	}
	if mode == "strict" {
		lower := strings.ToLower(strings.TrimSpace(options.ServerURL))
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "ws://") {
			return fmt.Errorf("agent-tls-mode=strict 要求 HTTPS/WSS 服务地址")
		}
	}
	return nil
}

// yamlScalar quotes only values that are not already plain YAML-safe scalars,
// keeping identifiers readable while preventing values from injecting extra
// Kubernetes objects.
func yamlScalar(value string) string {
	safe := value != ""
	for _, r := range value {
		if !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') &&
			!(r >= '0' && r <= '9') && !strings.ContainsRune("._:/@-", r) {
			safe = false
			break
		}
	}
	if safe {
		return value
	}
	return strconv.Quote(value)
}

func indentYAML(raw string, spaces int) string {
	padding := strings.Repeat(" ", spaces)
	lines := strings.Split(strings.TrimRight(raw, "\n"), "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) != "" {
			lines[i] = padding + line
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

// updateClusterConditionList updates Rancher-style conditions while preserving
// transition timestamps for unchanged states.
func updateClusterConditionList(existing any, next map[string]any, now string) []map[string]any {
	out := make([]map[string]any, 0)
	seen := map[string]bool{}
	if list, ok := existing.([]any); ok {
		for _, item := range list {
			record, ok := item.(map[string]any)
			if !ok {
				continue
			}
			conditionType := targetName(record["type"])
			if conditionType == "" {
				continue
			}
			copyRecord := map[string]any{}
			for k, v := range record {
				copyRecord[k] = v
			}
			if conditionType == targetName(next["type"]) {
				same := targetName(copyRecord["status"]) == targetName(next["status"]) &&
					targetName(copyRecord["reason"]) == targetName(next["reason"]) &&
					targetName(copyRecord["message"]) == targetName(next["message"])
				for k, v := range next {
					copyRecord[k] = v
				}
				if !same || targetName(copyRecord["lastUpdateTime"]) == "" {
					copyRecord["lastUpdateTime"] = now
				}
				if targetName(copyRecord["status"]) != targetName(next["status"]) || targetName(copyRecord["lastTransitionTime"]) == "" {
					copyRecord["lastTransitionTime"] = now
				}
			}
			seen[conditionType] = true
			out = append(out, copyRecord)
		}
	}
	if !seen[targetName(next["type"])] {
		copyRecord := map[string]any{}
		for k, v := range next {
			copyRecord[k] = v
		}
		copyRecord["lastUpdateTime"] = now
		copyRecord["lastTransitionTime"] = now
		out = append(out, copyRecord)
	}
	return out
}
