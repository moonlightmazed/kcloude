package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
)

// gitopsSyncInterval 返回 GitOps 自动同步间隔；GITOPS_SYNC_INTERVAL=0 表示关闭自动同步。
// 没有自动同步时，Git 中的变更只有在有人手动点击同步后才会到达集群。
func gitopsSyncInterval() time.Duration {
	raw := strings.TrimSpace(config.Get("GITOPS_SYNC_INTERVAL", "5m"))
	if raw == "" || raw == "0" {
		return 0
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < time.Minute {
		logger.Printf("[delivery] GITOPS_SYNC_INTERVAL=%q 无效，使用默认 5m", raw)
		return 5 * time.Minute
	}
	return d
}

// startGitOpsAutoSync 在后台按间隔同步所有开启 autoSync 的 GitOps 应用。
func startGitOpsAutoSync(conn *sql.DB) {
	interval := gitopsSyncInterval()
	if interval == 0 {
		logger.Printf("[delivery] GitOps 自动同步已关闭（GITOPS_SYNC_INTERVAL=0），仅支持手动同步")
		return
	}
	go func() {
		// 启动后稍作等待，避免与其他模块初始化争抢资源。
		time.Sleep(45 * time.Second)
		for {
			runAutoGitOpsSync(conn)
			time.Sleep(interval)
		}
	}()
	logger.Printf("[delivery] GitOps 自动同步已启动，间隔 %s", interval)
}

// runAutoGitOpsSync 执行一轮自动同步；单个应用的失败不影响其它应用。
func runAutoGitOpsSync(conn *sql.DB) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	rows, err := conn.QueryContext(ctx, "SELECT id, name, data FROM `delivery_gitops_apps` ORDER BY id")
	if err != nil {
		logger.Printf("[delivery] 读取 GitOps 应用失败: %v", err)
		return
	}
	type record struct {
		id   uint64
		name string
		data map[string]any
	}
	records := make([]record, 0)
	for rows.Next() {
		var id uint64
		var name string
		var raw []byte
		if err := rows.Scan(&id, &name, &raw); err != nil {
			continue
		}
		data := map[string]any{}
		if json.Unmarshal(raw, &data) != nil {
			continue
		}
		if enabled, has := crud.Bool(data, "autoSync"); has && !enabled {
			continue
		}
		records = append(records, record{id: id, name: name, data: data})
	}
	_ = rows.Close()

	changed := false
	for _, rec := range records {
		if ctx.Err() != nil {
			logger.Printf("[delivery] 本轮 GitOps 自动同步超出时间预算，剩余应用延后到下一轮")
			break
		}
		syncCtx, syncCancel := context.WithTimeout(ctx, 3*time.Minute)
		updated, _, err := performGitOpsSync(syncCtx, rec.data, "")
		syncCancel()
		if err != nil {
			logger.Printf("[delivery] GitOps 应用 %s 自动同步: %v", rec.name, err)
		}
		raw, marshalErr := json.Marshal(updated)
		if marshalErr != nil {
			continue
		}
		if _, err := conn.ExecContext(ctx, "UPDATE `delivery_gitops_apps` SET name = ?, data = ? WHERE id = ?", rec.name, raw, rec.id); err != nil {
			logger.Printf("[delivery] 保存 GitOps 应用 %s 同步结果失败: %v", rec.name, err)
			continue
		}
		changed = true
		if synced, _ := updated["syncedCommit"].(string); synced != "" {
			logger.Printf("[delivery] GitOps 应用 %s 已同步到 %s", rec.name, synced[:min(8, len(synced))])
		}
	}
	if changed {
		cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0).
			Bump(context.Background(), "kcloudde:crud:delivery_gitops_apps:ver")
	}
}
