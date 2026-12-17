// 从 kcloudde-web/src/mock/data.js 生成 MySQL 建表脚本与初始化数据脚本。
// 用法（在仓库根目录执行）：node backend/deploy/scripts/gen-seed.mjs
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'

const here = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(here, '../../..')
const mock = await import(pathToFileURL(path.join(repoRoot, 'kcloudde-web/src/mock/data.js')).href)
const initDir = path.resolve(here, '../mysql/init')
fs.mkdirSync(initDir, { recursive: true })

// [表名, mock 导出名（或内联数组）, name 列取值字段]
const extraSettings = [
  { key: 'platformName', value: 'KubeMan', category: 'basic' },
  { key: 'defaultCluster', value: 'prod-sh', category: 'basic' },
  { key: 'sessionTimeout', value: '8 小时', category: 'basic' },
  { key: 'auditRetention', value: '365 天', category: 'basic' },
  { key: 'autoRefresh', value: true, category: 'basic' },
  { key: 'passwordPolicy', value: '强', category: 'auth' },
  { key: 'mfa', value: true, category: 'auth' },
  { key: 'oidc', value: true, category: 'auth' },
]

// [表名, mock 导出名, name 字段]
const TABLES = [
  ['cluster_clusters', 'clusters', 'name'],
  ['cluster_nodes', 'nodes', 'name'],
  ['cluster_ops', 'clusterOps', 'id'],
  ['workload_deployments', 'deployments', 'name'],
  ['workload_pods', 'pods', 'name'],
  ['workload_statefulsets', 'statefulsets', 'name'],
  ['workload_daemonsets', 'daemonsets', 'name'],
  ['workload_jobs', 'jobs', 'name'],
  ['workload_cronjobs', 'cronjobs', 'name'],
  ['workload_helm_apps', 'helmApps', 'name'],
  ['network_services', 'services', 'name'],
  ['network_ingresses', 'ingresses', 'name'],
  ['network_policies', 'networkPolicies', 'name'],
  ['storage_volumes', 'persistentVolumes', 'name'],
  ['storage_classes', 'storageClasses', 'name'],
  ['storage_snapshots', 'snapshots', 'name'],
  ['config_configmaps', 'configMaps', 'name'],
  ['config_secrets', 'secrets', 'name'],
  ['config_hpas', 'hpas', 'name'],
  ['security_users', 'users', 'username'],
  ['security_roles', 'roleBindings', 'role'],
  ['security_tenants', 'tenants', 'name'],
  ['security_audit_logs', 'auditLogs', 'id'],
  ['security_checks', 'securityChecks', 'item'],
  ['observability_alert_rules', 'alertRules', 'name'],
  ['observability_alert_events', 'alertEvents', 'id'],
  ['observability_logs', 'logSamples', 'pod'],
  ['ops_backups', 'backups', 'name'],
  ['ops_inspections', 'inspectTasks', 'name'],
  ['delivery_gitops_apps', 'gitopsApps', 'name'],
  ['delivery_releases', 'releases', 'app'],
  ['operation_cost_rows', 'costRows', 'tenant'],
  ['operation_invoices', 'invoices', 'id'],
  ['operation_tickets', 'tickets', 'id'],
  ['system_settings', null, 'key'],
]

// 默认管理员 admin / admin123 的 bcrypt 哈希。可用 scripts/hash-password 重新生成。
const ADMIN_PASSWORD_HASH = process.env.ADMIN_PASSWORD_HASH || '$2a$10$XRFU8AuPAkuV4W50YpIA/eg00rX.GvEBsg5qEGRRyJm7CZwrXUT62'

function ddl(table) {
  return `CREATE TABLE IF NOT EXISTS \`${table}\` (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  name VARCHAR(255) NOT NULL DEFAULT '',
  data JSON NOT NULL,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  PRIMARY KEY (id),
  KEY idx_name (name)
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
  ...TABLES.map(([table]) => ddl(table)),
  '',
].join('\n')

const seed = [
  '-- 由 backend/deploy/scripts/gen-seed.mjs 自动生成，数据来源：kcloudde-web/src/mock/data.js',
  'USE `kcloudde`;',
  'SET NAMES utf8mb4;',
  '',
]

let rowCount = 0
for (const [table, exportName, nameField] of TABLES) {
  let rows = exportName ? [...(mock[exportName] || [])] : [...extraSettings]
  if (exportName && !mock[exportName]) throw new Error(`mock 数据缺少导出: ${exportName}`)
  if (table === 'security_users') {
    rows = rows.map((r) => (r.username === 'admin' ? { ...r, passwordHash: ADMIN_PASSWORD_HASH } : r))
  }
  seed.push(`-- ${table} (${rows.length})`)
  for (const row of rows) {
    const name = row[nameField] ?? row.name ?? row.username ?? row.id ?? row.role ?? row.item ?? row.app ?? row.tenant ?? ''
    seed.push(`INSERT INTO \`${table}\` (name, data) VALUES (${sqlString(name)}, ${hex(row)});`)
    rowCount++
  }
  seed.push('')
}

fs.writeFileSync(path.join(initDir, '01_schema.sql'), schema)
fs.writeFileSync(path.join(initDir, '02_seed.sql'), seed.join('\n'))
console.log(`generated ${TABLES.length} tables, ${rowCount} seed rows -> ${initDir}`)
