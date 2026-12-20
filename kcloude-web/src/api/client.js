// 后端网关 API 封装。所有请求走 /api，由 Vite 代理转发到 Hertz 网关。
const TOKEN_KEY = 'kcloudde_token'
const USER_KEY = 'kcloudde_user'
const CLUSTER_KEY = 'kcloudde_cluster'

export const getToken = () => localStorage.getItem(TOKEN_KEY) || ''

export const getUser = () => {
  try {
    return JSON.parse(localStorage.getItem(USER_KEY) || 'null')
  } catch {
    return null
  }
}

export const setAuth = (token, user) => {
  localStorage.setItem(TOKEN_KEY, token || '')
  localStorage.setItem(USER_KEY, JSON.stringify(user || null))
}

export const clearAuth = () => {
  localStorage.removeItem(TOKEN_KEY)
  localStorage.removeItem(USER_KEY)
}

export const getCluster = () => localStorage.getItem(CLUSTER_KEY) || ''

export const setCluster = (cluster) => {
  if (cluster) localStorage.setItem(CLUSTER_KEY, cluster)
  else localStorage.removeItem(CLUSTER_KEY)
}

function buildQuery(params = {}) {
  const sp = new URLSearchParams()
  Object.entries(params).forEach(([k, v]) => {
    if (v !== undefined && v !== null && v !== '') sp.set(k, v)
  })
  const s = sp.toString()
  return s ? `?${s}` : ''
}

export async function request(path, { method = 'GET', body, params, signal } = {}) {
  const token = getToken()
  const headers = { Accept: 'application/json' }
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  if (token) headers.Authorization = `Bearer ${token}`

  const res = await fetch(`/api${path}${buildQuery(params)}`, {
    method,
    headers,
    body: body !== undefined ? JSON.stringify(body) : undefined,
    signal,
  })

  let payload = null
  try {
    payload = await res.json()
  } catch {
    payload = null
  }

  if (res.status === 401) {
    clearAuth()
    if (!window.location.pathname.startsWith('/login')) {
      window.location.href = '/login'
    }
    throw new Error(payload?.message || '登录已过期，请重新登录')
  }
  if (!res.ok || (payload && payload.code !== 0)) {
    throw new Error(payload?.message || `请求失败（${res.status}）`)
  }
  return payload
}

export async function login(username, password, otp) {
  const res = await request('/auth/login', { method: 'POST', body: { username, password, otp: otp || '' } })
  setAuth(res.data.token, res.data.user)
  return res.data
}

export async function logout() {
  try {
    await request('/security/profile/logout', { method: 'POST', body: {} })
  } catch {
    // 本地退出始终成功，服务端注销失败由 token 过期兜底。
  }
}

export async function fetchProfile() {
  const res = await request('/security/profile')
  return res.data || {}
}

export async function updateProfile(values) {
  const res = await request('/security/profile', { method: 'PUT', body: values })
  return res.data || {}
}

export async function setupMfa() {
  const res = await request('/security/profile/mfa/setup', { method: 'POST', body: {} })
  return res.data || {}
}

export async function enableMfa(code) {
  const res = await request('/security/profile/mfa/enable', { method: 'POST', body: { code } })
  return res.data || {}
}

export async function disableMfa(code) {
  const res = await request('/security/profile/mfa/disable', { method: 'POST', body: { code } })
  return res.data || {}
}

const CLUSTER_SCOPED_MODULES = new Set(['workload', 'network', 'storage', 'config', 'observability', 'ops', 'delivery', 'operation'])

export const isClusterScoped = (module, resource) => {
  if (module === 'cluster') return resource === 'nodes' || resource === 'ops'
  if (module === 'operation') return resource === 'cost-rows'
  return CLUSTER_SCOPED_MODULES.has(module)
}

const clusterScopeParams = (module, resource) => {
  const cluster = getCluster()
  return cluster && isClusterScoped(module, resource) ? { cluster } : undefined
}

