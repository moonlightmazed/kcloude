package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
)

var (
	workloadDB         *sql.DB
	catalogRepoMu      sync.Mutex
	catalogRefreshTick = 30 * time.Second
)

func catalogRepoResource() *crud.Resource {
	return &crud.Resource{
		Name:           "catalog-repos",
		Table:          "workload_catalog_repos",
		NameField:      "name",
		IdentityFields: []string{"name"},
		Hidden:         []string{"passwordEnc", "sshPrivateKeyEnc"},
		Search:         []string{"name", "url", "type", "status", "description"},
		Filter:         []string{"type", "status", "enabled"},
		Sort:           []string{"name", "status", "chartCount", "lastSyncAt"},
		Numeric:        []string{"chartCount", "versionCount"},
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			return prepareCatalogRepo(ctx, body)
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			merged := mergeWorkloadFields(current, body)
			for key, value := range merged {
				if key != "_id" {
					body[key] = value
				}
			}
			return prepareCatalogRepo(ctx, body)
		},
		Actions: map[string]crud.ActionFunc{
			"refresh": catalogRepoRefreshAction,
			"enable":  catalogRepoEnableAction,
			"disable": catalogRepoDisableAction,
			"info":    catalogRepoInfoAction,
		},
	}
}

// catalogRepoConfig 是从 Catalog 记录解析出的运行时连接配置。
// 密码和私钥只在内存中解密，落库字段由 CRUD 隐藏。
type catalogRepoConfig struct {
	Type                  string
	URL                   string
	GitRepo               string
	GitBranch             string
	CABundle              string
	Username              string
	Password              string
	PrivateKey            string
	KnownHosts            string
	InsecurePlainHTTP     bool
	InsecureSkipTLSVerify bool
	DisableSameOrigin     bool
}

func normalizeCatalogRepo(body map[string]any) error {
	name := mapString(body, "name", "")
	if name == "" {
		return fmt.Errorf("Catalog 仓库名称不能为空")
	}
	repoType := strings.ToLower(mapString(body, "type", "helm"))
	if repoType == "" || repoType == "http" {
		repoType = "helm"
	}
	body["name"] = name
	body["type"] = repoType
	body["description"] = mapString(body, "description", "")
	for _, key := range []string{"insecurePlainHttp", "insecureSkipTLSVerify", "disableSameOriginCheck"} {
		if _, exists := body[key]; !exists {
			continue
		}
		value, ok := crud.Bool(body, key)
		if !ok {
			return fmt.Errorf("字段 %s 必须是布尔值", key)
		}
		body[key] = value
	}
	if err := normalizeCatalogRepoCommon(body, repoType); err != nil {
		return err
	}
	if clear, _ := crud.Bool(body, "clearCredentials"); clear {
		delete(body, "username")
		delete(body, "passwordEnc")
		delete(body, "sshPrivateKeyEnc")
		delete(body, "sshKnownHosts")
		delete(body, "clearCredentials")
	}
	if username := mapString(body, "username", ""); username != "" {
		body["username"] = username
	} else {
		delete(body, "username")
	}
	if raw, ok := body["password"].(string); ok {
		if strings.TrimSpace(raw) != "" {
			encrypted, err := kubeclient.EncryptSecret(raw)
			if err != nil {
				return fmt.Errorf("加密 Catalog 密码失败: %w", err)
			}
			body["passwordEnc"] = encrypted
		}
		delete(body, "password")
	}
	if raw, ok := body["sshPrivateKey"].(string); ok {
		if strings.TrimSpace(raw) != "" {
			encrypted, err := kubeclient.EncryptSecret(raw)
			if err != nil {
				return fmt.Errorf("加密 Catalog SSH 私钥失败: %w", err)
			}
			body["sshPrivateKeyEnc"] = encrypted
		}
		delete(body, "sshPrivateKey")
	}
	if branch := mapString(body, "branch", ""); branch != "" {
		body["gitBranch"] = branch
		delete(body, "branch")
	}
	if repoType == "helm" {
		repoURL := strings.TrimRight(mapString(body, "url", ""), "/")
		u, err := url.Parse(repoURL)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return fmt.Errorf("Helm HTTP 仓库 URL 必须为 http/https 地址")
		}
		body["url"] = repoURL
		body["insecurePlainHttp"] = false
		body["insecureSkipTLSVerify"] = mapBool(body, "insecureSkipTLSVerify")
		body["disableSameOriginCheck"] = mapBool(body, "disableSameOriginCheck")
		delete(body, "gitRepo")
		delete(body, "gitBranch")
		delete(body, "sshPrivateKeyEnc")
		delete(body, "sshKnownHosts")
		return nil
	}
	if repoType == "oci" {
		repoURL := strings.TrimRight(mapString(body, "url", ""), "/")
		if _, _, _, err := parseOCIRepositoryURL(repoURL); err != nil {
			return err
		}
		body["url"] = repoURL
		body["insecurePlainHttp"] = mapBool(body, "insecurePlainHttp")
		body["insecureSkipTLSVerify"] = mapBool(body, "insecureSkipTLSVerify")
		delete(body, "gitRepo")
		delete(body, "gitBranch")
		delete(body, "sshPrivateKeyEnc")
		delete(body, "sshKnownHosts")
		return nil
	}
	if repoType == "git" {
		gitRepo := mapString(body, "gitRepo", mapString(body, "url", ""))
		if gitRepo == "" {
			return fmt.Errorf("Git Catalog 仓库地址不能为空")
		}
		if !allowedGitCatalogRepo(gitRepo) {
			return fmt.Errorf("Git Catalog 仅支持 http(s)/ssh/git@ 仓库地址（本地路径需设置 CATALOG_ALLOW_LOCAL=1）")
		}
		if mapBool(body, "insecurePlainHttp") {
			return fmt.Errorf("insecurePlainHttp 仅适用于 OCI 仓库")
		}
		body["gitRepo"] = gitRepo
		body["gitBranch"] = mapString(body, "gitBranch", "")
		body["url"] = gitRepo
		body["insecurePlainHttp"] = false
		return nil
	}
	return fmt.Errorf("不支持的 Catalog 类型 %s，仅支持 helm/oci/git", repoType)
}

