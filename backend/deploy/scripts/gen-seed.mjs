// 生成 MySQL 建表脚本与最小初始化数据脚本（仅管理员、系统角色和基础配置）。
// 用法：node backend/deploy/scripts/gen-seed.mjs
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const here = path.dirname(fileURLToPath(import.meta.url))
const initDir = path.resolve(here, '../mysql/init')
fs.mkdirSync(initDir, { recursive: true })

const TABLES = [
  'fleet_settings',
  'fleet_cleanup_tasks',
  'cluster_clusters',
  'cluster_registration_tokens',
  'cluster_nodes',
  'cluster_ops',
  'workload_deployments',
  'workload_pods',
  'workload_statefulsets',
  'workload_daemonsets',
  'workload_jobs',
  'workload_cronjobs',
  'workload_catalog_repos',
  'workload_helm_operations',
  'workload_helm_apps',
  'network_services',
  'network_ingresses',
  'network_policies',
  'storage_volumes',
  'storage_classes',
  'storage_snapshots',
  'config_configmaps',
  'config_secrets',
  'config_hpas',
  'security_users',
  'security_roles',
  'security_tenants',
  'security_role_templates',
  'security_global_roles',
  'security_global_role_bindings',
  'security_cluster_role_template_bindings',
  'security_project_role_template_bindings',
  'security_rbac_cleanup_tasks',
  'security_projects',
  'security_project_namespaces',
  'security_project_quotas',
  'security_auth_configs',
  'security_principals',
  'security_groups',
  'security_group_members',
  'security_audit_logs',
  'observability_alert_events',
  'observability_logs',
  'ops_backups',
  'ops_backup_jobs',
  'ops_resource_sets',
  'ops_platform_backups',
  'ops_platform_backup_jobs',
  'ops_platform_restores',
  'ops_scan_profiles',
  'ops_cluster_scans',
  'ops_scan_benchmarks',
  'ops_scan_reports',
  'cluster_psa_templates',
  'delivery_releases',
  'operation_cost_rows',
  'operation_invoices',
  'operation_tickets',
  'system_settings',
  'system_token_secrets',
  'system_features',
  'system_notifications',
  'security_user_preferences',
  'security_user_attributes',
  'provisioning_cloud_credentials',
  'provisioning_node_drivers',
  'provisioning_kontainer_drivers',
  'provisioning_kdm_cache',
  'provisioning_machine_configs',
  'provisioning_clusters',
  'provisioning_cluster_logs',
  'provisioning_registration_tokens',
  'provisioning_machines',
  'provisioning_node_plans',
  'provisioning_etcd_snapshots',
  'provisioning_cluster_templates',
  'provisioning_cluster_template_revisions',
]

const IDENTITY_FIELDS = {
  fleet_settings: ['name'],
  fleet_cleanup_tasks: ['name'],
  cluster_clusters: ['name'],
  cluster_registration_tokens: ['clusterId'],
  cluster_nodes: ['cluster', 'name'],
  cluster_ops: ['target', 'id'],
  workload_deployments: ['cluster', 'namespace', 'name'],
  workload_pods: ['cluster', 'namespace', 'name'],
  workload_statefulsets: ['cluster', 'namespace', 'name'],
  workload_daemonsets: ['cluster', 'namespace', 'name'],
  workload_jobs: ['cluster', 'namespace', 'name'],
  workload_cronjobs: ['cluster', 'namespace', 'name'],
  workload_catalog_repos: ['name'],
  workload_helm_operations: ['name'],
  workload_helm_apps: ['cluster', 'namespace', 'name'],
  network_services: ['cluster', 'namespace', 'name'],
  network_ingresses: ['cluster', 'namespace', 'name'],
  network_policies: ['cluster', 'namespace', 'name'],
  storage_volumes: ['cluster', 'namespace', 'name'],
  storage_classes: ['cluster', 'name'],
  storage_snapshots: ['cluster', 'namespace', 'name'],
  config_configmaps: ['cluster', 'namespace', 'name'],
  config_secrets: ['cluster', 'namespace', 'name'],
  config_hpas: ['cluster', 'namespace', 'name'],
  security_users: ['username'],
  security_roles: ['role'],
  security_tenants: ['code'],
  security_role_templates: ['name'],
  security_global_roles: ['name'],
  security_global_role_bindings: ['globalRoleName', 'userName', 'groupPrincipalName'],
  security_cluster_role_template_bindings: ['clusterName', 'roleTemplateName', 'userName', 'groupPrincipalName'],
  security_project_role_template_bindings: ['projectId', 'roleTemplateName', 'userName', 'groupPrincipalName'],
  security_rbac_cleanup_tasks: ['name'],
  security_projects: ['cluster', 'name'],
  security_project_namespaces: ['cluster', 'namespace'],
  security_project_quotas: ['cluster', 'projectId', 'scope', 'namespace'],
  security_auth_configs: ['name'],
  security_principals: ['principalId'],
  security_groups: ['provider', 'name'],
  security_group_members: ['groupName', 'groupPrincipalName', 'userName'],
  security_audit_logs: ['id'],
  observability_alert_events: ['id'],
  observability_logs: ['id'],
  ops_backups: ['cluster', 'namespace', 'name'],
  ops_backup_jobs: ['name'],
  ops_resource_sets: ['name'],
  ops_platform_backups: ['name'],
  ops_platform_backup_jobs: ['name'],
  ops_platform_restores: ['name'],
  ops_scan_profiles: ['cluster', 'name'],
  ops_cluster_scans: ['cluster', 'name'],
  ops_scan_benchmarks: ['name'],
  ops_scan_reports: ['cluster', 'name'],
  cluster_psa_templates: ['name'],
  delivery_releases: ['cluster', 'namespace', 'app', 'revision'],
  operation_cost_rows: ['tenant', 'cluster'],
  operation_invoices: ['id'],
  operation_tickets: ['id'],
  system_settings: ['key'],
  system_token_secrets: ['name'],
  system_features: ['name'],
  system_notifications: ['name'],
  security_user_preferences: ['name'],
  security_user_attributes: ['name'],
  provisioning_cloud_credentials: ['name'],
  provisioning_node_drivers: ['name'],
  provisioning_kontainer_drivers: ['name'],
  provisioning_kdm_cache: ['name'],
  provisioning_machine_configs: ['provider', 'name'],
  provisioning_clusters: ['name'],
  provisioning_cluster_logs: [],
  provisioning_registration_tokens: ['name'],
  provisioning_machines: ['cluster', 'name'],
  provisioning_node_plans: ['cluster', 'nodeName'],
  provisioning_etcd_snapshots: ['cluster', 'name'],
  provisioning_cluster_templates: ['name'],
  provisioning_cluster_template_revisions: ['name'],
}

