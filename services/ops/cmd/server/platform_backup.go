package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/robfig/cron/v3"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/response"
)

const (
	platformBackupVersion = "kcloude-backup/v1"
	platformBackupDir     = "/tmp/kcloude-backups"
	platformEncPrefix     = "KCLOUDE-ENC-V1:"
	platformJobTable      = "ops_platform_backup_jobs"
)

var opsCache *cache.Client
var opsDB *sql.DB

func platformBackupDirPath() string {
	dir := strings.TrimSpace(config.Get("BACKUP_DIR", platformBackupDir))
	if dir == "" {
		dir = platformBackupDir
	}
	return dir
}

func resourceSetResource() *crud.Resource {
	return &crud.Resource{
		Name:           "resource-sets",
		Table:          "ops_resource_sets",
		NameField:      "name",
		Search:         []string{"name", "description"},
		Filter:         []string{"builtin"},
		Sort:           []string{"name", "builtin"},
		IdentityFields: []string{"name"},
		ValidateCreate: func(ctx context.Context, conn *sql.DB, body map[string]any) error {
			return validateResourceSetBody(body)
		},
		ValidateUpdate: func(ctx context.Context, conn *sql.DB, id uint64, current, body map[string]any) error {
			merged := cloneRecord(current)
			for k, v := range body {
				merged[k] = v
			}
			return validateResourceSetBody(merged)
		},
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			body["builtin"] = false
			return nil
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			if builtin, _ := current["builtin"].(bool); builtin {
				return fmt.Errorf("内置 ResourceSet 不可修改")
			}
			return nil
		},
		BeforeDelete: func(ctx context.Context, current map[string]any) error {
			if builtin, _ := current["builtin"].(bool); builtin {
				return fmt.Errorf("内置 ResourceSet 不可删除")
			}
			return nil
		},
	}
}

func validateResourceSetBody(body map[string]any) error {
	if strings.TrimSpace(crud.TextField(body, "name")) == "" {
		return fmt.Errorf("缺少 ResourceSet 名称")
	}
	selectors, ok := body["selectors"].(map[string]any)
	if !ok || selectors == nil {
		return fmt.Errorf("selectors 必填")
	}
	for _, key := range []string{"tables", "excludeTables"} {
		if raw, exists := selectors[key]; exists && raw != nil {
			if _, ok := raw.([]any); !ok {
				if _, ok := raw.([]string); !ok {
					return fmt.Errorf("selectors.%s 必须是字符串数组", key)
				}
			}
		}
	}
	for _, key := range []string{"includeSettings", "includeKeyMaterial", "includeAuthProviders"} {
		if raw, exists := selectors[key]; exists && raw != nil {
			if _, ok := raw.(bool); !ok {
				return fmt.Errorf("selectors.%s 必须是布尔值", key)
			}
		}
	}
	return nil
}

func platformBackupResource() *crud.Resource {
	return &crud.Resource{
		Name:           "platform-backups",
		Table:          "ops_platform_backups",
		NameField:      "name",
		Search:         []string{"name", "description", "status", "resourceSetName"},
		Filter:         []string{"status", "resourceSetName"},
		Sort:           []string{"name", "lastSnapshotTs", "nextSnapshotAt", "status"},
		IdentityFields: []string{"name"},
		ValidateCreate: func(ctx context.Context, conn *sql.DB, body map[string]any) error {
			return validatePlatformBackupBody(ctx, conn, body)
		},
		ValidateUpdate: func(ctx context.Context, conn *sql.DB, id uint64, current, body map[string]any) error {
			merged := cloneRecord(current)
			for k, v := range body {
				merged[k] = v
			}
			return validatePlatformBackupBody(ctx, conn, merged)
		},
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			normalizePlatformBackupBody(body)
			body["generation"] = 1
			body["observedGeneration"] = 0
			body["status"] = "Pending"
			body["conditions"] = []any{map[string]any{"type": "Ready", "status": "False", "reason": "Pending", "message": "等待首次备份"}}
			body["nextSnapshotAt"] = nextPlatformBackupTime(crud.TextField(body, "schedule"))
			body["createdAt"] = crud.Now()
			body["updatedAt"] = crud.Now()
			return nil
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			normalizePlatformBackupBody(body)
			gen, _ := crud.Int(current, "generation")
			body["generation"] = gen + 1
			body["updatedAt"] = crud.Now()
			if _, exists := body["nextSnapshotAt"]; !exists {
				body["nextSnapshotAt"] = nextPlatformBackupTime(crud.TextField(body, "schedule"))
			}
			return nil
		},
		Actions: map[string]crud.ActionFunc{
			"runNow": runPlatformBackupNowAction,
		},
	}
}

