import { getCluster, request } from './client.js'

function clusterValue(cluster) {
  return cluster || getCluster()
}

// P10 起 Monitoring / Logging / alerting-drivers 统一由 workload 的 cluster-tools 管理；
// 这里把旧的组件状态结构适配成 cluster-tools 返回结果，保持监控/日志页面调用方式不变。
export async function fetchObservabilityStacks(cluster) {
  const res = await request('/workload/cluster-tools', { params: { cluster: clusterValue(cluster) } })
  const rows = res.data || []
  const stacks = {}
  rows.forEach((row) => {
    if (['monitoring', 'logging', 'alerting-drivers'].includes(row.id)) {
      stacks[row.id] = { ...row, component: row.id }
    }
  })
  return stacks
}

// values 是可选的 chart 覆盖值（点路径键），目前仅支持 monitoring 的 alertmanager.config。
export async function installObservabilityStack(cluster, component, version, values) {
  const selected = clusterValue(cluster)
  const res = await request('/workload/cluster-tools/install', {
    method: 'POST',
    params: { cluster: selected },
    body: { cluster: selected, tool: component, ...(version ? { version } : {}), ...(values ? { values } : {}) },
  })
  return res.data || {}
}

export async function uninstallObservabilityStack(cluster, component) {
  const selected = clusterValue(cluster)
  const res = await request('/workload/cluster-tools/uninstall', {
    method: 'POST',
    params: { cluster: selected },
    body: { cluster: selected, tool: component },
  })
  return res.data || {}
}

// 卸载组件后 CRD 默认保留；此操作会连同 CRD 内的全部自定义资源一起删除。
export async function removeObservabilityCrds(cluster, component) {
  const selected = clusterValue(cluster)
  const res = await request('/workload/cluster-tools/remove-crds', {
    method: 'POST',
    params: { cluster: selected },
    body: { cluster: selected, tool: component },
  })
  return res.data || {}
}

// 更新组件的 chart 覆盖值（例如集群级默认通知 alertmanager.config），通过 Helm 升级生效。
export async function configureObservabilityStack(cluster, component, values) {
  const selected = clusterValue(cluster)
  const res = await request(`/workload/cluster-tools/${encodeURIComponent(component)}/configure`, {
    method: 'POST',
    params: { cluster: selected },
    body: { cluster: selected, tool: component, values },
  })
  return res.data || {}
}

// 申请一次性票据：浏览器随后打开返回的 path 并带上 ticket，换取 Grafana 会话 cookie。
export async function createGrafanaTicket(cluster) {
  const res = await request('/observability/grafana/ticket', {
    method: 'POST',
    params: { cluster: clusterValue(cluster) },
    body: {},
  })
  return res.data || {}
}

export async function fetchMonitoringOverview(cluster, range = '1h') {
  const res = await request('/observability/monitoring/overview', {
    params: { cluster: clusterValue(cluster), range },
  })
  return res.data || {}
}

export async function queryPrometheus(cluster, query, time) {
  const res = await request('/observability/monitoring/query', {
    params: { cluster: clusterValue(cluster), query, ...(time ? { time } : {}) },
  })
  return res.data || {}
}

export async function queryPrometheusRange(cluster, query, start, end, step) {
  const res = await request('/observability/monitoring/query_range', {
    params: { cluster: clusterValue(cluster), query, start, end, ...(step ? { step } : {}) },
  })
  return res.data || {}
}

export async function fetchAlertmanagerAlerts(cluster, namespace) {
  const res = await request('/observability/alertmanager/alerts', {
    params: { cluster: clusterValue(cluster), ...(namespace ? { namespace } : {}) },
  })
  return { data: res.data || [], total: res.total || 0 }
}

export async function fetchAlertmanagerSilences(cluster) {
  const res = await request('/observability/alertmanager/silences', {
    params: { cluster: clusterValue(cluster) },
  })
  return { data: res.data || [], total: res.total || 0 }
}

export async function createAlertmanagerSilence(payload) {
  const res = await request('/observability/alertmanager/silences', {
    method: 'POST',
    params: { cluster: payload?.cluster || getCluster() },
    body: payload,
  })
  return res.data || {}
}

export async function deleteAlertmanagerSilence(cluster, id) {
  const res = await request(`/observability/alertmanager/silences/${encodeURIComponent(id)}`, {
    method: 'DELETE',
    params: { cluster: clusterValue(cluster) },
  })
  return res.data || {}
}

export async function syncAlertmanager(cluster) {
  const res = await request('/observability/alertmanager/sync', {
    method: 'POST',
    params: { cluster: clusterValue(cluster) },
    body: {},
  })
  return res.data || {}
}

export async function fetchKubernetesEvents(params) {
  const cluster = params?.cluster || getCluster()
  const res = await request('/observability/events', {
    params: { ...(params || {}), cluster },
  })
  return { data: res.data || [], total: res.total || 0, page: res.page || 1, pageSize: res.pageSize || 20 }
}
