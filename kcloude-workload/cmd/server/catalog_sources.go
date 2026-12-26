package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/cloudwego/hertz/pkg/app"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/registry"
	"helm.sh/helm/v3/pkg/repo"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"sigs.k8s.io/yaml"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/netguard"
	"kcloude/kcloude-common/response"
)

func catalogHTTPClient(cfg catalogRepoConfig, timeout time.Duration) (*http.Client, error) {
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if cfg.InsecureSkipTLSVerify {
		tlsConfig.InsecureSkipVerify = true
	}
	if strings.TrimSpace(cfg.CABundle) != "" {
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM([]byte(cfg.CABundle)) {
			return nil, fmt.Errorf("Catalog CA Bundle 不是有效的 PEM 证书")
		}
		tlsConfig.RootCAs = pool
	}
	return netguard.SafeHTTPClientWithTLS(timeout, tlsConfig), nil
}

func sameHTTPOrigin(a, b *url.URL) bool {
	if a == nil || b == nil || !strings.EqualFold(a.Scheme, b.Scheme) {
		return false
	}
	canonical := func(u *url.URL) string {
		host := strings.ToLower(u.Hostname())
		port := u.Port()
		if port == "" {
			switch strings.ToLower(u.Scheme) {
			case "http":
				port = "80"
			case "https":
				port = "443"
			}
		}
		return net.JoinHostPort(host, port)
	}
	return canonical(a) == canonical(b)
}

func catalogSourceURL(cfg catalogRepoConfig) string {
	if cfg.Type == "git" {
		if cfg.GitRepo != "" {
			return cfg.GitRepo
		}
		return cfg.URL
	}
	return cfg.URL
}

func applyCatalogRequestAuth(req *http.Request, cfg catalogRepoConfig, target string) {
	if cfg.Username == "" && cfg.Password == "" {
		return
	}
	targetURL, err := url.Parse(target)
	if err != nil {
		return
	}
	sourceURL, err := url.Parse(catalogSourceURL(cfg))
	if err != nil {
		return
	}
	if cfg.Type == "oci" {
		scheme := "https"
		if cfg.InsecurePlainHTTP {
			scheme = "http"
		}
		sourceURL, err = url.Parse(scheme + "://" + sourceURL.Host)
		if err != nil {
			return
		}
	}
	if !cfg.DisableSameOrigin && !sameHTTPOrigin(sourceURL, targetURL) {
		return
	}
	req.SetBasicAuth(cfg.Username, cfg.Password)
}

func validateCatalogTarget(ctx context.Context, cfg catalogRepoConfig) error {
	switch cfg.Type {
	case "helm":
		indexURL, _, err := catalogIndexLocation(cfg.URL)
		if err != nil {
			return err
		}
		if _, err := netguard.ValidateURL(ctx, indexURL); err != nil {
			return fmt.Errorf("Catalog URL 被安全策略拒绝: %w", err)
		}
	case "oci":
		host, _, _, err := parseOCIRepositoryURL(cfg.URL)
		if err != nil {
			return err
		}
		scheme := "https"
		if cfg.InsecurePlainHTTP {
			scheme = "http"
		}
		if _, err := netguard.ValidateURL(ctx, scheme+"://"+host); err != nil {
			return fmt.Errorf("OCI Registry 被安全策略拒绝: %w", err)
		}
	case "git":
		if strings.HasPrefix(cfg.GitRepo, "http://") || strings.HasPrefix(cfg.GitRepo, "https://") {
			if _, err := netguard.ValidateURL(ctx, cfg.GitRepo); err != nil {
				return fmt.Errorf("Git Catalog 被安全策略拒绝: %w", err)
			}
		}
	}
	return nil
}

func resolveCatalogIconURL(baseURL, icon string) string {
	icon = strings.TrimSpace(icon)
	if icon == "" {
		return ""
	}
	u, err := url.Parse(icon)
	if err != nil {
		return ""
	}
	if u.IsAbs() {
		if u.Scheme == "http" || u.Scheme == "https" {
			return u.String()
		}
		return ""
	}
	base, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || base.Hostname() == "" {
		return ""
	}
	if !strings.HasSuffix(base.Path, "/") {
		base.Path = strings.TrimRight(path.Dir(base.Path), "/") + "/"
	}
	return base.ResolveReference(u).String()
}

func fetchHelmCatalogCharts(ctx context.Context, repoURL string) ([]map[string]any, error) {
	return fetchHelmCatalogChartsWithConfig(ctx, catalogRepoConfig{Type: "helm", URL: repoURL})
}