func normalizePlatformBackupBody(body map[string]any) {
	if strings.TrimSpace(crud.TextField(body, "resourceSetName")) == "" {
		body["resourceSetName"] = "kcloude-full"
	}
	if _, exists := body["retentionCount"]; !exists || body["retentionCount"] == nil {
		body["retentionCount"] = 10
	}
	if _, exists := body["storageLocation"]; !exists || body["storageLocation"] == nil {
		body["storageLocation"] = map[string]any{}
	}
	if _, exists := body["schedule"]; !exists {
		body["schedule"] = ""
	}
}

func validatePlatformBackupBody(ctx context.Context, conn *sql.DB, body map[string]any) error {
	if strings.TrimSpace(crud.TextField(body, "name")) == "" {
		return fmt.Errorf("缺少备份策略名称")
	}
	if schedule := strings.TrimSpace(crud.TextField(body, "schedule")); schedule != "" {
		if _, err := cron.ParseStandard(schedule); err != nil {
			return fmt.Errorf("schedule 必须是 5 段 cron 表达式: %v", err)
		}
	}
	if raw, exists := body["retentionCount"]; exists && raw != nil {
		count, ok := crud.Int(body, "retentionCount")
		if !ok || count < 1 {
			return fmt.Errorf("retentionCount 必须是正整数")
		}
	}
	if raw, exists := body["storageLocation"]; exists && raw != nil {
		loc, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("storageLocation 必须是对象")
		}
		if s3Raw, exists := loc["s3"]; exists && s3Raw != nil {
			s3, ok := s3Raw.(map[string]any)
			if !ok {
				return fmt.Errorf("storageLocation.s3 必须是对象")
			}
			if strings.TrimSpace(crud.TextField(s3, "endpoint")) == "" || strings.TrimSpace(crud.TextField(s3, "bucket")) == "" {
				return fmt.Errorf("storageLocation.s3 必须提供 endpoint 与 bucket")
			}
		}
	}
	resourceSet := strings.TrimSpace(crud.TextField(body, "resourceSetName"))
	if resourceSet == "" {
		resourceSet = "kcloude-full"
	}
	var count int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM `ops_resource_sets` WHERE name = ?", resourceSet).Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("ResourceSet %s 不存在", resourceSet)
	}
	return nil
}

func nextPlatformBackupTime(schedule string) string {
	schedule = strings.TrimSpace(schedule)
	if schedule == "" {
		return ""
	}
	spec, err := cron.ParseStandard(schedule)
	if err != nil {
		return ""
	}
	return spec.Next(time.Now()).UTC().Format(time.RFC3339)
}

func platformRestoreResource() *crud.Resource {
	return &crud.Resource{
		Name:           "platform-restores",
		Table:          "ops_platform_restores",
		NameField:      "name",
		Search:         []string{"name", "backupFilename", "status"},
		Filter:         []string{"status"},
		Sort:           []string{"name", "restoreCompletionTs", "status"},
		IdentityFields: []string{"name"},
		ValidateCreate: func(ctx context.Context, conn *sql.DB, body map[string]any) error {
			if strings.TrimSpace(crud.TextField(body, "backupFilename")) == "" {
				return fmt.Errorf("backupFilename 必填")
			}
			if raw, exists := body["deleteTimeoutSeconds"]; exists && raw != nil {
				value, ok := crud.Int(body, "deleteTimeoutSeconds")
				if !ok || value < 0 {
					return fmt.Errorf("deleteTimeoutSeconds 必须是非负整数")
				}
			}
			return nil
		},
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			if _, exists := body["prune"]; !exists || body["prune"] == nil {
				body["prune"] = true
			}
			if _, exists := body["deleteTimeoutSeconds"]; !exists || body["deleteTimeoutSeconds"] == nil {
				body["deleteTimeoutSeconds"] = 300
			}
			body["status"] = "Pending"
			body["observedGeneration"] = 1
			body["conditions"] = []any{map[string]any{"type": "Reconciling", "status": "True", "reason": "Pending", "message": "恢复任务已提交"}}
			body["createdAt"] = crud.Now()
			body["updatedAt"] = crud.Now()
			return nil
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			return fmt.Errorf("恢复记录是一次性对象，不允许修改；请新建恢复任务")
		},
		BeforeDelete: func(ctx context.Context, current map[string]any) error {
			return fmt.Errorf("恢复记录不允许删除")
		},
		AfterCreate: func(ctx context.Context, conn *sql.DB, id uint64, body map[string]any) error {
			go executePlatformRestore(context.Background(), conn, id, cloneRecord(body))
			return nil
		},
	}
}

func ensurePlatformBackupSchema(ctx context.Context, conn *sql.DB) error {
	for _, table := range []string{platformJobTable, "ops_scan_benchmarks", "ops_backup_jobs"} {
		_, err := conn.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS `"+table+"` ("+
			"id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,"+
			"name VARCHAR(255) NOT NULL DEFAULT '',"+
			"data JSON NOT NULL,"+
			"created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,"+
			"updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,"+
			"identity_key VARCHAR(768) GENERATED ALWAYS AS (CONCAT_WS('/', name)) STORED,"+
			"PRIMARY KEY (id),"+
			"KEY idx_name (name),"+
			"UNIQUE KEY uniq_identity (identity_key)"+
			") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci")
		if err != nil {
			return err
		}
	}
	return nil
}

