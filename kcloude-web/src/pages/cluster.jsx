import { useState } from 'react'
import { Button, message, Modal, Form, Input, InputNumber, Select } from 'antd'
import { useNavigate } from 'react-router-dom'
import { PlusOutlined, CloudDownloadOutlined, SafetyCertificateOutlined, DatabaseOutlined, ArrowUpOutlined } from '@ant-design/icons'
import { DataTablePage, PageHead, Panel, StatusTag, UsageBar, RowActions, ServerTable, showActionOutput } from '../components/ui.jsx'
import { resourceFetcher, createResource, postJson } from '../api/client'
import { useAppStore } from '../store/useAppStore'

const nowStr = () => new Date().toLocaleString('sv-SE')

function CreateRecordModal({ open, title, fields, onCancel, onSubmit, submitting }) {
  const [form] = Form.useForm()
  const submit = async () => {
    let values
    try {
      values = await form.validateFields()
    } catch {
      return
    }
    await onSubmit(values)
    form.resetFields()
  }
  return (
    <Modal title={title} open={open} onCancel={onCancel} onOk={submit} confirmLoading={submitting} okText="创建" cancelText="取消" destroyOnClose>
      <Form form={form} layout="vertical" style={{ marginTop: 12, maxHeight: 480, overflow: 'auto', paddingRight: 6 }}>
        {fields.map((f) => (
          <Form.Item key={f.name} label={f.label} name={f.name} initialValue={f.initialValue} rules={f.required ? [{ required: true, message: `请输入${f.label}` }] : undefined}>
            {f.type === 'select' ? (
              <Select options={(f.options || []).map((o) => ({ label: String(o), value: o }))} />
            ) : f.type === 'number' ? (
              <InputNumber style={{ width: '100%' }} />
            ) : f.type === 'textarea' ? (
              <Input.TextArea rows={4} placeholder={f.placeholder} />
            ) : (
              <Input placeholder={f.placeholder} />
            )}
          </Form.Item>
        ))}
      </Form>
    </Modal>
  )
}

const fetchClusters = resourceFetcher('cluster', 'clusters')
const fetchNodes = resourceFetcher('cluster', 'nodes')

export function Clusters() {
  const navigate = useNavigate()
  const [importOpen, setImportOpen] = useState(false)
  const [submitting, setSubmitting] = useState(false)

  const submitImport = async (values) => {
    setSubmitting(true)
    try {
      const res = await postJson('/cluster/import-kubeconfig', {
        name: values.name,
        env: values.env,
        provider: values.provider,
        region: values.region,
        kubeconfig: values.kubeconfig || '',
      })
      message.success(`集群已接入，同步 ${res.importedNodes ?? 0} 个节点`)
      setImportOpen(false)
    } catch (err) {
      message.error(err.message || '接入失败')
    } finally {
      setSubmitting(false)
    }
  }

  const columns = [
    {
      title: '集群',
      dataIndex: 'name',
      sorter: true,
      render: (v, r) => (
        <div>
          <div style={{ fontWeight: 600 }}>{v}</div>
          <div className="muted" style={{ fontSize: 12 }}>{r.id}</div>
        </div>
      ),
    },
    { title: '环境', dataIndex: 'env', render: (v) => <span className="tag-soft">{v}</span> },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '版本', dataIndex: 'version', render: (v) => <span className="mono">{v}</span> },
    { title: '来源', dataIndex: 'provider' },
    { title: '地域', dataIndex: 'region' },
    { title: '节点', dataIndex: 'nodes', sorter: true, render: (v, r) => <span>{r.readyNodes} / {v}</span> },
    { title: 'CPU 使用率', dataIndex: 'cpu', sorter: true, render: (v) => <UsageBar percent={v} /> },
    { title: '内存使用率', dataIndex: 'mem', sorter: true, render: (v) => <UsageBar percent={v} /> },
    { title: '最近同步', dataIndex: 'updatedAt', render: (v) => <span className="muted">{v}</span> },
    { title: '操作', key: 'op', fixed: 'right', render: (_, r) => <RowActions items={['查看 YAML', '节点管理', '删除']} resource={{ module: 'cluster', resource: 'clusters', row: r }} onAction={(label) => { if (label === '节点管理') { navigate('/nodes'); return true } return false }} /> },
  ]
  return (
    <>
    <DataTablePage
      title="集群管理"
      desc="纳管、创建与维护多个 Kubernetes 集群，查看每个集群的健康状态与资源使用。"
      fetchData={fetchClusters}
      module="cluster"
      resource="clusters"
      columns={columns}
      searchPlaceholder="搜索集群名 / 地域 / 环境"
      filters={[{ key: 'status', label: '状态' }, { key: 'env', label: '环境' }]}
      extra={<Button icon={<CloudDownloadOutlined />} onClick={() => setImportOpen(true)}>接入已有集群</Button>}
    />
      <CreateRecordModal
        open={importOpen}
        title="接入已有集群"
        onCancel={() => setImportOpen(false)}
        onSubmit={submitImport}
        submitting={submitting}
        fields={[
          { name: 'name', label: '集群名称', required: true, placeholder: '留空使用 kubeconfig 当前上下文名称' },
          { name: 'env', label: '环境', type: 'select', options: ['生产', '预发', '开发', '测试'], initialValue: '开发' },
          { name: 'provider', label: '来源', initialValue: '本地 kubeconfig' },
          { name: 'region', label: '地域', initialValue: '本地' },
          { name: 'kubeconfig', label: 'kubeconfig', type: 'textarea', placeholder: '留空读取本地 ~/.kube/config，或粘贴 kubeconfig 内容' },
        ]}
      />
    </>
  )
}

