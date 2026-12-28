package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/config"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

var errDeploymentRevisionNotFound = errors.New("Deployment 历史版本不存在")

func deploymentRevisionNumber(dep *appsv1.Deployment) int {
	if dep == nil {
		return 0
	}
	rev, _ := strconv.Atoi(strings.TrimSpace(dep.Annotations["deployment.kubernetes.io/revision"]))
	return rev
}

func deploymentContainerImage(dep *appsv1.Deployment, container string) string {
	if dep == nil || len(dep.Spec.Template.Spec.Containers) == 0 {
		return ""
	}
	container = strings.TrimSpace(container)
	if container == "" {
		return dep.Spec.Template.Spec.Containers[0].Image
	}
	for _, item := range dep.Spec.Template.Spec.Containers {
		if item.Name == container {
			return item.Image
		}
	}
	return ""
}

func deploymentRollbackInternal(ctx context.Context, cluster, namespace, name string, revision int, container string) (map[string]any, error) {
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	dep, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	rsList, err := clients.Kube.AppsV1().ReplicaSets(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取历史版本失败: %w", err)
	}
	type revRS struct {
		rev int
		rs  *appsv1.ReplicaSet
	}
	history := make([]revRS, 0)
	for i := range rsList.Items {
		rs := &rsList.Items[i]
		owned := false
		for _, ref := range rs.OwnerReferences {
			if ref.Kind == "Deployment" && ref.UID == dep.UID {
				owned = true
				break
			}
		}
		if !owned {
			continue
		}
		rev, parseErr := strconv.Atoi(strings.TrimSpace(rs.Annotations["deployment.kubernetes.io/revision"]))
		if parseErr != nil {
			continue
		}
		history = append(history, revRS{rev: rev, rs: rs})
	}
	currentRev := deploymentRevisionNumber(dep)
	var target *appsv1.ReplicaSet
	if revision > 0 {
		for _, item := range history {
			if item.rev == revision {
				target = item.rs
				break
			}
		}
		if target == nil {
			return nil, fmt.Errorf("%w: revision %d", errDeploymentRevisionNotFound, revision)
		}
	} else {
		if currentRev == 0 && len(history) > 0 {
			for _, item := range history {
				if item.rev > currentRev {
					currentRev = item.rev
				}
			}
		}
		best := 0
		for _, item := range history {
			if item.rev < currentRev && item.rev > best {
				best = item.rev
				target = item.rs
			}
		}
		if target == nil {
			return nil, fmt.Errorf("Deployment %s 没有可回滚的历史版本", name)
		}
	}
	previousRev := deploymentRevisionNumber(dep)
	dep.Spec.Template = *target.Spec.Template.DeepCopy()
	updated, err := clients.Kube.AppsV1().Deployments(namespace).Update(ctx, dep, metav1.UpdateOptions{})
	if err != nil {
		return nil, fmt.Errorf("回滚 Deployment 失败: %w", err)
	}
	newRevision := deploymentRevisionNumber(updated)
	if !dep.Spec.Paused {
		newRevision = waitDeploymentRevision(ctx, clients, namespace, name, previousRev)
	}
	return map[string]any{
		"revision":  newRevision,
		"image":     deploymentContainerImage(updated, container),
		"updatedAt": time.Now().Format("2006-01-02 15:04:05"),
	}, nil
}

func deploymentPauseInternal(ctx context.Context, cluster, namespace, name string, paused bool) (map[string]any, error) {
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	dep, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	dep.Spec.Paused = paused
	updated, err := clients.Kube.AppsV1().Deployments(namespace).Update(ctx, dep, metav1.UpdateOptions{})
	if err != nil {
		return nil, fmt.Errorf("切换 Deployment 暂停状态失败: %w", err)
	}
	return map[string]any{"paused": updated.Spec.Paused}, nil
}