func ensureBuiltinResourceSets(ctx context.Context, conn *sql.DB) error {
	var count int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM `ops_resource_sets` WHERE name = 'kcloude-full'").Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	body := map[string]any{
		"name": "kcloude-full", "description": "Kcloude 全量平台数据（全部表、设置、密钥材料与认证配置）", "builtin": true,
		"selectors": map[string]any{
			"tables": []any{}, "excludeTables": []any{},
			"includeSettings": true, "includeKeyMaterial": true, "includeAuthProviders": true,
		},
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, "INSERT INTO `ops_resource_sets` (name, data) VALUES (?, ?)", "kcloude-full", raw)
	return err
}

func resolveResourceSetTables(ctx context.Context, conn *sql.DB, name string) ([]string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "kcloude-full"
	}
	var raw []byte
	if err := conn.QueryRowContext(ctx, "SELECT data FROM `ops_resource_sets` WHERE name = ? ORDER BY id LIMIT 1", name).Scan(&raw); err != nil {
		return nil, fmt.Errorf("ResourceSet %s 不存在", name)
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	selectors, _ := data["selectors"].(map[string]any)
	allTables := make([]string, 0)
	rows, err := conn.QueryContext(ctx, "SELECT table_name FROM information_schema.tables WHERE table_schema = DATABASE() AND table_type = 'BASE TABLE' ORDER BY table_name")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err == nil {
			allTables = append(allTables, table)
		}
	}
	_ = rows.Close()
	return selectResourceSetTables(allTables, selectors), nil
}

func selectResourceSetTables(allTables []string, selectors map[string]any) []string {
	selected := make([]string, 0)
	seen := map[string]bool{}
	add := func(table string) {
		table = strings.TrimSpace(table)
		if table == "" || seen[table] || table == platformJobTable || table == "ops_platform_restores" || table == "ops_backup_jobs" {
			return
		}
		seen[table] = true
		selected = append(selected, table)
	}
	tables, _ := stringList(selectors["tables"])
	if len(tables) == 0 {
		for _, table := range allTables {
			add(table)
		}
	} else {
		for _, table := range tables {
			add(table)
		}
	}
	if boolValue(selectors["includeSettings"]) {
		add("system_settings")
	}
	if boolValue(selectors["includeKeyMaterial"]) {
		add("system_token_secrets")
	}
	if boolValue(selectors["includeAuthProviders"]) {
		add("security_auth_configs")
	}
	excludes, _ := stringList(selectors["excludeTables"])
	excludeSet := map[string]bool{}
	for _, table := range excludes {
		excludeSet[strings.TrimSpace(table)] = true
	}
	out := make([]string, 0, len(selected))
	for _, table := range selected {
		if !excludeSet[table] {
			out = append(out, table)
		}
	}
	sort.Strings(out)
	return out
}

func stringList(raw any) ([]string, bool) {
	switch value := raw.(type) {
	case []string:
		return value, true
	case []any:
		out := make([]string, 0, len(value))
		for _, item := range value {
			out = append(out, fmt.Sprint(item))
		}
		return out, true
	default:
		return nil, false
	}
}

func boolValue(raw any) bool {
	value, _ := raw.(bool)
	return value
}

func loadManagementSecret(ctx context.Context, name string) (map[string][]byte, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("Secret 名称不能为空")
	}
	namespace := strings.TrimSpace(config.Get("BACKUP_SECRET_NAMESPACE", "default"))
	if strings.Contains(name, "/") {
		parts := strings.SplitN(name, "/", 2)
		namespace, name = parts[0], parts[1]
	}
	cluster := strings.TrimSpace(config.Get("BACKUP_MANAGEMENT_CLUSTER", "orbstack"))
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return nil, fmt.Errorf("连接管理集群 %s 失败: %w", cluster, err)
	}
	secret, err := clients.Kube.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 Secret %s/%s 失败: %w", namespace, name, err)
	}
	return secret.Data, nil
}

func secretValue(data map[string][]byte, keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(string(data[key])); value != "" {
			return value
		}
	}
	if len(data) == 1 {
		for _, value := range data {
			return strings.TrimSpace(string(value))
		}
	}
	return ""
}

func resolveEncryptionKey(ctx context.Context, name string) ([]byte, error) {
	data, err := loadManagementSecret(ctx, name)
	if err != nil {
		return nil, err
	}
	value := secretValue(data, "key", "encryptionKey", "encryption-config.yaml", "config")
	if value == "" {
		return nil, fmt.Errorf("Secret %s 中没有可用的加密密钥", name)
	}
	sum := sha256.Sum256([]byte(value))
	return sum[:], nil
}

func encryptPlatformBackup(plain, key []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	sealed := gcm.Seal(nonce, nonce, plain, nil)
	return []byte(platformEncPrefix + base64.StdEncoding.EncodeToString(sealed)), nil
}

