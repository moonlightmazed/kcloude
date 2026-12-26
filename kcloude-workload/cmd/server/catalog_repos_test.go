package main

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/registry"
)

func TestCatalogIndexLocation(t *testing.T) {
	indexURL, baseURL, err := catalogIndexLocation("https://charts.example.com/stable")
	if err != nil {
		t.Fatalf("catalogIndexLocation: %v", err)
	}
	if indexURL != "https://charts.example.com/stable/index.yaml" || baseURL != "https://charts.example.com/stable/" {
		t.Fatalf("index/base = %q / %q", indexURL, baseURL)
	}
	indexURL, baseURL, err = catalogIndexLocation("https://charts.example.com/custom/index.yml")
	if err != nil || indexURL != "https://charts.example.com/custom/index.yml" || baseURL != "https://charts.example.com/custom/" {
		t.Fatalf("custom index/base = %q / %q / %v", indexURL, baseURL, err)
	}
}

func TestFetchHelmCatalogCharts(t *testing.T) {
	t.Setenv("ALLOW_PRIVATE_WEBHOOKS", "1")
	indexYAML := `apiVersion: v1
entries:
  demo:
    - name: demo
      version: 1.2.0
      appVersion: "2.0"
      description: Demo chart
      urls:
        - charts/demo-1.2.0.tgz
      created: "2026-01-01T00:00:00Z"
    - name: demo
      version: 1.1.0
      appVersion: "1.0"
      urls:
        - charts/demo-1.1.0.tgz
      created: "2025-01-01T00:00:00Z"
generated: "2026-01-01T00:00:00Z"
`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repo/index.yaml" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/yaml")
		_, _ = w.Write([]byte(indexYAML))
	}))
	defer server.Close()
	charts, err := fetchHelmCatalogCharts(context.Background(), server.URL+"/repo")
	if err != nil {
		t.Fatalf("fetchHelmCatalogCharts: %v", err)
	}
	if len(charts) != 2 {
		t.Fatalf("charts len = %d, want 2", len(charts))
	}
	if charts[0]["name"] != "demo" || charts[0]["version"] != "1.2.0" {
		t.Fatalf("first chart = %#v", charts[0])
	}
	if charts[0]["chartURL"] != server.URL+"/repo/charts/demo-1.2.0.tgz" {
		t.Fatalf("chartURL = %v", charts[0]["chartURL"])
	}
}

func TestFetchHelmCatalogChartsWithBasicAuthAndCustomCA(t *testing.T) {
	t.Setenv("ALLOW_PRIVATE_WEBHOOKS", "1")
	const indexYAML = `apiVersion: v1
entries:
  secure-demo:
    - name: secure-demo
      version: 1.0.0
      urls:
        - secure-demo-1.0.0.tgz
generated: "2026-01-01T00:00:00Z"
`
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		username, password, ok := r.BasicAuth()
		if !ok || username != "catalog-user" || password != "catalog-pass" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/repo/index.yaml" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(indexYAML))
	}))
	defer server.Close()
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	cfg := catalogRepoConfig{
		Type:     "helm",
		URL:      server.URL + "/repo",
		Username: "catalog-user",
		Password: "catalog-pass",
		CABundle: string(caPEM),
	}
	charts, err := fetchHelmCatalogChartsWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatalf("fetchHelmCatalogChartsWithConfig: %v", err)
	}
	if len(charts) != 1 || charts[0]["name"] != "secure-demo" {
		t.Fatalf("charts = %#v", charts)
	}
}

