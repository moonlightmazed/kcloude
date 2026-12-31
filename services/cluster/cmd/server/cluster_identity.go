package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

var stableClusterIDPattern = regexp.MustCompile(`^c-[0-9a-f]{16}$`)

// newClusterID creates the stable public identifier used by Agent bootstrap,
// kubeconfig files and the cluster proxy. Unlike the database row id or the
// editable display name, this value never changes after import.
func newClusterID() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成 clusterId 失败: %w", err)
	}
	return "c-" + hex.EncodeToString(buf), nil
}

func ensureClusterIdentitySchema(ctx context.Context, conn *sql.DB) error {
	var columns int
	if err := conn.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'cluster_clusters' AND COLUMN_NAME = 'cluster_id'",
	).Scan(&columns); err != nil {
		return fmt.Errorf("检查 cluster_id 列失败: %w", err)
	}
	if columns == 0 {
		if _, err := conn.ExecContext(ctx,
			"ALTER TABLE `cluster_clusters` ADD COLUMN `cluster_id` VARCHAR(64) NULL AFTER `name`",
		); err != nil {
			return fmt.Errorf("添加 cluster_id 列失败: %w", err)
		}
	}

	rows, err := conn.QueryContext(ctx, "SELECT id, cluster_id, data FROM `cluster_clusters` ORDER BY id")
	if err != nil {
		return fmt.Errorf("读取集群标识失败: %w", err)
	}
	type record struct {
		id        uint64
		clusterID string
		data      map[string]any
	}
	records := make([]record, 0)
	for rows.Next() {
		var id uint64
		var clusterID sql.NullString
		var raw []byte
		if err := rows.Scan(&id, &clusterID, &raw); err != nil {
			_ = rows.Close()
			return fmt.Errorf("扫描集群标识失败: %w", err)
		}
		data := map[string]any{}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &data); err != nil {
				_ = rows.Close()
				return fmt.Errorf("解析集群 %d 数据失败: %w", id, err)
			}
		}
		value := strings.TrimSpace(clusterID.String)
		if !stableClusterIDPattern.MatchString(value) {
			if candidate := targetName(data["clusterId"]); stableClusterIDPattern.MatchString(candidate) {
				value = candidate
			}
		}
		records = append(records, record{id: id, clusterID: value, data: data})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	seen := map[string]bool{}
	for _, record := range records {
		id := record.clusterID
		if !stableClusterIDPattern.MatchString(id) || seen[id] {
			generated, err := newClusterID()
			if err != nil {
				return err
			}
			id = generated
		}
		seen[id] = true
		if record.clusterID == id && targetName(record.data["clusterId"]) == id {
			continue
		}
		record.data["clusterId"] = id
		raw, err := json.Marshal(record.data)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx,
			"UPDATE `cluster_clusters` SET cluster_id = ?, data = ? WHERE id = ?", id, raw, record.id,
		); err != nil {
			return fmt.Errorf("回填集群标识失败: %w", err)
		}
	}

	var indexes int
	if err := conn.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'cluster_clusters' AND INDEX_NAME = 'uniq_cluster_id'",
	).Scan(&indexes); err != nil {
		return err
	}
	if indexes == 0 {
		if _, err := conn.ExecContext(ctx,
			"ALTER TABLE `cluster_clusters` ADD UNIQUE KEY `uniq_cluster_id` (`cluster_id`)",
		); err != nil {
			return fmt.Errorf("创建 cluster_id 唯一索引失败: %w", err)
		}
	}
	return nil
}