func decryptPlatformBackup(data, key []byte) ([]byte, error) {
	text := strings.TrimSpace(string(data))
	if !strings.HasPrefix(text, platformEncPrefix) {
		return data, nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(text, platformEncPrefix))
	if err != nil {
		return nil, fmt.Errorf("备份密文解码失败: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(raw) < gcm.NonceSize() {
		return nil, fmt.Errorf("备份密文长度无效")
	}
	nonce, ciphertext := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("备份解密失败: %w", err)
	}
	return plain, nil
}

func storageS3Config(location map[string]any) (s3Config, bool) {
	if location == nil {
		return s3Config{}, false
	}
	raw, exists := location["s3"]
	if !exists || raw == nil {
		return s3Config{}, false
	}
	obj, ok := raw.(map[string]any)
	if !ok || len(obj) == 0 {
		return s3Config{}, false
	}
	cfg := s3Config{
		Endpoint:              crud.TextField(obj, "endpoint"),
		Bucket:                crud.TextField(obj, "bucket"),
		Region:                crud.TextField(obj, "region"),
		Folder:                crud.TextField(obj, "folder"),
		AccessKeySecretName:   crud.TextField(obj, "accessKeySecretName"),
		SecretKeySecretName:   crud.TextField(obj, "secretKeySecretName"),
		EndpointCA:            crud.TextField(obj, "endpointCA"),
		InsecureSkipTLSVerify: boolValue(obj["insecureSkipTLSVerify"]),
	}
	return cfg, cfg.Endpoint != "" || cfg.Bucket != ""
}

func s3ClientForConfig(ctx context.Context, cfg s3Config) (*s3Client, error) {
	accessKey := strings.TrimSpace(config.Get("AWS_ACCESS_KEY_ID", ""))
	secretKey := strings.TrimSpace(config.Get("AWS_SECRET_ACCESS_KEY", ""))
	if cfg.AccessKeySecretName != "" {
		data, err := loadManagementSecret(ctx, cfg.AccessKeySecretName)
		if err != nil {
			return nil, err
		}
		accessKey = secretValue(data, "accessKey", "accessKeyId", "AWS_ACCESS_KEY_ID")
	}
	if cfg.SecretKeySecretName != "" {
		data, err := loadManagementSecret(ctx, cfg.SecretKeySecretName)
		if err != nil {
			return nil, err
		}
		secretKey = secretValue(data, "secretKey", "secretAccessKey", "AWS_SECRET_ACCESS_KEY")
	}
	if accessKey == "" {
		accessKey = strings.TrimSpace(config.Get("MINIO_ROOT_USER", ""))
	}
	if secretKey == "" {
		secretKey = strings.TrimSpace(config.Get("MINIO_ROOT_PASSWORD", ""))
	}
	return newS3Client(cfg, accessKey, secretKey)
}

func writePlatformBackupFile(ctx context.Context, location map[string]any, filename string, data []byte) error {
	if cfg, ok := storageS3Config(location); ok {
		client, err := s3ClientForConfig(ctx, cfg)
		if err != nil {
			return err
		}
		return client.putObject(ctx, filename, data, "application/octet-stream")
	}
	dir := platformBackupDirPath()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, filename), data, 0o600)
}

func readPlatformBackupFile(ctx context.Context, location map[string]any, filename string) ([]byte, error) {
	if cfg, ok := storageS3Config(location); ok {
		client, err := s3ClientForConfig(ctx, cfg)
		if err != nil {
			return nil, err
		}
		return client.getObject(ctx, filename)
	}
	return os.ReadFile(filepath.Join(platformBackupDirPath(), filename))
}

func deletePlatformBackupFile(ctx context.Context, location map[string]any, filename string) error {
	if cfg, ok := storageS3Config(location); ok {
		client, err := s3ClientForConfig(ctx, cfg)
		if err != nil {
			return err
		}
		return client.deleteObject(ctx, filename)
	}
	return os.Remove(filepath.Join(platformBackupDirPath(), filename))
}

func listPlatformBackupFiles(ctx context.Context, location map[string]any, prefix string) ([]map[string]any, error) {
	out := make([]map[string]any, 0)
	if cfg, ok := storageS3Config(location); ok {
		client, err := s3ClientForConfig(ctx, cfg)
		if err != nil {
			return nil, err
		}
		objects, err := client.listObjects(ctx, prefix)
		if err != nil {
			return nil, err
		}
		folderPrefix := strings.Trim(cfg.Folder, "/")
		for _, obj := range objects {
			name := obj.Key
			if folderPrefix != "" {
				name = strings.TrimPrefix(name, folderPrefix+"/")
			}
			out = append(out, map[string]any{
				"name": name, "size": obj.Size, "time": obj.LastModified,
				"encrypted": strings.HasSuffix(name, ".enc"),
			})
		}
		return out, nil
	}
	dir := platformBackupDirPath()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		out = append(out, map[string]any{
			"name": entry.Name(), "size": info.Size(), "time": info.ModTime().UTC().Format(time.RFC3339),
			"encrypted": strings.HasSuffix(entry.Name(), ".enc"),
		})
	}
	sort.Slice(out, func(i, j int) bool { return fmt.Sprint(out[i]["time"]) > fmt.Sprint(out[j]["time"]) })
	return out, nil
}

