import { getCluster, request } from './client.js'

const clusterValue = (cluster) => cluster || getCluster()

export async function fetchClusterTools(cluster) {
  const res = await request('/workload/cluster-tools', { params: { cluster: clusterValue(cluster) } })
  return res.data || []
}

export async function fetchClusterToolSchema(tool, version) {
  const res = await request(`/workload/cluster-tools/${encodeURIComponent(tool)}/values-schema`, {
    params: version ? { version } : undefined,
  })
  return res.data || {}
}

export async function installClusterTool({ cluster, tool, version, values }) {
  const selected = clusterValue(cluster)
  const res = await request('/workload/cluster-tools/install', {
    method: 'POST',
    params: { cluster: selected },
    body: { cluster: selected, tool, ...(version ? { version } : {}), ...(values ? { values } : {}) },
  })
  return res.data || {}
}

export async function upgradeClusterTool({ cluster, tool, version, values }) {
  const selected = clusterValue(cluster)
  const res = await request('/workload/cluster-tools/upgrade', {
    method: 'POST',
    params: { cluster: selected },
    body: { cluster: selected, tool, ...(version ? { version } : {}), ...(values ? { values } : {}) },
  })
  return res.data || {}
}

export async function configureClusterTool(tool, { cluster, values }) {
  const selected = clusterValue(cluster)
  const res = await request(`/workload/cluster-tools/${encodeURIComponent(tool)}/configure`, {
    method: 'POST',
    params: { cluster: selected },
    body: { cluster: selected, tool, values },
  })
  return res.data || {}
}

export async function uninstallClusterTool({ cluster, tool }) {
  const selected = clusterValue(cluster)
  const res = await request('/workload/cluster-tools/uninstall', {
    method: 'POST',
    params: { cluster: selected },
    body: { cluster: selected, tool },
  })
  return res.data || {}
}

export async function removeClusterToolCrds({ cluster, tool }) {
  const selected = clusterValue(cluster)
  const res = await request('/workload/cluster-tools/remove-crds', {
    method: 'POST',
    params: { cluster: selected },
    body: { cluster: selected, tool },
  })
  return res.data || {}
}

export async function launchClusterTool(tool, cluster) {
  const selected = clusterValue(cluster)
  const res = await request(`/workload/cluster-tools/${encodeURIComponent(tool)}/launch`, {
    method: 'POST',
    params: { cluster: selected },
    body: { cluster: selected },
  })
  return res.data || {}
}