export function Nodes() {
  const columns = [
    {
      title: '节点',
      dataIndex: 'name',
      sorter: true,
      render: (v, r) => (
        <div>
          <div style={{ fontWeight: 600 }}>{v}</div>
          <div className="muted mono" style={{ fontSize: 12 }}>{r.ip}</div>
        </div>
      ),
    },
    { title: '集群', dataIndex: 'cluster' },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '角色', dataIndex: 'roles', render: (v) => <span className="tag-soft">{v}</span> },
    { title: '操作系统', dataIndex: 'os' },
    { title: 'kubelet', dataIndex: 'kubelet', render: (v) => <span className="mono">{v}</span> },
    { title: 'CPU', dataIndex: 'cpu', sorter: true, render: (v) => <UsageBar percent={v} /> },
    { title: '内存', dataIndex: 'mem', sorter: true, render: (v) => <UsageBar percent={v} /> },
    { title: 'Pod', dataIndex: 'pods', sorter: true, render: (v, r) => <span>{v} / {r.podsMax}</span> },
    { title: '运行时长', dataIndex: 'uptime' },
    { title: '污点', dataIndex: 'taints', render: (v) => (v === '无' ? <span className="muted">无</span> : <span className="tag-soft" style={{ background: '#fdf5e6', borderColor: '#f5e2bd', color: '#946200' }}>{v}</span>) },
    { title: '操作', key: 'op', fixed: 'right', render: (_, r) => (
      <RowActions items={[r.status === 'Ready' ? '隔离调度 (cordon)' : '恢复调度 (uncordon)', '驱逐节点 (drain)', '查看 YAML', '删除']} resource={{ module: 'cluster', resource: 'nodes', row: r }} actionMap={{ '隔离调度 (cordon)': 'cordon', '恢复调度 (uncordon)': 'uncordon', '驱逐节点 (drain)': 'drain' }} />
    ) },
  ]
  return (
    <>
    <DataTablePage
      title="节点管理"
        desc="查看节点健康、标签、污点与资源使用，执行隔离、恢复调度和驱逐。"
      fetchData={fetchNodes}
      module="cluster"
      resource="nodes"
      columns={columns}
      searchPlaceholder="搜索节点名 / IP / 集群"
      filters={[{ key: 'cluster', label: '集群' }, { key: 'status', label: '状态' }, { key: 'roles', label: '角色' }]}
    />
    </>
  )
}

