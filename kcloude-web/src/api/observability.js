import { getCluster, request } from './client.js'

function clusterValue(cluster) {
  return cluster || getCluster()
}

export async function fetchObservabilityStacks(cluster) {
  const res = await request('/observability/stacks', { params: { cluster: clusterValue(cluster) } })
  return res.data || {}
}

export async function installObservabilityStack(cluster, component, version) {
  const selected = clusterValue(cluster)
  const res = await request('/observability/stacks/install', {
    method: 'POST',
    params: { cluster: selected },
    body: { cluster: selected, component, ...(version ? { version } : {}) },
  })
  return res.data || {}
}

export async function uninstallObservabilityStack(cluster, component) {
  const selected = clusterValue(cluster)
  const res = await request('/observability/stacks/uninstall', {
    method: 'POST',
    params: { cluster: selected },
    body: { cluster: selected, component },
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
