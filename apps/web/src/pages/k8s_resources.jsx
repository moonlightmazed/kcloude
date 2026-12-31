import { useEffect, useMemo, useRef, useState } from 'react'
import { Alert, Button, Drawer, Input, Modal, Select, Space, Table, Tag, message } from 'antd'
import { ApiOutlined, CodeOutlined, DeleteOutlined, EditOutlined, ReloadOutlined, ThunderboltOutlined } from '@ant-design/icons'
import { PageHead, Panel } from '../components/ui.jsx'
import { request } from '../api/client'
import { useAppStore } from '../store/useAppStore'

const groupKey = (item) => `${item.group || 'core'}/${item.version}/${item.resource}`

function resourceLabel(item) {
  const prefix = item.group ? `${item.group}/` : ''
  return `${item.kind}  (${prefix}${item.version}/${item.resource})`
}

export function KubernetesResources() {
  const cluster = useAppStore((s) => s.clusterId)
  const [discovery, setDiscovery] = useState([])
  const [selectedKey, setSelectedKey] = useState('')
  const [namespace, setNamespace] = useState('')
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)
  const [keyword, setKeyword] = useState('')
  const [editorOpen, setEditorOpen] = useState(false)
  const [editorText, setEditorText] = useState('')
  const [editingRow, setEditingRow] = useState(null)
  const [diffOpen, setDiffOpen] = useState(false)
  const [diffData, setDiffData] = useState(null)
  const [eventsOpen, setEventsOpen] = useState(false)
  const [events, setEvents] = useState([])
  const socketRef = useRef(null)

  const selected = useMemo(() => discovery.find((item) => groupKey(item) === selectedKey), [discovery, selectedKey])

  const loadDiscovery = async () => {
    if (!cluster) return
    try {
      const res = await request('/k8s/discovery', { params: { cluster } })
      const items = res.data?.items || []
      setDiscovery(items)
      if (!selectedKey && items.length) {
        const preferred = items.find((item) => item.group === 'apps' && item.version === 'v1' && item.resource === 'deployments') || items.find((item) => item.resource === 'pods') || items[0]
        setSelectedKey(groupKey(preferred))
      }
    } catch (err) {
      message.error(err.message || '读取 Kubernetes Discovery 失败')
    }
  }

  const loadRows = async () => {
    if (!cluster || !selected) return
    setLoading(true)
    try {
      const params = { cluster }
      if (selected.namespaced && namespace) params.namespace = namespace
      const res = await request(`/k8s/resources/${selected.group || 'core'}/${selected.version}/${selected.resource}`, { params })
      const items = (res.data?.items || []).map((object) => {
        const metadata = object.metadata || {}
        return {
          _name: metadata.name || '',
          _namespace: metadata.namespace || '',
          _kind: object.kind || selected.kind,
          _created: metadata.creationTimestamp || '',
          _resourceVersion: metadata.resourceVersion || '',
          _object: object,
        }
      })
      setRows(items)
    } catch (err) {
      setRows([])
      message.error(err.message || '读取 Kubernetes 资源失败')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    loadDiscovery()
  }, [cluster])

  useEffect(() => {
    loadRows()
  }, [cluster, selectedKey, namespace])

  useEffect(() => {
    if (!cluster) return undefined
    let closed = false
    const connect = async () => {
      try {
        const res = await request('/k8s/events/ticket', { method: 'POST', params: { cluster } })
        if (closed) return
        const ticket = res.data || {}
        const ws = new WebSocket(ticket.wsUrl || `${window.location.protocol === 'https:' ? 'wss' : 'ws'}://${window.location.host}${ticket.wsPath}`)
        socketRef.current = ws
        ws.onmessage = (event) => {
          try {
            const payload = JSON.parse(event.data)
            if (payload.type === 'resource-changed') loadRows()
          } catch {
            // ignore malformed event
          }
        }
      } catch {
        // Ticket/WS is a best-effort realtime enhancement; manual refresh remains available.
      }
    }
    connect()
    return () => {
      closed = true
      if (socketRef.current) {
        try { socketRef.current.close() } catch { /* ignore */ }
        socketRef.current = null
      }
    }
  }, [cluster, selectedKey, namespace])

  const openCreate = () => {
    if (!selected) return
    const apiVersion = selected.group ? `${selected.group}/${selected.version}` : selected.version
    const template = {
      apiVersion,
      kind: selected.kind,
      metadata: { name: '', ...(selected.namespaced ? { namespace: namespace || 'default' } : {}) },
      spec: {},
    }
    setEditingRow(null)
    setEditorText(JSON.stringify(template, null, 2))
    setEditorOpen(true)
  }

  const openEdit = (row) => {
    setEditingRow(row)
    setEditorText(JSON.stringify(row._object, null, 2))
    setEditorOpen(true)
  }

  const diffObject = async () => {
    if (!cluster) return
    try {
      const res = await request('/k8s/resources/diff', { method: 'POST', body: { cluster, yaml: editorText } })
      const item = (res.data?.items || [])[0]
      setDiffData(item || { changes: [] })
      setDiffOpen(true)
    } catch (err) {
      message.error(err.message || 'Diff 失败')
    }
  }

  const applyObject = async () => {
    if (!cluster) return
    try {
      const res = await request('/k8s/resources/apply', { method: 'POST', body: { cluster, yaml: editorText } })
      message.success(`已应用 ${res.data?.applied ?? 1} 个资源`)
      setEditorOpen(false)
      await loadRows()
    } catch (err) {
      message.error(err.message || 'Apply 失败')
    }
  }

  const deleteRow = (row) => {
    if (!selected) return
    Modal.confirm({
      title: '删除 Kubernetes 资源',
      content: `确定删除 ${selected.kind} ${row._namespace ? `${row._namespace}/` : ''}${row._name} 吗？`,
      okText: '删除',
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          await request(`/k8s/resources/${selected.group || 'core'}/${selected.version}/${selected.resource}/${row._name}`, {
            method: 'DELETE',
            params: { cluster, ...(selected.namespaced ? { namespace: row._namespace || 'default' } : {}) },
          })
          message.success('资源已删除')
          await loadRows()
        } catch (err) {
          message.error(err.message || '删除失败')
          throw err
        }
      },
    })
  }

  const showEvents = async (row) => {
    try {
      const res = await request('/k8s/events', {
        params: { cluster, kind: selected?.kind, name: row._name, ...(row._namespace ? { namespace: row._namespace } : {}) },
      })
      setEvents(res.data?.items || [])
      setEventsOpen(true)
    } catch (err) {
      message.error(err.message || '读取事件失败')
    }
  }

  const filteredRows = rows.filter((row) => {
    const kw = keyword.trim().toLowerCase()
    return !kw || row._name.toLowerCase().includes(kw) || row._namespace.toLowerCase().includes(kw)
  })

  const columns = [
    {
      title: '名称', dataIndex: '_name', sorter: (a, b) => a._name.localeCompare(b._name),
      render: (v, r) => <div><div style={{ fontWeight: 600 }}>{v}</div><div className="muted mono" style={{ fontSize: 11.5 }}>{r._resourceVersion ? `rv ${r._resourceVersion}` : ''}</div></div>,
    },
    { title: 'Namespace', dataIndex: '_namespace', render: (v) => v || <span className="muted">集群级</span> },
    { title: '类型', dataIndex: '_kind', render: (v) => <span className="tag-soft">{v}</span> },
    { title: '创建时间', dataIndex: '_created', render: (v) => <span className="muted">{v || '-'}</span> },
    {
      title: '操作', key: 'op', width: 260, fixed: 'right',
      render: (_, r) => (
        <Space size={4}>
          <Button type="link" size="small" icon={<EditOutlined />} onClick={() => openEdit(r)}>编辑</Button>
          <Button type="link" size="small" onClick={() => showEvents(r)}>事件</Button>
          <Button type="link" size="small" danger icon={<DeleteOutlined />} onClick={() => deleteRow(r)}>删除</Button>
        </Space>
      ),
    },
  ]

  const options = discovery.map((item) => ({
    value: groupKey(item),
    label: resourceLabel(item),
  }))

  return (
    <>
      <PageHead
        title="Kubernetes 资源"
        desc="基于集群真实 Discovery 和 OpenAPI 动态浏览核心资源与 CRD；支持完整 JSON/YAML 编辑、server-side dry-run、Diff、Apply、事件和实时刷新。"
        extra={<Button icon={<ReloadOutlined />} onClick={() => { loadDiscovery(); loadRows() }}>刷新</Button>}
      />
      <Alert
        type="info"
        showIcon
        message="所有写入均以当前用户身份执行 Kubernetes impersonation；系统命名空间、提权资源和下游 RBAC 会在服务端强制校验。"
        style={{ marginBottom: 12 }}
      />
      <Panel
        title="资源浏览"
        icon={<ApiOutlined />}
        extra={<Button type="primary" icon={<CodeOutlined />} onClick={openCreate}>新建 / Apply YAML</Button>}
      >
        <div className="toolbar" style={{ marginBottom: 12 }}>
          <Select
            showSearch
            optionFilterProp="label"
            value={selectedKey || undefined}
            onChange={setSelectedKey}
            options={options}
            placeholder="选择 Kubernetes 资源类型"
            style={{ width: 420 }}
          />
          <Input
            value={namespace}
            onChange={(e) => setNamespace(e.target.value)}
            placeholder={selected?.namespaced ? 'Namespace（留空表示全部）' : '集群级资源无需 Namespace'}
            disabled={!selected?.namespaced}
            style={{ width: 260 }}
          />
          <Input
            value={keyword}
            onChange={(e) => setKeyword(e.target.value)}
            placeholder="搜索名称 / Namespace"
            style={{ width: 240 }}
          />
        </div>
        <Table
          rowKey={(r) => `${r._namespace}/${r._name}/${r._resourceVersion}`}
          columns={columns}
          dataSource={filteredRows}
          loading={loading}
          size="middle"
          scroll={{ x: 'max-content' }}
          pagination={{ pageSize: 20, showSizeChanger: true }}
        />
      </Panel>

      <Modal
        title={editingRow ? `编辑 ${selected?.kind || ''} · ${editingRow._name}` : `新建 / Apply ${selected?.kind || 'YAML'}`}
        open={editorOpen}
        onCancel={() => setEditorOpen(false)}
        width={900}
        footer={[
          <Button key="diff" icon={<ThunderboltOutlined />} onClick={diffObject}>Dry-run / Diff</Button>,
          <Button key="cancel" onClick={() => setEditorOpen(false)}>取消</Button>,
          <Button key="apply" type="primary" onClick={applyObject}>Apply</Button>,
        ]}
      >
        {selected?.kind === 'Secret' && (
          <Alert type="warning" showIcon message="Secret 数据已脱敏" description="列表/详情返回的 data 值为 ***。更新 Secret 时请填写真实的新值；留空或照填 *** 会覆盖原值。" style={{ marginBottom: 10 }} />
        )}
        <Input.TextArea
          className="mono"
          value={editorText}
          onChange={(e) => setEditorText(e.target.value)}
          rows={22}
          style={{ fontSize: 12 }}
        />
      </Modal>

      <Modal title="Dry-run / Diff" open={diffOpen} onCancel={() => setDiffOpen(false)} footer={<Button onClick={() => setDiffOpen(false)}>关闭</Button>} width={820}>
        {diffData?.changes?.length ? (
          <Table
            rowKey={(r) => r.path}
            pagination={false}
            size="small"
            dataSource={diffData.changes}
            columns={[
              { title: '字段', dataIndex: 'path', render: (v) => <span className="mono">{v}</span> },
              { title: '当前值', dataIndex: 'before', render: (v) => <span className="mono" style={{ fontSize: 12 }}>{JSON.stringify(v)}</span> },
              { title: '目标值', dataIndex: 'after', render: (v) => <span className="mono" style={{ fontSize: 12 }}>{JSON.stringify(v)}</span> },
            ]}
          />
        ) : <Alert type="success" showIcon message="没有字段差异" />}
      </Modal>

      <Drawer title={`事件 · ${selected?.kind || ''}`} open={eventsOpen} onClose={() => setEventsOpen(false)} width={760}>
        <Table
          rowKey={(r) => `${r.namespace}/${r.name}/${r.lastTimestamp}`}
          dataSource={events}
          pagination={false}
          size="small"
          columns={[
            { title: '类型', dataIndex: 'type', render: (v) => <Tag bordered={false} color={v === 'Warning' ? 'warning' : 'success'}>{v}</Tag> },
            { title: '原因', dataIndex: 'reason' },
            { title: '消息', dataIndex: 'message' },
            { title: '时间', dataIndex: 'lastTimestamp' },
          ]}
        />
      </Drawer>
    </>
  )
}