func exportPlatformTables(ctx context.Context, conn *sql.DB, tables []string) (map[string]any, map[string]int, error) {
	result := map[string]any{}
	counts := map[string]int{}
	for _, table := range tables {
		var exists int
		if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?", table).Scan(&exists); err != nil {
			return nil, nil, err
		}
		if exists == 0 {
			continue
		}
		rows, err := conn.QueryContext(ctx, "SELECT * FROM `"+table+"`")
		if err != nil {
			return nil, nil, fmt.Errorf("导出表 %s 失败: %w", table, err)
		}
		columns, err := rows.Columns()
		if err != nil {
			_ = rows.Close()
			return nil, nil, err
		}
		items := make([]map[string]any, 0)
		for rows.Next() {
			values := make([]any, len(columns))
			ptrs := make([]any, len(columns))
			for i := range values {
				ptrs[i] = &values[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			row := map[string]any{}
			for i, column := range columns {
				switch value := values[i].(type) {
				case []byte:
					row[column] = string(value)
				case time.Time:
					row[column] = value.Format("2006-01-02 15:04:05")
				default:
					row[column] = value
				}
			}
			items = append(items, row)
		}
		_ = rows.Close()
		result[table] = items
		counts[table] = len(items)
	}
	return result, counts, nil
}

func restorePlatformTables(ctx context.Context, conn *sql.DB, tables map[string]any, prune, ignoreErrors bool) (map[string]any, error) {
	summary := map[string]any{"tables": 0, "rows": 0, "prune": prune, "skipped": []string{}}
	skipped := make([]string, 0)
	for table, rawRows := range tables {
		rows, ok := rawRows.([]any)
		if !ok {
			continue
		}
		var exists int
		if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?", table).Scan(&exists); err != nil {
			return summary, err
		}
		if exists == 0 {
			skipped = append(skipped, table)
			continue
		}
		columns, err := insertableColumns(ctx, conn, table)
		if err != nil {
			return summary, err
		}
		columnSet := map[string]bool{}
		for _, column := range columns {
			columnSet[column] = true
		}
		if prune {
			if _, err := conn.ExecContext(ctx, "DELETE FROM `"+table+"`"); err != nil {
				if ignoreErrors {
					skipped = append(skipped, table)
					continue
				}
				return summary, fmt.Errorf("清空表 %s 失败: %w", table, err)
			}
		}
		inserted := 0
		for _, rawRow := range rows {
			row, ok := rawRow.(map[string]any)
			if !ok {
				continue
			}
			cols := make([]string, 0, len(row))
			vals := make([]any, 0, len(row))
			for _, column := range columns {
				value, exists := row[column]
				if !exists {
					continue
				}
				cols = append(cols, "`"+column+"`")
				vals = append(vals, value)
			}
			if len(cols) == 0 {
				continue
			}
			if !prune {
				if id, exists := row["id"]; exists {
					_, _ = conn.ExecContext(ctx, "DELETE FROM `"+table+"` WHERE id = ?", id)
				}
			}
			placeholders := strings.TrimRight(strings.Repeat("?,", len(cols)), ",")
			query := fmt.Sprintf("INSERT INTO `%s` (%s) VALUES (%s)", table, strings.Join(cols, ","), placeholders)
			if _, err := conn.ExecContext(ctx, query, vals...); err != nil {
				if ignoreErrors {
					continue
				}
				return summary, fmt.Errorf("恢复表 %s 失败: %w", table, err)
			}
			inserted++
		}
		summary["tables"] = summary["tables"].(int) + 1
		summary["rows"] = summary["rows"].(int) + inserted
	}
	summary["skipped"] = skipped
	return summary, nil
}

func insertableColumns(ctx context.Context, conn *sql.DB, table string) ([]string, error) {
	rows, err := conn.QueryContext(ctx, "SELECT column_name, extra FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? ORDER BY ordinal_position", table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var name, extra string
		if err := rows.Scan(&name, &extra); err != nil {
			continue
		}
		if strings.Contains(strings.ToUpper(extra), "GENERATED") {
			continue
		}
		out = append(out, name)
	}
	return out, nil
}

func bumpAllOpsCaches(ctx context.Context, conn *sql.DB) {
	client := opsCache
	if client == nil {
		client = cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0)
	}
	rows, err := conn.QueryContext(ctx, "SELECT table_name FROM information_schema.tables WHERE table_schema = DATABASE() AND table_type = 'BASE TABLE'")
	if err != nil {
		return
	}
	tables := make([]string, 0)
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err == nil {
			tables = append(tables, table)
		}
	}
	_ = rows.Close()
	for _, table := range tables {
		client.Bump(ctx, "kcloudde:crud:"+table+":ver")
	}
}

