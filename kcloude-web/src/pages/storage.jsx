import { useEffect, useState } from 'react'
import { Button, message, Modal, Input } from 'antd'
import { HddOutlined, DatabaseOutlined, CameraOutlined } from '@ant-design/icons'
import { DataTablePage, PageHead, StatusTag, RowActions, ServerTable, doAction } from '../components/ui.jsx'
import { createResource, fetchAll, resourceFetcher } from '../api/client'

const fetchVolumes = resourceFetcher('storage', 'volumes')
const fetchClasses = resourceFetcher('storage', 'classes')

export function PersistentVolumes() {
  const [expandRow, setExpandRow] = useState(null)
  const [capacity, setCapacity] = useState('')
  const [submitting, setSubmitting] = useState(false)

  const submitExpand = async () => {
    if (!capacity.trim()) {
      message.warning('请输入目标容量')
      return
    }
    setSubmitting(true)
    const ok = await doAction('storage', 'volumes', expandRow, 'expand', { capacity: capacity.trim() }, '卷扩容成功')
    setSubmitting(false)
    if (ok) setExpandRow(null)
  }

  const columns = [
    { title: 'PVC 名称', dataIndex: 'name', render: (v, r) => <div><div style={{ fontWeight: 600 }}>{v}</div><div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.cluster}</div></div> },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '容量', dataIndex: 'capacity' },
    { title: '访问模式', dataIndex: 'accessMode', render: (v) => <span className="tag-soft">{v}</span> },
    { title: 'StorageClass', dataIndex: 'storageClass', render: (v) => <span className="mono">{v}</span> },
    { title: '绑定的 PV', dataIndex: 'claim', render: (v) => <span className="mono" style={{ fontSize: 12 }}>{v}</span> },
    { title: '创建时间', dataIndex: 'created', render: (v) => <span className="muted">{v}</span> },
    { title: '操作', key: 'op', fixed: 'right', render: (_, r) => <div style={{ display: 'flex' }}><Button type="link" size="small" onClick={() => { setExpandRow(r); setCapacity(r.capacity || '') }}>扩容</Button><RowActions items={['查看 YAML', '创建快照', '删除']} resource={{ module: 'storage', resource: 'volumes', row: r }} /></div> },
  ]
  return (
    <>
      <DataTablePage
      title="存储卷"
      desc="管理持久卷声明（PVC）与持久卷（PV），支持动态供给、卷扩容与快照。"
      fetchData={fetchVolumes}
      module="storage"
      resource="volumes"
      columns={columns}
      searchPlaceholder="搜索 PVC / PV"
      filters={[{ key: 'status', label: '状态' }, { key: 'storageClass', label: 'StorageClass' }, { key: 'cluster', label: '集群' }]}
      createText="创建 PVC"
      createFields={[
        { name: 'name', label: 'PVC 名称', required: true },
        { name: 'namespace', label: '命名空间', required: true, initialValue: 'default' },
        { name: 'cluster', label: '集群', required: true, initialValue: 'prod-sh' },
        { name: 'status', label: '状态', type: 'select', options: ['Pending', 'Bound'], initialValue: 'Pending' },
        { name: 'capacity', label: '容量', initialValue: '10 Gi' },
        { name: 'accessMode', label: '访问模式', type: 'select', options: ['ReadWriteOnce', 'ReadWriteMany', 'ReadOnlyMany'], initialValue: 'ReadWriteOnce' },
        { name: 'storageClass', label: 'StorageClass', initialValue: 'ceph-rbd-ssd' },
        { name: 'claim', label: '绑定的 PV', initialValue: '-' },
        { name: 'created', label: '创建时间', placeholder: '2026-12-17 12:00:00' },
      ]}
      />
      <Modal
        title={`卷扩容 · ${expandRow?.name || ''}`}
        open={Boolean(expandRow)}
        onCancel={() => setExpandRow(null)}
        onOk={submitExpand}
        confirmLoading={submitting}
        okText="扩容"
        cancelText="取消"
        destroyOnClose
      >
        <div style={{ margin: '12px 0 4px' }}>目标容量</div>
        <Input value={capacity} onChange={(e) => setCapacity(e.target.value)} placeholder="例如 50 Gi" />
      </Modal>
    </>
  )
}

