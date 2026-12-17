import { useState } from 'react'
import { Button, message, Modal, Form, Input, InputNumber, Select } from 'antd'
import { useNavigate } from 'react-router-dom'
import { PlusOutlined, CloudDownloadOutlined, SafetyCertificateOutlined, DatabaseOutlined, ArrowUpOutlined } from '@ant-design/icons'
import { DataTablePage, PageHead, Panel, StatusTag, UsageBar, RowActions, ServerTable } from '../components/ui.jsx'
import { resourceFetcher, createResource, listResource, runResourceAction } from '../api/client'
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
      const now = nowStr()
      await createResource('cluster', 'clusters', {
        id: values.name,
        name: values.name,
        env: values.env,
        status: 'Healthy',
        version: values.version || 'v1.31.4',
        provider: values.provider || '已有集群',
        region: values.region || '-',
        nodes: values.nodes ?? 1,
        readyNodes: values.nodes ?? 1,
        pods: 0,
        cpu: 0,
        mem: 0,
        disk: 0,
        updatedAt: now,
      })
      message.success('集群已接入')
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
    { title: '操作', key: 'op', fixed: 'right', render: (_, r) => <RowActions items={['查看 YAML', '升级集群', '节点管理', '删除']} resource={{ module: 'cluster', resource: 'clusters', row: r }} actionMap={{ 升级集群: 'upgrade' }} onAction={(label) => { if (label === '节点管理') { navigate('/nodes'); return true } return false }} /> },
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
      createText="新建集群"
      createFields={[
        { name: 'name', label: '集群名称', required: true },
        { name: 'env', label: '环境', type: 'select', options: ['生产', '预发', '开发', '测试'], initialValue: '生产' },
        { name: 'status', label: '状态', type: 'select', options: ['Healthy', 'Degraded'], initialValue: 'Healthy' },
        { name: 'version', label: 'Kubernetes 版本', initialValue: 'v1.31.4' },
        { name: 'provider', label: '来源', initialValue: '自建 IDC' },
        { name: 'region', label: '地域', initialValue: '华东 · 上海' },
        { name: 'nodes', label: '节点数', type: 'number', initialValue: 3 },
        { name: 'readyNodes', label: '就绪节点数', type: 'number', initialValue: 3 },
        { name: 'pods', label: 'Pod 数', type: 'number', initialValue: 0 },
        { name: 'cpu', label: 'CPU 使用率', type: 'number', initialValue: 0 },
        { name: 'mem', label: '内存使用率', type: 'number', initialValue: 0 },
        { name: 'disk', label: '磁盘使用率', type: 'number', initialValue: 0 },
      ]}
    />
      <CreateRecordModal
        open={importOpen}
        title="接入已有集群"
        onCancel={() => setImportOpen(false)}
        onSubmit={submitImport}
        submitting={submitting}
        fields={[
          { name: 'name', label: '集群名称', required: true },
          { name: 'env', label: '环境', type: 'select', options: ['生产', '预发', '开发', '测试'], initialValue: '生产' },
          { name: 'version', label: 'Kubernetes 版本', initialValue: 'v1.31.4' },
          { name: 'provider', label: '来源', initialValue: '已有集群' },
          { name: 'region', label: '地域', initialValue: '华东 · 上海' },
          { name: 'nodes', label: '节点数', type: 'number', initialValue: 1 },
          { name: 'kubeconfig', label: 'kubeconfig', type: 'textarea', placeholder: '粘贴 kubeconfig 内容' },
        ]}
      />
    </>
  )
}

