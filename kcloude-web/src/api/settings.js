import { createResource, listResource, updateResource } from './client'

// 读取全部系统设置，返回 key -> 设置记录 的映射。
export async function loadSettings() {
  const res = await listResource('system', 'settings', { page: 1, pageSize: 100 })
  const map = {}
  res.data.forEach((row) => {
    map[row.key] = row
  })
  return map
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