func runPlatformBackup(ctx context.Context, conn *sql.DB, backup map[string]any) (string, map[string]any, int64, error) {
	name := strings.TrimSpace(crud.TextField(backup, "name"))
	if name == "" {
		return "", nil, 0, fmt.Errorf("缺少备份策略名称")
	}
	tables, err := resolveResourceSetTables(ctx, conn, crud.TextField(backup, "resourceSetName"))
	if err != nil {
		return "", nil, 0, err
	}
	exported, counts, err := exportPlatformTables(ctx, conn, tables)
	if err != nil {
		return "", nil, 0, err
	}
	manifest := map[string]any{
		"version": platformBackupVersion, "schemaVersion": "p4b", "createdAt": time.Now().UTC().Format(time.RFC3339),
		"backup": name, "tables": counts,
	}
	payload := map[string]any{"manifest": manifest, "tables": exported}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", nil, 0, err
	}
	filename := fmt.Sprintf("%s-%s.json", sanitizeKubeName(name), time.Now().UTC().Format("20060102T150405Z"))
	if secretName := strings.TrimSpace(crud.TextField(backup, "encryptionSecretName")); secretName != "" {
		key, err := resolveEncryptionKey(ctx, secretName)
		if err != nil {
			return "", nil, 0, err
		}
		raw, err = encryptPlatformBackup(raw, key)
		if err != nil {
			return "", nil, 0, err
		}
		filename += ".enc"
	}
	location, _ := backup["storageLocation"].(map[string]any)
	if err := writePlatformBackupFile(ctx, location, filename, raw); err != nil {
		return "", nil, 0, err
	}
	retention := 10
	if value, ok := crud.Int(backup, "retentionCount"); ok && value > 0 {
		retention = value
	}
	files, err := listPlatformBackupFiles(ctx, location, sanitizeKubeName(name)+"-")
	if err == nil && len(files) > retention {
		sort.Slice(files, func(i, j int) bool { return fmt.Sprint(files[i]["time"]) < fmt.Sprint(files[j]["time"]) })
		for _, file := range files[:len(files)-retention] {
			_ = deletePlatformBackupFile(ctx, location, fmt.Sprint(file["name"]))
		}
	}
	summary := map[string]any{"tables": len(counts), "rows": 0, "encrypted": strings.HasSuffix(filename, ".enc")}
	for _, count := range counts {
		summary["rows"] = summary["rows"].(int) + count
	}
	return filename, summary, int64(len(raw)), nil
}

func updatePlatformRecord(ctx context.Context, conn *sql.DB, table string, id uint64, data map[string]any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, "UPDATE `"+table+"` SET data = ? WHERE id = ?", raw, id)
	return err
}

func loadPlatformRecord(ctx context.Context, conn *sql.DB, table string, id uint64) (map[string]any, error) {
	var raw []byte
	if err := conn.QueryRowContext(ctx, "SELECT data FROM `"+table+"` WHERE id = ?", id).Scan(&raw); err != nil {
		return nil, err
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	data["_id"] = id
	return data, nil
}

func hasActivePlatformJob(ctx context.Context, conn *sql.DB, backupID uint64) bool {
	var count int
	_ = conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM `"+platformJobTable+"` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.backupId')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.status')) IN ('Pending','Running')", fmt.Sprint(backupID)).Scan(&count)
	return count > 0
}

func insertPlatformJob(ctx context.Context, conn *sql.DB, backupID uint64, backupName string) (string, error) {
	jobName := fmt.Sprintf("platform-backup-%d-%d", backupID, time.Now().UnixNano())
	body := map[string]any{
		"name": jobName, "backupId": backupID, "backupName": backupName, "status": "Pending",
		"createdAt": crud.Now(), "startedAt": "", "finishedAt": "", "error": "", "filename": "", "summary": map[string]any{},
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	if _, err := conn.ExecContext(ctx, "INSERT INTO `"+platformJobTable+"` (name, data) VALUES (?, ?)", jobName, raw); err != nil {
		return "", err
	}
	return jobName, nil
}

func runPlatformBackupNowAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	if hasActivePlatformJob(ctx, a.DB, a.ID) {
		return nil, &crud.ConflictError{Message: "该备份策略已有运行中的任务，请稍后刷新查看结果"}
	}
	jobName, err := insertPlatformJob(ctx, a.DB, a.ID, crud.TextField(a.Current, "name"))
	if err != nil {
		return nil, err
	}
	a.Current["status"] = "Reconciling"
	a.Current["updatedAt"] = crud.Now()
	if _, err := a.Save(ctx); err != nil {
		return nil, err
	}
	return map[string]any{"name": jobName, "started": true, "message": "平台备份任务已进入队列"}, nil
}

