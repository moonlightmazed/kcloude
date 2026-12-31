package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/notifyclient"
)

func updateClusterRecord(ctx context.Context, conn *sql.DB, clusterID string, mutate func(map[string]any)) (map[string]any, error) {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var id uint64
	var raw []byte
	err = tx.QueryRowContext(ctx,
		"SELECT id, data FROM `cluster_clusters` WHERE cluster_id = ? ORDER BY id LIMIT 1 FOR UPDATE", clusterID,
	).Scan(&id, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("集群不存在")
	}
	if err != nil {
		return nil, err
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	mutate(data)
	data["clusterId"] = clusterID
	updated, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE `cluster_clusters` SET data = ? WHERE id = ?", updated, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	data["_id"] = id
	return data, nil
}

func markAgentConnected(ctx context.Context, conn *sql.DB, clusterID, clusterName string, info agentConnectionInfo) error {
	now := crud.Now()
	_, err := updateClusterRecord(ctx, conn, clusterID, func(cluster map[string]any) {
		cluster["agentStatus"] = "Connected"
		cluster["agentVersion"] = info.AgentVersion
		cluster["kubernetesVersion"] = info.KubernetesVersion
		cluster["agentCapabilities"] = cleanCapabilities(info.Capabilities)
		cluster["agentNodeCount"] = info.NodeCount
		if apiServer := strings.TrimSpace(info.APIServerURL); apiServer != "" {
			cluster["apiServer"] = strings.TrimRight(apiServer, "/")
		}
		if caData := strings.TrimSpace(info.CAData); caData != "" {
			cluster["caData"] = caData
		}
		cluster["agentLastHeartbeatAt"] = now
		if strings.TrimSpace(targetName(cluster["kubernetesVersion"])) != "" {
			cluster["version"] = targetName(cluster["kubernetesVersion"])
		}
		if status := targetName(cluster["status"]); status != "Healthy" && status != "Degraded" {
			cluster["status"] = "Syncing"
		}
		cluster["syncStatus"] = "Pending"
		cluster["updatedAt"] = now
		cluster["conditions"] = updateClusterConditionList(cluster["conditions"], map[string]any{
			"type": "AgentConnected", "status": "True", "reason": "Connected",
			"message": "Agent 隧道已连接",
		}, now)
	})
	_ = clusterName
	return err
}

func markAgentHeartbeat(ctx context.Context, conn *sql.DB, clusterID string, info agentConnectionInfo) error {
	now := crud.Now()
	_, err := updateClusterRecord(ctx, conn, clusterID, func(cluster map[string]any) {
		cluster["agentLastHeartbeatAt"] = now
		if info.AgentVersion != "" {
			cluster["agentVersion"] = info.AgentVersion
		}
		if info.KubernetesVersion != "" {
			cluster["kubernetesVersion"] = info.KubernetesVersion
			cluster["version"] = info.KubernetesVersion
		}
		if info.NodeCount > 0 {
			cluster["agentNodeCount"] = info.NodeCount
		}
		if len(info.Capabilities) > 0 {
			cluster["agentCapabilities"] = cleanCapabilities(info.Capabilities)
		}
		if apiServer := strings.TrimSpace(info.APIServerURL); apiServer != "" {
			cluster["apiServer"] = strings.TrimRight(apiServer, "/")
		}
		if caData := strings.TrimSpace(info.CAData); caData != "" {
			cluster["caData"] = caData
		}
		cluster["updatedAt"] = now
	})
	return err
}

func markAgentDisconnected(ctx context.Context, conn *sql.DB, clusterID, reason, message string) error {
	now := crud.Now()
	var clusterName string
	wasConnected := false
	_, err := updateClusterRecord(ctx, conn, clusterID, func(cluster map[string]any) {
		clusterName = targetName(cluster["name"])
		wasConnected = targetName(cluster["agentStatus"]) != "Disconnected"
		cluster["agentStatus"] = "Disconnected"
		cluster["status"] = "Disconnected"
		cluster["syncStatus"] = "Disconnected"
		cluster["updatedAt"] = now
		cluster["conditions"] = updateClusterConditionList(cluster["conditions"], map[string]any{
			"type": "AgentConnected", "status": "False", "reason": reason, "message": message,
		}, now)
	})
	if err == nil && wasConnected && clusterName != "" {
		go func() {
			notifyCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if notifyErr := notifyclient.Send(notifyCtx, notifyclient.Event{
				Title: "集群 Agent 断连", Content: "集群 " + clusterName + " Agent 已断开：" + message,
				Component: "agent", Severity: "critical", Cluster: clusterName,
				EventID: "agent-disconnected:" + clusterID + ":" + now,
			}); notifyErr != nil {
				logger.Printf("[cluster] 发送 Agent 断连通知失败: %v", notifyErr)
			}
		}()
	}
	return err
}

func startAgentTimeoutLoop(conn *sql.DB, registry *agentRegistry) {
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for now := range ticker.C {
			stale := registry.Expire(now.Add(-45 * time.Second))
			for _, connection := range stale {
				if connection.session != nil {
					_ = connection.session.Close()
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				if err := markAgentDisconnected(ctx, conn, connection.clusterID, "HeartbeatTimeout", "Agent 45 秒内未上报心跳"); err != nil {
					logger.Printf("[cluster] 标记 Agent %s 超时断开失败: %v", connection.clusterID, err)
				}
				cancel()
			}
		}
	}()
}

func startAgentSessionWatcher(conn *sql.DB, registry *agentRegistry, connection *agentConnection) {
	go func() {
		<-connection.session.Done()
		if !registry.RemoveIfCurrent(connection.clusterID, connection.session) {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := markAgentDisconnected(ctx, conn, connection.clusterID, "TunnelClosed", "Agent 隧道连接已断开，等待自动重连"); err != nil {
			logger.Printf("[cluster] 标记 Agent %s 断开失败: %v", connection.clusterID, err)
		}
	}()
}
