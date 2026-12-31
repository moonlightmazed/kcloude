import { useEffect, useMemo, useRef, useState } from 'react'
import { Input, InputNumber, Table, Button, Tag, Progress, Dropdown, Modal, message, Select, Form, Switch } from 'antd'
import { SearchOutlined, PlusOutlined, ReloadOutlined, MoreOutlined } from '@ant-design/icons'
import { createResource, downloadCsv, fetchAll, listResource, removeResource, runResourceAction, updateResource, getCluster, isClusterScoped } from '../api/client'
import { useAppStore } from '../store/useAppStore'

export function PageHead({ title, desc, extra }) {
  return (
    <div className="page-head">
      <div>
        <h2>{title}</h2>
        {desc && <p>{desc}</p>}
      </div>
      {extra && <div className="toolbar" style={{ marginBottom: 0 }}>{extra}</div>}
    </div>
  )
}

const SYSTEM_NAMESPACES = ['kube-system', 'kube-public', 'kube-node-lease', 'local-path-storage']

export function isSystemNamespace(namespace) {
  const ns = String(namespace || '').trim()
  return SYSTEM_NAMESPACES.includes(ns) || ns.startsWith('kube-')
}

export function SystemNamespaceTag({ namespace }) {
  if (!isSystemNamespace(namespace)) return null
  return (
    <span
      className="tag-soft"
      style={{ marginLeft: 6, background: '#eef4fb', borderColor: '#d6e4f5', color: '#2b6cb0', fontSize: 11.5 }}
    >
      系统组件
    </span>
  )
}

export function SystemReadOnlyAction() {
  return (
    <Button
      type="text"
      size="small"
      icon={<MoreOutlined />}
      disabled
      aria-label="系统组件只读"
      style={{ cursor: 'not-allowed' }}
    />
  )
}

export function SystemFilterSwitch({ checked, onChange }) {
  return (
    <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, fontSize: 13, color: '#5b6875', whiteSpace: 'nowrap' }}>
      <Switch size="small" checked={checked} onChange={onChange} />
      显示系统组件
    </span>
  )
}

const SHOW_SYSTEM_KEY = 'kcloudde_show_system'

export function useShowSystem() {
  const [showSystem, setShowSystemState] = useState(() => {
    try {
      return localStorage.getItem(SHOW_SYSTEM_KEY) !== '0'
    } catch {
      return true
    }
  })
  const setShowSystem = (value) => {
    setShowSystemState(value)
    try {
      localStorage.setItem(SHOW_SYSTEM_KEY, value ? '1' : '0')
    } catch {
      // ignore
    }
  }
  return [showSystem, setShowSystem]
}

export function Panel({ title, icon, extra, children, className = '', style, bodyStyle }) {
  return (
    <section className={`panel ${className}`} style={style}>
      {(title || extra) && (
        <div className="panel-head">
          <div className="panel-title">
            {icon}
            {title}
          </div>
          {extra}
        </div>
      )}
      <div className="panel-body" style={bodyStyle}>{children}</div>
    </section>
  )
}

// 状态到 antd Tag 颜色的唯一映射表
const STATUS_COLOR = {
  // 成功
  Running: 'success',
  Ready: 'success',
  Healthy: 'success',
  Bound: 'success',
  Active: 'success',
  Succeeded: 'success',
  Success: 'success',
  deployed: 'success',
  Synced: 'success',
  Connected: 'success',
  Normal: 'success',
  Pass: 'success',
  成功: 'success',
  运行中: 'success',
  已支付: 'success',
  已发布: 'success',
  已解决: 'success',
  完成: 'success',
  // 处理中
  Updating: 'processing',
  Syncing: 'processing',
  Pending: 'processing',
  Waiting: 'default',
  Scaling: 'processing',
  Progressing: 'processing',
  处理中: 'processing',
  发布中: 'processing',
  Resolved: 'success',
  已回滚到此版本: 'warning',
  已被回滚: 'default',
  已被取代: 'default',
  有警告: 'warning',
  // 警告
  Degraded: 'warning',
  OutOfSync: 'warning',
  Warn: 'warning',
  Suspended: 'warning',
  Paused: 'warning',
  待处理: 'warning',
  待支付: 'warning',
  已暂停: 'warning',
  需关注: 'warning',
  // 错误
  NotReady: 'error',
  Disconnected: 'error',
  Revoked: 'error',
  Failed: 'error',
  failed: 'error',
  CrashLoopBackOff: 'error',
  Firing: 'error',
  Fail: 'error',
  Disabled: 'error',
  失败: 'error',
  拒绝: 'error',
}