func TestNormalizeCatalogRepoTracksHTTPOCIGitAndEncryptsCredentials(t *testing.T) {
	t.Setenv("JWT_SECRET", "catalog-test-secret")
	t.Setenv("KUBECONFIG_ENC_KEY", "catalog-test-key")

	httpRepo := map[string]any{
		"name": "bitnami", "type": "helm", "url": "https://charts.example.com/stable/",
		"username": "user", "password": "secret",
	}
	if err := normalizeCatalogRepo(httpRepo); err != nil {
		t.Fatalf("normalize HTTP repo: %v", err)
	}
	if httpRepo["type"] != "helm" || httpRepo["url"] != "https://charts.example.com/stable" {
		t.Fatalf("normalized HTTP repo = %#v", httpRepo)
	}
	if _, leaked := httpRepo["password"]; leaked {
		t.Fatal("plaintext password must not remain in catalog row")
	}
	cfg, err := catalogConfigFromRepo(httpRepo)
	if err != nil {
		t.Fatalf("catalogConfigFromRepo: %v", err)
	}
	if cfg.Password != "secret" || cfg.Username != "user" {
		t.Fatalf("decoded credentials = %q/%q", cfg.Username, cfg.Password)
	}

	ociRepo := map[string]any{
		"name": "oci-demo", "type": "oci", "url": "oci://registry.example.com/team/demo",
		"insecurePlainHttp": true,
	}
	if err := normalizeCatalogRepo(ociRepo); err != nil {
		t.Fatalf("normalize OCI repo: %v", err)
	}
	if ociRepo["type"] != "oci" {
		t.Fatalf("OCI type = %v", ociRepo["type"])
	}

	gitRepo := map[string]any{
		"name": "git-demo", "type": "git",
		"gitRepo": "https://git.example.com/charts.git", "gitBranch": "release",
		"username": "git-user", "password": "git-pass",
	}
	if err := normalizeCatalogRepo(gitRepo); err != nil {
		t.Fatalf("normalize Git repo: %v", err)
	}
	if gitRepo["gitRepo"] != "https://git.example.com/charts.git" || gitRepo["gitBranch"] != "release" {
		t.Fatalf("normalized Git repo = %#v", gitRepo)
	}
	gitCfg, err := catalogConfigFromRepo(gitRepo)
	if err != nil || gitCfg.Password != "git-pass" {
		t.Fatalf("Git config = %#v, err=%v", gitCfg, err)
	}

	for _, invalid := range []map[string]any{
		{"name": "bad-http", "type": "helm", "url": "oci://registry.example.com/team/demo"},
		{"name": "bad-oci", "type": "oci", "url": "https://charts.example.com"},
		{"name": "bad-git", "type": "git", "insecurePlainHttp": true, "gitRepo": "https://git.example.com/charts.git"},
		{"name": "bad-type", "type": "svn", "url": "https://example.com/charts"},
	} {
		if err := normalizeCatalogRepo(invalid); err == nil {
			t.Errorf("normalizeCatalogRepo(%#v) should fail", invalid)
		}
	}
}

func TestFetchOCICatalogChartsUsesTagsAndLatestMetadata(t *testing.T) {
	cfg := catalogRepoConfig{Type: "oci", URL: "oci://registry.example.com/team/demo"}
	fake := &fakeOCIClient{
		tags: map[string][]string{"registry.example.com/team/demo": {"1.2.0", "1.1.0"}},
		pulls: map[string]*registry.PullResult{
			"registry.example.com/team/demo:1.2.0": {
				Chart: &registry.DescriptorPullSummaryWithMeta{
					Meta: &chart.Metadata{
						Name: "demo", Version: "1.2.0", AppVersion: "2.0",
						Description: "Demo OCI chart", Icon: "https://icons.example.com/demo.svg",
					},
				},
			},
		},
	}
	charts, err := fetchOCIRepoChartsWithClient(context.Background(), cfg, fake)
	if err != nil {
		t.Fatalf("fetchOCIRepoChartsWithClient: %v", err)
	}
	if len(charts) != 2 {
		t.Fatalf("charts len = %d, want 2", len(charts))
	}
	if charts[0]["version"] != "1.2.0" || charts[0]["appVersion"] != "2.0" || charts[0]["description"] != "Demo OCI chart" {
		t.Fatalf("latest OCI chart = %#v", charts[0])
	}
	if charts[0]["chartURL"] != "oci://registry.example.com/team/demo:1.2.0" {
		t.Fatalf("latest chartURL = %v", charts[0]["chartURL"])
	}
	if charts[1]["chartURL"] != "oci://registry.example.com/team/demo:1.1.0" {
		t.Fatalf("older chartURL = %v", charts[1]["chartURL"])
	}
}

func TestCatalogChartEntryOnlyResolvesHTTPRelativeIcon(t *testing.T) {
	meta := &chart.Metadata{Name: "demo", Version: "1.0.0", Icon: "icon.svg"}
	ociEntry := catalogChartEntry(meta, "1.0.0", "oci://registry.example.com/team/demo:1.0.0", "icon.svg", "", false, time.Time{})
	if mapString(ociEntry, "iconURL", "") != "" {
		t.Fatalf("OCI relative icon must not become oci:// URL: %#v", ociEntry)
	}
	httpEntry := catalogChartEntry(meta, "1.0.0", "https://charts.example.com/repo/demo-1.0.0.tgz", "icon.svg", "", false, time.Time{})
	if mapString(httpEntry, "iconURL", "") != "https://charts.example.com/repo/icon.svg" {
		t.Fatalf("HTTP relative icon URL = %q", mapString(httpEntry, "iconURL", ""))
	}
}

