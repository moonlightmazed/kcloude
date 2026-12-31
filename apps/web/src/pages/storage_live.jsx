import { useCallback, useEffect, useMemo, useState } from 'react'
import { Alert, Button, Drawer, Form, Input, Modal, Space, Table, Tag, message } from 'antd'
import { CameraOutlined, DatabaseOutlined, DeleteOutlined, EditOutlined, EyeOutlined, PlusOutlined, ReloadOutlined } from '@ant-design/icons'
import { PageHead, Panel, StatusTag } from '../components/ui.jsx'
import { createResource, removeLiveResource, request, updateLiveResource, watchClusterEvents } from '../api/client'
import { useAppStore } from '../store/useAppStore'

function useLiveRows(module, resource, eventResources) {
  const cluster = useAppStore((s) => s.clusterId)
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const watchedResources = eventResources.join(',')

  const load = useCallback(async () => {
    if (!cluster) {
      setRows([])
      return
    }
    setLoading(true)
    setError('')
    try {
      const res = await request(`/${module}/${resource}`, { params: { cluster } })
      setRows(res.data || [])
    } catch (err) {
      setRows([])
      setError(err.message || `读取 ${resource} 失败`)
    } finally {
      setLoading(false)
    }
  }, [cluster, module, resource])

  useEffect(() => {
    load()
    const onChanged = () => load()
    window.addEventListener('kcloudde:data-changed', onChanged)
    const unwatch = watchClusterEvents(cluster, (event) => {
      if (!event.resource || watchedResources.split(',').includes(event.resource) || event.resource === 'sync') load()
    })
    return () => {
      window.removeEventListener('kcloudde:data-changed', onChanged)
      unwatch()
    }
  }, [cluster, load, watchedResources])

  return { cluster, rows, loading, error, load }
}