export function Nodes() {
  const [addOpen, setAddOpen] = useState(false)
  const [submitting, setSubmitting] = useState(false)

  const submitAdd = async (values) => {
    setSubmitting(true)
    try {
      await createResource('cluster', 'nodes', {
        name: values.name,
        cluster: values.cluster,
        status: 'Ready',
        roles: values.roles || 'worker',
        ip: values.ip || '10.0.0.1',
        os: values.os || 'Ubuntu 24.04 LTS',
        kubelet: values.kubelet || 'v1.31.4',
        cpu: 0,
        mem: 0,
        pods: 0,
        podsMax: 110,
        uptime: '0 天',
        taints: '无',
      })
      message.success('节点已添加')
      setAddOpen(false)
    } catch (err) {
      message.error(err.message || '添加节点失败')
    } finally {
      setSubmitting(false)
    }
  }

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
      desc="查看节点健康、标签、污点与资源使用，执行隔离、驱逐和节点池扩缩容。"
      fetchData={fetchNodes}
      module="cluster"
      resource="nodes"
      columns={columns}
      searchPlaceholder="搜索节点名 / IP / 集群"
      filters={[{ key: 'cluster', label: '集群' }, { key: 'status', label: '状态' }, { key: 'roles', label: '角色' }]}
      extra={<Button icon={<PlusOutlined />} onClick={() => setAddOpen(true)}>扩容节点</Button>}
    />
    <CreateRecordModal
      open={addOpen}
      title="扩容节点"
      onCancel={() => setAddOpen(false)}
      onSubmit={submitAdd}
      submitting={submitting}
      fields={[
        { name: 'name', label: '节点名称', required: true },
        { name: 'cluster', label: '集群', required: true, initialValue: 'prod-sh' },
        { name: 'ip', label: '节点 IP', initialValue: '10.20.1.100' },
        { name: 'roles', label: '角色', type: 'select', options: ['worker', 'control-plane,master'], initialValue: 'worker' },
        { name: 'os', label: '操作系统', initialValue: 'Ubuntu 24.04.4 LTS' },
        { name: 'kubelet', label: 'kubelet 版本', initialValue: 'v1.31.4' },
      ]}
    />
  </>
  )
}

export function ClusterOps() {
  const clusterId = useAppStore((s) => s.clusterId)

  const backupNow = async () => {
    const now = nowStr()
    try {
      await createResource('cluster', 'ops', {
        type: 'etcd 备份',
        target: clusterId,
        from: '-',
        to: `snapshot-${now.slice(0, 10).replace(/-/g, '')}`,
        status: '成功',
        operator: 'admin',
        startedAt: now,
        duration: '1 秒',
      })
      message.success('etcd 快照任务已创建')
    } catch (err) {
      message.error(err.message || '创建快照失败')
    }
  }

  const upgradeCluster = () => {
    Modal.confirm({
      title: '升级集群',
      content: `确定将集群 ${clusterId} 升级到 v1.31.4 吗？`,
      okText: '确认升级',
      cancelText: '取消',
      onOk: async () => {
        try {
          const res = await listResource('cluster', 'clusters', { page: 1, pageSize: 100 })
          const row = res.data.find((c) => c.id === clusterId || c.name === clusterId || c._id === clusterId)
          if (!row) throw new Error('未找到目标集群')
          await runResourceAction('cluster', 'clusters', row, 'upgrade', { version: 'v1.31.4' })
          message.success('集群升级成功')
        } catch (err) {
          message.error(err.message || '升级失败')
          throw err
        }
      },
    })
  }

  const items = [
    { icon: <ArrowUpOutlined />, label: '版本升级', value: 'v1.31.4', foot: '最新稳定版 · 可升级 2 个集群' },
    { icon: <DatabaseOutlined />, label: 'etcd 快照', value: '今日 03:00', foot: '最近快照成功 · 保留 7 份' },
    { icon: <SafetyCertificateOutlined />, label: '集群证书', value: '剩余 44 天', foot: '最早到期：gateway-tls' },
    { icon: <CloudDownloadOutlined />, label: '备份恢复', value: '128 次', foot: '本月恢复演练 1 次成功' },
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
    { title: '操作', key: 'op', fixed: 'right', render: (_, r) => <RowActions items={['查看详情', '查看日志', '删除']} resource={{ module: 'cluster', resource: 'ops', row: r }} /> },
  ]
  return (
    <>
      <PageHead
        title="集群运维"
        desc="管理集群升级、etcd 快照、证书轮换等运维任务，并保留完整操作记录。"
        extra={
          <>
            <Button icon={<DatabaseOutlined />} onClick={backupNow}>立即备份</Button>
            <Button type="primary" icon={<ArrowUpOutlined />} onClick={upgradeCluster}>升级集群</Button>
          </>
        }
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
        <ServerTable module="cluster" resource="ops" columns={columns} rowKey={(r) => r._id ?? r.id} pageSize={8} />
      </Panel>
    </>
  )
}