func normalizeCatalogRepoCommon(body map[string]any, repoType string) error {
	if raw, exists := body["enabled"]; exists && raw != nil {
		value, ok := crud.Bool(body, "enabled")
		if !ok {
			return fmt.Errorf("字段 enabled 必须是布尔值")
		}
		body["enabled"] = value
	} else {
		body["enabled"] = true
	}
	defaultInterval := 3600
	if repoType == "oci" {
		defaultInterval = 86400
	}
	interval := defaultInterval
	if raw, exists := body["refreshInterval"]; exists && raw != nil {
		value, ok := crud.Int(body, "refreshInterval")
		if !ok {
			return fmt.Errorf("字段 refreshInterval 必须是整数秒")
		}
		if value > 0 {
			interval = value
		}
	}
	body["refreshInterval"] = interval
	defaultMin, defaultMax, defaultRetries := 300, 1200, 3
	if repoType == "oci" {
		defaultMin, defaultMax, defaultRetries = 1, 5, 5
	}
	backoff := map[string]any{"minWait": defaultMin, "maxWait": defaultMax, "maxRetries": defaultRetries}
	if raw, exists := body["exponentialBackOffValues"]; exists && raw != nil {
		values, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("字段 exponentialBackOffValues 必须是对象")
		}
		if value, present := values["minWait"]; present && value != nil {
			parsed, ok := catalogIntValue(value)
			if !ok || parsed < 1 {
				return fmt.Errorf("exponentialBackOffValues.minWait 必须大于等于 1")
			}
			backoff["minWait"] = parsed
		}
		if value, present := values["maxWait"]; present && value != nil {
			parsed, ok := catalogIntValue(value)
			if !ok || parsed < 1 {
				return fmt.Errorf("exponentialBackOffValues.maxWait 必须大于等于 1")
			}
			backoff["maxWait"] = parsed
		}
		if value, present := values["maxRetries"]; present && value != nil {
			parsed, ok := catalogIntValue(value)
			if !ok || parsed < 0 {
				return fmt.Errorf("exponentialBackOffValues.maxRetries 必须大于等于 0")
			}
			backoff["maxRetries"] = parsed
		}
		if backoff["maxWait"].(int) < backoff["minWait"].(int) {
			return fmt.Errorf("exponentialBackOffValues.maxWait 不能小于 minWait")
		}
	}
	body["exponentialBackOffValues"] = backoff
	body["serviceAccount"] = strings.TrimSpace(mapString(body, "serviceAccount", ""))
	body["serviceAccountNamespace"] = strings.TrimSpace(mapString(body, "serviceAccountNamespace", ""))
	return nil
}