export function PersistentVolumeInventory() {
  const { rows, loading, error, load } = useLiveRows('storage', 'persistent-volumes', ['persistentvolumes', 'persistentvolumeclaims'])
  const [detail, setDetail] = useState(null)
  const [keyword, setKeyword] = useState('')

  const removeRow = (row) => {
    Modal.confirm({
      title: '删除 PersistentVolume',
      content: `确定删除集群级 PersistentVolume ${row.name} 吗？回收策略为 ${row.reclaimPolicy || '-'}，删除后底层存储是否保留取决于该策略。`,
      okText: '删除',
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          await removeLiveResource('storage', 'persistent-volumes', row)
          message.success('PersistentVolume 已删除')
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
    return rows.filter((row) => [row.name, row.claim, row.storageClass, row.volumeSource]
      .some((value) => String(value || '').toLowerCase().includes(kw)))
  }, [rows, keyword])

  const columns = [
    {
      title: 'PV 名称', dataIndex: 'name',
      render: (value, row) => <div><div style={{ fontWeight: 600 }}>{value}</div><div className="muted mono" style={{ fontSize: 12 }}>{row.volumeSource || '-'}</div></div>,
    },
    { title: '状态', dataIndex: 'status', render: (value) => <StatusTag value={value} /> },
    { title: '容量', dataIndex: 'capacity', render: (value) => value || '-' },
    { title: '访问模式', dataIndex: 'accessModes', render: (value) => value ? <span className="tag-soft">{value}</span> : '-' },
    { title: '绑定 PVC', dataIndex: 'claim', render: (value) => value && value !== '未绑定' ? <span className="mono">{value}</span> : <span className="muted">未绑定</span> },
    { title: 'StorageClass', dataIndex: 'storageClass', render: (value) => <span className="mono">{value || '-'}</span> },
    { title: '回收策略', dataIndex: 'reclaimPolicy', render: (value) => <Tag bordered={false}>{value || '-'}</Tag> },
    { title: '创建时间', dataIndex: 'created', render: (value) => <span className="muted">{value || '-'}</span> },
    {
      title: '操作', key: 'op', fixed: 'right', width: 180,
      render: (_, row) => (
        <Space size={2}>
          <Button type="link" size="small" icon={<EyeOutlined />} onClick={() => setDetail(row)}>查看对象</Button>
          <Button type="link" size="small" danger icon={<DeleteOutlined />} onClick={() => removeRow(row)}>删除</Button>
        </Space>
      ),
    },
  ]

  return (
    <>
      <PageHead
        title="持久卷（PV）"
        desc="集群级持久卷清单，展示真实容量、访问模式、绑定 PVC、StorageClass、回收策略与底层卷来源。PV 通常由 StorageClass 动态供给或由管理员预置。"
        extra={<Button icon={<ReloadOutlined />} onClick={load}>刷新</Button>}
      />
      {error && <Alert type="error" showIcon message="读取 PersistentVolume 失败" description={error} style={{ marginBottom: 12 }} />}
      <Panel
        title="集群持久卷"
        icon={<DatabaseOutlined />}
        extra={<Input allowClear value={keyword} onChange={(event) => setKeyword(event.target.value)} placeholder="搜索 PV / PVC / StorageClass" style={{ width: 280 }} />}
      >
        <Table
          rowKey={(row) => row.name}
          columns={columns}
          dataSource={filtered}
          loading={loading}
          size="middle"
          scroll={{ x: 'max-content' }}
          pagination={{ pageSize: 20, showSizeChanger: true }}
        />
      </Panel>
      <Drawer title={`PersistentVolume · ${detail?.name || ''}`} open={Boolean(detail)} onClose={() => setDetail(null)} width={760}>
        {detail && <pre className="mono" style={{ margin: 0, fontSize: 12, whiteSpace: 'pre-wrap', maxHeight: 650, overflow: 'auto' }}>{JSON.stringify(detail.object || {}, null, 2)}</pre>}
      </Drawer>
    </>
  )
}

const snapshotClassObject = ({ name, driver, deletionPolicy, parameters }) => ({
  apiVersion: 'snapshot.storage.k8s.io/v1',
  kind: 'VolumeSnapshotClass',
  metadata: { name: name.trim() },
  driver: driver.trim(),
  deletionPolicy,
  ...(parameters && Object.keys(parameters).length ? { parameters } : {}),
})

export function SnapshotClasses() {
  const { cluster, rows, loading, error, load } = useLiveRows('storage', 'snapshot-classes', ['volumesnapshotclasses'])
  const [open, setOpen] = useState(false)
  const [editing, setEditing] = useState(null)
  const [saving, setSaving] = useState(false)
  const [detail, setDetail] = useState(null)
  const [keyword, setKeyword] = useState('')
  const [form] = Form.useForm()

  const openCreate = () => {
    setEditing(null)
    form.resetFields()
    form.setFieldsValue({ deletionPolicy: 'Delete', parameters: '{}' })
    setOpen(true)
  }

  const openEdit = (row) => {
    setEditing(row)
    form.setFieldsValue({
      name: row.name,
      driver: row.driver || '',
      deletionPolicy: row.deletionPolicy || 'Delete',
      parameters: JSON.stringify(row.parameters || {}, null, 2),
    })
    setOpen(true)
  }

  const submit = async () => {
    let values
    try { values = await form.validateFields() } catch { return }
    let parameters
    try {
      parameters = JSON.parse(values.parameters || '{}')
      if (!parameters || typeof parameters !== 'object' || Array.isArray(parameters)) throw new Error('must be object')
    } catch {
      message.error('parameters 必须是 JSON 对象')
      return
    }
    const object = snapshotClassObject({ ...values, parameters })
    setSaving(true)
    try {
      if (editing) {
        await updateLiveResource('storage', 'snapshot-classes', editing, { object })
        message.success('VolumeSnapshotClass 已更新')
      } else {
        await createResource('storage', 'snapshot-classes', { cluster, object })
        message.success('VolumeSnapshotClass 已创建')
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
      title: '删除 VolumeSnapshotClass',
      content: `确定删除 ${row.name} 吗？已有 VolumeSnapshot 不会自动迁移到其他快照类。`,
      okText: '删除',
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          await removeLiveResource('storage', 'snapshot-classes', row)
          message.success('VolumeSnapshotClass 已删除')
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
    return rows.filter((row) => [row.name, row.driver, row.deletionPolicy]
      .some((value) => String(value || '').toLowerCase().includes(kw)))
  }, [rows, keyword])

  const columns = [
    { title: '名称', dataIndex: 'name', render: (value) => <b>{value}</b> },
    { title: 'CSI Driver', dataIndex: 'driver', render: (value) => <span className="mono">{value || '-'}</span> },
    { title: '删除策略', dataIndex: 'deletionPolicy', render: (value) => <Tag bordered={false} color={value === 'Retain' ? 'gold' : 'default'}>{value || '-'}</Tag> },
    { title: '参数', dataIndex: 'parameters', render: (value) => <span className="mono" style={{ fontSize: 12 }}>{value && Object.keys(value).length ? JSON.stringify(value) : '-'}</span> },
    { title: '创建时间', dataIndex: 'created', render: (value) => <span className="muted">{value || '-'}</span> },
    {
      title: '操作', key: 'op', fixed: 'right', width: 230,
      render: (_, row) => (
        <Space size={2}>
          <Button type="link" size="small" icon={<EyeOutlined />} onClick={() => setDetail(row)}>查看</Button>
          <Button type="link" size="small" icon={<EditOutlined />} onClick={() => openEdit(row)}>编辑</Button>
          <Button type="link" size="small" danger icon={<DeleteOutlined />} onClick={() => removeRow(row)}>删除</Button>
        </Space>
      ),
    },
  ]

  return (
    <>
      <PageHead
        title="VolumeSnapshotClass"
        desc="管理 snapshot.storage.k8s.io/v1 快照类。只有集群安装 VolumeSnapshot CRD 与 CSI 快照控制器后才能真实创建和删除快照。"
        extra={<Space><Button icon={<ReloadOutlined />} onClick={load}>刷新</Button><Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>创建快照类</Button></Space>}
      />
      {error && <Alert type="warning" showIcon message="读取 VolumeSnapshotClass 失败" description={`${error}（若当前集群未安装 snapshot-controller/CRD，这是预期状态，不会用 MySQL 伪造结果。）`} style={{ marginBottom: 12 }} />}
      <Panel title="快照类" icon={<CameraOutlined />} extra={<Input allowClear value={keyword} onChange={(event) => setKeyword(event.target.value)} placeholder="搜索名称 / Driver" style={{ width: 240 }} />}>
        <Table rowKey={(row) => row.name} columns={columns} dataSource={filtered} loading={loading} size="middle" scroll={{ x: 'max-content' }} pagination={{ pageSize: 20 }} />
      </Panel>

      <Modal title={editing ? '编辑 VolumeSnapshotClass' : '创建 VolumeSnapshotClass'} open={open} onCancel={() => setOpen(false)} onOk={submit} confirmLoading={saving} okText={editing ? '保存' : '创建'} cancelText="取消" width={620} destroyOnClose>
        <Form form={form} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input disabled={Boolean(editing)} /></Form.Item>
          <Form.Item label="CSI Driver" name="driver" rules={[{ required: true, message: '请输入 CSI Driver' }]}><Input placeholder="例如 hostpath.csi.k8s.io" /></Form.Item>
          <Form.Item label="删除策略" name="deletionPolicy" rules={[{ required: true }]}><Input placeholder="Delete 或 Retain" /></Form.Item>
          <Form.Item label="参数（JSON 对象）" name="parameters"><Input.TextArea rows={6} className="mono" placeholder='{"snapshotter":"hostpath.csi.k8s.io"}' /></Form.Item>
        </Form>
      </Modal>
      <Drawer title={`VolumeSnapshotClass · ${detail?.name || ''}`} open={Boolean(detail)} onClose={() => setDetail(null)} width={720}>
        {detail && <pre className="mono" style={{ margin: 0, fontSize: 12, whiteSpace: 'pre-wrap' }}>{JSON.stringify(detail.object || {}, null, 2)}</pre>}
      </Drawer>
    </>
  )
}
