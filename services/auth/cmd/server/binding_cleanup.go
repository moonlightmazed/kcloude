package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
)

const bindingCleanupTaskTable = "security_rbac_cleanup_tasks"

func ensureBindingCleanupTaskSchema(ctx context.Context, conn *sql.DB) error {
	_, err := conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS security_rbac_cleanup_tasks (
		id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
		name VARCHAR(255) NOT NULL DEFAULT '',
		data JSON NOT NULL,
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
		PRIMARY KEY (id),
		UNIQUE KEY uniq_cleanup_task_name (name)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`)
	if err != nil {
		return fmt.Errorf("创建 RBAC 清理任务表失败: %w", err)
	}
	return nil
}

func clusterBindingCleanupTaskData(binding map[string]any) (map[string]any, error) {
	cluster := crud.TextField(binding, "clusterName")
	source := crud.TextField(binding, "name")
	if cluster == "" || source == "" {
		return nil, fmt.Errorf("集群角色绑定缺少 clusterName 或 name")
	}
	return map[string]any{
		"kind":           "cluster",
		"clusterName":    cluster,
		"sourceName":     source,
		"downstreamName": downstreamBindingName("cluster", source),
		"createdAt":      time.Now().UTC().Format(time.RFC3339),
	}, nil
}

func projectBindingCleanupTaskData(binding map[string]any, namespaces []string) (map[string]any, error) {
	cluster := crud.TextField(binding, "clusterName")
	source := crud.TextField(binding, "name")
	projectID := uint64ValueAny(binding["projectId"])
	if cluster == "" || source == "" || projectID == 0 {
		return nil, fmt.Errorf("Project 角色绑定缺少必要字段")
	}
	seen := map[string]bool{}
	cleanNamespaces := make([]string, 0, len(namespaces))
	for _, namespace := range namespaces {
		namespace = strings.TrimSpace(namespace)
		if namespace == "" || seen[namespace] {
			continue
		}
		seen[namespace] = true
		cleanNamespaces = append(cleanNamespaces, namespace)
	}
	sort.Strings(cleanNamespaces)
	return map[string]any{
		"kind":           "project",
		"clusterName":    cluster,
		"sourceName":     source,
		"projectId":      projectID,
		"downstreamName": downstreamBindingName("project", source),
		"namespaces":     cleanNamespaces,
		"createdAt":      time.Now().UTC().Format(time.RFC3339),
	}, nil
}

func persistBindingCleanupTask(ctx context.Context, conn *sql.DB, task map[string]any) error {
	kind := crud.TextField(task, "kind")
	source := crud.TextField(task, "sourceName")
	if kind == "" || source == "" {
		return fmt.Errorf("RBAC 清理任务缺少 kind 或 sourceName")
	}
	raw, err := json.Marshal(task)
	if err != nil {
		return err
	}
	name := kind + ":" + source
	_, err = conn.ExecContext(ctx,
		"INSERT INTO `security_rbac_cleanup_tasks` (name, data) VALUES (?, ?) ON DUPLICATE KEY UPDATE data = VALUES(data)",
		name, raw,
	)
	if err != nil {
		return fmt.Errorf("保存 RBAC 清理任务失败: %w", err)
	}
	return nil
}

func queueClusterRoleTemplateBindingCleanup(ctx context.Context, conn *sql.DB, binding map[string]any) error {
	if err := deleteClusterRoleTemplateBinding(ctx, binding); err == nil {
		return nil
	} else {
		task, taskErr := clusterBindingCleanupTaskData(binding)
		if taskErr != nil {
			return taskErr
		}
		if persistErr := persistBindingCleanupTask(ctx, conn, task); persistErr != nil {
			return persistErr
		}
		logger.Printf("[auth] 集群角色绑定 %s 下游删除暂不可达，已保存清理任务等待 reconcile: %v", crud.TextField(binding, "name"), err)
		return nil
	}
}

func queueProjectRoleTemplateBindingCleanup(ctx context.Context, conn *sql.DB, binding map[string]any) error {
	projectID := uint64ValueAny(binding["projectId"])
	rows, err := projectNamespaceRecords(ctx, conn, projectID)
	if err != nil {
		return err
	}
	namespaces := make([]string, 0, len(rows))
	for _, row := range rows {
		if namespace := crud.TextField(row, "namespace"); namespace != "" {
			namespaces = append(namespaces, namespace)
		}
	}
	task, err := projectBindingCleanupTaskData(binding, namespaces)
	if err != nil {
		return err
	}
	if err := deleteProjectRoleTemplateBinding(ctx, conn, binding); err == nil {
		return nil
	} else {
		if persistErr := persistBindingCleanupTask(ctx, conn, task); persistErr != nil {
			return persistErr
		}
		logger.Printf("[auth] Project 角色绑定 %s 下游删除暂不可达，已保存清理任务等待 reconcile: %v", crud.TextField(binding, "name"), err)
		return nil
	}
}

func reconcileBindingCleanupTasks(ctx context.Context, conn *sql.DB) error {
	rows, err := conn.QueryContext(ctx, "SELECT id, data FROM `security_rbac_cleanup_tasks` ORDER BY id")
	if err != nil {
		return err
	}
	type taskRow struct {
		id   uint64
		data map[string]any
	}
	tasks := make([]taskRow, 0)
	for rows.Next() {
		var id uint64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			_ = rows.Close()
			return err
		}
		data := map[string]any{}
		if err := json.Unmarshal(raw, &data); err != nil {
			_ = rows.Close()
			return err
		}
		tasks = append(tasks, taskRow{id: id, data: data})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	for _, item := range tasks {
		task := item.data
		kind := crud.TextField(task, "kind")
		cluster := crud.TextField(task, "clusterName")
		source := crud.TextField(task, "sourceName")
		var cleanupErr error
		switch kind {
		case "cluster":
			cleanupErr = deleteClusterRoleBinding(ctx, cluster, downstreamBindingName("cluster", source), source)
		case "project":
			downstreamName := downstreamBindingName("project", source)
			for _, rawNamespace := range toStringsAny(task["namespaces"]) {
				if err := deleteRoleBinding(ctx, cluster, rawNamespace, downstreamName, source); err != nil {
					cleanupErr = err
					break
				}
			}
		default:
			cleanupErr = fmt.Errorf("未知 RBAC 清理任务类型 %q", kind)
		}
		if cleanupErr != nil {
			logger.Printf("[auth] reconcile RBAC 清理任务 %s/%s 失败: %v", kind, source, cleanupErr)
			continue
		}
		if _, err := conn.ExecContext(ctx, "DELETE FROM `security_rbac_cleanup_tasks` WHERE id = ?", item.id); err != nil {
			logger.Printf("[auth] 删除已完成 RBAC 清理任务 %d 失败: %v", item.id, err)
		}
	}
	return nil
}