export function StatusTag({ value }) {
  if (value == null) return <span className="muted">-</span>
  return (
    <Tag color={STATUS_COLOR[value] || 'default'} bordered={false} style={{ borderRadius: 6, fontWeight: 500 }}>
      {value}
    </Tag>
  )
}

export function UsageBar({ percent }) {
  return (
    <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 110 }}>
      <div className="bar" style={{ flex: 1, marginTop: 0 }}>
        <i style={{ width: `${percent}%`, background: percent > 85 ? '#d9534f' : percent > 70 ? '#e8a23a' : undefined }} />
      </div>
      <span style={{ fontSize: 12, color: '#5b6875', width: 34 }}>{percent}%</span>
    </div>
  )
}

export function Ring({ percent, color = '#1f8a5b', label }) {
  return (
    <div className="ring-wrap">
      <Progress
        type="circle"
        percent={percent}
        size={88}
        strokeWidth={9}
        trailColor="#eef1f4"
        strokeColor={color}
        format={() => null}
      />
      <div className="ring-center">
        {percent}%{label && <small>{label}</small>}
      </div>
    </div>
  )
}

const defaultRowKey = (r) => r._id ?? r.id ?? r.name ?? r.username ?? r.role

/**
 * 服务端表格：用于面板 / 标签页里的简单列表，进入时拉取一次第一页数据。
 * 监听到 kcloudde:data-changed 事件后自动刷新。
 */
export function ServerTable({ module, resource, columns, rowKey = defaultRowKey, pageSize = 10, pagination, onData, filterRow, params, ...rest }) {
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)

  useEffect(() => {
    let alive = true
    const load = () => {
      setLoading(true)
      // 集群级资源自动带上当前集群参数，否则集群受限账号会被网关以“缺少 cluster 参数”拒绝。
      const cluster = getCluster()
      const query = { ...(params || {}) }
      if (cluster && isClusterScoped(module, resource) && query.cluster === undefined) query.cluster = cluster
      fetchAll(module, resource, query)
        .then((rows) => {
          if (alive) {
            setRows(rows)
            onData?.(rows)
          }
        })
        .catch((e) => {
          if (alive) message.error(e.message || '数据加载失败')
        })
        .finally(() => {
          if (alive) setLoading(false)
        })
    }
    load()
    window.addEventListener('kcloudde:data-changed', load)
    return () => {
      alive = false
      window.removeEventListener('kcloudde:data-changed', load)
    }
  }, [module, resource, JSON.stringify(params || null)])

  return (
    <Table
      rowKey={rowKey}
      columns={columns}
      dataSource={typeof filterRow === 'function' ? rows.filter(filterRow) : rows}
      loading={loading}
      size="middle"
      pagination={pagination === undefined ? { pageSize, hideOnSinglePage: true } : pagination}
      scroll={{ x: 'max-content' }}
      {...rest}
    />
  )
}

/**
 * 通用表格页。
 *
 * 两种模式：
 * 1. 本地模式：传 `data`，组件自己完成搜索、筛选、排序、分页。
 * 2. 服务端模式：传 `fetchData`，搜索、筛选、排序、分页变化时由组件重新请求。
 *    列上写 `sorter: true` 即可开启服务端排序。
 *
 * fetchData({ page, pageSize, sortField, sortOrder, keyword, filters, signal })
 *   => Promise<{ data: any[], total: number }>（也兼容直接返回数组）
 * signal 用于取消过期请求，翻页/搜索时可忽略它。
 *
 * 传 `module` + `resource` + `createFields` 后，创建按钮会打开通用表单并调用后端创建接口。
 */