const SEED_ROWS = [
  ['security_roles', 'role', {
    role: 'platform-admin',
    desc: '平台管理员，拥有全部资源和操作权限',
    users: 1,
    permissions: '全部资源 / 全部操作',
    builtin: true,
  }],
  ['system_settings', 'key', { key: 'platformName', value: 'KubeMan', category: 'basic' }],
  ['system_settings', 'key', { key: 'defaultCluster', value: '', category: 'basic' }],
  ['system_settings', 'key', { key: 'sessionTimeout', value: '8 小时', category: 'basic' }],
  ['system_settings', 'key', { key: 'auditRetention', value: '365 天', category: 'basic' }],
  ['system_settings', 'key', { key: 'autoRefresh', value: true, category: 'basic' }],
  ['system_settings', 'key', { key: 'passwordPolicy', value: '强', category: 'auth' }],
  ['system_settings', 'key', { key: 'mfa', value: true, category: 'auth' }],
  ['system_settings', 'key', { key: 'notifyChannels', value: [], category: 'notify' }],
]

function ddl(table) {
  if (table === 'cluster_clusters') {
    return `CREATE TABLE IF NOT EXISTS \`cluster_clusters\` (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  name VARCHAR(255) NOT NULL DEFAULT '',
  cluster_id VARCHAR(64) NULL,
  data JSON NOT NULL,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  identity_key VARCHAR(768) GENERATED ALWAYS AS (CONCAT_WS('/', name)) STORED,
  PRIMARY KEY (id),
  KEY idx_name (name),
  UNIQUE KEY uniq_identity (identity_key),
  UNIQUE KEY uniq_cluster_id (cluster_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;`
  }
  if (table === 'cluster_registration_tokens') {
    return `CREATE TABLE IF NOT EXISTS \`cluster_registration_tokens\` (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  name VARCHAR(255) NOT NULL DEFAULT '',
  cluster_id VARCHAR(64) NOT NULL DEFAULT '',
  data JSON NOT NULL,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  identity_key VARCHAR(768) GENERATED ALWAYS AS (CONCAT_WS('/', cluster_id, name)) STORED,
  PRIMARY KEY (id),
  KEY idx_name (name),
  KEY idx_registration_cluster (cluster_id),
  UNIQUE KEY uniq_identity (identity_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;`
  }
  const fields = IDENTITY_FIELDS[table] || []
  const identityExpr = fields.length
    ? `CONCAT_WS('/', ${fields.map((field) => field === 'name' || field === 'id' ? 'name' : `COALESCE(JSON_UNQUOTE(JSON_EXTRACT(data, '$.${field}')), '')`).join(', ')})`
    : ''
  const identityColumn = identityExpr ? `,\n  identity_key VARCHAR(768) GENERATED ALWAYS AS (${identityExpr}) STORED` : ''
  const identityKey = identityExpr ? `,\n  UNIQUE KEY uniq_identity (identity_key)` : ''
  return `CREATE TABLE IF NOT EXISTS \`${table}\` (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  name VARCHAR(255) NOT NULL DEFAULT '',
  data JSON NOT NULL,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP${identityColumn},
  PRIMARY KEY (id),
  KEY idx_name (name)${identityKey}
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;`
}

function hex(value) {
  return `CONVERT(0x${Buffer.from(JSON.stringify(value), 'utf8').toString('hex')} USING utf8mb4)`
}

function sqlString(value) {
  return `'${String(value).replace(/\\/g, '\\\\').replace(/'/g, "''")}'`
}

const schema = [
  '-- 由 backend/deploy/scripts/gen-seed.mjs 自动生成，请勿手工修改。',
  'CREATE DATABASE IF NOT EXISTS `kcloudde` DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;',
  'USE `kcloudde`;',
  '',
  ...TABLES.map(ddl),
  '',
].join('\n')

const seed = [
  '-- 仅初始化系统管理员和基础配置，业务数据由真实集群 kubeconfig 导入。',
  'USE `kcloudde`;',
  'SET NAMES utf8mb4;',
  '',
]
for (const [table, nameField, row] of SEED_ROWS) {
  seed.push(`INSERT INTO \`${table}\` (name, data) VALUES (${sqlString(row[nameField] ?? row.name ?? row.id ?? '')}, ${hex(row)});`)
}

fs.writeFileSync(path.join(initDir, '01_schema.sql'), schema)
fs.writeFileSync(path.join(initDir, '02_seed.sql'), seed.join('\n') + '\n')
console.log(`generated ${TABLES.length} tables, ${SEED_ROWS.length} seed rows -> ${initDir}`)
