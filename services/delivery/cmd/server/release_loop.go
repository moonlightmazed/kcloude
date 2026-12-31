package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
)

// startReleaseReconcileLoop 周期性把“发布中”的发布记录与集群中的真实滚动状态对齐。
// 没有这一步，发布记录会永远停在“发布中”，列表里的进度与成功率都没有意义。
func startReleaseReconcileLoop(conn *sql.DB) {
	interval := 30 * time.Second
	if raw := strings.TrimSpace(config.Get("RELEASE_RECONCILE_INTERVAL", "")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d >= 10*time.Second {
			interval = d
		}
	}
	go func() {
		time.Sleep(30 * time.Second)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			reconcileReleases(conn)
		}
	}()
	logger.Printf("[delivery] 发布状态对账已启动，间隔 %s", interval)
}

func reconcileReleases(conn *sql.DB) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rows, err := conn.QueryContext(ctx, "SELECT id, data FROM `delivery_releases` ORDER BY id")
	if err != nil {
		logger.Printf("[delivery] 读取发布记录失败: %v", err)
		return
	}
	type rec struct {
		id     uint64
		data   map[string]any
		status string
	}
	records := make([]rec, 0)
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
		// 四种“仍然有效”的记录都要做“已被取代”判定：
		//  - 发布中 / 已回滚到此版本：进行中的滚动发布，需要推进度，就绪后转为已发布；
		//  - 已暂停：不推进度，但被别的发布覆盖后不能永远停在已暂停；
		//  - 已发布：新发布（发布中）触发后旧版本不再是线上镜像，应转为已被取代，否则同一应用会出现两条“已发布”。
		status := fmt.Sprint(data["status"])
		switch status {
		case "发布中", "已回滚到此版本", "已暂停", "已发布":
		default:
			continue
		}
		records = append(records, rec{id: id, data: data, status: status})
	}
	_ = rows.Close()

	changed := false
	for _, r := range records {
		app, namespace, cluster := releaseScope(r.data)
		clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
		if err != nil {
			continue
		}
		dep, err := clients.Kube.AppsV1().Deployments(namespace).Get(ctx, app, metav1.GetOptions{})
		if err != nil {
			// 目标 Deployment 不存在时保留原状态，由使用者决定是否删除记录。
			continue
		}
		liveImage := ""
		if len(dep.Spec.Template.Spec.Containers) > 0 {
			liveImage = dep.Spec.Template.Spec.Containers[0].Image
		}
		if liveImage != fieldText(r.data, "image", "") {
			// 集群里的镜像已经被别的发布或回滚改走：这条记录不再代表当前版本。
			r.data["status"] = "已被取代"
			r.data["supersededAt"] = crud.Now()
			saveReleaseRecord(ctx, conn, r.id, r.data)
			changed = true
			continue
		}
		if r.status != "发布中" && r.status != "已回滚到此版本" {
			continue
		}
		desired := int32(1)
		if dep.Spec.Replicas != nil {
			desired = *dep.Spec.Replicas
		}
		progress := 100
		if desired > 0 {
			progress = int(dep.Status.UpdatedReplicas) * 100 / int(desired)
			if progress > 100 {
				progress = 100
			}
		}
		ready := desired == 0 || dep.Status.ReadyReplicas >= desired
		progressText := fmt.Sprintf("%d%%", progress)
		if ready {
			r.data["status"] = "已发布"
			r.data["progress"] = "100%"
			r.data["finishedAt"] = crud.Now()
		} else if progressText == fieldText(r.data, "progress", "") {
			// 未就绪且进度没有变化：保持“发布中 / 已回滚到此版本”的原状态。
			continue
		} else {
			r.data["progress"] = progressText
		}
		saveReleaseRecord(ctx, conn, r.id, r.data)
		changed = true
	}
	if changed {
		cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0).
			Bump(context.Background(), "kcloudde:crud:delivery_releases:ver")
	}
}

func saveReleaseRecord(ctx context.Context, conn *sql.DB, id uint64, data map[string]any) {
	raw, err := json.Marshal(data)
	if err != nil {
		return
	}
	name := fieldText(data, "app", fieldText(data, "name", ""))
	if _, err := conn.ExecContext(ctx, "UPDATE `delivery_releases` SET name = ?, data = ? WHERE id = ?", name, raw, id); err != nil {
		logger.Printf("[delivery] 保存发布记录 %s 的状态失败: %v", name, err)
	}
}
