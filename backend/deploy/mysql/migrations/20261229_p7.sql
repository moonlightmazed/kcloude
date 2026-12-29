-- P7 已有库升级脚本（2026-12-29）

-- 新增 Feature Flag、用户通知、用户偏好与用户属性表。
CREATE TABLE IF NOT EXISTS `system_features` (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  name VARCHAR(255) NOT NULL DEFAULT '',
  data JSON NOT NULL,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  identity_key VARCHAR(768) GENERATED ALWAYS AS (name) STORED,
  PRIMARY KEY (id),
  KEY idx_name (name),
  UNIQUE KEY uniq_identity (identity_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `system_notifications` (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  name VARCHAR(255) NOT NULL DEFAULT '',
  data JSON NOT NULL,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  identity_key VARCHAR(768) GENERATED ALWAYS AS (name) STORED,
  PRIMARY KEY (id),
  KEY idx_name (name),
  UNIQUE KEY uniq_identity (identity_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `security_user_preferences` (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  name VARCHAR(255) NOT NULL DEFAULT '',
  data JSON NOT NULL,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  identity_key VARCHAR(768) GENERATED ALWAYS AS (name) STORED,
  PRIMARY KEY (id),
  KEY idx_name (name),
  UNIQUE KEY uniq_identity (identity_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `security_user_attributes` (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  name VARCHAR(255) NOT NULL DEFAULT '',
  data JSON NOT NULL,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  identity_key VARCHAR(768) GENERATED ALWAYS AS (name) STORED,
  PRIMARY KEY (id),
  KEY idx_name (name),
  UNIQUE KEY uniq_identity (identity_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- 移除无消费方的旧设置键。
DELETE FROM `system_settings` WHERE `name` IN ('oidc', 'oidcIssuer', 'ldap', 'saml', 'admission', 'apiTokens');

-- 下线遗留全局角色（Q9）。
DELETE FROM `security_roles` WHERE `role` IN ('developer', 'viewer', 'standard-user');

-- 旧版按角色列表授权的 Token 在服务启动时自动失效；如需手工清理可执行：
-- DELETE FROM `system_token_secrets` WHERE JSON_EXTRACT(data, '$.roles') IS NOT NULL;