export function ClusterOps() {
  const clusterId = useAppStore((s) => s.clusterId)
  const [opsStats, setOpsStats] = useState({ upgrade: null, etcd: null, cert: null, backupCount: 0, backupOk: 0, backupFail: 0 })

  const computeStats = (rows) => {
    const latest = (keyword) => rows
      .filter((r) => String(r.type || '').includes(keyword))
      .sort((a, b) => String(b.startedAt || '').localeCompare(String(a.startedAt || '')))[0] || null
    const backups = rows.filter((r) => /备份|恢复/.test(String(r.type || '')))
    setOpsStats({
      upgrade: latest('版本升级'),
      etcd: latest('etcd'),
      cert: latest('证书'),
      backupCount: backups.length,
      backupOk: backups.filter((r) => r.status === '成功').length,
      backupFail: backups.filter((r) => r.status === '失败').length,
    })
  }

  const backupNow = async () => {
    const now = nowStr()
    try {
      await createResource('cluster', 'ops', {
        type: '集群运维记录',
        target: clusterId,
        from: '-',
        to: `snapshot-${now.slice(0, 10).replace(/-/g, '')}`,
        status: '已记录',
        operator: useAppStore.getState().user?.username || '-',
        startedAt: now,
        duration: '1 秒',
      })
      message.success('运维任务已记录')
    } catch (err) {
      message.error(err.message || '创建快照失败')
    }
  }

  const items = [
    { icon: <ArrowUpOutlined />, label: '最近运维任务', value: opsStats.upgrade?.to || '-', foot: opsStats.upgrade ? `最近任务 ${opsStats.upgrade.target} · ${opsStats.upgrade.startedAt}` : '暂无运维记录' },
    { icon: <DatabaseOutlined />, label: '最近备份任务', value: opsStats.etcd?.to || '-', foot: opsStats.etcd ? `${opsStats.etcd.startedAt} · ${opsStats.etcd.status}` : '暂无备份任务记录' },
    { icon: <SafetyCertificateOutlined />, label: '最近巡检任务', value: opsStats.cert?.to || '-', foot: opsStats.cert ? `最近任务 ${opsStats.cert.target} · ${opsStats.cert.startedAt}` : '暂无巡检任务记录' },
    { icon: <CloudDownloadOutlined />, label: '备份恢复', value: `${opsStats.backupCount} 次`, foot: `成功 ${opsStats.backupOk} · 失败 ${opsStats.backupFail}` },
  ]
  const columns = [
    { title: '任务编号', dataIndex: 'id', render: (v) => <span className="mono">{v}</span> },
    { title: '类型', dataIndex: 'type', render: (v) => <span className="tag-soft">{v}</span> },
    { title: '目标集群', dataIndex: 'target' },
    { title: '变更前', dataIndex: 'from' },
    { title: '变更后', dataIndex: 'to' },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '操作人', dataIndex: 'operator' },
    { title: '开始时间', dataIndex: 'startedAt', render: (v) => <span className="muted">{v}</span> },
    { title: '耗时', dataIndex: 'duration' },
    { title: '操作', key: 'op', fixed: 'right', render: (_, r) => <RowActions items={['查看详情', '查看日志', '删除']} resource={{ module: 'cluster', resource: 'ops', row: r }} onAction={async (label) => { if (label === '查看日志') { await showActionOutput('cluster', 'ops', r, 'logs', '运维日志'); return true } return false }} /> },
  ]
  return (
    <>
      <PageHead
        title="集群运维"
        desc="记录集群运维操作；真实备份和巡检请使用运维与容灾模块。"
        extra={<Button icon={<DatabaseOutlined />} onClick={backupNow}>记录运维任务</Button>}
      />
      <div className="grid stat-grid" style={{ gridTemplateColumns: 'repeat(4, minmax(0, 1fr))', marginBottom: 14 }}>
        {items.map((i) => (
          <section className="panel mini-card" key={i.label}>
            <div className="label">{i.icon} {i.label}</div>
            <div className="value">{i.value}</div>
            <div className="foot">{i.foot}</div>
          </section>
        ))}
      </div>
      <Panel title="运维任务记录" bodyStyle={{ padding: '0 8px 8px' }}>
        <ServerTable module="cluster" resource="ops" columns={columns} rowKey={(r) => r._id ?? r.id} pageSize={10} onData={computeStats} />
      </Panel>
    </>
  )
}
