package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeutil "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
)

var psaLevels = map[string]bool{"privileged": true, "baseline": true, "restricted": true}

func psaNamespaceLabelsFromBody(body map[string]any) (map[string]string, error) {
	labels := map[string]string{}
	for _, item := range []struct{ key, label string }{
		{"enforce", "pod-security.kubernetes.io/enforce"},
		{"audit", "pod-security.kubernetes.io/audit"},
		{"warn", "pod-security.kubernetes.io/warn"},
	} {
		level := strings.TrimSpace(fmt.Sprint(body[item.key]))
		if level == "" || level == "<nil>" {
			continue
		}
		if !psaLevels[level] {
			return nil, fmt.Errorf("%s 必须是 privileged、baseline 或 restricted", item.key)
		}
		labels[item.label] = level
		versionKey := item.key + "Version"
		version := strings.TrimSpace(fmt.Sprint(body[versionKey]))
		if version == "" || version == "<nil>" {
			version = "latest"
		}
		if version != "latest" && !strings.HasPrefix(version, "v1.") {
			return nil, fmt.Errorf("%s 必须是 latest 或 v1.x", versionKey)
		}
		labels[item.label+"-version"] = version
	}
	if len(labels) == 0 {
		return nil, fmt.Errorf("至少需要设置 enforce、audit 或 warn 之一")
	}
	return labels, nil
}

func canUpdateNamespacePSA(ctx context.Context) bool {
	identity := middleware.IdentityFromContext(ctx)
	if identity == nil {
		return true
	}
	if middleware.HasAdminRole(identity.Roles) {
		return true
	}
	for _, role := range identity.Roles {
		switch strings.ToLower(strings.TrimSpace(role)) {
		case "cluster-owner", "cluster-admin":
			return true
		}
	}
	return false
}

func projectNamespacePSAAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	if !canUpdateNamespacePSA(ctx) {
		return nil, &crud.ForbiddenError{Message: "只有集群所有者或平台管理员可以修改命名空间 PSA 标签"}
	}
	cluster := crud.TextField(a.Current, "cluster")
	namespace := crud.TextField(a.Current, "namespace")
	if cluster == "" || namespace == "" {
		return nil, fmt.Errorf("命名空间记录缺少 cluster 或 namespace")
	}
	labels, err := psaNamespaceLabelsFromBody(a.Body)
	if err != nil {
		return nil, err
	}
	clients, err := kubeutil.ClientsForCluster(ctx, cluster)
	if err != nil {
		return nil, fmt.Errorf("连接集群 %s 失败: %w", cluster, err)
	}
	ns, err := clients.Kube.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取命名空间 %s 失败: %w", namespace, err)
	}
	if ns.Labels == nil {
		ns.Labels = map[string]string{}
	}
	for key, value := range labels {
		ns.Labels[key] = value
	}
	if _, err := clients.Kube.CoreV1().Namespaces().Update(ctx, ns, metav1.UpdateOptions{}); err != nil {
		return nil, fmt.Errorf("写入命名空间 PSA 标签失败: %w", err)
	}
	actor := middleware.ActorFromContext(ctx)
	insertProjectInternalAudit(ctx, a.DB, actor, "namespace.psa", cluster, namespace+" labels="+fmt.Sprint(labels), "成功")
	out := map[string]any{}
	for k, v := range a.Current {
		out[k] = v
	}
	out["psaLabels"] = labels
	out["updatedAt"] = crud.Now()
	return out, nil
}

func applyClusterPSADefault(ctx context.Context, cluster, namespace string) error {
	payload, _ := json.Marshal(map[string]any{"cluster": cluster, "namespace": namespace})
	target := strings.TrimRight(config.Get("SVC_CLUSTER", "http://127.0.0.1:9001"), "/") + "/internal/psa/apply-namespace"
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("集群服务返回 HTTP %d", resp.StatusCode)
	}
	return nil
}

func applyClusterPSADefaultBestEffort(ctx context.Context, cluster, namespace string) {
	if err := applyClusterPSADefault(ctx, cluster, namespace); err != nil {
		logger.Printf("[auth] 为命名空间 %s/%s 应用默认 PSA 模板失败: %v", cluster, namespace, err)
	}
}