func fetchHelmCatalogChartsWithConfig(ctx context.Context, cfg catalogRepoConfig) ([]map[string]any, error) {
	if err := validateCatalogTarget(ctx, cfg); err != nil {
		return nil, err
	}
	indexURL, baseURL, err := catalogIndexLocation(cfg.URL)
	if err != nil {
		return nil, err
	}
	client, err := catalogHTTPClient(cfg, 30*time.Second)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, indexURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/yaml, text/yaml, */*")
	applyCatalogRequestAuth(req, cfg, indexURL)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("下载 Helm index.yaml 失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("下载 Helm index.yaml 失败: HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 30<<20))
	if err != nil {
		return nil, fmt.Errorf("读取 Helm index.yaml 失败: %w", err)
	}
	index := &repo.IndexFile{}
	if err := yaml.Unmarshal(raw, index); err != nil {
		return nil, fmt.Errorf("解析 Helm index.yaml 失败: %w", err)
	}
	if strings.TrimSpace(index.APIVersion) == "" {
		return nil, fmt.Errorf("Helm index.yaml 缺少 apiVersion")
	}
	index.SortEntries()
	base, _ := url.Parse(baseURL)
	chartNames := make([]string, 0, len(index.Entries))
	for name := range index.Entries {
		chartNames = append(chartNames, name)
	}
	sort.Strings(chartNames)
	charts := make([]map[string]any, 0)
	for _, name := range chartNames {
		versions := index.Entries[name]
		if len(versions) > 50 {
			versions = versions[:50]
		}
		for _, version := range versions {
			if version == nil || version.Metadata == nil || len(version.URLs) == 0 {
				continue
			}
			rawURL := strings.TrimSpace(version.URLs[0])
			if rawURL == "" {
				continue
			}
			ref, parseErr := url.Parse(rawURL)
			if parseErr != nil {
				continue
			}
			chartURL := base.ResolveReference(ref).String()
			charts = append(charts, catalogChartEntry(version.Metadata, version.Version, chartURL, version.Icon, version.Home, version.Deprecated, version.Created))
			if len(charts) >= 2000 {
				return charts, nil
			}
		}
	}
	if len(charts) == 0 {
		return nil, fmt.Errorf("Helm index.yaml 中没有可用 chart/version")
	}
	return charts, nil
}

func catalogChartEntry(meta *chart.Metadata, version, chartURL, icon, home string, deprecated bool, created time.Time) map[string]any {
	if meta == nil {
		meta = &chart.Metadata{}
	}
	if version == "" {
		version = meta.Version
	}
	rawIcon := icon
	if meta.Icon != "" {
		rawIcon = meta.Icon
	}
	iconURL := ""
	lowerIcon := strings.ToLower(strings.TrimSpace(rawIcon))
	if strings.HasPrefix(lowerIcon, "http://") || strings.HasPrefix(lowerIcon, "https://") {
		iconURL = strings.TrimSpace(rawIcon)
	} else if strings.HasPrefix(strings.ToLower(chartURL), "http://") || strings.HasPrefix(strings.ToLower(chartURL), "https://") {
		iconURL = resolveCatalogIconURL(chartURL, rawIcon)
	}
	createdText := ""
	if !created.IsZero() {
		createdText = created.UTC().Format(time.RFC3339)
	}
	return map[string]any{
		"name":        meta.Name,
		"version":     version,
		"appVersion":  meta.AppVersion,
		"description": meta.Description,
		"icon":        icon,
		"iconURL":     iconURL,
		"home":        home,
		"deprecated":  deprecated,
		"created":     createdText,
		"chartURL":    chartURL,
		"kubeVersion": meta.KubeVersion,
		"annotations": meta.Annotations,
		"chartType":   meta.Type,
		"condition":   meta.Condition,
		"tags":        meta.Tags,
		"maintainers": meta.Maintainers,
		"sources":     meta.Sources,
	}
}

func parseOCIRepositoryURL(raw string) (host, repository, tag string, err error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "oci://") {
		return "", "", "", fmt.Errorf("OCI Catalog URL 必须以 oci:// 开头")
	}
	rest := strings.TrimPrefix(raw, "oci://")
	if rest == "" || strings.Contains(rest, "?") || strings.Contains(rest, "#") {
		return "", "", "", fmt.Errorf("OCI Catalog URL 无效")
	}
	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		host = rest
	} else {
		host = rest[:slash]
		repository = strings.Trim(rest[slash+1:], "/")
	}
	if host == "" || strings.Contains(host, "@") {
		return "", "", "", fmt.Errorf("OCI Catalog URL 缺少有效 Registry 主机名")
	}
	if repository != "" {
		if idx := strings.LastIndexByte(repository, ':'); idx > strings.LastIndexByte(repository, '/') {
			tag = repository[idx+1:]
			repository = repository[:idx]
		}
	}
	if repository == "" && tag != "" {
		return "", "", "", fmt.Errorf("OCI Catalog URL 的 tag 必须位于仓库路径之后")
	}
	if !validRegistryHost(host) {
		return "", "", "", fmt.Errorf("OCI Registry 主机名无效")
	}
	return host, repository, tag, nil
}

func validRegistryHost(host string) bool {
	if host == "" || strings.ContainsAny(host, " /\\") {
		return false
	}
	if strings.Contains(host, ":") {
		_, port, err := net.SplitHostPort(host)
		if err != nil {
			return false
		}
		n, err := strconv.Atoi(port)
		return err == nil && n > 0 && n <= 65535
	}
	return true
}

func ociCatalogReference(host, repository, tag string) string {
	ref := host
	if repository != "" {
		ref += "/" + repository
	}
	if tag != "" {
		ref += ":" + tag
	}
	return ref
}

func ociChartURL(host, repository, tag string) string {
	return "oci://" + ociCatalogReference(host, repository, tag)
}

func newOCIRegistryClient(cfg catalogRepoConfig, host string) (*registry.Client, error) {
	httpClient, err := catalogHTTPClient(cfg, 45*time.Second)
	if err != nil {
		return nil, err
	}
	options := []registry.ClientOption{
		registry.ClientOptHTTPClient(httpClient),
		registry.ClientOptCredentialsFile(filepath.Join(os.TempDir(), fmt.Sprintf("kcloude-registry-%d.json", os.Getpid()))),
	}
	if cfg.InsecurePlainHTTP {
		options = append(options, registry.ClientOptPlainHTTP())
	}
	if cfg.Username != "" || cfg.Password != "" {
		options = append(options, registry.ClientOptBasicAuthForHost(host, cfg.Username, cfg.Password))
	}
	return registry.NewClient(options...)
}

type ociCatalogLister interface {
	Tags(ref string) ([]string, error)
	Pull(ref string, options ...registry.PullOption) (*registry.PullResult, error)
}

func sortedSemverTags(tags []string) []string {
	type item struct {
		raw string
		ver *semver.Version
	}
	items := make([]item, 0, len(tags))
	for _, tag := range tags {
		ver, err := semver.StrictNewVersion(strings.ReplaceAll(strings.TrimSpace(tag), "_", "+"))
		if err != nil {
			continue
		}
		items = append(items, item{raw: tag, ver: ver})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ver.GreaterThan(items[j].ver) })
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.raw)
	}
	return out
}

func fetchOCIRepoChartsWithClient(_ context.Context, cfg catalogRepoConfig, client ociCatalogLister) ([]map[string]any, error) {
	host, repository, tag, err := parseOCIRepositoryURL(cfg.URL)
	if err != nil {
		return nil, err
	}
	if repository == "" {
		return nil, fmt.Errorf("OCI Catalog URL 缺少仓库路径")
	}
	ref := ociCatalogReference(host, repository, "")
	if tag != "" {
		result, err := client.Pull(ref + ":" + tag)
		if err != nil {
			return nil, fmt.Errorf("拉取 OCI Chart %s:%s 失败: %w", ref, tag, err)
		}
		meta := ociPullMetadata(result)
		if meta.Name == "" {
			meta.Name = path.Base(repository)
		}
		if meta.Version == "" {
			meta.Version = tag
		}
		entry := catalogChartEntry(meta, meta.Version, ociChartURL(host, repository, tag), meta.Icon, meta.Home, meta.Deprecated, time.Time{})
		return []map[string]any{entry}, nil
	}
	tags, err := client.Tags(ref)
	if err != nil {
		return nil, fmt.Errorf("读取 OCI 标签失败: %w", err)
	}
	tags = sortedSemverTags(tags)
	if len(tags) == 0 {
		return nil, fmt.Errorf("OCI 仓库 %s 中没有 SemVer 标签", ref)
	}
	if len(tags) > 50 {
		tags = tags[:50]
	}
	latest := tags[0]
	result, err := client.Pull(ref + ":" + latest)
	if err != nil {
		return nil, fmt.Errorf("拉取 OCI Chart %s:%s 失败: %w", ref, latest, err)
	}
	latestMeta := ociPullMetadata(result)
	chartName := latestMeta.Name
	if chartName == "" {
		chartName = path.Base(repository)
	}
	charts := make([]map[string]any, 0, len(tags))
	for i, version := range tags {
		meta := &chart.Metadata{Name: chartName, Version: version}
		if i == 0 {
			meta = latestMeta
			if meta.Name == "" {
				meta.Name = chartName
			}
			if meta.Version == "" {
				meta.Version = version
			}
		}
		charts = append(charts, catalogChartEntry(meta, version, ociChartURL(host, repository, version), meta.Icon, meta.Home, meta.Deprecated, time.Time{}))
	}
	return charts, nil
}

func ociPullMetadata(result *registry.PullResult) *chart.Metadata {
	if result != nil && result.Chart != nil && result.Chart.Meta != nil {
		return result.Chart.Meta
	}
	return &chart.Metadata{}
}

func fetchOCICatalogCharts(ctx context.Context, cfg catalogRepoConfig) ([]map[string]any, error) {
	host, repository, _, err := parseOCIRepositoryURL(cfg.URL)
	if err != nil {
		return nil, err
	}
	if err := validateCatalogTarget(ctx, cfg); err != nil {
		return nil, err
	}
	client, err := newOCIRegistryClient(cfg, host)
	if err != nil {
		return nil, err
	}
	if repository != "" {
		return fetchOCIRepoChartsWithClient(ctx, cfg, client)
	}
	repositories, err := listOCIRepositories(ctx, cfg, host)
	if err != nil {
		return nil, err
	}
	sort.Strings(repositories)
	charts := make([]map[string]any, 0)
	var lastErr error
	for _, name := range repositories {
		repoCfg := cfg
		repoCfg.URL = "oci://" + host + "/" + name
		items, itemErr := fetchOCIRepoChartsWithClient(ctx, repoCfg, client)
		if itemErr != nil {
			lastErr = itemErr
			logger.Printf("[workload] OCI 仓库 %s 索引失败: %v", name, itemErr)
			continue
		}
		charts = append(charts, items...)
		if len(charts) >= 2000 {
			charts = charts[:2000]
			break
		}
	}
	if len(charts) == 0 {
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, fmt.Errorf("OCI Registry %s 中没有可用 Chart", host)
	}
	return charts, nil
}

func listOCIRepositories(ctx context.Context, cfg catalogRepoConfig, host string) ([]string, error) {
	httpClient, err := catalogHTTPClient(cfg, 45*time.Second)
	if err != nil {
		return nil, err
	}
	reg, err := remote.NewRegistry(host)
	if err != nil {
		return nil, fmt.Errorf("创建 OCI Registry 客户端失败: %w", err)
	}
	reg.PlainHTTP = cfg.InsecurePlainHTTP
	authClient := &auth.Client{
		Client: httpClient,
		Header: http.Header{"User-Agent": {"kcloude-catalog"}},
		Cache:  auth.NewCache(),
	}
	if cfg.Username != "" || cfg.Password != "" {
		authClient.Credential = auth.StaticCredential(host, auth.Credential{Username: cfg.Username, Password: cfg.Password})
	}
	reg.Client = authClient
	repositories := make([]string, 0)
	if err := reg.Repositories(ctx, "", func(items []string) error {
		repositories = append(repositories, items...)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("列出 OCI Repositories 失败: %w", err)
	}
	return repositories, nil
}

func allowedGitCatalogRepo(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "-") {
		return false
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "ssh://") || strings.HasPrefix(lower, "git@") {
		return true
	}
	allowLocal := strings.ToLower(strings.TrimSpace(os.Getenv("CATALOG_ALLOW_LOCAL")))
	if allowLocal == "1" || allowLocal == "true" || allowLocal == "yes" {
		return strings.HasPrefix(raw, "file://") || filepath.IsAbs(raw)
	}
	return false
}

func withoutEnvPrefix(env []string, prefix string) []string {
	out := make([]string, 0, len(env))
	for _, item := range env {
		if strings.HasPrefix(item, prefix) {
			continue
		}
		out = append(out, item)
	}
	return out
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func gitCatalogEnv(cfg catalogRepoConfig, tempDir string) ([]string, error) {
	env := withoutEnvPrefix(os.Environ(), "GIT_CONFIG_")
	env = append(env, "GIT_TERMINAL_PROMPT=0")
	lowerRepo := strings.ToLower(cfg.GitRepo)
	if (strings.HasPrefix(lowerRepo, "http://") || strings.HasPrefix(lowerRepo, "https://")) &&
		(cfg.Username != "" || cfg.Password != "") {
		header := "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(cfg.Username+":"+cfg.Password))
		env = append(env,
			"GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0=http.extraHeader",
			"GIT_CONFIG_VALUE_0="+header,
		)
	}
	if strings.TrimSpace(cfg.CABundle) != "" {
		caPath := filepath.Join(tempDir, "catalog-ca.pem")
		if err := os.WriteFile(caPath, []byte(cfg.CABundle), 0o600); err != nil {
			return nil, err
		}
		env = append(env, "GIT_SSL_CAINFO="+caPath)
	}
	if cfg.InsecureSkipTLSVerify {
		env = append(env, "GIT_SSL_NO_VERIFY=true")
	}
	if strings.TrimSpace(cfg.PrivateKey) != "" {
		keyPath := filepath.Join(tempDir, "catalog-ssh-key")
		if err := os.WriteFile(keyPath, []byte(cfg.PrivateKey), 0o600); err != nil {
			return nil, err
		}
		sshCommand := "ssh -i " + shellQuote(keyPath) + " -o IdentitiesOnly=yes"
		if strings.TrimSpace(cfg.KnownHosts) != "" {
			knownHostsPath := filepath.Join(tempDir, "catalog-known-hosts")
			if err := os.WriteFile(knownHostsPath, []byte(cfg.KnownHosts), 0o600); err != nil {
				return nil, err
			}
			sshCommand += " -o UserKnownHostsFile=" + shellQuote(knownHostsPath) + " -o StrictHostKeyChecking=yes"
		} else {
			sshCommand += " -o StrictHostKeyChecking=accept-new"
		}
		env = append(env, "GIT_SSH_COMMAND="+sshCommand)
	}
	return env, nil
}

func cloneGitCatalogRepo(ctx context.Context, cfg catalogRepoConfig, tempDir string) (string, string, func(), error) {
	if !allowedGitCatalogRepo(cfg.GitRepo) {
		return "", "", func() {}, fmt.Errorf("Git Catalog 仓库地址不被允许")
	}
	if strings.HasPrefix(strings.TrimSpace(cfg.GitBranch), "-") || strings.ContainsAny(cfg.GitBranch, "\r\n") {
		return "", "", func() {}, fmt.Errorf("Git 分支名称无效")
	}
	if err := os.MkdirAll(tempDir, 0o700); err != nil {
		return "", "", func() {}, err
	}
	cloneDir := filepath.Join(tempDir, "repo")
	cleanup := func() { _ = os.RemoveAll(tempDir) }
	args := []string{"clone", "--depth=1"}
	if branch := strings.TrimSpace(cfg.GitBranch); branch != "" {
		args = append(args, "--branch", branch)
	}
	args = append(args, cfg.GitRepo, cloneDir)
	commandCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(commandCtx, "git", args...)
	env, err := gitCatalogEnv(cfg, tempDir)
	if err != nil {
		cleanup()
		return "", "", func() {}, err
	}
	cmd.Env = env
	if output, err := cmd.CombinedOutput(); err != nil {
		cleanup()
		return "", "", func() {}, fmt.Errorf("git clone Catalog 失败: %s", strings.TrimSpace(string(output)))
	}
	revCmd := exec.CommandContext(commandCtx, "git", "-C", cloneDir, "rev-parse", "HEAD")
	revOut, err := revCmd.Output()
	if err != nil {
		cleanup()
		return "", "", func() {}, fmt.Errorf("读取 Git Catalog 提交失败: %w", err)
	}
	return cloneDir, strings.TrimSpace(string(revOut)), cleanup, nil
}

func ensureNoCatalogSymlinks(root string) error {
	return filepath.WalkDir(root, func(filePath string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("Git Catalog 不允许符号链接: %s", filePath)
		}
		return nil
	})
}

func cleanRepoRelative(rel string) (string, error) {
	rel = strings.TrimPrefix(strings.TrimSpace(rel), "file://")
	rel = filepath.ToSlash(rel)
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel)))
	if clean == "." {
		return ".", nil
	}
	if filepath.IsAbs(rel) || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("Catalog 文件路径超出仓库范围")
	}
	return clean, nil
}

func safeRepoPath(root, rel string) (string, error) {
	clean, err := cleanRepoRelative(rel)
	if err != nil {
		return "", err
	}
	full := root
	if clean != "." {
		full = filepath.Join(root, filepath.FromSlash(clean))
	}
	rootResolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	fullResolved, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(rootResolved, fullResolved)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("Catalog 文件路径超出仓库范围")
	}
	return fullResolved, nil
}

func findGitCatalogIndex(root string) string {
	selected := ""
	_ = filepath.WalkDir(root, func(filePath string, entry os.DirEntry, err error) error {
		if err != nil || entry == nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		name := strings.ToLower(entry.Name())
		if name != "index.yaml" && name != "index.yml" {
			return nil
		}
		if selected == "" || len(filePath) < len(selected) {
			selected = filePath
		}
		return nil
	})
	return selected
}

func gitChartEntry(root, chartRel string, meta *chart.Metadata, created time.Time) map[string]any {
	if meta == nil {
		meta = &chart.Metadata{}
	}
	chartRel = filepath.ToSlash(filepath.Clean(chartRel))
	if chartRel == "" {
		chartRel = "."
	}
	icon := strings.TrimSpace(meta.Icon)
	iconPath := ""
	if icon != "" && !strings.HasPrefix(strings.ToLower(icon), "http://") && !strings.HasPrefix(strings.ToLower(icon), "https://") {
		rawIcon := strings.TrimPrefix(icon, "file://")
		base := chartRel
		lower := strings.ToLower(base)
		if strings.HasSuffix(lower, ".tgz") || strings.HasSuffix(lower, ".tar.gz") {
			base = path.Dir(base)
		}
		if !filepath.IsAbs(rawIcon) {
			if resolved, err := cleanRepoRelative(path.Join(base, rawIcon)); err == nil {
				iconPath = resolved
			}
		}
	}
	entry := catalogChartEntry(meta, meta.Version, chartRel, icon, meta.Home, meta.Deprecated, created)
	entry["iconPath"] = iconPath
	return entry
}

func sortCatalogCharts(charts []map[string]any) {
	sort.Slice(charts, func(i, j int) bool {
		leftName := strings.ToLower(mapString(charts[i], "name", ""))
		rightName := strings.ToLower(mapString(charts[j], "name", ""))
		if leftName != rightName {
			return leftName < rightName
		}
		leftVersion, leftErr := semver.StrictNewVersion(mapString(charts[i], "version", ""))
		rightVersion, rightErr := semver.StrictNewVersion(mapString(charts[j], "version", ""))
		if leftErr == nil && rightErr == nil {
			return leftVersion.GreaterThan(rightVersion)
		}
		return mapString(charts[i], "version", "") > mapString(charts[j], "version", "")
	})
}

func gitIndexChartEntries(root, indexPath string) ([]map[string]any, error) {
	index, err := repo.LoadIndexFile(indexPath)
	if err != nil {
		return nil, fmt.Errorf("读取 Git Catalog index.yaml 失败: %w", err)
	}
	index.SortEntries()
	relIndex, err := filepath.Rel(root, indexPath)
	if err != nil {
		return nil, err
	}
	indexDir := path.Dir(filepath.ToSlash(relIndex))
	if indexDir == "." {
		indexDir = ""
	}
	names := make([]string, 0, len(index.Entries))
	for name := range index.Entries {
		names = append(names, name)
	}
	sort.Strings(names)
	charts := make([]map[string]any, 0)
	for _, name := range names {
		versions := index.Entries[name]
		if len(versions) > 50 {
			versions = versions[:50]
		}
		for _, version := range versions {
			if version == nil || version.Metadata == nil || len(version.URLs) == 0 {
				continue
			}
			rawURL := strings.TrimSpace(version.URLs[0])
			if rawURL == "" {
				continue
			}
			chartURL := rawURL
			lowerURL := strings.ToLower(rawURL)
			if !strings.HasPrefix(lowerURL, "http://") && !strings.HasPrefix(lowerURL, "https://") {
				parsed, parseErr := url.Parse(rawURL)
				if parseErr != nil {
					continue
				}
				relURL := strings.TrimPrefix(parsed.Path, "/")
				joined := path.Join(indexDir, filepath.ToSlash(relURL))
				clean, cleanErr := cleanRepoRelative(joined)
				if cleanErr != nil || clean == "." {
					continue
				}
				chartURL = clean
			}
			entry := gitChartEntry(root, chartURL, version.Metadata, version.Created)
			if icon := strings.TrimSpace(version.Metadata.Icon); icon != "" &&
				!strings.HasPrefix(strings.ToLower(icon), "http://") && !strings.HasPrefix(strings.ToLower(icon), "https://") {
				rawIcon := strings.TrimPrefix(icon, "file://")
				if !filepath.IsAbs(rawIcon) {
					if resolved, err := cleanRepoRelative(path.Join(indexDir, rawIcon)); err == nil {
						entry["iconPath"] = resolved
					}
				}
			}
			charts = append(charts, entry)
			if len(charts) >= 2000 {
				return charts, nil
			}
		}
	}
	if len(charts) == 0 {
		return nil, fmt.Errorf("Git Catalog index.yaml 中没有可用 chart/version")
	}
	return charts, nil
}

func scanGitCatalogCharts(root string) ([]map[string]any, error) {
	charts := make([]map[string]any, 0)
	err := filepath.WalkDir(root, func(filePath string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("Git Catalog 不允许符号链接: %s", filePath)
		}
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return filepath.SkipDir
			}
			if !hasChartYAML(filePath) {
				return nil
			}
			ok, err := chartutil.IsChartDir(filePath)
			if err != nil {
				return err
			}
			if !ok {
				return nil
			}
			loaded, err := loader.LoadDir(filePath)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, filePath)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if rel == "" {
				rel = "."
			}
			charts = append(charts, gitChartEntry(root, rel, loaded.Metadata, time.Time{}))
			if len(charts) >= 2000 {
				return filepath.SkipAll
			}
			return filepath.SkipDir
		}
		lower := strings.ToLower(entry.Name())
		if !strings.HasSuffix(lower, ".tgz") && !strings.HasSuffix(lower, ".tar.gz") {
			return nil
		}
		loaded, err := loadChartArchiveFile(filePath)
		if err != nil {
			return fmt.Errorf("解析 Git Catalog Chart %s 失败: %w", filePath, err)
		}
		rel, err := filepath.Rel(root, filePath)
		if err != nil {
			return err
		}
		info, _ := entry.Info()
		created := time.Time{}
		if info != nil {
			created = info.ModTime()
		}
		charts = append(charts, gitChartEntry(root, filepath.ToSlash(rel), loaded.Metadata, created))
		if len(charts) >= 2000 {
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(charts) == 0 {
		return nil, fmt.Errorf("Git Catalog 仓库中没有 index.yaml 或 Chart 目录/tgz")
	}
	sortCatalogCharts(charts)
	return charts, nil
}

func hasChartYAML(dir string) bool {
	for _, name := range []string{"Chart.yaml", "Chart.yml", "chart.yaml", "chart.yml"} {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

func fetchGitCatalogCharts(ctx context.Context, cfg catalogRepoConfig) ([]map[string]any, error) {
	if !allowedGitCatalogRepo(cfg.GitRepo) {
		return nil, fmt.Errorf("Git Catalog 仓库地址不被允许")
	}
	if err := validateCatalogTarget(ctx, cfg); err != nil {
		return nil, err
	}
	tempDir, err := os.MkdirTemp("", "kcloude-catalog-git-*")
	if err != nil {
		return nil, err
	}
	repoDir, _, cleanup, err := cloneGitCatalogRepo(ctx, cfg, tempDir)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	if err := ensureNoCatalogSymlinks(repoDir); err != nil {
		return nil, err
	}
	if indexPath := findGitCatalogIndex(repoDir); indexPath != "" {
		return gitIndexChartEntries(repoDir, indexPath)
	}
	return scanGitCatalogCharts(repoDir)
}

func downloadChartHTTP(ctx context.Context, cfg catalogRepoConfig, rawURL string) (*chart.Chart, string, error) {
	if _, err := netguard.ValidateURL(ctx, rawURL); err != nil {
		return nil, "", fmt.Errorf("chart URL 被安全策略拒绝: %w", err)
	}
	client, err := catalogHTTPClient(cfg, 45*time.Second)
	if err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", err
	}
	applyCatalogRequestAuth(req, cfg, rawURL)
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("下载 Helm chart 失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("下载 Helm chart 失败: HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, "", fmt.Errorf("读取 Helm chart 失败: %w", err)
	}
	loaded, err := loader.LoadArchive(bytes.NewReader(raw))
	if err != nil {
		return nil, "", fmt.Errorf("解析 Helm chart 失败: %w", err)
	}
	return loaded, rawURL, nil
}

func loadChartArchiveFile(filePath string) (*chart.Chart, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return loader.LoadArchive(file)
}

func pullOCIChart(ctx context.Context, cfg catalogRepoConfig, rawURL string) (*chart.Chart, string, error) {
	host, repository, tag, err := parseOCIRepositoryURL(rawURL)
	if err != nil {
		return nil, "", err
	}
	if repository == "" || tag == "" {
		return nil, "", fmt.Errorf("OCI chart URL 必须包含仓库路径和 tag")
	}
	targetCfg := cfg
	targetCfg.Type = "oci"
	targetCfg.URL = rawURL
	if err := validateCatalogTarget(ctx, targetCfg); err != nil {
		return nil, "", err
	}
	client, err := newOCIRegistryClient(cfg, host)
	if err != nil {
		return nil, "", err
	}
	result, err := client.Pull(ociCatalogReference(host, repository, tag))
	if err != nil {
		return nil, "", fmt.Errorf("拉取 OCI Chart 失败: %w", err)
	}
	if result == nil || result.Chart == nil || len(result.Chart.Data) == 0 {
		return nil, "", fmt.Errorf("OCI Registry 未返回 Chart 数据")
	}
	loaded, err := loader.LoadArchive(bytes.NewReader(result.Chart.Data))
	if err != nil {
		return nil, "", fmt.Errorf("解析 OCI Chart 失败: %w", err)
	}
	return loaded, rawURL, nil
}

func loadChartForCatalogEntry(ctx context.Context, repo map[string]any, entry map[string]any) (*chart.Chart, string, error) {
	cfg, err := catalogConfigFromRepo(repo)
	if err != nil {
		return nil, "", err
	}
	chartURL := mapString(entry, "chartURL", mapString(entry, "url", ""))
	if chartURL == "" {
		return nil, "", fmt.Errorf("Chart 条目缺少 chartURL")
	}
	switch cfg.Type {
	case "helm":
		return downloadChartHTTP(ctx, cfg, chartURL)
	case "oci":
		return pullOCIChart(ctx, cfg, chartURL)
	case "git":
		lower := strings.ToLower(chartURL)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			return downloadChartHTTP(ctx, cfg, chartURL)
		}
		tempDir, err := os.MkdirTemp("", "kcloude-catalog-chart-*")
		if err != nil {
			return nil, "", err
		}
		repoDir, commit, cleanup, err := cloneGitCatalogRepo(ctx, cfg, tempDir)
		if err != nil {
			return nil, "", err
		}
		defer cleanup()
		if err := ensureNoCatalogSymlinks(repoDir); err != nil {
			return nil, "", err
		}
		fullPath, err := safeRepoPath(repoDir, chartURL)
		if err != nil {
			return nil, "", err
		}
		info, err := os.Stat(fullPath)
		if err != nil {
			return nil, "", fmt.Errorf("Git Catalog Chart 不存在: %s", chartURL)
		}
		var loaded *chart.Chart
		if info.IsDir() {
			loaded, err = loader.LoadDir(fullPath)
		} else {
			loaded, err = loadChartArchiveFile(fullPath)
		}
		if err != nil {
			return nil, "", fmt.Errorf("加载 Git Catalog Chart 失败: %w", err)
		}
		source := cfg.GitRepo + "#" + chartURL
		if commit != "" {
			source = cfg.GitRepo + "@" + commit[:min(12, len(commit))] + "#" + chartURL
		}
		return loaded, source, nil
	default:
		return nil, "", fmt.Errorf("不支持的 Catalog 类型 %s", cfg.Type)
	}
}

func chartInfoFromChart(c *chart.Chart) (map[string]any, error) {
	if c == nil || c.Metadata == nil {
		return nil, fmt.Errorf("Chart 元数据不可用")
	}
	metadataBytes, _ := json.Marshal(c.Metadata)
	metadata := map[string]any{}
	_ = json.Unmarshal(metadataBytes, &metadata)
	info := map[string]any{
		"chart":  metadata,
		"values": c.Values,
	}
	if len(bytes.TrimSpace(c.Schema)) > 0 {
		info["schemaText"] = string(c.Schema)
		var schema any
		if err := json.Unmarshal(c.Schema, &schema); err == nil {
			info["valuesSchema"] = schema
		} else {
			info["valuesSchemaError"] = err.Error()
		}
	}
	for _, file := range c.Files {
		if file == nil {
			continue
		}
		base := strings.ToLower(path.Base(file.Name))
		switch base {
		case "readme.md":
			info["readme"] = string(file.Data)
		case "app-readme.md":
			info["appReadme"] = string(file.Data)
		case "questions.yaml", "questions.yml":
			questions := map[string]any{}
			if err := yaml.Unmarshal(file.Data, &questions); err == nil {
				info["questions"] = questions
			} else {
				info["questionsError"] = err.Error()
			}
		}
	}
	return info, nil
}

func findCatalogChartEntry(repo map[string]any, chartName, version string) (map[string]any, error) {
	rawCharts, _ := repo["charts"].([]any)
	for _, raw := range rawCharts {
		entry, _ := raw.(map[string]any)
		if entry == nil || mapString(entry, "name", "") != chartName {
			continue
		}
		if version == "" || mapString(entry, "version", "") == version {
			return entry, nil
		}
	}
	return nil, fmt.Errorf("Catalog 中不存在 chart %s version %s", chartName, version)
}

func loadCatalogRepoByName(ctx context.Context, name string) (map[string]any, error) {
	if workloadDB == nil {
		return nil, fmt.Errorf("Catalog 数据存储不可用")
	}
	var raw []byte
	if err := workloadDB.QueryRowContext(ctx, "SELECT data FROM `workload_catalog_repos` WHERE name = ? LIMIT 1", name).Scan(&raw); err != nil {
		return nil, fmt.Errorf("读取 Catalog 仓库 %s 失败: %v", name, err)
	}
	repo := map[string]any{}
	if err := json.Unmarshal(raw, &repo); err != nil {
		return nil, fmt.Errorf("Catalog 仓库 %s 数据损坏", name)
	}
	return repo, nil
}

func loadCatalogRepoByID(ctx context.Context, id uint64) (map[string]any, error) {
	if workloadDB == nil {
		return nil, fmt.Errorf("Catalog 数据存储不可用")
	}
	var raw []byte
	if err := workloadDB.QueryRowContext(ctx, "SELECT data FROM `workload_catalog_repos` WHERE id = ?", id).Scan(&raw); err != nil {
		return nil, err
	}
	repo := map[string]any{}
	if err := json.Unmarshal(raw, &repo); err != nil {
		return nil, err
	}
	return repo, nil
}

func catalogRepoInfoAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	chartName := mapString(a.Body, "chartName", mapString(a.Body, "chart", ""))
	version := mapString(a.Body, "version", "")
	if chartName == "" {
		return nil, fmt.Errorf("缺少 chartName")
	}
	entry, err := findCatalogChartEntry(a.Current, chartName, version)
	if err != nil {
		return nil, err
	}
	loaded, source, err := loadChartForCatalogEntry(ctx, a.Current, entry)
	if err != nil {
		return nil, err
	}
	info, err := chartInfoFromChart(loaded)
	if err != nil {
		return nil, err
	}
	info["name"] = mapString(entry, "name", loaded.Name())
	info["version"] = mapString(entry, "version", loaded.Metadata.Version)
	info["source"] = source
	info["iconURL"] = mapString(entry, "iconURL", "")
	return info, nil
}

func imageMime(iconURL string, data []byte) string {
	switch strings.ToLower(path.Ext(iconURL)) {
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".ico":
		return "image/x-icon"
	}
	return http.DetectContentType(data)
}

func readCatalogIcon(ctx context.Context, repo, entry map[string]any) ([]byte, string, error) {
	cfg, err := catalogConfigFromRepo(repo)
	if err != nil {
		return nil, "", err
	}
	if cfg.Type == "git" {
		if iconPath := mapString(entry, "iconPath", ""); iconPath != "" {
			tempDir, err := os.MkdirTemp("", "kcloude-catalog-icon-*")
			if err != nil {
				return nil, "", err
			}
			repoDir, _, cleanup, err := cloneGitCatalogRepo(ctx, cfg, tempDir)
			if err != nil {
				return nil, "", err
			}
			defer cleanup()
			if err := ensureNoCatalogSymlinks(repoDir); err != nil {
				return nil, "", err
			}
			fullPath, err := safeRepoPath(repoDir, iconPath)
			if err != nil {
				return nil, "", err
			}
			raw, err := os.ReadFile(fullPath)
			if err != nil {
				return nil, "", err
			}
			if len(raw) > 2<<20 {
				return nil, "", fmt.Errorf("Catalog 图标超过 2 MiB")
			}
			return raw, imageMime(iconPath, raw), nil
		}
	}
	rawIcon := strings.TrimSpace(mapString(entry, "icon", ""))
	lowerRawIcon := strings.ToLower(rawIcon)
	if cfg.Type == "oci" && rawIcon != "" &&
		!strings.HasPrefix(lowerRawIcon, "http://") && !strings.HasPrefix(lowerRawIcon, "https://") {
		loaded, _, err := loadChartForCatalogEntry(ctx, repo, entry)
		if err != nil {
			return nil, "", err
		}
		wanted := strings.TrimPrefix(filepath.ToSlash(rawIcon), "./")
		for _, file := range loaded.Files {
			if file == nil {
				continue
			}
			name := strings.TrimPrefix(filepath.ToSlash(file.Name), "./")
			if name == wanted || path.Base(name) == path.Base(wanted) {
				if len(file.Data) > 2<<20 {
					return nil, "", fmt.Errorf("Catalog 图标超过 2 MiB")
				}
				return file.Data, imageMime(wanted, file.Data), nil
			}
		}
		return nil, "", fmt.Errorf("OCI Chart 归档中未找到图标 %s", rawIcon)
	}
	iconURL := mapString(entry, "iconURL", mapString(entry, "icon", ""))
	if iconURL == "" {
		return nil, "", fmt.Errorf("Chart 没有图标")
	}
	if parsed, parseErr := url.Parse(iconURL); parseErr != nil || !parsed.IsAbs() {
		base := cfg.URL
		if cfg.Type == "helm" {
			_, indexBase, err := catalogIndexLocation(cfg.URL)
			if err == nil {
				base = indexBase
			}
		}
		iconURL = resolveCatalogIconURL(base, iconURL)
	}
	if iconURL == "" {
		return nil, "", fmt.Errorf("Chart 图标地址无效")
	}
	if _, err := netguard.ValidateURL(ctx, iconURL); err != nil {
		return nil, "", fmt.Errorf("图标 URL 被安全策略拒绝: %w", err)
	}
	client, err := catalogHTTPClient(cfg, 10*time.Second)
	if err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, iconURL, nil)
	if err != nil {
		return nil, "", err
	}
	applyCatalogRequestAuth(req, cfg, iconURL)
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("下载 Chart 图标失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("下载 Chart 图标失败: HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if err != nil {
		return nil, "", err
	}
	if len(raw) > 2<<20 {
		return nil, "", fmt.Errorf("Catalog 图标超过 2 MiB")
	}
	return raw, imageMime(iconURL, raw), nil
}

func catalogRepoIconHandler() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		id, err := strconv.ParseUint(string(c.Param("id")), 10, 64)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, "无效的 Catalog ID")
			return
		}
		repo, err := loadCatalogRepoByID(ctx, id)
		if err != nil {
			response.Fail(c, http.StatusNotFound, "Catalog 仓库不存在")
			return
		}
		chartName := strings.TrimSpace(string(c.Query("chartName")))
		version := strings.TrimSpace(string(c.Query("version")))
		if chartName == "" {
			response.Fail(c, http.StatusBadRequest, "缺少 chartName")
			return
		}
		entry, err := findCatalogChartEntry(repo, chartName, version)
		if err != nil {
			response.Fail(c, http.StatusNotFound, err.Error())
			return
		}
		raw, mime, err := readCatalogIcon(ctx, repo, entry)
		if err != nil {
			response.Fail(c, http.StatusBadGateway, err.Error())
			return
		}
		c.Response.Header.Set("Cache-Control", "private, max-age=300")
		c.Response.Header.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
		c.Response.Header.Set("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, mime, raw)
	}
}
