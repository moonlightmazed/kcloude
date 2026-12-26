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

// schedulerInterval 是定时任务的检查间隔。
const schedulerInterval = 30 * time.Second

func startInspectionScheduler(conn *sql.DB, cacheClient *cache.Client) {
	go func() {
		ticker := time.NewTicker(schedulerInterval)
		defer ticker.Stop()
		// 用“上次检查时刻”作为计算窗口起点，而不是固定减去检查间隔：
		// 调度循环一旦被长任务拖慢，固定窗口会漏掉本应触发的计划。
		lastCheck := time.Now().Add(-schedulerInterval)
		for now := range ticker.C {
			since := lastCheck
			lastCheck = time.Now()
			runDueInspections(now, since, conn, cacheClient)
			runDueBackups(now, since, conn, cacheClient)
		}
	}()
	logger.Printf("[ops] 巡检与备份定时调度已启动，检查间隔 %s", schedulerInterval)
}

func loadScheduledRecords(ctx context.Context, conn *sql.DB, table string) ([]struct {
	id   uint64
	data map[string]any
}, error) {
	rows, err := conn.QueryContext(ctx, "SELECT id, data FROM `"+table+"` ORDER BY id")
	if err != nil {
		return nil, err
	}
	type rec = struct {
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
	return records, nil
}

// isScheduleDue 判断 cron 表达式在 (since, now] 窗口内是否有触发点。
func isScheduleDue(schedule string, since, now time.Time) bool {
	spec, err := cron.ParseStandard(schedule)
	if err != nil {
		return false
	}
	return !spec.Next(since).After(now)
}

func runDueInspections(now, since time.Time, conn *sql.DB, cacheClient *cache.Client) {
	records, err := loadScheduledRecords(context.Background(), conn, "ops_inspections")
	if err != nil {
		logger.Printf("[ops] 读取巡检任务失败: %v", err)
		return
	}
	for _, r := range records {
		schedule := strings.TrimSpace(fmt.Sprint(r.data["schedule"]))
		if schedule == "" || schedule == "<nil>" {
			continue
		}
		if _, err := cron.ParseStandard(schedule); err != nil {
			logger.Printf("[ops] 巡检任务 %d 调度表达式无效 %q: %v", r.id, schedule, err)
			continue
		}
		if !isScheduleDue(schedule, since, now) {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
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

func runDueBackups(now, since time.Time, conn *sql.DB, cacheClient *cache.Client) {
	records, err := loadScheduledRecords(context.Background(), conn, "ops_backups")
	if err != nil {
		logger.Printf("[ops] 读取备份策略失败: %v", err)
		return
	}
	invalidate := func(ctx context.Context, table string) {
		if cacheClient != nil {
			cacheClient.Bump(ctx, "kcloudde:crud:"+table+":ver")
		}
	}
	for _, r := range records {
		if strings.TrimSpace(fmt.Sprint(r.data["status"])) == "Paused" {
			continue
		}
		schedule := strings.TrimSpace(fmt.Sprint(r.data["schedule"]))
		if schedule == "" || schedule == "<nil>" {
			continue
		}
		if _, err := cron.ParseStandard(schedule); err != nil {
			logger.Printf("[ops] 备份策略 %d 调度表达式无效 %q: %v", r.id, schedule, err)
			continue
		}
		if !isScheduleDue(schedule, since, now) {
			continue
		}
		// 备份在后台执行（等待快照就绪最长 2 分钟），调度循环不被阻塞；同一策略重复触发会被跳过。
		if started := startBackupJob(conn, invalidate, r.id, r.data); !started {
			logger.Printf("[ops] 备份策略 %s 上一次任务尚未结束，跳过本次调度", fmt.Sprint(r.data["name"]))
		}
	}
}