func catalogIntValue(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		if typed != math.Trunc(typed) {
			return 0, false
		}
		return int(typed), true
	case json.Number:
		n, err := typed.Int64()
		return int(n), err == nil
	case string:
		var n int
		if _, err := fmt.Sscan(strings.TrimSpace(typed), &n); err != nil {
			return 0, false
		}
		return n, true
	default:
		return 0, false
	}
}

func mapBool(m map[string]any, key string) bool {
	value, _ := crud.Bool(m, key)
	return value
}

func catalogRepoEnabled(repo map[string]any) bool {
	value, ok := crud.Bool(repo, "enabled")
	if !ok {
		return true
	}
	return value
}

func catalogRepoRefreshInterval(repo map[string]any) time.Duration {
	seconds, ok := crud.Int(repo, "refreshInterval")
	if !ok || seconds <= 0 {
		if strings.EqualFold(mapString(repo, "type", ""), "oci") {
			seconds = 86400
		} else {
			seconds = 3600
		}
	}
	return time.Duration(seconds) * time.Second
}

func catalogBackoffValues(repo map[string]any) (int, int, int) {
	defaultMin, defaultMax, defaultRetries := 300, 1200, 3
	if strings.EqualFold(mapString(repo, "type", ""), "oci") {
		defaultMin, defaultMax, defaultRetries = 1, 5, 5
	}
	values, _ := repo["exponentialBackOffValues"].(map[string]any)
	if values == nil {
		return defaultMin, defaultMax, defaultRetries
	}
	minWait, maxWait, maxRetries := defaultMin, defaultMax, defaultRetries
	if parsed, ok := catalogIntValue(values["minWait"]); ok && parsed >= 1 {
		minWait = parsed
	}
	if parsed, ok := catalogIntValue(values["maxWait"]); ok && parsed >= minWait {
		maxWait = parsed
	}
	if parsed, ok := catalogIntValue(values["maxRetries"]); ok && parsed >= 0 {
		maxRetries = parsed
	}
	return minWait, maxWait, maxRetries
}

func catalogConfigFromRepo(repo map[string]any) (catalogRepoConfig, error) {
	cfg := catalogRepoConfig{
		Type:                  strings.ToLower(mapString(repo, "type", "helm")),
		URL:                   mapString(repo, "url", ""),
		GitRepo:               mapString(repo, "gitRepo", ""),
		GitBranch:             mapString(repo, "gitBranch", ""),
		CABundle:              mapString(repo, "caBundle", ""),
		Username:              mapString(repo, "username", ""),
		KnownHosts:            mapString(repo, "sshKnownHosts", ""),
		InsecurePlainHTTP:     mapBool(repo, "insecurePlainHttp"),
		InsecureSkipTLSVerify: mapBool(repo, "insecureSkipTLSVerify"),
		DisableSameOrigin:     mapBool(repo, "disableSameOriginCheck"),
	}
	if cfg.Type == "" || cfg.Type == "http" {
		cfg.Type = "helm"
	}
	if cfg.Type == "git" && cfg.GitRepo == "" {
		cfg.GitRepo = cfg.URL
	}
	if cfg.URL == "" {
		cfg.URL = cfg.GitRepo
	}
	if encrypted := mapString(repo, "passwordEnc", ""); encrypted != "" {
		password, err := kubeclient.DecryptSecret(encrypted)
		if err != nil {
			return cfg, fmt.Errorf("解密 Catalog 密码失败: %w", err)
		}
		cfg.Password = password
	}
	if encrypted := mapString(repo, "sshPrivateKeyEnc", ""); encrypted != "" {
		privateKey, err := kubeclient.DecryptSecret(encrypted)
		if err != nil {
			return cfg, fmt.Errorf("解密 Catalog SSH 私钥失败: %w", err)
		}
		cfg.PrivateKey = privateKey
	}
	return cfg, nil
}

