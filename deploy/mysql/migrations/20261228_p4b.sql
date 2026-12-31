-- P4b 已有库升级脚本（2026-12-28）
-- 1. 新增 Fleet 集群删除清理任务表（与 01_schema.sql 保持一致）
CREATE TABLE IF NOT EXISTS `fleet_cleanup_tasks` (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  name VARCHAR(255) NOT NULL DEFAULT '',
  data JSON NOT NULL,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  identity_key VARCHAR(768) GENERATED ALWAYS AS (CONCAT_WS('/', name)) STORED,
  PRIMARY KEY (id),
  KEY idx_name (name),
  UNIQUE KEY uniq_identity (identity_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- 2. 下线旧 GitOps 表（不迁移旧数据）
DROP TABLE IF EXISTS `delivery_gitops_apps`;
