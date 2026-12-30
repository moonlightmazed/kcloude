import { createResource, listResource, request, updateResource } from './client'

// 读取全部系统设置，返回 key -> 设置记录 的映射。
export async function loadSettings() {
  const res = await listResource('system', 'settings', { page: 1, pageSize: 100 })
  const map = {}
  res.data.forEach((row) => {
    map[row.key] = row
  })
  return map
}

// 登录页公开的品牌/横幅/声明设置（无需登录）。
export async function loadPublicSettings() {
  const res = await request('/system/settings-public')
  return res.data || {}
}

// 批量保存系统设置：已存在的 key 用 PUT 更新，不存在的用 POST 创建。
export async function saveSettings(values, category = 'basic') {
  const current = await loadSettings()
  const saved = []
  for (const [key, value] of Object.entries(values)) {
    if (current[key]) {
      const body = { ...current[key], key, value, category: current[key].category || category }
      delete body._id
      saved.push(await updateResource('system', 'settings', current[key], body))
    } else {
      saved.push(await createResource('system', 'settings', { key, value, category }))
    }
  }
  return saved
}

export async function testNotification(channel) {
  const res = await request('/system/notifications/test', { method: 'POST', body: channel })
  return res.data || {}
}

export async function fetchApiTokens() {
  const res = await request('/system/tokens')
  return res.data?.tokens || []
}

export async function createApiToken(values) {
  const res = await request('/system/tokens', { method: 'POST', body: values || {} })
  return res.data || {}
}

export async function revokeApiToken(token) {
  const res = await request('/system/tokens/revoke', { method: 'POST', body: { token } })
  return res.data || {}
}

export async function fetchLicense() {
  const res = await request('/system/license')
  return res.data || {}
}

export async function saveLicense(values) {
  const res = await request('/system/license', { method: 'POST', body: values || {} })
  return res.data || {}
}

export async function removeLicense() {
  const res = await request('/system/license', { method: 'DELETE' })
  return res.data || {}
}

export async function testWebhook(url) {
  const res = await request('/system/webhook/test', { method: 'POST', body: { url: url || '' } })
  return res.data || {}
}