func prepareCatalogRepo(ctx context.Context, body map[string]any) error {
	if err := normalizeCatalogRepo(body); err != nil {
		return err
	}
	now := crud.Now()
	if mapString(body, "createdAt", "") == "" {
		body["createdAt"] = now
	}
	body["updatedAt"] = now
	generation, _ := crud.Int(body, "generation")
	body["generation"] = generation + 1
	body["observedGeneration"] = 0
	body["numberOfRetries"] = 0
	body["nextRetryAt"] = ""
	if _, exists := body["conditions"]; !exists || body["conditions"] == nil {
		body["conditions"] = []any{}
	}
	if _, exists := body["charts"]; !exists || body["charts"] == nil {
		body["charts"] = []any{}
		body["chartCount"] = 0
		body["versionCount"] = 0
	}
	catalogRepoMu.Lock()
	defer catalogRepoMu.Unlock()
	if !catalogRepoEnabled(body) {
		applyCatalogRepoDisabled(body, now)
		return nil
	}
	return refreshCatalogRepoState(ctx, body, now)
}

func applyCatalogRepoDisabled(body map[string]any, now string) {
	body["status"] = "Disabled"
	delete(body, "error")
	body["numberOfRetries"] = 0
	body["nextRetryAt"] = ""
	generation, _ := crud.Int(body, "generation")
	body["observedGeneration"] = generation
	body["updatedAt"] = now
	setCatalogRepoCondition(body, catalogRepoConditionType(body), "False", "Disabled", "Catalog 仓库已停用", now)
}

func catalogRepoConditionType(repo map[string]any) string {
	if strings.EqualFold(mapString(repo, "type", ""), "oci") {
		return "OCIDownloaded"
	}
	return "Downloaded"
}

func setCatalogRepoCondition(body map[string]any, conditionType, status, reason, message, now string) {
	conditions := []any{}
	switch current := body["conditions"].(type) {
	case []any:
		conditions = append(conditions, current...)
	case []map[string]any:
		for _, item := range current {
			conditions = append(conditions, item)
		}
	}
	found := false
	for i, raw := range conditions {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if mapString(item, "type", "") != conditionType {
			continue
		}
		oldStatus := mapString(item, "status", "")
		item["status"] = status
		item["reason"] = reason
		item["message"] = message
		item["lastUpdateTime"] = now
		if oldStatus != status {
			item["lastTransitionTime"] = now
		}
		conditions[i] = item
		found = true
		break
	}
	if !found {
		conditions = append(conditions, map[string]any{
			"type": conditionType, "status": status, "reason": reason, "message": message,
			"lastUpdateTime": now, "lastTransitionTime": now,
		})
	}
	body["conditions"] = conditions
}

func catalogRepoErrorCode(err error) int {
	if err == nil {
		return 0
	}
	message := strings.ToUpper(err.Error())
	for _, code := range []int{401, 403, 404, 429} {
		if strings.Contains(message, fmt.Sprint(code)) {
			return code
		}
	}
	switch {
	case strings.Contains(message, "UNAUTHORIZED"), strings.Contains(message, "DENIED"), strings.Contains(message, "FORBIDDEN"):
		return 401
	case strings.Contains(message, "NOT_FOUND"), strings.Contains(message, "NOT FOUND"):
		return 404
	case strings.Contains(message, "TOOMANYREQUESTS"), strings.Contains(message, "TOO MANY REQUESTS"):
		return 429
	}
	return 0
}

func catalogRepoBackoffDelay(retries, minWait, maxWait int) time.Duration {
	if retries < 1 {
		retries = 1
	}
	base := float64(minWait) * math.Pow(2, float64(retries-1))
	jitter := 0.8 + rand.Float64()*0.4
	seconds := base * jitter
	if seconds < float64(minWait) {
		seconds = float64(minWait)
	}
	if seconds > float64(maxWait) {
		seconds = float64(maxWait)
	}
	return time.Duration(seconds * float64(time.Second))
}

