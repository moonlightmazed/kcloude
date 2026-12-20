package main

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
)

func fieldText(m map[string]any, key, fallback string) string {
	if v, ok := m[key]; ok && v != nil {
		s := strings.TrimSpace(fmt.Sprint(v))
		if s != "" && s != "<nil>" {
			return s
		}
	}
	return fallback
}

func releaseScope(m map[string]any) (app, namespace, cluster string) {
	app = fieldText(m, "app", "")
	if app == "" {
		app = fieldText(m, "name", "")
	}
	namespace = fieldText(m, "namespace", "default")
	cluster = fieldText(m, "cluster", "")
	return
}

func releaseBeforeCreate(ctx context.Context, body map[string]any) error {
	app, namespace, cluster := releaseScope(body)
	if app == "" {
		return fmt.Errorf("应用名称不能为空")
	}
	image := fieldText(body, "image", "")
	if image == "" {
		return fmt.Errorf("发布镜像 image 不能为空")
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	dep, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, app, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取目标 Deployment %s/%s 失败: %v", namespace, app, err)
	}
	if len(dep.Spec.Template.Spec.Containers) == 0 {
		return fmt.Errorf("Deployment %s 未找到可发布容器", app)
	}
	dep.Spec.Template.Spec.Containers[0].Image = image
	if _, err := clients.Kube.AppsV1().Deployments(namespace).Update(ctx, dep, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("发布更新 Deployment 失败: %v", err)
	}
	body["app"] = app
	body["namespace"] = namespace
	body["cluster"] = cluster
	body["image"] = image
	body["status"] = "已发布"
	body["progress"] = "100%"
	body["time"] = crud.Now()
	return nil
}

func releaseRollbackAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	app, namespace, cluster := releaseScope(a.Current)
	if app == "" {
		return nil, fmt.Errorf("缺少应用名称")
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return nil, err
	}
	dep, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, app, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 Deployment 失败: %v", err)
	}
	rsList, err := clients.Kube.AppsV1().ReplicaSets(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取历史版本失败: %v", err)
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
		rev, err := strconv.Atoi(rs.Annotations["deployment.kubernetes.io/revision"])
		if err != nil {
			continue
		}
		history = append(history, revRS{rev: rev, rs: rs})
	}
	curRev, _ := strconv.Atoi(dep.Annotations["deployment.kubernetes.io/revision"])
	if curRev == 0 && len(history) > 0 {
		sort.Slice(history, func(i, j int) bool { return history[i].rev > history[j].rev })
		curRev = history[0].rev
	}
	sort.Slice(history, func(i, j int) bool { return history[i].rev > history[j].rev })
	var target *appsv1.ReplicaSet
	for _, h := range history {
		if h.rev < curRev {
			target = h.rs
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("Deployment %s 没有可回滚的历史版本", app)
	}
	dep.Spec.Template = *target.Spec.Template.DeepCopy()
	if _, err := clients.Kube.AppsV1().Deployments(namespace).Update(ctx, dep, metav1.UpdateOptions{}); err != nil {
		return nil, fmt.Errorf("回滚 Deployment 失败: %v", err)
	}
	a.Current["status"] = "已回滚"
	a.Current["progress"] = "100%"
	a.Current["time"] = crud.Now()
	a.Current["rollbackToRevision"] = target.Annotations["deployment.kubernetes.io/revision"]
	return a.Save(ctx)
}

func releasePauseAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	app, namespace, cluster := releaseScope(a.Current)
	if app == "" {
		return nil, fmt.Errorf("缺少应用名称")
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return nil, err
	}
	dep, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, app, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 Deployment 失败: %v", err)
	}
	dep.Spec.Paused = !dep.Spec.Paused
	if _, err := clients.Kube.AppsV1().Deployments(namespace).Update(ctx, dep, metav1.UpdateOptions{}); err != nil {
		return nil, fmt.Errorf("切换 Deployment 暂停状态失败: %v", err)
	}
	if dep.Spec.Paused {
		a.Current["status"] = "已暂停"
	} else {
		a.Current["status"] = "发布中"
	}
	a.Current["time"] = crud.Now()
	return a.Save(ctx)
}

func releaseLogsAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	app, namespace, cluster := releaseScope(a.Current)
	if app == "" {
		return nil, fmt.Errorf("缺少应用名称")
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return nil, err
	}
	events, err := clients.Kube.CoreV1().Events(namespace).List(ctx, metav1.ListOptions{
		FieldSelector: fmt.Sprintf("involvedObject.name=%s,involvedObject.kind=Deployment", app),
	})
	if err != nil {
		return nil, fmt.Errorf("读取 Deployment 事件失败: %v", err)
	}
	lines := make([]string, 0, len(events.Items)+2)
	lines = append(lines, fmt.Sprintf("应用 %s/%s 最近事件（集群 %s）：", namespace, app, cluster))
	type ev struct {
		ts   time.Time
		line string
	}
	items := make([]ev, 0, len(events.Items))
	for _, e := range events.Items {
		ts := e.LastTimestamp.Time
		if ts.IsZero() {
			ts = e.CreationTimestamp.Time
		}
		items = append(items, ev{
			ts:   ts,
			line: fmt.Sprintf("%s %s %s %s", ts.Local().Format("2006-01-02 15:04:05"), e.Type, e.Reason, e.Message),
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ts.Before(items[j].ts) })
	for _, it := range items {
		lines = append(lines, it.line)
	}
	if len(items) == 0 {
		lines = append(lines, "暂无 Deployment 事件记录")
	}
	var _ = corev1.EventTypeNormal
	return map[string]any{
		"name":  app,
		"app":   app,
		"lines": lines,
	}, nil
}
