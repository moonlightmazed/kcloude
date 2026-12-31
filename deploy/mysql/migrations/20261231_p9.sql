-- P9 已有库升级脚本（2026-12-31）

-- 新增托管集群驱动（KontainerDriver）表。
CREATE TABLE IF NOT EXISTS `provisioning_kontainer_drivers` (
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

-- P9 托管集群刷新周期设置（默认 300 秒，0 关闭）。
INSERT IGNORE INTO `system_settings` (name, data) VALUES
  ('aks-refresh', JSON_OBJECT('key', 'aks-refresh', 'value', 300, 'category', 'provisioning')),
  ('eks-refresh', JSON_OBJECT('key', 'eks-refresh', 'value', 300, 'category', 'provisioning')),
  ('gke-refresh', JSON_OBJECT('key', 'gke-refresh', 'value', 300, 'category', 'provisioning'));