func refreshCatalogRepoState(ctx context.Context, body map[string]any, now string) error {
	cfg, err := catalogConfigFromRepo(body)
	if err != nil {
		return err
	}
	if !catalogRepoEnabled(body) {
		applyCatalogRepoDisabled(body, now)
		return nil
	}
	var charts []map[string]any
	switch cfg.Type {
	case "helm":
		charts, err = fetchHelmCatalogChartsWithConfig(ctx, cfg)
	case "oci":
		charts, err = fetchOCICatalogCharts(ctx, cfg)
	case "git":
		charts, err = fetchGitCatalogCharts(ctx, cfg)
	default:
		err = fmt.Errorf("不支持的 Catalog 类型 %s", cfg.Type)
	}
	generation, _ := crud.Int(body, "generation")
	if generation <= 0 {
		generation = 1
		body["generation"] = generation
	}
	body["observedGeneration"] = generation
	body["lastSyncAt"] = now
	body["updatedAt"] = now
	conditionType := catalogRepoConditionType(body)
	if err == nil {
		body["status"] = "Active"
		delete(body, "error")
		body["numberOfRetries"] = 0
		body["nextRetryAt"] = ""
		body["charts"] = charts
		names := map[string]bool{}
		for _, item := range charts {
			names[fmt.Sprint(item["name"])] = true
		}
		body["chartCount"] = len(names)
		body["versionCount"] = len(charts)
		setCatalogRepoCondition(body, conditionType, "True", conditionType, "Catalog 仓库刷新成功", now)
		return nil
	}
	body["status"] = "Error"
	body["error"] = err.Error()
	if _, exists := body["charts"]; !exists || body["charts"] == nil {
		body["charts"] = []any{}
		body["chartCount"] = 0
		body["versionCount"] = 0
	}
	minWait, maxWait, maxRetries := catalogBackoffValues(body)
	retries, _ := crud.Int(body, "numberOfRetries")
	code := catalogRepoErrorCode(err)
	reason := "DownloadFailed"
	if cfg.Type == "oci" {
		reason = "OCIDownloadFailed"
	}
	if cfg.Type == "oci" && (code == 401 || code == 403 || code == 404) {
		body["numberOfRetries"] = 0
		body["nextRetryAt"] = ""
	} else if (cfg.Type == "oci" && code == 429) || cfg.Type != "oci" {
		retries++
		if retries > maxRetries {
			body["numberOfRetries"] = 0
			body["nextRetryAt"] = ""
		} else {
			body["numberOfRetries"] = retries
			delay := catalogRepoBackoffDelay(retries, minWait, maxWait)
			body["nextRetryAt"] = time.Now().UTC().Add(delay).Format(time.RFC3339)
		}
	} else {
		body["numberOfRetries"] = 0
		body["nextRetryAt"] = ""
	}
	setCatalogRepoCondition(body, conditionType, "False", reason, err.Error(), now)
	return nil
}

func refreshCatalogRepo(ctx context.Context, body map[string]any) error {
	return refreshCatalogRepoState(ctx, body, crud.Now())
}

func catalogRepoRefreshAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	if err := normalizeCatalogRepo(a.Current); err != nil {
		return nil, err
	}
	if !catalogRepoEnabled(a.Current) {
		return nil, fmt.Errorf("Catalog 仓库已停用，不能刷新")
	}
	catalogRepoMu.Lock()
	defer catalogRepoMu.Unlock()
	if err := refreshCatalogRepoState(ctx, a.Current, crud.Now()); err != nil {
		return nil, err
	}
	saved, err := a.Save(ctx)
	if err != nil {
		return nil, err
	}
	auditCatalogRepo(middleware.ActorFromContext(ctx), "catalog-repo.refresh", mapString(a.Current, "name", ""), "成功")
	return saved, nil
}

func catalogRepoEnableAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	if err := normalizeCatalogRepo(a.Current); err != nil {
		return nil, err
	}
	catalogRepoMu.Lock()
	defer catalogRepoMu.Unlock()
	now := crud.Now()
	generation, _ := crud.Int(a.Current, "generation")
	a.Current["generation"] = generation + 1
	a.Current["observedGeneration"] = 0
	a.Current["numberOfRetries"] = 0
	a.Current["nextRetryAt"] = ""
	a.Current["enabled"] = true
	a.Current["updatedAt"] = now
	if err := refreshCatalogRepoState(ctx, a.Current, now); err != nil {
		return nil, err
	}
	saved, err := a.Save(ctx)
	if err != nil {
		return nil, err
	}
	auditCatalogRepo(middleware.ActorFromContext(ctx), "catalog-repo.enable", mapString(a.Current, "name", ""), "成功")
	return saved, nil
}

func catalogRepoDisableAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	if err := normalizeCatalogRepo(a.Current); err != nil {
		return nil, err
	}
	catalogRepoMu.Lock()
	defer catalogRepoMu.Unlock()
	now := crud.Now()
	a.Current["enabled"] = false
	a.Current["updatedAt"] = now
	applyCatalogRepoDisabled(a.Current, now)
	saved, err := a.Save(ctx)
	if err != nil {
		return nil, err
	}
	auditCatalogRepo(middleware.ActorFromContext(ctx), "catalog-repo.disable", mapString(a.Current, "name", ""), "成功")
	return saved, nil
}

func auditCatalogRepo(actor, action, repo, result string) {
	payload, _ := json.Marshal(map[string]any{
		"actor": actor, "action": action, "resource": "catalog-repos", "detail": repo, "result": result,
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
		logger.Printf("[workload] 写入 Catalog 审计失败: %v", err)
		return
	}
	_ = resp.Body.Close()
}

func catalogSystemSetting(ctx context.Context, key, fallback string) string {
	var out struct {
		Value any `json:"value"`
	}
	target := strings.TrimRight(config.Get("SVC_SYSTEM", "http://127.0.0.1:9011"), "/") + "/internal/settings?key=" + url.QueryEscape(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return fallback
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return fallback
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if resp.StatusCode >= 300 || json.Unmarshal(raw, &out) != nil || out.Value == nil {
		return fallback
	}
	value := strings.TrimSpace(fmt.Sprint(out.Value))
	if value == "" || value == "<nil>" {
		return fallback
	}
	return value
}

func seedDefaultCatalogRepos(ctx context.Context, conn *sql.DB) {
	if conn == nil {
		return
	}
	root := strings.TrimRight(catalogSystemSetting(ctx, "chart-default-url", "https://git.rancher.io/"), "/") + "/"
	partnerRoot := strings.TrimRight(catalogSystemSetting(ctx, "partner-chart-default-url", "https://git.rancher.io/"), "/") + "/"
	repos := []struct {
		name, root, branch string
	}{
		{"rancher-charts", root, catalogSystemSetting(ctx, "chart-default-branch", "release-v2.11")},
		{"rancher-partner-charts", partnerRoot, catalogSystemSetting(ctx, "partner-chart-default-branch", "main")},
	}
	for _, item := range repos {
		repoURL := item.root + strings.TrimPrefix(item.name, "rancher-")
		var raw []byte
		err := conn.QueryRowContext(ctx, "SELECT data FROM `workload_catalog_repos` WHERE name = ? LIMIT 1", item.name).Scan(&raw)
		if err == sql.ErrNoRows {
			now := crud.Now()
			data := map[string]any{
				"name": item.name, "type": "git", "url": repoURL, "gitRepo": repoURL, "gitBranch": item.branch,
				"description": "Rancher 默认 Catalog 仓库", "enabled": true, "refreshInterval": 3600,
				"exponentialBackOffValues": map[string]any{"minWait": 300, "maxWait": 1200, "maxRetries": 3},
				"serviceAccount":           "", "serviceAccountNamespace": "", "disableSameOriginCheck": false,
				"status": "Pending", "generation": 1, "observedGeneration": 0, "numberOfRetries": 0,
				"nextRetryAt": "", "charts": []any{}, "chartCount": 0, "versionCount": 0, "conditions": []any{},
				"createdAt": now, "updatedAt": now,
			}
			encoded, _ := json.Marshal(data)
			if _, insertErr := conn.ExecContext(ctx, "INSERT INTO `workload_catalog_repos` (name, data) VALUES (?, ?)", item.name, encoded); insertErr != nil {
				logger.Printf("[workload] 创建默认 Catalog 仓库 %s 失败: %v", item.name, insertErr)
				continue
			}
			bumpWorkloadCRUDCache("workload_catalog_repos")
			continue
		}
		if err != nil {
			logger.Printf("[workload] 读取默认 Catalog 仓库 %s 失败: %v", item.name, err)
			continue
		}
		data := map[string]any{}
		if json.Unmarshal(raw, &data) != nil {
			continue
		}
		if mapString(data, "url", "") == repoURL && mapString(data, "gitRepo", "") == repoURL && mapString(data, "gitBranch", "") == item.branch {
			continue
		}
		now := crud.Now()
		data["url"] = repoURL
		data["gitRepo"] = repoURL
		data["gitBranch"] = item.branch
		generation, _ := crud.Int(data, "generation")
		data["generation"] = generation + 1
		data["observedGeneration"] = 0
		data["numberOfRetries"] = 0
		data["nextRetryAt"] = ""
		data["status"] = "Pending"
		data["updatedAt"] = now
		encoded, _ := json.Marshal(data)
		if _, updateErr := conn.ExecContext(ctx, "UPDATE `workload_catalog_repos` SET data = ? WHERE name = ?", encoded, item.name); updateErr != nil {
			logger.Printf("[workload] 更新默认 Catalog 仓库 %s 失败: %v", item.name, updateErr)
			continue
		}
		bumpWorkloadCRUDCache("workload_catalog_repos")
	}
}

func catalogRepoDue(repo map[string]any, now time.Time) bool {
	if !catalogRepoEnabled(repo) {
		return false
	}
	generation, _ := crud.Int(repo, "generation")
	observed, _ := crud.Int(repo, "observedGeneration")
	if observed < generation {
		return true
	}
	if nextRaw := strings.TrimSpace(mapString(repo, "nextRetryAt", "")); nextRaw != "" {
		if next, err := time.Parse(time.RFC3339, nextRaw); err == nil {
			return !now.Before(next)
		}
	}
	lastRaw := strings.TrimSpace(mapString(repo, "lastSyncAt", ""))
	if lastRaw == "" {
		return true
	}
	last, err := time.ParseInLocation("2006-01-02 15:04:05", lastRaw, time.Local)
	if err != nil {
		if parsed, parseErr := time.Parse(time.RFC3339, lastRaw); parseErr == nil {
			last = parsed
		} else {
			return true
		}
	}
	return !now.Before(last.Add(catalogRepoRefreshInterval(repo)))
}

func refreshDueCatalogRepos(ctx context.Context, conn *sql.DB) {
	if conn == nil {
		return
	}
	rows, err := conn.QueryContext(ctx, "SELECT id, data FROM `workload_catalog_repos` ORDER BY id")
	if err != nil {
		logger.Printf("[workload] 读取 Catalog 仓库刷新队列失败: %v", err)
		return
	}
	type repoRow struct {
		id   uint64
		data map[string]any
	}
	items := make([]repoRow, 0)
	for rows.Next() {
		var id uint64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			continue
		}
		data := map[string]any{}
		if json.Unmarshal(raw, &data) == nil {
			items = append(items, repoRow{id: id, data: data})
		}
	}
	_ = rows.Close()
	now := time.Now()
	for _, item := range items {
		if !catalogRepoDue(item.data, now) {
			continue
		}
		catalogRepoMu.Lock()
		body := item.data
		body["_id"] = item.id
		refreshErr := refreshCatalogRepoState(ctx, body, crud.Now())
		if refreshErr == nil {
			if saveErr := saveWorkloadRow(ctx, "workload_catalog_repos", item.id, body); saveErr != nil {
				logger.Printf("[workload] 保存 Catalog 仓库 %s 刷新状态失败: %v", mapString(body, "name", ""), saveErr)
			}
		}
		catalogRepoMu.Unlock()
	}
}

func startCatalogRepoRefreshLoop(conn *sql.DB) {
	go func() {
		seedCtx, seedCancel := context.WithTimeout(context.Background(), 2*time.Minute)
		seedDefaultCatalogRepos(seedCtx, conn)
		refreshDueCatalogRepos(seedCtx, conn)
		seedCancel()
		ticker := time.NewTicker(catalogRefreshTick)
		defer ticker.Stop()
		for range ticker.C {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			refreshDueCatalogRepos(ctx, conn)
			cancel()
		}
	}()
}

func catalogIndexLocation(raw string) (indexURL, baseURL string, err error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return "", "", fmt.Errorf("Helm 仓库 URL 无效")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", "", fmt.Errorf("仅支持 http/https Helm 仓库")
	}
	lowerPath := strings.ToLower(u.Path)
	if !strings.HasSuffix(lowerPath, ".yaml") && !strings.HasSuffix(lowerPath, ".yml") {
		u.Path = strings.TrimRight(u.Path, "/") + "/index.yaml"
	}
	base := *u
	base.Path = strings.TrimRight(path.Dir(base.Path), "/") + "/"
	base.RawQuery = ""
	base.Fragment = ""
	return u.String(), base.String(), nil
}