func processPlatformBackupJobs(ctx context.Context, conn *sql.DB) {
	// 回收超时运行中的任务，避免进程重启后任务永久卡住。
	rows, err := conn.QueryContext(ctx, "SELECT id, data FROM `"+platformJobTable+"` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.status')) = 'Running'")
	if err == nil {
		for rows.Next() {
			var id uint64
			var raw []byte
			if err := rows.Scan(&id, &raw); err != nil {
				continue
			}
			data := map[string]any{}
			if json.Unmarshal(raw, &data) != nil {
				continue
			}
			started, _ := time.Parse("2006-01-02 15:04:05", crud.TextField(data, "startedAt"))
			if !started.IsZero() && time.Since(started) < 30*time.Minute {
				continue
			}
			data["status"] = "Failed"
			data["error"] = "任务执行超时"
			data["finishedAt"] = crud.Now()
			_ = updatePlatformRecord(ctx, conn, platformJobTable, id, data)
		}
		_ = rows.Close()
	}
	// 入队到期策略。
	backups, err := loadScheduledRecords(ctx, conn, "ops_platform_backups")
	if err == nil {
		now := time.Now()
		for _, item := range backups {
			if strings.EqualFold(crud.TextField(item.data, "status"), "Paused") {
				continue
			}
			schedule := strings.TrimSpace(crud.TextField(item.data, "schedule"))
			if schedule == "" {
				continue
			}
			nextRaw := strings.TrimSpace(crud.TextField(item.data, "nextSnapshotAt"))
			next, _ := time.Parse(time.RFC3339, nextRaw)
			if !next.IsZero() && now.Before(next) {
				continue
			}
			if hasActivePlatformJob(ctx, conn, item.id) {
				continue
			}
			if _, err := insertPlatformJob(ctx, conn, item.id, crud.TextField(item.data, "name")); err != nil {
				logger.Printf("[ops] 入队平台备份任务失败: %v", err)
				continue
			}
			item.data["status"] = "Reconciling"
			item.data["nextSnapshotAt"] = nextPlatformBackupTime(schedule)
			item.data["updatedAt"] = crud.Now()
			_ = updatePlatformRecord(ctx, conn, "ops_platform_backups", item.id, item.data)
		}
	}
	// 执行一个待处理任务。
	var jobID uint64
	var jobRaw []byte
	err = conn.QueryRowContext(ctx, "SELECT id, data FROM `"+platformJobTable+"` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.status')) = 'Pending' ORDER BY id LIMIT 1").Scan(&jobID, &jobRaw)
	if err != nil {
		return
	}
	job := map[string]any{}
	if json.Unmarshal(jobRaw, &job) != nil {
		return
	}
	job["status"] = "Running"
	job["startedAt"] = crud.Now()
	_ = updatePlatformRecord(ctx, conn, platformJobTable, jobID, job)
	backupID, _ := crud.Int(job, "backupId")
	backup, err := loadPlatformRecord(ctx, conn, "ops_platform_backups", uint64(backupID))
	if err != nil {
		job["status"] = "Failed"
		job["error"] = "备份策略不存在"
		job["finishedAt"] = crud.Now()
		_ = updatePlatformRecord(ctx, conn, platformJobTable, jobID, job)
		return
	}
	filename, summary, size, runErr := runPlatformBackup(ctx, conn, backup)
	now := crud.Now()
	if runErr != nil {
		backup["status"] = "Stalled"
		backup["conditions"] = []any{map[string]any{"type": "Ready", "status": "False", "reason": "BackupFailed", "message": runErr.Error()}}
		backup["lastError"] = runErr.Error()
		backup["updatedAt"] = now
		job["status"] = "Failed"
		job["error"] = runErr.Error()
		notifyBackupStalled(context.Background(), "", crud.TextField(backup, "name"), runErr.Error())
	} else {
		backup["status"] = "Ready"
		backup["conditions"] = []any{
			map[string]any{"type": "Ready", "status": "True", "reason": "BackupCompleted", "message": "备份完成"},
			map[string]any{"type": "Uploaded", "status": "True", "reason": "Uploaded", "message": "备份文件已写入存储"},
		}
		backup["lastSnapshotTs"] = now
		backup["filename"] = filename
		backup["summary"] = summary
		backup["size"] = size
		backup["lastError"] = ""
		backup["observedGeneration"] = backup["generation"]
		backup["updatedAt"] = now
		job["status"] = "Done"
		job["filename"] = filename
		job["summary"] = summary
	}
	job["finishedAt"] = now
	_ = updatePlatformRecord(ctx, conn, "ops_platform_backups", uint64(backupID), backup)
	_ = updatePlatformRecord(ctx, conn, platformJobTable, jobID, job)
	if opsCache != nil {
		opsCache.Bump(ctx, "kcloudde:crud:ops_platform_backups:ver")
	}
}

func startPlatformBackupWorker(conn *sql.DB, cacheClient *cache.Client) {
	opsCache = cacheClient
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			processPlatformBackupJobs(ctx, conn)
			cancel()
		}
	}()
}