export function DataTablePage({
  title,
  desc,
  columns,
  data = [],
  searchKeys = ['name'],
  searchPlaceholder = '搜索名称',
  extra,
  createText,
  onCreate,
  filters,
  fetchData,
  defaultPageSize = 10,
  pageSizeOptions = [10, 20, 50, 100],
  loading: loadingProp,
  module,
  resource,
  createFields,
}) {
  const serverMode = typeof fetchData === 'function'
  const [keyword, setKeyword] = useState('')
  const [filterValues, setFilterValues] = useState({})
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(defaultPageSize)
  const [sort, setSort] = useState({ field: null, order: null })
  const [reloadTick, setReloadTick] = useState(0)
  // 服务端模式下的数据与状态
  const [serverRows, setServerRows] = useState([])
  const [optionRows, setOptionRows] = useState([])
  const [total, setTotal] = useState(0)
  const [loading, setLoading] = useState(false)
  const requestId = useRef(0)
  // 通用创建表单
  const [createOpen, setCreateOpen] = useState(false)
  const [creating, setCreating] = useState(false)
  const [createForm] = Form.useForm()
  const canCreateByForm = Boolean(createText && !onCreate && module && resource && createFields?.length)

  // 本地模式：前端搜索 + 筛选
  const filtered = useMemo(() => {
    const kw = keyword.trim().toLowerCase()
    return data.filter((row) => {
      const matchKeyword = !kw || searchKeys.some((k) => String(row[k] ?? '').toLowerCase().includes(kw))
      const matchFilters = Object.entries(filterValues).every(([k, v]) => !v || row[k] === v)
      return matchKeyword && matchFilters
    })
  }, [data, keyword, filterValues, searchKeys])

  // 数据变动（创建/删除）后自动刷新
  useEffect(() => {
    const onChanged = () => setReloadTick((t) => t + 1)
    window.addEventListener('kcloudde:data-changed', onChanged)
    return () => window.removeEventListener('kcloudde:data-changed', onChanged)
  }, [])

  // 服务端模式下加载全部数据，用于填充筛选下拉框的选项
  useEffect(() => {
    if (!serverMode || !module || !resource) return undefined
    let alive = true
    const load = () => {
      fetchAll(module, resource)
        .then((rows) => { if (alive) setOptionRows(rows) })
        .catch(() => {})
    }
    load()
    window.addEventListener('kcloudde:data-changed', load)
    return () => {
      alive = false
      window.removeEventListener('kcloudde:data-changed', load)
    }
  }, [serverMode, module, resource])

  // 服务端模式：参数变化时请求，关键字输入做 250ms 防抖，过期请求自动取消
  useEffect(() => {
    if (!serverMode) return undefined
    const id = ++requestId.current
    const controller = new AbortController()
    setLoading(true)
    const timer = setTimeout(() => {
      Promise.resolve()
        .then(() =>
          fetchData({
            page,
            pageSize,
            sortField: sort.field,
            sortOrder: sort.order,
            keyword: keyword.trim(),
            filters: filterValues,
            signal: controller.signal,
          }),
        )
        .then((res) => {
          if (id !== requestId.current) return
          const rows = Array.isArray(res) ? res : res?.data ?? res?.list ?? res?.items ?? []
          setServerRows(rows)
          setTotal(Array.isArray(res) ? rows.length : res?.total ?? rows.length)
        })
        .catch((err) => {
          if (id !== requestId.current) return
          if (err?.name === 'AbortError' || err?.code === 'ERR_CANCELED') return
          message.error(err?.message || '数据加载失败')
        })
        .finally(() => {
          if (id === requestId.current) setLoading(false)
        })
    }, 250)
    return () => {
      clearTimeout(timer)
      controller.abort()
    }
  }, [serverMode, fetchData, page, pageSize, sort.field, sort.order, keyword, filterValues, reloadTick])

  const handleTableChange = (pag, _tableFilters, sorter) => {
    const nextSize = pag.pageSize || pageSize
    if (nextSize !== pageSize) {
      setPageSize(nextSize)
      setPage(1)
    } else {
      setPage(pag.current || 1)
    }
    if (serverMode) {
      const s = Array.isArray(sorter) ? sorter[0] : sorter
      const nextField = s?.order ? s.field : null
      const nextOrder = s?.order || null
      if (nextField !== sort.field || nextOrder !== sort.order) {
        setSort({ field: nextField, order: nextOrder })
        setPage(1)
      }
    }
  }

  const handleRefresh = () => {
    if (serverMode) {
      setReloadTick((t) => t + 1)
    } else {
      message.success('已刷新')
    }
  }

  const handleCreateClick = () => {
    if (onCreate) {
      onCreate()
      return
    }
    if (canCreateByForm) {
      createForm.resetFields()
      setCreateOpen(true)
      return
    }
    message.info(`打开「${createText}」表单`)
  }

  const submitCreate = async () => {
    let values
    try {
      values = await createForm.validateFields()
    } catch {
      return
    }
    setCreating(true)
    try {
      await createResource(module, resource, values)
      message.success('创建成功')
      setCreateOpen(false)
    } catch (err) {
      message.error(err.message || '创建失败')
    } finally {
      setCreating(false)
    }
  }

  const pagination = serverMode
    ? {
        current: page,
        pageSize,
        total,
        showSizeChanger: true,
        pageSizeOptions,
        showTotal: (t) => `共 ${t} 条`,
        hideOnSinglePage: true,
      }
    : {
        current: page,
        pageSize,
        showSizeChanger: false,
        hideOnSinglePage: true,
        onChange: (p, ps) => {
          setPage(ps !== pageSize ? 1 : p)
          setPageSize(ps)
        },
      }

  return (
    <>
      <PageHead
        title={title}
        desc={desc}
        extra={
          <>
            {extra}
            <Button icon={<ReloadOutlined />} loading={serverMode && loading} onClick={handleRefresh}>
              刷新
            </Button>
            {createText && (
              <Button type="primary" icon={<PlusOutlined />} onClick={handleCreateClick}>
                {createText}
              </Button>
            )}
          </>
        }
      />
      <div className="toolbar">
        <Input
          allowClear
          prefix={<SearchOutlined style={{ color: '#a0abb6' }} />}
          placeholder={searchPlaceholder}
          style={{ width: 260 }}
          value={keyword}
          onChange={(e) => {
            setKeyword(e.target.value)
            setPage(1)
          }}
        />
        {filters?.map((f) => (
          <Select
            key={f.key}
            allowClear
            placeholder={f.label}
            style={{ width: 140 }}
            options={(f.options || [...new Set((serverMode ? optionRows : data).map((d) => d[f.key]).filter((v) => v !== undefined && v !== null))]).map((o) => ({ label: String(o), value: o }))}
            value={filterValues[f.key]}
            onChange={(v) => {
              setFilterValues((s) => ({ ...s, [f.key]: v }))
              setPage(1)
            }}
          />
        ))}
        <span className="spacer" />
        <span className="muted" style={{ fontSize: 12 }}>共 {serverMode ? total : filtered.length} 条</span>
      </div>
      <div className="panel table-panel">
        <Table
          rowKey={defaultRowKey}
          columns={columns}
          dataSource={serverMode ? serverRows : filtered}
          loading={loadingProp ?? (serverMode && loading)}
          size="middle"
          pagination={pagination}
          onChange={handleTableChange}
          scroll={{ x: 'max-content' }}
        />
      </div>
      {canCreateByForm && (
        <Modal
          title={createText}
          open={createOpen}
          onCancel={() => setCreateOpen(false)}
          onOk={submitCreate}
          confirmLoading={creating}
          okText="创建"
          cancelText="取消"
          destroyOnClose
        >
          <Form form={createForm} layout="vertical" style={{ marginTop: 12 }}>
            {createFields.map((f) => (
              <Form.Item
                key={f.name}
                label={f.label}
                name={f.name}
                initialValue={f.initialValue}
                rules={f.required ? [{ required: true, message: `请输入${f.label}` }] : undefined}
              >
                {f.type === 'select' ? (
                  <Select options={(f.options || []).map((o) => ({ label: String(o), value: o }))} placeholder={f.placeholder} />
                ) : f.type === 'number' ? (
                  <InputNumber style={{ width: '100%' }} placeholder={f.placeholder} />
                ) : f.type === 'textarea' ? (
                  <Input.TextArea rows={3} placeholder={f.placeholder} />
                ) : (
                  <Input placeholder={f.placeholder} />
                )}
              </Form.Item>
            ))}
          </Form>
        </Modal>
      )}
    </>
  )
}

