import { useCallback, useEffect, useMemo, useState } from 'react'
import { Alert, Button, Drawer, Form, Input, Modal, Space, Table, Tabs, Tag, message } from 'antd'
import { DeleteOutlined, EditOutlined, EyeOutlined, PlusOutlined, ReloadOutlined, SafetyCertificateOutlined } from '@ant-design/icons'
import { PageHead, Panel, StatusTag } from '../components/ui.jsx'
import { createResource, removeLiveResource, request, updateLiveResource, watchClusterEvents } from '../api/client'
import { useAppStore } from '../store/useAppStore'

const POLICY_TABS = [
  { key: 'pdb', label: 'PodDisruptionBudget', resource: 'poddisruptionbudgets', createText: '创建 PDB' },
  { key: 'limitrange', label: 'LimitRange', resource: 'limitranges', createText: '创建 LimitRange' },
  { key: 'resourcequota', label: 'ResourceQuota', resource: 'resourcequotas', createText: '创建 ResourceQuota' },
]

const DEFAULT_LIMIT_ITEMS = `[
  {
    "type": "Container",
    "defaultRequest": { "cpu": "100m", "memory": "128Mi" },
    "default": { "cpu": "500m", "memory": "512Mi" }
  }
]`

function parseJSON(text, label) {
  try {
    const value = JSON.parse(text || '')
    if (!value || typeof value !== 'object' || Array.isArray(value) && label !== 'limits') {
      throw new Error('invalid')
    }
    return value
  } catch {
    message.error(`${label} 必须是合法的 JSON ${label === 'limits' ? '数组' : '对象'}`)
    return null
  }
}

function intOrPercent(raw) {
  const text = String(raw ?? '').trim()
  if (!text) return undefined
  if (/^\d+$/.test(text)) return Number(text)
  return text
}

function isManagedPolicy(row) {
  const metadata = row?.object?.metadata || {}
  const labels = metadata.labels || {}
  const annotations = metadata.annotations || {}
  return String(row?.name || '').startsWith('kcloude-project-')
    || String(row?.name || '').startsWith('kcloude-container-default-')
    || Object.prototype.hasOwnProperty.call(labels, 'kcloude.io/project-id')
    || Object.prototype.hasOwnProperty.call(labels, 'kcloude.io/quota-scope')
    || Object.prototype.hasOwnProperty.call(annotations, 'field.cattle.io/resourceQuota')
}

