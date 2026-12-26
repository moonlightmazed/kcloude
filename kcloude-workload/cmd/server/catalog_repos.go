package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"path"
	"strings"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
)

var workloadDB *sql.DB

func catalogRepoResource() *crud.Resource {
	return &crud.Resource{
		Name:           "catalog-repos",
		Table:          "workload_catalog_repos",
		NameField:      "name",
		IdentityFields: []string{"name"},
		Hidden:         []string{"passwordEnc", "sshPrivateKeyEnc"},
		Search:         []string{"name", "url", "type", "status", "description"},
		Filter:         []string{"type", "status"},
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

func mapBool(m map[string]any, key string) bool {
	value, _ := crud.Bool(m, key)
	return value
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
	if mapString(body, "createdAt", "") == "" {
		body["createdAt"] = crud.Now()
	}
	body["updatedAt"] = crud.Now()
	return refreshCatalogRepo(ctx, body)
}

func refreshCatalogRepo(ctx context.Context, body map[string]any) error {
	cfg, err := catalogConfigFromRepo(body)
	if err != nil {
		return err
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
	body["lastSyncAt"] = crud.Now()
	body["updatedAt"] = crud.Now()
	if err != nil {
		body["status"] = "Error"
		body["error"] = err.Error()
		body["charts"] = []any{}
		body["chartCount"] = 0
		body["versionCount"] = 0
		return nil
	}
	body["status"] = "Active"
	delete(body, "error")
	body["charts"] = charts
	names := map[string]bool{}
	for _, item := range charts {
		names[fmt.Sprint(item["name"])] = true
	}
	body["chartCount"] = len(names)
	body["versionCount"] = len(charts)
	return nil
}

func catalogRepoRefreshAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	if err := normalizeCatalogRepo(a.Current); err != nil {
		return nil, err
	}
	if err := refreshCatalogRepo(ctx, a.Current); err != nil {
		return nil, err
	}
	return a.Save(ctx)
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
