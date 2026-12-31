package main

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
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

// releaseRevision 返回发布版本号；未填写时按时间生成，保证同一应用可以保留多条发布记录。
func releaseRevision(body map[string]any) string {
	if rev := fieldText(body, "revision", ""); rev != "" {
		return rev
	}
	return time.Now().Format("20060102-150405")
}

func releaseValidateCreate(ctx context.Context, conn *sql.DB, body map[string]any) error {
	app, namespace, cluster := releaseScope(body)
	if app == "" {
		return fmt.Errorf("应用名称不能为空")
	}
	// 在修改集群之前先确认版本号不重复，避免出现“集群已更新但记录写入失败”的不一致。
	var count int
	if err := conn.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM `delivery_releases` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.namespace')) = ? AND name = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.revision')) = ?",
		cluster, namespace, app, releaseRevision(body),
	).Scan(&count); err != nil {
		return fmt.Errorf("校验发布版本唯一性失败")
	}
	if count > 0 {
		return fmt.Errorf("应用 %s 的发布版本 %s 已存在，请更换版本号", app, releaseRevision(body))
	}
	return nil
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
	result, err := callWorkloadDeployment(ctx, cluster, namespace, app, "image", map[string]any{"image": image})
	if err != nil {
		auditDelivery(middleware.ActorFromContext(ctx), "release.create", cluster, fmt.Sprintf("%s/%s image=%s", namespace, app, image), "失败: "+err.Error())
		return fmt.Errorf("发布更新 Deployment 失败: %v", err)
	}
	body["app"] = app
	body["namespace"] = namespace
	body["cluster"] = cluster
	body["revision"] = releaseRevision(body)
	body["image"] = image
	if revision, ok := crud.Int(result, "revision"); ok && revision > 0 {
		body["deploymentRevision"] = revision
	}
	// 镜像更新只是触发了滚动发布，Pod 是否全部就绪要等控制器完成后才知道，不能在这里直接标记为“已发布 100%”。
	body["status"] = "发布中"
	body["progress"] = "0%"
	body["operator"] = fieldText(body, "operator", middleware.ActorFromContext(ctx))
	body["time"] = crud.Now()
	delete(body, "rollbackToRevision")
	auditDelivery(middleware.ActorFromContext(ctx), "release.create", cluster, fmt.Sprintf("%s/%s revision=%s image=%s", namespace, app, body["revision"], image), "成功")
	return nil
}

// releaseRollbackAction 把目标 Deployment 的镜像回滚到这条发布记录对应的版本（“回滚到此版本”）。
func releaseRollbackAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	app, namespace, cluster := releaseScope(a.Current)
	if app == "" {
		return nil, fmt.Errorf("缺少应用名称")
	}
	actor := middleware.ActorFromContext(ctx)
	deploymentRevision, hasDeploymentRevision := crud.Int(a.Current, "deploymentRevision")
	if hasDeploymentRevision && deploymentRevision > 0 {
		if _, err := callWorkloadDeployment(ctx, cluster, namespace, app, "rollback", map[string]any{"revision": deploymentRevision}); err != nil {
			auditDelivery(actor, "release.rollback", cluster, fmt.Sprintf("%s/%s revision=%d", namespace, app, deploymentRevision), "失败: "+err.Error())
			return nil, fmt.Errorf("回滚 Deployment 失败: %v", err)
		}
	} else {
		image := fieldText(a.Current, "image", "")
		if image == "" {
			return nil, fmt.Errorf("该发布记录没有 Deployment revision 或镜像信息，无法回滚到此版本")
		}
		if _, err := callWorkloadDeployment(ctx, cluster, namespace, app, "image", map[string]any{"image": image}); err != nil {
			auditDelivery(actor, "release.rollback", cluster, fmt.Sprintf("%s/%s image=%s", namespace, app, image), "失败: "+err.Error())
			return nil, fmt.Errorf("回滚 Deployment 失败: %v", err)
		}
	}
	now := crud.Now()
	// 同一应用的其它记录（当前版本以及仍在滚动 / 暂停中的版本）都不再代表集群里的镜像。
	if _, err := a.DB.ExecContext(ctx,
		"UPDATE `delivery_releases` SET data = JSON_SET(data, '$.status', '已被回滚') WHERE id <> ? AND name = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.namespace')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.status')) IN ('已发布', '发布中', '已暂停')",
		a.ID, app, cluster, namespace,
	); err != nil {
		logger.Printf("[delivery] 更新应用 %s 的历史发布状态失败: %v", app, err)
	}
	// 回滚本身也是一次滚动发布：先保持“已回滚到此版本”，进度与就绪状态由对账循环推进，就绪后转为“已发布”。
	// time 保留原始发布时间，回滚时刻单独记在 rollbackAt；原发布留下的完成时间不再适用。
	a.Current["status"] = "已回滚到此版本"
	a.Current["progress"] = "0%"
	delete(a.Current, "finishedAt")
	a.Current["rollbackAt"] = now
	a.Current["rollbackBy"] = actor
	saved, err := a.Save(ctx)
	if err != nil {
		return nil, err
	}
	a.Invalidate(ctx, "delivery_releases")
	kubeclient.TriggerClusterSync(cluster)
	auditDelivery(actor, "release.rollback", cluster, fmt.Sprintf("%s/%s", namespace, app), "成功")
	return saved, nil
}

func releasePauseAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	// 同一应用可以有多条发布记录，而 spec.paused 是 Deployment 级别的状态：
	// 只允许对“发布中 / 已暂停”的记录操作，避免在一条已发布的历史记录上暂停另一次滚动。
	status := fieldText(a.Current, "status", "")
	if status != "发布中" && status != "已暂停" {
		return nil, fmt.Errorf("只有发布中或已暂停的发布才能暂停 / 继续，当前状态为「%s」", status)
	}
	app, namespace, cluster := releaseScope(a.Current)
	if app == "" {
		return nil, fmt.Errorf("缺少应用名称")
	}
	paused, ok := a.Body["paused"].(bool)
	if !ok {
		return nil, fmt.Errorf("缺少布尔字段 paused")
	}
	actor := middleware.ActorFromContext(ctx)
	if _, err := callWorkloadDeployment(ctx, cluster, namespace, app, "pause", map[string]any{"paused": paused}); err != nil {
		auditDelivery(actor, "release.pause", cluster, fmt.Sprintf("%s/%s paused=%v", namespace, app, paused), "失败: "+err.Error())
		return nil, fmt.Errorf("切换 Deployment 暂停状态失败: %v", err)
	}
	// time 是发布的开始时间，暂停 / 继续只改状态，不能把它覆盖成当前时刻。
	msg := "已继续滚动发布"
	if paused {
		a.Current["status"] = "已暂停"
		msg = "已暂停滚动发布"
	} else {
		a.Current["status"] = "发布中"
	}
	a.Current["pausedAt"] = crud.Now()
	saved, err := a.Save(ctx)
	if err != nil {
		return nil, err
	}
	if saved == nil {
		saved = map[string]any{}
	}
	saved["message"] = msg
	auditDelivery(actor, "release.pause", cluster, fmt.Sprintf("%s/%s paused=%v", namespace, app, paused), "成功")
	return saved, nil
}

func releaseLogsAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	app, namespace, cluster := releaseScope(a.Current)
	if app == "" {
		return nil, fmt.Errorf("缺少应用名称")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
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