/**
 * 执行资源动作并提示结果。
 * 例：doAction('workload', 'deployments', row, 'scale', { replicas: 5 }, '已扩缩容')
 */
export async function doAction(module, resource, row, action, body, okText = '操作成功') {
  try {
    await runResourceAction(module, resource, row, action, body)
    message.success(okText)
    return true
  } catch (err) {
    message.error(err.message || '操作失败')
    return false
  }
}

/** 调用后端只读动作，并用返回的内容展示结果（日志、差异、Values 等）。 */
export async function showActionOutput(module, resource, row, action, title) {
  try {
    const res = await runResourceAction(module, resource, row, action)
    const raw = res?.lines ?? res?.output ?? res?.values ?? JSON.stringify(res, null, 2)
    const text = Array.isArray(raw) ? raw.join('\n') : String(raw)
    const subject = res?.name || res?.app || res?.id || row?.name || row?.app || ''
    Modal.info({
      title: subject ? `${title} · ${subject}` : title,
      width: 760,
      okText: '关闭',
      content: (
        <pre className="mono" style={{ margin: 0, whiteSpace: 'pre-wrap', fontSize: 12, maxHeight: 440, overflow: 'auto' }}>
          {text}
        </pre>
      ),
    })
    return res
  } catch (err) {
    message.error(err.message || `${title}获取失败`)
    return null
  }
}