export function StorageClasses() {
  const columns = [
    { title: '名称', dataIndex: 'name', render: (v, r) => <div style={{ fontWeight: 600 }}>{v} {r.isDefault && <span className="tag-soft" style={{ marginLeft: 6 }}>默认</span>}</div> },
    { title: '供应器', dataIndex: 'provisioner', render: (v) => <span className="mono">{v}</span> },
    { title: '回收策略', dataIndex: 'reclaimPolicy', render: (v) => <span className="tag-soft">{v}</span> },
    { title: '绑定模式', dataIndex: 'bindingMode' },
    { title: '允许扩容', dataIndex: 'allowExpansion', render: (v) => (v ? '是' : '否') },
    { title: '已绑定卷', dataIndex: 'volumes' },
    { title: '操作', key: 'op', render: (_, r) => <RowActions items={['查看 YAML', '设为默认', '编辑', '删除']} resource={{ module: 'storage', resource: 'classes', row: r }} /> },
  ]
  return (
    <DataTablePage
      title="StorageClass"
      desc="定义存储供应器、回收策略与绑定模式，为 PVC 提供动态存储。"
      fetchData={fetchClasses}
      module="storage"
      resource="classes"
      columns={columns}
      searchPlaceholder="搜索名称 / 供应器"
      createText="创建 StorageClass"
      createFields={[
        { name: 'name', label: '名称', required: true },
        { name: 'provisioner', label: '供应器', required: true, initialValue: 'rbd.csi.ceph.com' },
        { name: 'reclaimPolicy', label: '回收策略', type: 'select', options: ['Delete', 'Retain'], initialValue: 'Delete' },
        { name: 'bindingMode', label: '绑定模式', type: 'select', options: ['Immediate', 'WaitForFirstConsumer'], initialValue: 'Immediate' },
        { name: 'allowExpansion', label: '允许扩容', type: 'select', options: [true, false], initialValue: true },
        { name: 'isDefault', label: '设为默认', type: 'select', options: [false, true], initialValue: false },
        { name: 'volumes', label: '已绑定卷', type: 'number', initialValue: 0 },
      ]}
    />
  )
}

export function Snapshots() {
  const [snaps, setSnaps] = useState([])

  useEffect(() => {
    let alive = true
    const load = () => {
      fetchAll('storage', 'snapshots')
        .then((rows) => { if (alive) setSnaps(rows) })
        .catch(() => {})
    }
    load()
    window.addEventListener('kcloudde:data-changed', load)
    return () => { alive = false; window.removeEventListener('kcloudde:data-changed', load) }
  }, [])

  const totalSize = snaps.reduce((acc, r) => acc + (parseFloat(r.size) || 0), 0)
  const latest = [...snaps].sort((a, b) => String(b.created || '').localeCompare(String(a.created || '')))[0]

  const createSnapshot = async () => {
    const now = new Date().toLocaleString('sv-SE')
    try {
      await createResource('storage', 'snapshots', {
        name: `snap-${Date.now()}`,
        namespace: 'default',
        cluster: 'prod-sh',
        source: '-',
        size: '0 GiB',
        status: 'Ready',
        created: now,
        expires: '-',
      })
      message.success('快照已创建')
    } catch (err) {
      message.error(err.message || '创建快照失败')
    }
  }

  const columns = [
    { title: '快照名称', dataIndex: 'name', render: (v, r) => <div><div style={{ fontWeight: 600 }}>{v}</div><div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.cluster}</div></div> },
    { title: '来源卷', dataIndex: 'source', render: (v) => <span className="mono">{v}</span> },
    { title: '大小', dataIndex: 'size' },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '创建时间', dataIndex: 'created', render: (v) => <span className="muted">{v}</span> },
    { title: '到期时间', dataIndex: 'expires' },
    { title: '操作', key: 'op', render: (_, r) => <div style={{ display: 'flex' }}><Button type="link" size="small" onClick={() => doAction('storage', 'snapshots', r, 'restore', undefined, '已创建恢复任务')}>恢复</Button><RowActions items={['查看详情', '删除']} resource={{ module: 'storage', resource: 'snapshots', row: r }} /></div> },
  ]
  return (
    <>
      <PageHead title="卷快照" desc="为存储卷创建快照，支持从快照恢复数据和设置定期快照策略。" extra={<Button type="primary" icon={<CameraOutlined />} onClick={createSnapshot}>创建快照</Button>} />
      <div className="grid stat-grid" style={{ gridTemplateColumns: 'repeat(3, minmax(0, 1fr))', marginBottom: 14 }}>
        <Mini label="快照总数" value={String(snaps.length)} foot="来自存储模块" icon={<CameraOutlined />} />
        <Mini label="快照占用" value={`${totalSize.toFixed(1)} GiB`} foot="合计各快照大小" icon={<HddOutlined />} />
        <Mini label="最近快照" value={latest ? latest.name : '-'} foot={latest ? `${latest.created} · ${latest.size}` : '暂无快照'} icon={<DatabaseOutlined />} />
      </div>
      <div className="panel table-panel">
        <ServerTable module="storage" resource="snapshots" columns={columns} pageSize={8} />
      </div>
    </>
  )
}

function Mini({ label, value, foot, icon }) {
  return (
    <section className="panel mini-card">
      <div className="label">{icon} {label}</div>
      <div className="value">{value}</div>
      <div className="foot">{foot}</div>
    </section>
  )
}
