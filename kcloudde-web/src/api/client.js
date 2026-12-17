// 后端网关 API 封装。所有请求走 /api，由 Vite 代理转发到 Hertz 网关。
const TOKEN_KEY = 'kcloudde_token'
const USER_KEY = 'kcloudde_user'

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

export async function login(username, password) {
  const res = await request('/auth/login', { method: 'POST', body: { username, password } })
  setAuth(res.data.token, res.data.user)
  return res.data
}

export async function listResource(module, resource, { page = 1, pageSize = 10, keyword, sortField, sortOrder, filters } = {}) {
  const params = { page, pageSize }
  if (keyword) params.keyword = keyword
  if (sortField && sortOrder) {
    params.sortField = sortField
    params.sortOrder = sortOrder
  }
  if (filters) {
    Object.entries(filters).forEach(([k, v]) => {
      if (v !== undefined && v !== null && v !== '') params[k] = v
    })
  }
  const res = await request(`/${module}/${resource}`, { params })
  return { data: res.data || [], total: res.total || 0 }
}

// 在模块顶层创建一次，保证 fetchData 引用稳定，避免表格重复请求。
export const resourceFetcher = (module, resource) => (params) => listResource(module, resource, params)

export async function createResource(module, resource, body) {
  const res = await request(`/${module}/${resource}`, { method: 'POST', body })
  window.dispatchEvent(new Event('kcloudde:data-changed'))
  return res.data
}

export async function removeResource(module, resource, record) {
  const id = record?._id ?? record?.id
  await request(`/${module}/${resource}/${id}`, { method: 'DELETE' })
  window.dispatchEvent(new Event('kcloudde:data-changed'))
}

export async function fetchOverview() {
  const res = await request('/overview')
  return res.data || {}
}

// 执行资源动作：POST /api/<module>/<resource>/:id/:action
export async function runResourceAction(module, resource, record, action, body) {
  const id = record?._id ?? record?.id
  const res = await request(`/${module}/${resource}/${id}/${action}`, { method: 'POST', body: body || {} })
  window.dispatchEvent(new Event('kcloudde:data-changed'))
  return res.data
}

// 更新一条记录（PUT），成功后通知表格刷新。
export async function updateResource(module, resource, record, body) {
  const id = record?._id ?? record?.id
  const res = await request(`/${module}/${resource}/${id}`, { method: 'PUT', body })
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
  for (let page = 1; page <= 50; page += 1) {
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