function DetailContent({ row }) {
  if (!row) return null
  return (
    <div style={{ maxHeight: 420, overflow: 'auto' }}>
      {Object.entries(row).filter(([k]) => k !== '_id').map(([k, v]) => (
        <div key={k} style={{ display: 'flex', gap: 12, padding: '4px 0', borderBottom: '1px solid #f0f2f5' }}>
          <span className="muted" style={{ width: 120, flexShrink: 0 }}>{k}</span>
          <span className="mono" style={{ fontSize: 12, wordBreak: 'break-all' }}>{v !== null && typeof v === 'object' ? JSON.stringify(v) : String(v ?? '-')}</span>
        </div>
      ))}
    </div>
  )
}

/** 编辑表单默认不展示、也不回传的服务端内部字段。 */
const EDIT_INTERNAL_FIELDS = [
  '_id', 'lastLogin', 'tokenVersion', 'evaluatedAt', 'lastEventID', 'lastEventAt', 'pendingSince', 'lastDetails',
  'syncedCommit', 'previousRevision', 'appliedResources',
]

/** 根据字段值推断表单控件类型；对象/对象数组按 JSON 文本编辑，避免被 join/split 破坏。 */
export function editFieldKind(v) {
  if (Array.isArray(v)) return v.every((x) => x === null || typeof x !== 'object') ? 'array' : 'json'
  if (v !== null && typeof v === 'object') return 'json'
  return typeof v
}

