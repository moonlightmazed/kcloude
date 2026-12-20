package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	k8syaml "k8s.io/apimachinery/pkg/util/yaml"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
)

func allowedGitRepo(repo string) bool {
	repo = strings.TrimSpace(repo)
	if repo == "" || strings.HasPrefix(repo, "-") {
		return false
	}
	if strings.HasPrefix(repo, "http://") || strings.HasPrefix(repo, "https://") ||
		strings.HasPrefix(repo, "ssh://") || strings.HasPrefix(repo, "git@") {
		return true
	}
	allowLocal := strings.ToLower(strings.TrimSpace(config.Get("GITOPS_ALLOW_LOCAL", "")))
	if allowLocal == "1" || allowLocal == "true" {
		return strings.HasPrefix(repo, "file://") || strings.HasPrefix(repo, "/")
	}
	return false
}

func gitopsBeforeCreate(ctx context.Context, body map[string]any) error {
	repo := fieldText(body, "repo", "")
	if repo == "" {
		return fmt.Errorf("Git 仓库地址不能为空")
	}
	if !allowedGitRepo(repo) {
		return fmt.Errorf("仅支持 http(s)/ssh/git@ 仓库地址（本地路径需设置 GITOPS_ALLOW_LOCAL=1）")
	}
	path := fieldText(body, "path", "")
	clean := filepath.Clean(path)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || filepath.IsAbs(clean) {
		return fmt.Errorf("清单路径必须位于仓库目录内")
	}
	return nil
}

func materializeGit(ctx context.Context, repo, revision string) (dir, commit string, cleanup func(), err error) {
	if !allowedGitRepo(repo) {
		return "", "", func() {}, fmt.Errorf("Git 仓库地址不被允许")
	}
	dir, err = os.MkdirTemp("", "kcloude-gitops-*")
	if err != nil {
		return "", "", func() {}, err
	}
	cleanup = func() { _ = os.RemoveAll(dir) }
	args := []string{"clone", "--no-checkout"}
	rev := strings.TrimSpace(revision)
	args = append(args, repo, dir)
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if out, err := cmd.Output(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(string(out))
		}
		if msg == "" {
			msg = err.Error()
		}
		cleanup()
		return "", "", func() {}, fmt.Errorf("git clone 失败: %s", msg)
	}
	if rev != "" && rev != "HEAD" {
		checkout := exec.CommandContext(ctx, "git", "-C", dir, "checkout", "--detach", rev)
		if out, err := checkout.CombinedOutput(); err != nil {
			cleanup()
			return "", "", func() {}, fmt.Errorf("git checkout %s 失败: %s", rev, strings.TrimSpace(string(out)))
		}
	} else {
		checkout := exec.CommandContext(ctx, "git", "-C", dir, "checkout", "--detach", "origin/HEAD")
		if out, err := checkout.CombinedOutput(); err != nil {
			cleanup()
			return "", "", func() {}, fmt.Errorf("git checkout 默认分支失败: %s", strings.TrimSpace(string(out)))
		}
	}
	revCmd := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "HEAD")
	revOut, err := revCmd.Output()
	if err != nil {
		cleanup()
		return "", "", func() {}, fmt.Errorf("读取 Git 提交失败: %v", err)
	}
	return dir, strings.TrimSpace(string(revOut)), cleanup, nil
}

func parseManifestsFile(data []byte) ([]*unstructured.Unstructured, error) {
	out := make([]*unstructured.Unstructured, 0)
	decoder := k8syaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	for {
		var obj map[string]any
		if err := decoder.Decode(&obj); err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}
		if len(obj) == 0 {
			continue
		}
		kind := fmt.Sprint(obj["kind"])
		if strings.HasSuffix(kind, "List") {
			if items, ok := obj["items"].([]any); ok {
				for _, raw := range items {
					m, ok := raw.(map[string]any)
					if !ok {
						continue
					}
					out = append(out, &unstructured.Unstructured{Object: m})
				}
				continue
			}
		}
		out = append(out, &unstructured.Unstructured{Object: obj})
	}
	filtered := make([]*unstructured.Unstructured, 0, len(out))
	for _, obj := range out {
		apiVersion := obj.GetAPIVersion()
		kind := obj.GetKind()
		name := obj.GetName()
		if apiVersion == "" || kind == "" || name == "" {
			continue
		}
		filtered = append(filtered, obj)
	}
	return filtered, nil
}

