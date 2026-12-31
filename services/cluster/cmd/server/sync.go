package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
)

// resourceCache 用于同步完成后让各模块列表缓存失效，由 start 初始化。
var resourceCache *cache.Client

// syncing 记录正在后台同步的集群，避免同一集群重复排队。
var syncing = struct {
	sync.Mutex
	m map[string]bool
}{m: map[string]bool{}}

var debouncedSync = struct {
	sync.Mutex
	timers map[string]*time.Timer
}{timers: map[string]*time.Timer{}}

// scheduleClusterSync coalesces Agent watch events into one sync per cluster
// after a short quiet period.
func scheduleClusterSync(conn *sql.DB, name string) {
	debouncedSync.Lock()
	defer debouncedSync.Unlock()
	if timer := debouncedSync.timers[name]; timer != nil {
		timer.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(2*time.Second, func() {
		debouncedSync.Lock()
		if debouncedSync.timers[name] == timer {
			delete(debouncedSync.timers, name)
		}
		debouncedSync.Unlock()
		triggerClusterSync(conn, name)
	})
	debouncedSync.timers[name] = timer
}

// clusterSyncInterval 返回定时同步间隔；CLUSTER_SYNC_INTERVAL=0 表示关闭定时同步。
// 同步只发生在导入时刻会让平台数据随集群变化逐渐失真（Pod 重建、扩缩容、外部变更都看不到）。
func clusterSyncInterval() time.Duration {
	raw := strings.TrimSpace(config.Get("CLUSTER_SYNC_INTERVAL", "5m"))
	if raw == "" || raw == "0" {
		return 0
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 30*time.Second {
		logger.Printf("[cluster] CLUSTER_SYNC_INTERVAL=%q 无效，使用默认 5m", raw)
		return 5 * time.Minute
	}
	return d
}

// listClusterNames 返回全部已接入集群的名称。
func listClusterNames(ctx context.Context, conn *sql.DB) []string {
	rows, err := conn.QueryContext(ctx, "SELECT name FROM `cluster_clusters` ORDER BY id")
	if err != nil {
		logger.Printf("[cluster] 读取集群列表失败: %v", err)
		return nil
	}
	defer rows.Close()
	names := make([]string, 0)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err == nil && strings.TrimSpace(name) != "" {
			names = append(names, name)
		}
	}
	return names
}

// loadClusterRecord 读取集群记录；集群不存在时返回 nil。
func loadClusterRecord(ctx context.Context, conn *sql.DB, name string) map[string]any {
	var raw []byte
	err := conn.QueryRowContext(ctx, "SELECT data FROM `cluster_clusters` WHERE name = ? ORDER BY id LIMIT 1", name).Scan(&raw)
	if err != nil {
		return nil
	}
	data := map[string]any{}
	if json.Unmarshal(raw, &data) != nil {
		return nil
	}
	return data
}

// markSyncStatus 只更新集群记录上的同步状态字段，不触碰凭据与其他元数据。
func markSyncStatus(conn *sql.DB, name, status, message string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := conn.ExecContext(ctx,
		"UPDATE `cluster_clusters` SET data = JSON_SET(data, '$.syncStatus', ?, '$.syncError', ?, '$.lastSyncAt', ?) WHERE name = ?",
		status, message, crud.Now(), name,
	); err != nil {
		logger.Printf("[cluster] 更新集群 %s 同步状态失败: %v", name, err)
	}
}

// triggerClusterSync 在后台触发一次集群同步；同一集群同时只允许一个同步任务，返回是否已启动。
func triggerClusterSync(conn *sql.DB, name string) bool {
	record := loadClusterRecord(context.Background(), conn, name)
	if record == nil {
		return false
	}
	if targetName(record["importMode"]) == "agent" && clusterAgentRegistry.Get(targetName(record["clusterId"])) == nil {
		markSyncStatus(conn, name, "Disconnected", "Agent 未连接")
		return false
	}
	if targetName(record["importMode"]) == "hosted" && strings.TrimSpace(targetName(record["kubeconfigEnc"])) == "" {
		markSyncStatus(conn, name, "Pending", "等待托管集群 kubeconfig")
		return false
	}
	syncing.Lock()
	if syncing.m[name] {
		syncing.Unlock()
		return false
	}
	syncing.m[name] = true
	syncing.Unlock()
	go func() {
		defer func() {
			syncing.Lock()
			delete(syncing.m, name)
			syncing.Unlock()
		}()
		markSyncStatus(conn, name, "Running", "")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		if err := syncClusterByName(ctx, conn, name); err != nil {
			markSyncStatus(conn, name, "Failed", err.Error())
			logger.Printf("[cluster] 同步集群 %s 失败: %v", name, err)
		}
		invalidateResourceCache(resourceCache)
	}()
	return true
}

// syncClusterByName synchronizes through the unified cluster proxy. Agent
// clusters use the active tunnel; kubeconfig clusters use the encrypted saved
// credentials inside the cluster service.
func syncClusterByName(ctx context.Context, conn *sql.DB, name string) error {
	clients, err := k8s.ClientsForCluster(ctx, name)
	if err != nil {
		return err
	}
	_, err = syncClusterNow(ctx, conn, name, clients, "", nil)
	return err
}

// startClusterSyncLoop 按固定间隔在后台同步全部集群，使平台数据跟随集群实际状态刷新。
func startClusterSyncLoop(conn *sql.DB, cacheClient *cache.Client) {
	resourceCache = cacheClient
	interval := clusterSyncInterval()
	if interval == 0 {
		logger.Printf("[cluster] 定时同步已关闭（CLUSTER_SYNC_INTERVAL=0），仅支持手动同步与导入时同步")
		return
	}
	go func() {
		// 启动后稍作等待，避免与其他模块初始化争抢数据库与集群连接。
		time.Sleep(20 * time.Second)
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			names := listClusterNames(ctx, conn)
			cancel()
			for _, name := range names {
				triggerClusterSync(conn, name)
			}
			time.Sleep(interval)
		}
	}()
	logger.Printf("[cluster] 定时同步已启动，间隔 %s", interval)
}

// syncClusterAction 手动触发一次集群同步：POST /api/cluster/clusters/:id/sync，同步在后台执行。
func syncClusterAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name := targetName(a.Current["name"])
	if name == "" {
		return nil, fmt.Errorf("缺少集群名称")
	}
	mode := targetName(a.Current["importMode"])
	if mode == "agent" {
		if clusterAgentRegistry.Get(targetName(a.Current["clusterId"])) == nil {
			return nil, fmt.Errorf("集群 %s 的 Agent 未连接，无法同步", name)
		}
	} else if enc := targetName(a.Current["kubeconfigEnc"]); enc == "" || enc == "<nil>" {
		return nil, fmt.Errorf("集群 %s 未保存 kubeconfig，无法同步，请重新导入", name)
	}
	// 先落盘“同步中”再启动后台任务，避免后台任务先完成后被这里的写回覆盖。
	a.Current["syncStatus"] = "Running"
	delete(a.Current, "syncError")
	if _, err := a.Save(ctx); err != nil {
		return nil, err
	}
	started := triggerClusterSync(a.DB, name)
	if !started {
		return map[string]any{"name": name, "started": false, "message": "该集群已有同步任务在进行中"}, nil
	}
	return map[string]any{"name": name, "started": true, "message": "同步已在后台开始，稍后刷新列表查看结果"}, nil
}