/** 编辑记录弹窗：根据记录字段自动生成表单，保存时调用 PUT 接口。 */
export function EditRecordModal({ open, title, module, resource, row, onClose, fields }) {
  const [form] = Form.useForm()
  const [saving, setSaving] = useState(false)
  const entries = useMemo(() => {
    if (!row) return []
    // 显式传入 fields 时，未声明 kind 的字段按行数据推断类型：
    // 否则布尔字段会被渲染成文本框，提交的是字符串 "true" 而不是布尔值。
    if (fields?.length) return fields.map((f) => (f.kind ? f : { ...f, kind: editFieldKind(row[f.name]) }))
    return Object.keys(row)
      .filter((k) => k !== '_id' && !EDIT_INTERNAL_FIELDS.includes(k))
      .map((k) => ({ name: k, label: k, kind: editFieldKind(row[k]) }))
  }, [row, fields])

  useEffect(() => {
    if (!open || !row) return
    const init = {}
    entries.forEach((f) => {
      const v = row[f.name]
      if (f.kind === 'json') init[f.name] = v === undefined || v === null ? '' : JSON.stringify(v, null, 2)
      else if (Array.isArray(v)) init[f.name] = v.join(', ')
      else init[f.name] = v
    })
    form.setFieldsValue(init)
  }, [open, row, entries, form])

  const submit = async () => {
    let values
    try {
      values = await form.validateFields()
    } catch {
      return
    }
    for (const f of entries) {
      const raw = values[f.name]
      if (f.kind === 'array') {
        values[f.name] = Array.isArray(raw) ? raw : String(raw ?? '').split(',').map((x) => x.trim()).filter(Boolean)
      } else if (f.kind === 'json') {
        if (String(raw ?? '').trim() === '') {
          values[f.name] = null
          continue
        }
        try {
          values[f.name] = JSON.parse(raw)
        } catch {
          message.error(`字段 ${f.label} 不是合法的 JSON`)
          return
        }
      }
    }
    setSaving(true)
    try {
      // 只提交表单里实际展示的字段；整行回传会把服务端维护的字段一并覆盖。
      const body = { ...values }
      if (!fields?.length && row.cluster !== undefined && body.cluster === undefined) body.cluster = row.cluster
      await updateResource(module, resource, row, body)
      message.success('保存成功')
      onClose?.()
    } catch (err) {
      message.error(err.message || '保存失败')
    } finally {
      setSaving(false)
    }
  }

  return (
    <Modal
      title={title || '编辑'}
      open={open}
      onCancel={onClose}
      onOk={submit}
      confirmLoading={saving}
      okText="保存"
      cancelText="取消"
      destroyOnClose
      width={560}
    >
      <Form form={form} layout="vertical" style={{ marginTop: 12, maxHeight: 500, overflow: 'auto', paddingRight: 6 }}>
        {entries.map((f) => (
          <Form.Item key={f.name} label={f.label} name={f.name} extra={f.kind === 'json' ? 'JSON 格式' : undefined}>
            {f.kind === 'boolean' ? (
              <Select options={[{ label: '是', value: true }, { label: '否', value: false }]} />
            ) : f.kind === 'number' ? (
              <InputNumber style={{ width: '100%' }} />
            ) : f.kind === 'array' ? (
              <Input placeholder="多个值用逗号分隔" />
            ) : f.kind === 'json' ? (
              <Input.TextArea rows={4} className="mono" style={{ fontSize: 12 }} />
            ) : (
              <Input />
            )}
          </Form.Item>
        ))}
      </Form>
    </Modal>
  )
}

/** 只读输出类标签：直接调用后端只读动作并以文本展示结果。 */
const OUTPUT_LABELS = {
  查看内容: { action: 'data', title: '内容' },
  查看值: { action: 'values', title: '键值' },
  查看记录: { action: 'logs', title: '记录' },
  查看日志: { action: 'logs', title: '日志' },
  查看巡检报告: { action: 'report', title: '巡检报告' },
  查看证书: { action: 'tls', title: 'TLS 证书' },
  关联日志: { action: 'related-logs', title: '关联日志' },
  查看差异对比: { action: 'diff', title: '版本对比' },
  版本对比: { action: 'diff', title: '版本对比' },
  查看表达式测试: { action: 'test', title: '表达式测试' },
}

/**
 * 行操作菜单。
 * 传 `resource={{ module, resource, row }}` 后：
 *  - 「删除」调用后端删除接口
 *  - 「查看 YAML」调用后端资源动作生成 YAML 预览
 *  - 「编辑*」「调整配额」等打开编辑弹窗并保存到后端
 *  - 「查看详情」等展示记录真实数据
 *  - 其他标签可通过 actionMap 或 onAction 接管
 */