func loadGitManifests(repoDir, subPath string) ([]*unstructured.Unstructured, error) {
	clean := filepath.Clean(subPath)
	if clean == "." {
		clean = ""
	}
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || filepath.IsAbs(clean) {
		return nil, fmt.Errorf("清单路径非法")
	}
	target := filepath.Join(repoDir, clean)
	rel, err := filepath.Rel(repoDir, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("清单路径超出仓库范围")
	}
	info, err := os.Stat(target)
	if err != nil {
		return nil, fmt.Errorf("清单路径不存在: %s", subPath)
	}
	files := make([]string, 0)
	if !info.IsDir() {
		files = append(files, target)
	} else {
		err = filepath.Walk(target, func(path string, fi os.FileInfo, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if fi.IsDir() {
				if fi.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			ext := strings.ToLower(filepath.Ext(path))
			if ext == ".yaml" || ext == ".yml" {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(files)
	if len(files) > 200 {
		return nil, fmt.Errorf("清单文件过多（%d > 200）", len(files))
	}
	manifests := make([]*unstructured.Unstructured, 0)
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if len(raw) > 5<<20 {
			return nil, fmt.Errorf("清单文件过大: %s", path)
		}
		items, err := parseManifestsFile(raw)
		if err != nil {
			return nil, fmt.Errorf("解析 %s 失败: %w", path, err)
		}
		manifests = append(manifests, items...)
	}
	return manifests, nil
}

type gvrInfo struct {
	gvr        schema.GroupVersionResource
	namespaced bool
}

func resolveGVR(clients *kubeclient.Clients, apiVersion, kind string, cache map[string]gvrInfo) (gvrInfo, error) {
	key := apiVersion + "|" + kind
	if info, ok := cache[key]; ok {
		return info, nil
	}
	group := ""
	version := apiVersion
	if i := strings.LastIndex(apiVersion, "/"); i >= 0 {
		group = apiVersion[:i]
		version = apiVersion[i+1:]
	}
	groupVersion := version
	if group != "" {
		groupVersion = group + "/" + version
	}
	list, err := clients.Kube.Discovery().ServerResourcesForGroupVersion(groupVersion)
	if err != nil {
		return gvrInfo{}, fmt.Errorf("发现资源类型 %s %s 失败: %w", apiVersion, kind, err)
	}
	for _, r := range list.APIResources {
		if r.Kind == kind && !strings.Contains(r.Name, "/") {
			info := gvrInfo{gvr: schema.GroupVersionResource{Group: group, Version: version, Resource: r.Name}, namespaced: r.Namespaced}
			cache[key] = info
			return info, nil
		}
	}
	return gvrInfo{}, fmt.Errorf("集群不支持资源类型 %s %s", apiVersion, kind)
}

func prepareManifestForApply(obj *unstructured.Unstructured, defaultNS string) (name, ns string, raw []byte, err error) {
	objCopy := obj.DeepCopy()
	delete(objCopy.Object, "status")
	name = objCopy.GetName()
	metadata, _ := objCopy.Object["metadata"].(map[string]any)
	if metadata == nil {
		metadata = map[string]any{"name": name}
		objCopy.Object["metadata"] = metadata
	}
	ns = objCopy.GetNamespace()
	if ns == "" {
		ns = defaultNS
		metadata["namespace"] = ns
	}
	raw, err = json.Marshal(objCopy.Object)
	return name, ns, raw, err
}

func normalizedContent(obj map[string]any) any {
	content := map[string]any{}
	for k, v := range obj {
		switch k {
		case "status", "apiVersion", "kind":
			continue
		}
		if k == "metadata" {
			metadata, _ := v.(map[string]any)
			cleaned := map[string]any{}
			for mk, mv := range metadata {
				switch mk {
				case "uid", "resourceVersion", "generation", "creationTimestamp", "managedFields", "selfLink":
					continue
				default:
					cleaned[mk] = mv
				}
			}
			content[k] = cleaned
			continue
		}
		content[k] = v
	}
	raw, _ := json.Marshal(content)
	var out any
	_ = json.Unmarshal(raw, &out)
	return out
}

func applyManifest(ctx context.Context, clients *kubeclient.Clients, obj *unstructured.Unstructured, cache map[string]gvrInfo, dryRun bool) (*unstructured.Unstructured, string, string, error) {
	info, err := resolveGVR(clients, obj.GetAPIVersion(), obj.GetKind(), cache)
	if err != nil {
		return nil, obj.GetName(), "", err
	}
	name, ns, raw, err := prepareManifestForApply(obj, "default")
	if err != nil {
		return nil, obj.GetName(), "", err
	}
	force := true
	opts := metav1.PatchOptions{FieldManager: "kcloude-gitops", Force: &force}
	if dryRun {
		opts.DryRun = []string{metav1.DryRunAll}
	}
	if info.namespaced {
		res, err := clients.Dynamic.Resource(info.gvr).Namespace(ns).Patch(ctx, name, types.ApplyPatchType, raw, opts)
		return res, ns, name, err
	}
	ns = ""
	res, err := clients.Dynamic.Resource(info.gvr).Patch(ctx, name, types.ApplyPatchType, raw, opts)
	return res, ns, name, err
}

func performGitOpsSync(ctx context.Context, current map[string]any, revisionOverride string) (map[string]any, []string, error) {
	repo := fieldText(current, "repo", "")
	path := fieldText(current, "path", "")
	cluster := fieldText(current, "cluster", "")
	revision := fieldText(current, "revision", "")
	if revisionOverride != "" {
		revision = revisionOverride
	}
	if repo == "" {
		return current, nil, fmt.Errorf("Git 仓库地址为空")
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return current, nil, err
	}
	dir, commit, cleanup, err := materializeGit(ctx, repo, revision)
	if err != nil {
		return current, nil, err
	}
	defer cleanup()
	manifests, err := loadGitManifests(dir, path)
	if err != nil {
		return current, nil, err
	}
	if len(manifests) == 0 {
		return current, nil, fmt.Errorf("路径 %s 下没有可应用的 YAML 清单", path)
	}
	cache := map[string]gvrInfo{}
	lines := make([]string, 0, len(manifests)+2)
	lines = append(lines, fmt.Sprintf("--- Git 仓库 %s#%s（%s）", repo, revision, commit))
	applied, failed := 0, 0
	appliedDeployments := make([]struct{ cluster, ns, name string }, 0)
	for _, obj := range manifests {
		_, ns, name, err := applyManifest(ctx, clients, obj, cache, false)
		ref := fmt.Sprintf("%s %s/%s", obj.GetKind(), ns, name)
		if ns == "" {
			ref = fmt.Sprintf("%s %s", obj.GetKind(), name)
		}
		if err != nil {
			failed++
			lines = append(lines, "✗ 应用失败 "+ref+": "+err.Error())
			continue
		}
		applied++
		lines = append(lines, "✓ 已应用 "+ref)
		if obj.GetKind() == "Deployment" && ns != "" {
			appliedDeployments = append(appliedDeployments, struct{ cluster, ns, name string }{cluster, ns, name})
		}
	}
	health := "Healthy"
	if failed > 0 {
		health = "Degraded"
	}
	if failed == 0 {
		for _, d := range appliedDeployments {
			dep, err := clients.Kube.AppsV1().Deployments(d.ns).Get(ctx, d.name, metav1.GetOptions{})
			if err != nil {
				continue
			}
			desired := int32(1)
			if dep.Spec.Replicas != nil {
				desired = *dep.Spec.Replicas
			}
			if dep.Status.ReadyReplicas < desired {
				health = "Progressing"
				break
			}
		}
	}
	oldRevision := fieldText(current, "revision", "")
	if oldRevision != "" && oldRevision != commit {
		current["previousRevision"] = oldRevision
	}
	current["revision"] = commit
	current["sync"] = map[bool]string{true: "Synced", false: "OutOfSync"}[failed == 0]
	current["health"] = health
	current["updated"] = crud.Now()
	current["lastSyncAt"] = crud.Now()
	current["lastAppliedCount"] = applied
	current["lastSyncErrorCount"] = failed
	lines = append(lines, fmt.Sprintf("同步结果: 应用 %d 个，失败 %d 个，健康状态 %s", applied, failed, health))
	if failed > 0 {
		return current, lines, fmt.Errorf("同步完成但有 %d 个资源失败", failed)
	}
	return current, lines, nil
}

func gitopsSyncAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	updated, lines, syncErr := performGitOpsSync(ctx, a.Current, "")
	for k, v := range updated {
		a.Current[k] = v
	}
	saved, err := a.Save(ctx)
	if err != nil {
		return nil, err
	}
	if syncErr != nil {
		return nil, syncErr
	}
	out := map[string]any{}
	for k, v := range saved {
		out[k] = v
	}
	out["lines"] = lines
	return out, nil
}

func gitopsRollbackAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	prev := fieldText(a.Current, "previousRevision", "")
	if prev == "" {
		return nil, fmt.Errorf("没有可回滚的历史版本，请先执行一次同步")
	}
	updated, lines, syncErr := performGitOpsSync(ctx, a.Current, prev)
	for k, v := range updated {
		a.Current[k] = v
	}
	saved, err := a.Save(ctx)
	if err != nil {
		return nil, err
	}
	if syncErr != nil {
		return nil, syncErr
	}
	out := map[string]any{}
	for k, v := range saved {
		out[k] = v
	}
	lines = append([]string{"回滚到上一版本 " + prev}, lines...)
	out["lines"] = lines
	return out, nil
}

func gitopsDiffAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	repo := fieldText(a.Current, "repo", "")
	path := fieldText(a.Current, "path", "")
	cluster := fieldText(a.Current, "cluster", "")
	revision := fieldText(a.Current, "revision", "")
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return nil, err
	}
	dir, commit, cleanup, err := materializeGit(ctx, repo, revision)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	manifests, err := loadGitManifests(dir, path)
	if err != nil {
		return nil, err
	}
	cache := map[string]gvrInfo{}
	lines := make([]string, 0, len(manifests)+2)
	lines = append(lines, fmt.Sprintf("--- Git 仓库 %s#%s（%s）", repo, revision, commit))
	lines = append(lines, fmt.Sprintf("+++ 集群 %s", cluster))
	differences := 0
	for _, obj := range manifests {
		info, err := resolveGVR(clients, obj.GetAPIVersion(), obj.GetKind(), cache)
		if err != nil {
			lines = append(lines, "? 无法对比 "+obj.GetKind()+" "+obj.GetName()+": "+err.Error())
			differences++
			continue
		}
		name, ns, _, err := prepareManifestForApply(obj, "default")
		if err != nil {
			differences++
			continue
		}
		var live *unstructured.Unstructured
		if info.namespaced {
			live, err = clients.Dynamic.Resource(info.gvr).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
		} else {
			live, err = clients.Dynamic.Resource(info.gvr).Get(ctx, name, metav1.GetOptions{})
			ns = ""
		}
		ref := fmt.Sprintf("%s %s/%s", obj.GetKind(), ns, name)
		if ns == "" {
			ref = fmt.Sprintf("%s %s", obj.GetKind(), name)
		}
		if apierrors.IsNotFound(err) {
			differences++
			lines = append(lines, "+ 创建 "+ref)
			continue
		}
		if err != nil {
			differences++
			lines = append(lines, "? 读取集群资源失败 "+ref+": "+err.Error())
			continue
		}
		merged, _, _, err := applyManifest(ctx, clients, obj, cache, true)
		if err != nil {
			differences++
			lines = append(lines, "? 预演应用失败 "+ref+": "+err.Error())
			continue
		}
		if reflect.DeepEqual(normalizedContent(live.Object), normalizedContent(merged.Object)) {
			lines = append(lines, "= 无差异 "+ref)
		} else {
			differences++
			lines = append(lines, "~ 需要更新 "+ref)
		}
	}
	lines = append(lines, fmt.Sprintf("差异汇总: 共 %d 个资源，%d 个存在差异", len(manifests), differences))
	return map[string]any{"name": fieldText(a.Current, "name", ""), "differences": differences, "lines": lines}, nil
}
