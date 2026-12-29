package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
)

func cleanupFailuresTolerated(importMode string) bool {
	mode := strings.ToLower(strings.TrimSpace(importMode))
	return mode == "agent" || mode == "provisioned" || mode == "hosted"
}

func retryCleanup(ctx context.Context, attempts int, fn func(context.Context) error) error {
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if err := fn(ctx); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if attempt < attempts-1 {
			select {
			case <-ctx.Done():
				return lastErr
			case <-time.After(time.Duration(attempt+1) * 500 * time.Millisecond):
			}
		}
	}
	return lastErr
}

func agentClusterRoleBindingName(clusterID string) string {
	return agentNamespace + "-" + strings.TrimSpace(clusterID)
}

func deleteAgentSystemNamespace(ctx context.Context, clusterName, clusterID string) error {
	return retryCleanup(ctx, 3, func(ctx context.Context) error {
		clients, err := kubeclient.ClientsForCluster(ctx, clusterName)
		if err != nil {
			return err
		}
		err = clients.Kube.CoreV1().Namespaces().Delete(ctx, agentNamespace, metav1.DeleteOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			return err
		}
		crbName := agentClusterRoleBindingName(clusterID)
		if crbName != agentNamespace+"-" {
			err = clients.Kube.RbacV1().ClusterRoleBindings().Delete(ctx, crbName, metav1.DeleteOptions{})
			if err != nil && !apierrors.IsNotFound(err) {
				return err
			}
		}
		return nil
	})
}

func recordClusterCleanupWarning(ctx context.Context, conn *sql.DB, cluster string, warnings []string) {
	if len(warnings) == 0 {
		return
	}
	now := crud.Now()
	record := map[string]any{
		"id": crud.GenerateID("OPS"), "type": "集群清理警告", "target": cluster,
		"operator": "system", "status": "需关注", "startedAt": now, "updatedAt": now,
		"duration": "0s", "notes": strings.Join(warnings, "; "),
		"lines": warnings,
	}
	raw, err := json.Marshal(record)
	if err != nil {
		logger.Printf("[cluster] 序列化集群 %s 清理警告失败: %v", cluster, err)
		return
	}
	if _, err := conn.ExecContext(ctx,
		"INSERT INTO `cluster_ops` (name, data) VALUES (?, ?)", crud.TextField(record, "id"), raw,
	); err != nil {
		logger.Printf("[cluster] 记录集群 %s 清理警告失败: %v", cluster, err)
	}
}

func cleanupServiceURLs() ([]string, map[string]string) {
	services := []string{
		"SVC_WORKLOAD", "SVC_NETWORK", "SVC_STORAGE", "SVC_CONFIG",
		"SVC_OBSERVABILITY", "SVC_OPS", "SVC_DELIVERY", "SVC_OPERATION", "SVC_SECURITY",
		"SVC_FLEET", "SVC_SYSTEM", "SVC_PROVISIONING",
	}
	defaults := map[string]string{
		"SVC_WORKLOAD": "http://127.0.0.1:9002", "SVC_NETWORK": "http://127.0.0.1:9003",
		"SVC_STORAGE": "http://127.0.0.1:9004", "SVC_CONFIG": "http://127.0.0.1:9005",
		"SVC_OBSERVABILITY": "http://127.0.0.1:9007", "SVC_OPS": "http://127.0.0.1:9008",
		"SVC_DELIVERY": "http://127.0.0.1:9009", "SVC_OPERATION": "http://127.0.0.1:9010",
		"SVC_SECURITY": "http://127.0.0.1:9006",
		"SVC_FLEET":    "http://127.0.0.1:9012", "SVC_SYSTEM": "http://127.0.0.1:9011",
		"SVC_PROVISIONING": "http://127.0.0.1:9013",
	}
	return services, defaults
}

func formatCleanupWarnings(cluster string, failures []string) []string {
	if len(failures) == 0 {
		return nil
	}
	return []string{fmt.Sprintf("集群 %s Agent/下游清理未完全成功，平台记录已继续清理: %s", cluster, strings.Join(failures, "; "))}
}