export function RowActions({ items = ['查看 YAML', '编辑', '删除'], resource, onAction, actionMap = {} }) {
  const row = resource?.row
  const systemLocked = Boolean(row && isSystemNamespace(row.namespace))
  const [editLabel, setEditLabel] = useState('')
  const editLabels = ['调整配额', '调整副本范围', '分配角色', '分配处理人']
  const detailLabels = ['查看详情', '查看事件', '查看配额', '查看明细', '查看备份记录', '查看发布详情', '查看差异对比', '查看表达式测试']

  const doClick = async (label) => {
    if (onAction && await onAction(label, row)) return
    const action = actionMap[label]
    if (action && resource?.module && resource?.resource) {
      Modal.confirm({
        title: `确认${label}`,
        content: `确定对「${row?.name ?? row?.app ?? row?.username ?? row?.id ?? ''}」执行「${label}」吗？`,
        okText: '确认',
        cancelText: '取消',
        onOk: async () => {
          try {
            const def = typeof action === 'string' ? { name: action } : action
            const res = await runResourceAction(resource.module, resource.resource, row, def.name, def.body)
            if (res?.message) message.success(res.message)
            else message.success(`${label}成功`)
            if (res?.error) message.warning(res.error)
            if (Array.isArray(res?.lines) && res.lines.length) {
              Modal.info({
                title: `${label} · ${row?.name ?? row?.app ?? ''}`,
                width: 760,
                okText: '关闭',
                content: (
                  <pre className="mono" style={{ margin: 0, whiteSpace: 'pre-wrap', fontSize: 12, maxHeight: 440, overflow: 'auto' }}>
                    {res.lines.join('\n')}
                  </pre>
                ),
              })
            }
          } catch (err) {
            message.error(err.message || `${label}失败`)
            throw err
          }
        },
      })
      return
    }
    if (OUTPUT_LABELS[label] && resource?.module && resource?.resource) {
      await showActionOutput(resource.module, resource.resource, row, OUTPUT_LABELS[label].action, OUTPUT_LABELS[label].title)
    } else if (label === '删除') {
      Modal.confirm({
        title: '确认删除',
        content: resource
          ? `确定删除「${row?.name ?? row?.username ?? row?.id ?? row?._id ?? ''}」吗？此操作不可恢复。`
          : '此操作在真实环境中不可恢复，确定删除吗？',
        okText: '确认',
        cancelText: '取消',
        okButtonProps: { danger: true },
        onOk: async () => {
          if (!resource?.module || !resource?.resource) {
            message.success('已删除')
            return
          }
          try {
            await removeResource(resource.module, resource.resource, row)
            message.success('删除成功')
          } catch (err) {
            message.error(err.message || '删除失败')
            throw err
          }
        },
      })
    } else if (label === '查看 YAML' && resource?.module && resource?.resource) {
      await showActionOutput(resource.module, resource.resource, row, 'yaml', 'YAML 预览')
    } else if (resource?.module && (label.startsWith('编辑') || editLabels.includes(label))) {
      setEditLabel(label)
    } else if (label === '下载账单' && row) {
      downloadCsv(`${row.id || 'bill'}.csv`, Object.keys(row).filter((k) => k !== '_id').map((k) => ({ key: k, label: k })), [row])
      message.success('账单已下载')
    } else if (label === '创建快照' && row) {
      Modal.confirm({
        title: '创建快照',
        content: `确定为「${row.name}」创建卷快照吗？`,
        okText: '创建',
        cancelText: '取消',
        onOk: async () => {
          try {
            const now = new Date().toLocaleString('sv-SE')
            await createResource('storage', 'snapshots', {
              name: `snap-${row.name}-${Date.now()}`,
              namespace: row.namespace || 'default',
              cluster: row.cluster || useAppStore.getState().clusterId || '',
              // 在存储卷列表上创建快照：来源是 PVC 名称；claim 字段是它绑定的 PV，不能用作来源。
              source: row.name,
              size: row.capacity || '0 Gi',
              status: 'Pending',
              created: now,
              expires: '-',
            })
            message.success('快照已创建')
          } catch (err) {
            message.error(err.message || '创建快照失败')
            throw err
          }
        },
      })
    } else if (detailLabels.includes(label) && row) {
      Modal.info({
        title: label,
        width: 600,
        content: <DetailContent row={row} />,
      })
    } else {
      Modal.info({
        title: label,
        width: 600,
        content: row ? <DetailContent row={row} /> : <span className="muted">无详细信息</span>,
      })
    }
  }
  if (systemLocked) return <SystemReadOnlyAction />

  return (
    <>
      <Dropdown
        trigger={['click']}
        menu={{
          items: items.map((label, i) => ({ key: i, label, danger: label === '删除' })),
          onClick: ({ key }) => doClick(items[key]),
        }}
      >
        <Button type="text" size="small" icon={<MoreOutlined />} />
      </Dropdown>
      {resource?.module && (
        <EditRecordModal
          open={Boolean(editLabel)}
          title={editLabel}
          module={resource.module}
          resource={resource.resource}
          row={row}
          fields={resource.editFields}
          onClose={() => setEditLabel('')}
        />
      )}
    </>
  )
}