func deploymentImageInternal(ctx context.Context, cluster, namespace, name, image, container string) (map[string]any, error) {
	image = strings.TrimSpace(image)
	if image == "" {
		return nil, fmt.Errorf("缺少镜像地址 image")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	dep, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	if len(dep.Spec.Template.Spec.Containers) == 0 {
		return nil, fmt.Errorf("Deployment %s 未找到可更新的容器", name)
	}
	index := 0
	container = strings.TrimSpace(container)
	if container != "" {
		found := -1
		for i := range dep.Spec.Template.Spec.Containers {
			if dep.Spec.Template.Spec.Containers[i].Name == container {
				found = i
				break
			}
		}
		if found < 0 {
			return nil, fmt.Errorf("Deployment %s 未找到容器 %s", name, container)
		}
		index = found
	}
	previousRev := deploymentRevisionNumber(dep)
	previousImage := dep.Spec.Template.Spec.Containers[index].Image
	dep.Spec.Template.Spec.Containers[index].Image = image
	updated, err := clients.Kube.AppsV1().Deployments(namespace).Update(ctx, dep, metav1.UpdateOptions{})
	if err != nil {
		return nil, fmt.Errorf("更新 Deployment 镜像失败: %w", err)
	}
	revision := deploymentRevisionNumber(updated)
	if image != previousImage && !dep.Spec.Paused {
		revision = waitDeploymentRevision(ctx, clients, namespace, name, previousRev)
	}
	return map[string]any{
		"image":     image,
		"revision":  revision,
		"updatedAt": time.Now().Format("2006-01-02 15:04:05"),
	}, nil
}

func waitDeploymentRevision(ctx context.Context, clients *kubeclient.Clients, namespace, name string, previous int) int {
	deadline := time.Now().Add(5 * time.Second)
	latest := previous
	for {
		dep, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
		if err == nil {
			latest = deploymentRevisionNumber(dep)
			if latest != previous {
				return latest
			}
		}
		if time.Now().After(deadline) {
			return latest
		}
		select {
		case <-ctx.Done():
			return latest
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func authorizeWorkloadDeploymentAction(ctx context.Context, cluster, namespace, action string) error {
	identity := middleware.IdentityFromContext(ctx)
	if identity == nil || strings.TrimSpace(identity.Actor) == "" {
		return fmt.Errorf("缺少调用者身份")
	}
	payload, _ := json.Marshal(map[string]any{
		"actor":     identity.Actor,
		"method":    http.MethodPost,
		"path":      "/api/workload/deployments/1/" + action,
		"cluster":   cluster,
		"namespace": namespace,
	})
	target := strings.TrimRight(config.Get("SVC_SECURITY", "http://127.0.0.1:9006"), "/") + "/internal/rbac/authorize"
	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("权限服务不可用: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	var parsed struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Allowed bool   `json:"allowed"`
			Reason  string `json:"reason"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || resp.StatusCode >= 300 || parsed.Code != 0 {
		return fmt.Errorf("权限评估失败")
	}
	if !parsed.Data.Allowed {
		reason := parsed.Data.Reason
		if reason == "" {
			reason = "当前账号无权执行该操作"
		}
		return fmt.Errorf("%s", reason)
	}
	return nil
}

func workloadInternalErrorStatus(err error) int {
	switch {
	case errors.Is(err, errDeploymentRevisionNotFound):
		return http.StatusNotFound
	case apierrors.IsNotFound(err):
		return http.StatusNotFound
	case apierrors.IsForbidden(err):
		return http.StatusForbidden
	case apierrors.IsConflict(err):
		return http.StatusConflict
	}
	message := err.Error()
	if strings.Contains(message, "无权") || strings.Contains(message, "权限") {
		return http.StatusForbidden
	}
	if strings.Contains(message, "缺少") || strings.Contains(message, "无效") || strings.Contains(message, "必须") || strings.Contains(message, "不能") {
		return http.StatusBadRequest
	}
	return http.StatusBadGateway
}

func registerDeploymentInternalRoutes(h *server.Hertz) {
	h.POST("/internal/workload/deployments/:cluster/:ns/:name/rollback", func(ctx context.Context, c *app.RequestContext) {
		ctx = middleware.WithIdentityGroups(ctx, string(c.GetHeader(middleware.HeaderAuthUser)), middleware.RolesFromRequest(c), middleware.GroupsFromRequest(c))
		cluster := strings.TrimSpace(string(c.Param("cluster")))
		namespace := strings.TrimSpace(string(c.Param("ns")))
		name := strings.TrimSpace(string(c.Param("name")))
		body := map[string]any{}
		if raw, err := c.Body(); err == nil && len(raw) > 0 {
			if json.Unmarshal(raw, &body) != nil || body == nil {
				response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
				return
			}
		}
		revision, ok := crudIntValue(body["revision"])
		if !ok || revision < 1 {
			response.Fail(c, http.StatusBadRequest, "回滚需要正整数 revision")
			return
		}
		if err := authorizeWorkloadDeploymentAction(ctx, cluster, namespace, "rollback"); err != nil {
			response.Fail(c, workloadInternalErrorStatus(err), err.Error())
			return
		}
		result, err := deploymentRollbackInternal(ctx, cluster, namespace, name, revision, mapString(body, "container", ""))
		if err != nil {
			response.Fail(c, workloadInternalErrorStatus(err), err.Error())
			return
		}
		response.OK(c, result)
	})
	h.POST("/internal/workload/deployments/:cluster/:ns/:name/pause", func(ctx context.Context, c *app.RequestContext) {
		ctx = middleware.WithIdentityGroups(ctx, string(c.GetHeader(middleware.HeaderAuthUser)), middleware.RolesFromRequest(c), middleware.GroupsFromRequest(c))
		cluster := strings.TrimSpace(string(c.Param("cluster")))
		namespace := strings.TrimSpace(string(c.Param("ns")))
		name := strings.TrimSpace(string(c.Param("name")))
		body := map[string]any{}
		if raw, err := c.Body(); err == nil && len(raw) > 0 {
			if json.Unmarshal(raw, &body) != nil || body == nil {
				response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
				return
			}
		}
		paused, ok := body["paused"].(bool)
		if !ok {
			response.Fail(c, http.StatusBadRequest, "缺少布尔字段 paused")
			return
		}
		if err := authorizeWorkloadDeploymentAction(ctx, cluster, namespace, "pause"); err != nil {
			response.Fail(c, workloadInternalErrorStatus(err), err.Error())
			return
		}
		result, err := deploymentPauseInternal(ctx, cluster, namespace, name, paused)
		if err != nil {
			response.Fail(c, workloadInternalErrorStatus(err), err.Error())
			return
		}
		response.OK(c, result)
	})
	h.POST("/internal/workload/deployments/:cluster/:ns/:name/image", func(ctx context.Context, c *app.RequestContext) {
		ctx = middleware.WithIdentityGroups(ctx, string(c.GetHeader(middleware.HeaderAuthUser)), middleware.RolesFromRequest(c), middleware.GroupsFromRequest(c))
		cluster := strings.TrimSpace(string(c.Param("cluster")))
		namespace := strings.TrimSpace(string(c.Param("ns")))
		name := strings.TrimSpace(string(c.Param("name")))
		body := map[string]any{}
		if raw, err := c.Body(); err == nil && len(raw) > 0 {
			if json.Unmarshal(raw, &body) != nil || body == nil {
				response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
				return
			}
		}
		if err := authorizeWorkloadDeploymentAction(ctx, cluster, namespace, "image"); err != nil {
			response.Fail(c, workloadInternalErrorStatus(err), err.Error())
			return
		}
		result, err := deploymentImageInternal(ctx, cluster, namespace, name, mapString(body, "image", ""), mapString(body, "container", ""))
		if err != nil {
			response.Fail(c, workloadInternalErrorStatus(err), err.Error())
			return
		}
		response.OK(c, result)
	})
}

func crudIntValue(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case json.Number:
		n, err := typed.Int64()
		return int(n), err == nil
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(typed))
		return n, err == nil
	default:
		return 0, false
	}
}