export function ConfigPolicies() {
  const cluster = useAppStore((s) => s.clusterId)
  const [tab, setTab] = useState('pdb')
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [namespaceInput, setNamespaceInput] = useState('')
  const [namespace, setNamespace] = useState('')
  const [keyword, setKeyword] = useState('')
  const [open, setOpen] = useState(false)
  const [editing, setEditing] = useState(null)
  const [saving, setSaving] = useState(false)
  const [detail, setDetail] = useState(null)
  const [form] = Form.useForm()
  const active = POLICY_TABS.find((item) => item.key === tab) || POLICY_TABS[0]

  const load = useCallback(async () => {
    if (!cluster) {
      setRows([])
      return
    }
    setLoading(true)
    setError('')
    try {
      const res = await request(`/config/${active.resource}`, {
        params: { cluster, ...(namespace ? { namespace } : {}) },
      })
      setRows(res.data || [])
    } catch (err) {
      setRows([])
      setError(err.message || `读取 ${active.label} 失败`)
    } finally {
      setLoading(false)
    }
  }, [active.label, active.resource, cluster, namespace])

  useEffect(() => {
    load()
    const onChanged = () => load()
    window.addEventListener('kcloudde:data-changed', onChanged)
    const unwatch = watchClusterEvents(cluster, (event) => {
      if (!event.resource || event.resource === active.resource || event.resource === 'sync') load()
    })
    return () => {
      window.removeEventListener('kcloudde:data-changed', onChanged)
      unwatch()
    }
  }, [cluster, load, active.resource])

  const openCreate = () => {
    setEditing(null)
    form.resetFields()
    if (tab === 'pdb') {
      form.setFieldsValue({ namespace: 'default', selectorLabels: '{"app": ""}' })
    } else if (tab === 'limitrange') {
      form.setFieldsValue({ namespace: 'default', limitsText: DEFAULT_LIMIT_ITEMS })
    } else {
      form.setFieldsValue({ namespace: 'default', hardText: '{\n  "pods": "20",\n  "requests.cpu": "4"\n}' })
    }
    setOpen(true)
  }

  const openEdit = (row) => {
    setEditing(row)
    const spec = row.object?.spec || {}
    if (tab === 'pdb') {
      const selector = spec.selector?.matchLabels || {}
      form.setFieldsValue({
        name: row.name,
        namespace: row.namespace || 'default',
        selectorLabels: JSON.stringify(selector, null, 2),
        minAvailable: spec.minAvailable === undefined ? '' : String(spec.minAvailable),
        maxUnavailable: spec.maxUnavailable === undefined ? '' : String(spec.maxUnavailable),
      })
    } else if (tab === 'limitrange') {
      form.setFieldsValue({
        name: row.name,
        namespace: row.namespace || 'default',
        limitsText: JSON.stringify(spec.limits || [], null, 2),
      })
    } else {
      form.setFieldsValue({
        name: row.name,
        namespace: row.namespace || 'default',
        hardText: JSON.stringify(spec.hard || {}, null, 2),
      })
    }
    setOpen(true)
  }

  const submit = async () => {
    let values
    try { values = await form.validateFields() } catch { return }
    let spec
    if (tab === 'pdb') {
      const selectorLabels = parseJSON(values.selectorLabels || '{}', 'selectorLabels')
      if (!selectorLabels) return
      const minAvailable = intOrPercent(values.minAvailable)
      const maxUnavailable = intOrPercent(values.maxUnavailable)
      if (minAvailable === undefined && maxUnavailable === undefined) {
        message.warning('minAvailable 与 maxUnavailable 至少填写一个')
        return
      }
      if (minAvailable !== undefined && maxUnavailable !== undefined) {
        message.warning('minAvailable 与 maxUnavailable 只能填写一个')
        return
      }
      spec = {
        selector: { matchLabels: selectorLabels },
        ...(minAvailable !== undefined ? { minAvailable } : {}),
        ...(maxUnavailable !== undefined ? { maxUnavailable } : {}),
      }
    } else if (tab === 'limitrange') {
      const items = parseJSON(values.limitsText || '[]', 'limits')
      if (!items) return
      if (!Array.isArray(items) || !items.length) {
        message.warning('LimitRange limits 必须是非空 JSON 数组')
        return
      }
      spec = { limits: items }
    } else {
      const hard = parseJSON(values.hardText || '{}', 'hard')
      if (!hard) return
      if (!Object.keys(hard).length) {
        message.warning('ResourceQuota hard 不能为空')
        return
      }
      spec = { ...(editing?.object?.spec || {}), hard }
    }
    const payload = {
      cluster,
      namespace: values.namespace.trim(),
      name: values.name.trim(),
      spec,
    }
    setSaving(true)
    try {
      if (editing) {
        await updateLiveResource('config', active.resource, editing, payload)
        message.success(`${active.label} 已更新`)
      } else {
        await createResource('config', active.resource, payload)
        message.success(`${active.label} 已创建`)
      }
      setOpen(false)
      await load()
    } catch (err) {
      message.error(err.message || '保存失败')
    } finally {
      setSaving(false)
    }
  }

  const removeRow = (row) => {
    Modal.confirm({
      title: `删除 ${active.label}`,
      content: `确定删除 ${row.namespace}/${row.name} 吗？删除后 Kubernetes 会立即按剩余策略重新计算准入约束。`,
      okText: '删除',
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          await removeLiveResource('config', active.resource, row)
          message.success(`${active.label} 已删除`)
          await load()
        } catch (err) {
          message.error(err.message || '删除失败')
          throw err
        }
      },
    })
  }

  const filtered = useMemo(() => {
    const kw = keyword.trim().toLowerCase()
    if (!kw) return rows
    return rows.filter((row) => {
      const object = row.object || {}
      return [row.name, row.namespace, row.selector, row.usage, row.types, row.driver]
        .some((value) => String(value || '').toLowerCase().includes(kw))
        || JSON.stringify(object).toLowerCase().includes(kw)
    })
  }, [rows, keyword])

  const actionColumn = {
    title: '操作', key: 'op', fixed: 'right', width: 230,
    render: (_, row) => {
      const managed = isManagedPolicy(row)
      return (
        <Space size={2}>
          <Button type="link" size="small" icon={<EyeOutlined />} onClick={() => setDetail(row)}>查看</Button>
          {!managed && <Button type="link" size="small" icon={<EditOutlined />} onClick={() => openEdit(row)}>编辑</Button>}
          {!managed && <Button type="link" size="small" danger icon={<DeleteOutlined />} onClick={() => removeRow(row)}>删除</Button>}
        </Space>
      )
    },
  }

  const columns = tab === 'pdb' ? [
    { title: '名称', dataIndex: 'name', render: (value, row) => <div><div style={{ fontWeight: 600 }}>{value}</div><div className="muted" style={{ fontSize: 12 }}>{row.namespace} · {row.cluster}</div></div> },
    { title: '状态', dataIndex: 'status', render: (value) => <StatusTag value={value} /> },
    { title: '最小可用 / 最大不可用', key: 'budget', render: (_, row) => <span className="mono">{row.minAvailable !== '-' ? row.minAvailable : '-'} / {row.maxUnavailable !== '-' ? row.maxUnavailable : '-'}</span> },
    { title: '当前健康 / 期望', dataIndex: 'currentHealthy' },
    { title: '允许中断', dataIndex: 'disruptionsAllowed' },
    { title: '期望 Pod', dataIndex: 'expectedPods' },
    { title: '选择器', dataIndex: 'selector', render: (value) => <span className="mono" style={{ fontSize: 12 }}>{value}</span> },
    { title: '创建时间', dataIndex: 'created', render: (value) => <span className="muted">{value || '-'}</span> },
    actionColumn,
  ] : tab === 'limitrange' ? [
    { title: '名称', dataIndex: 'name', render: (value, row) => <div><div style={{ fontWeight: 600 }}>{value}</div><div className="muted" style={{ fontSize: 12 }}>{row.namespace} · {row.cluster}</div></div> },
    { title: '类型', dataIndex: 'types', render: (value) => value ? <Tag bordered={false}>{value}</Tag> : <span className="muted">-</span> },
    { title: '默认请求', dataIndex: 'defaultRequest', render: (value) => <span className="mono" style={{ fontSize: 12 }}>{value || '-'}</span> },
    { title: '默认限制', dataIndex: 'default', render: (value) => <span className="mono" style={{ fontSize: 12 }}>{value || '-'}</span> },
    { title: '最小 / 最大', key: 'range', render: (_, row) => <span className="mono" style={{ fontSize: 12 }}>{row.min || '-'} / {row.max || '-'}</span> },
    { title: '规则数', dataIndex: 'itemCount' },
    { title: '创建时间', dataIndex: 'created', render: (value) => <span className="muted">{value || '-'}</span> },
    actionColumn,
  ] : [
    { title: '名称', dataIndex: 'name', render: (value, row) => <div><div style={{ fontWeight: 600 }}>{value}</div><div className="muted" style={{ fontSize: 12 }}>{row.namespace} · {row.cluster}</div>{isManagedPolicy(row) && <Tag color="blue" bordered={false} style={{ marginTop: 4 }}>Project 控制器托管</Tag>}</div> },
    { title: '状态', dataIndex: 'status', render: (value) => <StatusTag value={value} /> },
    { title: '用量 / 硬限制', dataIndex: 'usage', render: (value) => <span className="mono" style={{ fontSize: 12 }}>{value || '-'}</span> },
    { title: '作用域', dataIndex: 'scopes', render: (value) => value || '-' },
    { title: '创建时间', dataIndex: 'created', render: (value) => <span className="muted">{value || '-'}</span> },
    actionColumn,
  ]

  return (
    <>
      <PageHead
        title="策略与配额"
        desc="管理 PodDisruptionBudget、LimitRange 与 ResourceQuota。由 Project 配额控制器生成的托管对象只读展示，请通过项目配额页面修改，避免绕过租户配额。"
        extra={<Button icon={<ReloadOutlined />} onClick={load}>刷新</Button>}
      />
      {error && <Alert type="error" showIcon message={`读取 ${active.label} 失败`} description={error} style={{ marginBottom: 12 }} />}
      <Panel
        title="Kubernetes 准入策略"
        icon={<SafetyCertificateOutlined />}
        extra={(
          <Space wrap>
            <Input.Search allowClear value={namespaceInput} onChange={(event) => setNamespaceInput(event.target.value)} onSearch={(value) => setNamespace(value.trim())} placeholder="Namespace（留空全部）" style={{ width: 210 }} />
            <Input allowClear value={keyword} onChange={(event) => setKeyword(event.target.value)} placeholder="搜索名称 / 规则" style={{ width: 220 }} />
            <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>{active.createText}</Button>
          </Space>
        )}
      >
        <Tabs activeKey={tab} onChange={setTab} items={POLICY_TABS.map((item) => ({ key: item.key, label: item.label }))} />
        <Table rowKey={(row) => `${row.namespace}/${row.name}`} columns={columns} dataSource={filtered} loading={loading} size="middle" scroll={{ x: 'max-content' }} pagination={{ pageSize: 20, showSizeChanger: true }} />
      </Panel>

      <Modal title={editing ? `编辑 ${active.label}` : `创建 ${active.label}`} open={open} onCancel={() => setOpen(false)} onOk={submit} confirmLoading={saving} okText={editing ? '保存' : '创建'} cancelText="取消" width={700} destroyOnClose>
        <Form form={form} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input disabled={Boolean(editing)} /></Form.Item>
          <Form.Item label="Namespace" name="namespace" rules={[{ required: true, message: '请输入 Namespace' }]}><Input disabled={Boolean(editing)} /></Form.Item>
          {tab === 'pdb' && (
            <>
              <Form.Item label="Pod 选择器 matchLabels（JSON 对象）" name="selectorLabels" rules={[{ required: true, message: '请输入 matchLabels' }]}>
                <Input.TextArea rows={3} className="mono" placeholder='{"app":"web"}' />
              </Form.Item>
              <Space style={{ width: '100%' }} size={12}>
                <Form.Item label="minAvailable（整数或百分比）" name="minAvailable"><Input placeholder="例如 1 或 50%" /></Form.Item>
                <Form.Item label="maxUnavailable（整数或百分比）" name="maxUnavailable"><Input placeholder="例如 1 或 25%" /></Form.Item>
              </Space>
              <div className="muted" style={{ fontSize: 12 }}>minAvailable 与 maxUnavailable 只能填写一个；空值不会写入 Kubernetes。</div>
            </>
          )}
          {tab === 'limitrange' && (
            <Form.Item label="limits 规则（JSON 数组，完整对应 Kubernetes LimitRangeItem）" name="limitsText" rules={[{ required: true, message: '请输入 limits' }]}>
              <Input.TextArea rows={12} className="mono" />
            </Form.Item>
          )}
          {tab === 'resourcequota' && (
            <Form.Item label="hard 硬限制（JSON 对象）" name="hardText" rules={[{ required: true, message: '请输入 hard' }]}>
              <Input.TextArea rows={9} className="mono" placeholder='{"pods":"20","requests.cpu":"4"}' />
            </Form.Item>
          )}
        </Form>
      </Modal>
      <Drawer title={`${active.label} · ${detail?.namespace || ''}/${detail?.name || ''}`} open={Boolean(detail)} onClose={() => setDetail(null)} width={760}>
        {detail && <pre className="mono" style={{ margin: 0, fontSize: 12, whiteSpace: 'pre-wrap', maxHeight: 650, overflow: 'auto' }}>{JSON.stringify(detail.object || {}, null, 2)}</pre>}
      </Drawer>
    </>
  )
}
