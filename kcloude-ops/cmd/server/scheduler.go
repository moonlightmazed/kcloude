package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/logger"
)

func startInspectionScheduler(conn *sql.DB, cacheClient *cache.Client) {
	interval := 30 * time.Second
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for now := range ticker.C {
			runDueInspections(now, interval, conn, cacheClient)
			runDueBackups(now, interval, conn, cacheClient)
		}
	}()
	logger.Printf("[ops] 巡检与备份定时调度已启动，检查间隔 %s", interval)
}

func runDueInspections(now time.Time, interval time.Duration, conn *sql.DB, cacheClient *cache.Client) {
	rows, err := conn.QueryContext(context.Background(), "SELECT id, data FROM `ops_inspections` ORDER BY id")
	if err != nil {
		logger.Printf("[ops] 读取巡检任务失败: %v", err)
		return
	}
	type rec struct {
		id   uint64
		data map[string]any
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
		records = append(records, rec{id: id, data: data})
	}
	_ = rows.Close()
	base := now.Add(-interval)
	for _, r := range records {
		schedule := strings.TrimSpace(fmt.Sprint(r.data["schedule"]))
		if schedule == "" || schedule == "<nil>" {
			continue
		}
		spec, err := cron.ParseStandard(schedule)
		if err != nil {
			logger.Printf("[ops] 巡检任务 %d 调度表达式无效 %q: %v", r.id, schedule, err)
			continue
		}
		next := spec.Next(base)
		if next.After(now) {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		updated, lines, err := performInspection(ctx, r.data)
		cancel()
		if err != nil {
			logger.Printf("[ops] 定时巡检任务 %d 执行失败: %v", r.id, err)
			continue
		}
		raw, err := json.Marshal(updated)
		if err != nil {
			continue
		}
		name := fmt.Sprint(updated["name"])
		if _, err := conn.ExecContext(context.Background(), "UPDATE `ops_inspections` SET name = ?, data = ? WHERE id = ?", name, raw, r.id); err != nil {
			logger.Printf("[ops] 保存定时巡检结果失败 id=%d: %v", r.id, err)
			continue
		}
		if cacheClient != nil {
			cacheClient.Bump(context.Background(), "kcloudde:crud:ops_inspections:ver")
		}
		logger.Printf("[ops] 定时巡检任务 %s 执行完成: %v", name, lines)
	}
}

func runDueBackups(now time.Time, interval time.Duration, conn *sql.DB, cacheClient *cache.Client) {
	rows, err := conn.QueryContext(context.Background(), "SELECT id, data FROM `ops_backups` ORDER BY id")
	if err != nil {
		logger.Printf("[ops] 读取备份策略失败: %v", err)
		return
	}
	type rec struct {
		id   uint64
		data map[string]any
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
		records = append(records, rec{id: id, data: data})
	}
	_ = rows.Close()
	base := now.Add(-interval)
	for _, r := range records {
		if strings.TrimSpace(fmt.Sprint(r.data["status"])) == "Paused" {
			continue
		}
		schedule := strings.TrimSpace(fmt.Sprint(r.data["schedule"]))
		if schedule == "" || schedule == "<nil>" {
			continue
		}
		spec, err := cron.ParseStandard(schedule)
		if err != nil {
			logger.Printf("[ops] 备份策略 %d 调度表达式无效 %q: %v", r.id, schedule, err)
			continue
		}
		if spec.Next(base).After(now) {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		updated, lines, err := performBackup(ctx, r.data)
		cancel()
		if err != nil {
			logger.Printf("[ops] 定时备份策略 %d 执行失败: %v", r.id, err)
			r.data["lastRunAt"] = now.Format("2006-01-02 15:04:05")
			r.data["lastResult"] = "失败: " + err.Error()
			r.data["nextBackup"] = nextBackupTime(fmt.Sprint(r.data["schedule"]))
			if raw, mErr := json.Marshal(r.data); mErr == nil {
				_, _ = conn.ExecContext(context.Background(), "UPDATE `ops_backups` SET data = ? WHERE id = ?", raw, r.id)
				if cacheClient != nil {
					cacheClient.Bump(context.Background(), "kcloudde:crud:ops_backups:ver")
				}
			}
			continue
		}
		raw, err := json.Marshal(updated)
		if err != nil {
			continue
		}
		name := fmt.Sprint(updated["name"])
		if _, err := conn.ExecContext(context.Background(), "UPDATE `ops_backups` SET name = ?, data = ? WHERE id = ?", name, raw, r.id); err != nil {
			logger.Printf("[ops] 保存定时备份结果失败 id=%d: %v", r.id, err)
			continue
		}
		if cacheClient != nil {
			cacheClient.Bump(context.Background(), "kcloudde:crud:ops_backups:ver")
		}
		logger.Printf("[ops] 定时备份任务 %s 执行完成: %v", name, lines)
	}
}