func TestFetchGitCatalogChartsBuildsIndexAndLoadsChart(t *testing.T) {
	t.Setenv("CATALOG_ALLOW_LOCAL", "1")
	repoDir := t.TempDir()
	chartDir := filepath.Join(repoDir, "charts", "git-demo")
	if err := os.MkdirAll(chartDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "Chart.yaml"), []byte(`apiVersion: v2
name: git-demo
version: 1.0.0
appVersion: "3.0"
description: Git chart
icon: icon.svg
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "values.yaml"), []byte("replicaCount: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "icon.svg"), []byte("<svg></svg>"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoDir, "init", "-b", "main")
	runGit(t, repoDir, "config", "user.name", "Kcloude Test")
	runGit(t, repoDir, "config", "user.email", "test@example.com")
	runGit(t, repoDir, "add", ".")
	runGit(t, repoDir, "commit", "-m", "add chart")

	cfg := catalogRepoConfig{
		Type: "git", URL: "file://" + repoDir, GitRepo: "file://" + repoDir, GitBranch: "main",
	}
	charts, err := fetchGitCatalogCharts(context.Background(), cfg)
	if err != nil {
		t.Fatalf("fetchGitCatalogCharts: %v", err)
	}
	if len(charts) != 1 {
		t.Fatalf("Git charts = %#v", charts)
	}
	if charts[0]["name"] != "git-demo" || charts[0]["version"] != "1.0.0" || charts[0]["appVersion"] != "3.0" {
		t.Fatalf("Git chart = %#v", charts[0])
	}
	repo := map[string]any{"name": "git-repo", "type": "git", "gitRepo": cfg.GitRepo, "gitBranch": "main"}
	loaded, source, err := loadChartForCatalogEntry(context.Background(), repo, charts[0])
	if err != nil {
		t.Fatalf("loadChartForCatalogEntry: %v", err)
	}
	if loaded.Name() != "git-demo" || source == "" {
		t.Fatalf("loaded chart = %#v source=%q", loaded.Metadata, source)
	}
}

func TestChartInfoIncludesValuesSchemaAndREADME(t *testing.T) {
	info, err := chartInfoFromChart(&chart.Chart{
		Metadata: &chart.Metadata{Name: "schema-demo", Version: "1.0.0", AppVersion: "2.0"},
		Values:   map[string]any{"replicaCount": float64(2)},
		Schema:   []byte(`{"type":"object","properties":{"replicaCount":{"type":"integer"}}}`),
		Files: []*chart.File{
			{Name: "README.md", Data: []byte("# Schema Demo\n")},
			{Name: "questions.yaml", Data: []byte("questions:\n  - variable: replicaCount\n")},
		},
	})
	if err != nil {
		t.Fatalf("chartInfoFromChart: %v", err)
	}
	if info["readme"] != "# Schema Demo\n" {
		t.Fatalf("readme = %#v", info["readme"])
	}
	schema, ok := info["valuesSchema"].(map[string]any)
	if !ok || schema["type"] != "object" {
		t.Fatalf("valuesSchema = %#v", info["valuesSchema"])
	}
	questions, ok := info["questions"].(map[string]any)
	if !ok || questions["questions"] == nil {
		t.Fatalf("questions = %#v", info["questions"])
	}
}

type fakeOCIClient struct {
	tags  map[string][]string
	pulls map[string]*registry.PullResult
}

func (f *fakeOCIClient) Tags(ref string) ([]string, error) {
	return f.tags[ref], nil
}

func (f *fakeOCIClient) Pull(ref string, _ ...registry.PullOption) (*registry.PullResult, error) {
	if result, ok := f.pulls[ref]; ok {
		return result, nil
	}
	return nil, context.Canceled
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestHelmValuesFromBody(t *testing.T) {
	values, present, err := helmValuesFromBody(map[string]any{"values": "replicaCount: 2\nimage:\n  tag: v1\n"})
	if err != nil || !present || values["replicaCount"] != float64(2) {
		t.Fatalf("YAML values = %#v present=%v err=%v", values, present, err)
	}
	values, present, err = helmValuesFromBody(map[string]any{"values": map[string]any{"replicaCount": 3}})
	if err != nil || !present || values["replicaCount"] != 3 {
		t.Fatalf("object values = %#v present=%v err=%v", values, present, err)
	}
	if _, _, err := helmValuesFromBody(map[string]any{"values": "a: [unterminated"}); err == nil || !strings.Contains(err.Error(), "YAML") {
		t.Fatalf("invalid YAML should fail, got %v", err)
	}
}