export async function listResource(module, resource, { page = 1, pageSize = 10, keyword, sortField, sortOrder, filters, signal } = {}) {
  const params = { page, pageSize }
  if (keyword) params.keyword = keyword
  if (sortField && sortOrder) {
    params.sortField = sortField
    params.sortOrder = sortOrder
  }
  const mergedFilters = { ...(filters || {}) }
  const cluster = getCluster()
  if (cluster && isClusterScoped(module, resource) && mergedFilters.cluster === undefined) {
    mergedFilters.cluster = cluster
  }
  Object.entries(mergedFilters).forEach(([k, v]) => {
    if (v !== undefined && v !== null && v !== '') params[k] = v
  })
  const res = await request(`/${module}/${resource}`, { params, signal })
  return { data: res.data || [], total: res.total || 0 }
}

// 在模块顶层创建一次，保证 fetchData 引用稳定，避免表格重复请求。
export const resourceFetcher = (module, resource) => (params) => listResource(module, resource, params)

export async function createResource(module, resource, body) {
  const payload = { ...(body || {}) }
  const cluster = getCluster()
  if (cluster && isClusterScoped(module, resource) && !payload.cluster) payload.cluster = cluster
  const res = await request(`/${module}/${resource}`, { method: 'POST', body: payload, params: clusterScopeParams(module, resource) })
  window.dispatchEvent(new Event('kcloudde:data-changed'))
  return res.data
}

export async function removeResource(module, resource, record) {
  const id = record?._id ?? record?.id
  await request(`/${module}/${resource}/${id}`, { method: 'DELETE', params: clusterScopeParams(module, resource) })
  window.dispatchEvent(new Event('kcloudde:data-changed'))
}

export async function fetchOverview() {
  const cluster = getCluster()
  const res = await request('/overview', { params: cluster ? { cluster } : undefined })
  return res.data || {}
}

export async function fetchMetrics(range) {
  const cluster = getCluster()
  const params = {}
  if (range) params.range = range
  if (cluster) params.cluster = cluster
  const res = await request('/overview/metrics', { params: Object.keys(params).length ? params : undefined })
  return res.data || { qps: 0, p99: 0, qpsSeries: [], p99Series: [], firingAlerts: 0, namespaces: [] }
}

// 执行资源动作：POST /api/<module>/<resource>/:id/:action
export async function runResourceAction(module, resource, record, action, body) {
  const id = record?._id ?? record?.id
  const res = await request(`/${module}/${resource}/${id}/${action}`, { method: 'POST', body: body || {}, params: clusterScopeParams(module, resource) })
  window.dispatchEvent(new Event('kcloudde:data-changed'))
  return res.data
}

// 更新一条记录（PUT），成功后通知表格刷新。
export async function updateResource(module, resource, record, body) {
  const id = record?._id ?? record?.id
  if (body && isClusterScoped(module, resource) && !body.cluster) body = { ...body, cluster: record?.cluster || getCluster() }
  const res = await request(`/${module}/${resource}/${id}`, { method: 'PUT', body, params: clusterScopeParams(module, resource) })
  window.dispatchEvent(new Event('kcloudde:data-changed'))
  return res.data
}

// 调用模块级 POST 接口，例如 /api/security/scan。
export async function postJson(path, body) {
  const res = await request(path, { method: 'POST', body: body || {} })
  window.dispatchEvent(new Event('kcloudde:data-changed'))
  return res.data
}

// 逐页拉取全部数据，用于导出（单页上限 100）。
export async function fetchAll(module, resource, params = {}) {
  const all = []
  for (let page = 1; page <= 200; page += 1) {
    const res = await listResource(module, resource, { ...params, page, pageSize: 100 })
    all.push(...res.data)
    if (all.length >= res.total || res.data.length < 100) break
  }
  return all
}

// 把数据导出为 CSV 文件并触发浏览器下载。
export function downloadCsv(filename, columns, rows) {
  const escape = (v) => {
    const s = v === undefined || v === null ? '' : String(v)
    return /[",\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s
  }
  const lines = [columns.map((c) => escape(c.label)).join(',')]
  rows.forEach((row) => lines.push(columns.map((c) => escape(row[c.key])).join(',')))
  const blob = new Blob(['\ufeff' + lines.join('\n')], { type: 'text/csv;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.appendChild(a)
  a.click()
  a.remove()
  URL.revokeObjectURL(url)
}
