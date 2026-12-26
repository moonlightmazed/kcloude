package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
)

// cleanupAuthCluster removes every auth/security artifact owned by an imported
// cluster. Downstream cleanup is best-effort so an unreachable cluster cannot
// leave stale platform rows behind; DB cleanup is mandatory and idempotent.
func cleanupAuthCluster(ctx context.Context, conn *sql.DB, cluster string) (int64, error) {
	cluster = strings.TrimSpace(cluster)
	if cluster == "" {
		return 0, nil
	}
	deleted := int64(0)
	projects, err := queryDataRows(ctx, conn, "security_projects",
		"JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ?", cluster)
	if err != nil {
		return 0, fmt.Errorf("读取集群 Project 失败: %w", err)
	}
	for _, project := range projects {
		projectID := uint64ValueAny(project["_id"])
		if projectID == 0 {
			continue
		}
		if err := deleteProjectMaterialization(ctx, conn, projectID, project); err != nil {
			logger.Printf("[auth] 清理集群 %s Project %d 失败: %v", cluster, projectID, err)
		}
		deleted++
	}

	clusterBindings, err := queryDataRows(ctx, conn, "security_cluster_role_template_bindings",
		"JSON_UNQUOTE(JSON_EXTRACT(data, '$.clusterName')) = ?", cluster)
	if err != nil {
		return deleted, fmt.Errorf("读取集群 CRTB 失败: %w", err)
	}
	for _, binding := range clusterBindings {
		if err := deleteClusterRoleTemplateBinding(ctx, binding); err != nil {
			logger.Printf("[auth] 清理集群 %s 下游 CRTB %s 失败: %v",
				cluster, crud.TextField(binding, "name"), err)
		}
	}

	for _, target := range []struct {
		table string
		field string
	}{
		{"security_cluster_role_template_bindings", "clusterName"},
		{"security_project_role_template_bindings", "clusterName"},
		{"security_project_namespaces", "cluster"},
		{"security_project_quotas", "cluster"},
		{"security_projects", "cluster"},
		{"security_checks", "target"},
	} {
		n, err := deleteAuthClusterRows(ctx, conn, target.table, target.field, cluster)
		if err != nil {
			return deleted, err
		}
		deleted += n
	}

	updatedTenants, err := removeDeletedClusterFromTenants(ctx, conn, cluster)
	if err != nil {
		return deleted, err
	}
	deleted += updatedTenants
	return deleted, nil
}

func deleteAuthClusterRows(ctx context.Context, conn *sql.DB, table, field, cluster string) (int64, error) {
	result, err := conn.ExecContext(ctx,
		fmt.Sprintf("DELETE FROM `%s` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.%s')) = ?", table, field),
		cluster,
	)
	if err != nil {
		return 0, fmt.Errorf("清理 %s 失败: %w", table, err)
	}
	affected, _ := result.RowsAffected()
	return affected, nil
}

func removeDeletedClusterFromTenants(ctx context.Context, conn *sql.DB, cluster string) (int64, error) {
	rows, err := queryDataRows(ctx, conn, "security_tenants", "")
	if err != nil {
		return 0, fmt.Errorf("读取租户失败: %w", err)
	}
	var updated int64
	for _, tenant := range rows {
		value, changed := removeClusterFromTenantClusters(tenant["clusters"], cluster)
		if !changed {
			continue
		}
		id := uint64ValueAny(tenant["_id"])
		if id == 0 {
			continue
		}
		tenant["clusters"] = value
		tenant["updatedAt"] = crud.Now()
		delete(tenant, "_id")
		raw, err := json.Marshal(tenant)
		if err != nil {
			return updated, err
		}
		if _, err := conn.ExecContext(ctx, "UPDATE `security_tenants` SET data = ? WHERE id = ?", raw, id); err != nil {
			return updated, fmt.Errorf("更新租户集群绑定失败: %w", err)
		}
		updated++
	}
	return updated, nil
}