func executePlatformRestore(ctx context.Context, conn *sql.DB, id uint64, restore map[string]any) {
	restore["status"] = "Reconciling"
	restore["conditions"] = []any{map[string]any{"type": "Reconciling", "status": "True", "reason": "Restoring", "message": "正在恢复平台数据"}}
	restore["updatedAt"] = crud.Now()
	_ = updatePlatformRecord(ctx, conn, "ops_platform_restores", id, restore)
	filename := strings.TrimSpace(crud.TextField(restore, "backupFilename"))
	location, _ := restore["storageLocation"].(map[string]any)
	raw, err := readPlatformBackupFile(ctx, location, filename)
	if err == nil {
		if secretName := strings.TrimSpace(crud.TextField(restore, "encryptionSecretName")); secretName != "" {
			key, keyErr := resolveEncryptionKey(ctx, secretName)
			if keyErr != nil {
				err = keyErr
			} else {
				raw, err = decryptPlatformBackup(raw, key)
			}
		} else if strings.HasPrefix(strings.TrimSpace(string(raw)), platformEncPrefix) {
			err = fmt.Errorf("备份文件已加密，必须提供 encryptionSecretName")
		}
	}
	var summary map[string]any
	if err == nil {
		payload := map[string]any{}
		if err = json.Unmarshal(raw, &payload); err == nil {
			manifest, _ := payload["manifest"].(map[string]any)
			if crud.TextField(manifest, "version") != platformBackupVersion {
				err = fmt.Errorf("备份 manifest 版本不兼容: %s", crud.TextField(manifest, "version"))
			} else {
				tables, _ := payload["tables"].(map[string]any)
				prune := true
				if value, ok := restore["prune"].(bool); ok {
					prune = value
				}
				ignoreErrors, _ := restore["ignoreErrors"].(bool)
				summary, err = restorePlatformTables(ctx, conn, tables, prune, ignoreErrors)
			}
		}
	}
	now := crud.Now()
	if err != nil {
		restore["status"] = "Stalled"
		restore["conditions"] = []any{map[string]any{"type": "Stalled", "status": "True", "reason": "RestoreFailed", "message": err.Error()}}
		restore["lastError"] = err.Error()
	} else {
		restore["status"] = "Ready"
		restore["conditions"] = []any{
			map[string]any{"type": "Reconciling", "status": "False", "reason": "Completed", "message": "恢复完成"},
			map[string]any{"type": "Ready", "status": "True", "reason": "RestoreCompleted", "message": "恢复完成"},
		}
		restore["restoreCompletionTs"] = now
		restore["backupSource"] = filename
		restore["summary"] = summary
		restore["lastError"] = ""
		bumpAllOpsCaches(ctx, conn)
	}
	restore["updatedAt"] = now
	_ = updatePlatformRecord(ctx, conn, "ops_platform_restores", id, restore)
	if opsCache != nil {
		opsCache.Bump(ctx, "kcloudde:crud:ops_platform_restores:ver")
	}
}

func platformBackupFilesHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		id, err := strconv.ParseUint(string(c.Param("id")), 10, 64)
		if err != nil || id == 0 {
			response.Fail(c, http.StatusBadRequest, "无效的 ID")
			return
		}
		backup, err := loadPlatformRecord(ctx, conn, "ops_platform_backups", id)
		if err == sql.ErrNoRows {
			response.Fail(c, http.StatusNotFound, "备份策略不存在")
			return
		}
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取备份策略失败")
			return
		}
		location, _ := backup["storageLocation"].(map[string]any)
		files, err := listPlatformBackupFiles(ctx, location, sanitizeKubeName(crud.TextField(backup, "name"))+"-")
		if err != nil {
			response.Fail(c, http.StatusBadGateway, "读取备份文件失败: "+err.Error())
			return
		}
		response.OK(c, files)
	}
}

func platformStorageBrowseHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		location := map[string]any{}
		if endpoint := strings.TrimSpace(string(c.Query("endpoint"))); endpoint != "" {
			location["s3"] = map[string]any{
				"endpoint": endpoint, "bucket": strings.TrimSpace(string(c.Query("bucket"))),
				"region": strings.TrimSpace(string(c.Query("region"))), "folder": strings.TrimSpace(string(c.Query("folder"))),
				"accessKeySecretName":   strings.TrimSpace(string(c.Query("accessKeySecretName"))),
				"secretKeySecretName":   strings.TrimSpace(string(c.Query("secretKeySecretName"))),
				"endpointCA":            strings.TrimSpace(string(c.Query("endpointCA"))),
				"insecureSkipTLSVerify": strings.EqualFold(strings.TrimSpace(string(c.Query("insecureSkipTLSVerify"))), "true"),
			}
		}
		prefix := strings.TrimSpace(string(c.Query("prefix")))
		files, err := listPlatformBackupFiles(ctx, location, prefix)
		if err != nil {
			response.Fail(c, http.StatusBadGateway, "浏览备份存储失败: "+err.Error())
			return
		}
		response.OK(c, files)
	}
}

var _ = corev1.Secret{}
