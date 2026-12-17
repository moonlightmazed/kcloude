import { useEffect, useState } from 'react'
import { Button, message, Modal, Form, Input, InputNumber } from 'antd'
import { PlusOutlined, PlayCircleOutlined, DatabaseOutlined } from '@ant-design/icons'
import { DataTablePage, PageHead, StatusTag, RowActions, Panel, ServerTable, doAction } from '../components/ui.jsx'
import { createResource, listResource, resourceFetcher } from '../api/client'

const fetchBackups = resourceFetcher('ops', 'backups')

export function Backup() {
  const showRepos = async () => {
    try {
      const res = await listResource('ops', 'backups', { page: 1, pageSize: 100 })
      const clusters = [...new Set(res.data.map((r) => r.cluster).filter(Boolean))]
      const total = res.data.reduce((acc, r) => acc + (parseFloat(r.size) || 0), 0)
      Modal.info({
        title: '备份仓库',
        okText: '关闭',
        content: (
          <div style={{ marginTop: 8 }}>
            <div className="kv-row"><span className="k">策略数量</span><span className="v">{res.data.length}</span></div>
            <div className="kv-row"><span className="k">覆盖集群</span><span className="v">{clusters.join('、') || '-'}</span></div>
            <div className="kv-row"><span className="k">备份总大小</span><span className="v">{total.toFixed(1)} GiB</span></div>
            <div className="kv-row"><span className="k">存储位置</span><span className="v mono">s3://kcloudde-backup/</span></div>
          </div>
        ),
      })
    } catch (err) {
      message.error(err.message || '加载备份仓库失败')
    }
  }
  const columns = [
    { title: '备份策略', dataIndex: 'name', render: (v) => <b>{v}</b> },
    { title: '范围', dataIndex: 'namespace' },
    { title: '集群', dataIndex: 'cluster' },
    { title: '调度', dataIndex: 'schedule', render: (v) => <span className="mono">{v}</span> },
    { title: '上次备份', dataIndex: 'lastBackup', render: (v) => <span className="muted">{v}</span> },
    { title: '下次备份', dataIndex: 'nextBackup' },
    { title: '大小', dataIndex: 'size' },
    { title: '保留策略', dataIndex: 'retention' },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v === 'Paused' ? 'Paused' : v} /> },
    { title: '操作', key: 'op', fixed: 'right', render: (_, r) => <div style={{ display: 'flex' }}><Button type="link" size="small" icon={<PlayCircleOutlined />} onClick={() => doAction('ops', 'backups', r, 'run', undefined, '已触发立即备份')}>立即备份</Button><RowActions items={['恢复演练', '查看备份记录', '编辑策略', '删除']} resource={{ module: 'ops', resource: 'backups', row: r }} actionMap={{ 恢复演练: 'restore' }} /></div> },
  ]
  return (
    <>
      <DataTablePage
        title="备份恢复"
        desc="按命名空间或应用定时备份集群资源与持久卷数据，支持跨集群恢复和定期恢复演练。"
        fetchData={fetchBackups}
        module="ops"
        resource="backups"
        columns={columns}
        searchPlaceholder="搜索策略 / 命名空间"
        filters={[{ key: 'cluster', label: '集群' }, { key: 'status', label: '状态' }]}
        extra={<Button icon={<DatabaseOutlined />} onClick={showRepos}>备份仓库</Button>}
        createText="创建备份策略"
        createFields={[
          { name: 'name', label: '策略名称', required: true },
          { name: 'namespace', label: '范围（命名空间）', required: true, initialValue: 'default' },
          { name: 'cluster', label: '集群', required: true, initialValue: 'prod-sh' },
          { name: 'schedule', label: '调度表达式', initialValue: '0 2 * * *' },
          { name: 'size', label: '大小', initialValue: '0 GiB' },
          { name: 'retention', label: '保留策略', initialValue: '保留 30 天' },
          { name: 'status', label: '状态', type: 'select', options: ['Active', 'Paused'], initialValue: 'Active' },
        ]}
      />
    </>
  )
}

export function Inspection() {
  const [result, setResult] = useState(null)
  const [createOpen, setCreateOpen] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [form] = Form.useForm()
  const [stats, setStats] = useState({ total: 0, passed: 0, warnings: 0, failed: 0 })

  useEffect(() => {
    let alive = true
    const load = () => {
      listResource('ops', 'inspections', { page: 1, pageSize: 100 })
        .then((res) => {
          if (!alive) return
          const rows = res.data
          setStats({
            total: rows.length,
            passed: rows.reduce((acc, r) => acc + (Number(r.passed) || 0), 0),
            warnings: rows.reduce((acc, r) => acc + (Number(r.warnings) || 0), 0),
            failed: rows.reduce((acc, r) => acc + (Number(r.failed) || 0), 0),
          })
        })
        .catch(() => {})
    }
    load()
    window.addEventListener('kcloudde:data-changed', load)
    return () => { alive = false; window.removeEventListener('kcloudde:data-changed', load) }
  }, [])
  const submitCreate = async () => {
    let v
    try {
      v = await form.validateFields()
    } catch {
      return
    }
    setSubmitting(true)
    try {
      await createResource('ops', 'inspections', {
        name: v.name,
        cluster: v.cluster || '全部',
        schedule: v.schedule || '0 6 * * *',
        lastRun: '-',
        duration: '-',
        passed: v.passed ?? 0,
        warnings: v.warnings ?? 0,
        failed: v.failed ?? 0,
        status: '待执行',
      })
      message.success('巡检任务已创建')
      setCreateOpen(false)
      form.resetFields()
    } catch (err) {
      message.error(err.message || '创建失败')
    } finally {
      setSubmitting(false)
    }
  }
  const columns = [
    { title: '巡检任务', dataIndex: 'name', render: (v) => <b>{v}</b> },
    { title: '集群', dataIndex: 'cluster' },
    { title: '调度', dataIndex: 'schedule', render: (v) => <span className="mono">{v}</span> },
    { title: '上次执行', dataIndex: 'lastRun', render: (v) => <span className="muted">{v}</span> },
    { title: '耗时', dataIndex: 'duration' },
    { title: '通过', dataIndex: 'passed', render: (v) => <span style={{ color: '#1f8a5b', fontWeight: 600 }}>{v}</span> },
    { title: '警告', dataIndex: 'warnings', render: (v) => <span style={{ color: v ? '#c5821e' : undefined, fontWeight: v ? 600 : 400 }}>{v}</span> },
    { title: '失败', dataIndex: 'failed', render: (v) => <span style={{ color: v ? '#d9534f' : undefined, fontWeight: v ? 600 : 400 }}>{v}</span> },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '操作', key: 'op', fixed: 'right', render: (_, r) => <div style={{ display: 'flex' }}><Button type="link" size="small" onClick={() => setResult(r)}>查看报告</Button><RowActions items={['立即执行', '编辑调度', '删除']} resource={{ module: 'ops', resource: 'inspections', row: r }} actionMap={{ 立即执行: 'run' }} /></div> },
  ]
  return (
    <>
      <PageHead
        title="巡检任务"
        desc="定时检查集群组件、节点、证书、存储与配置风险，输出可追踪的巡检报告。"
        extra={<Button type="primary" icon={<PlusOutlined />} onClick={() => setCreateOpen(true)}>创建巡检</Button>}
      />
      <div className="grid stat-grid" style={{ gridTemplateColumns: 'repeat(4, minmax(0, 1fr))', marginBottom: 14 }}>
        <section className="panel mini-card"><div className="label">巡检任务数</div><div className="value">{stats.total}</div><div className="foot">来自巡检任务表</div></section>
        <section className="panel mini-card"><div className="label">通过项</div><div className="value" style={{ color: '#1f8a5b' }}>{stats.passed}</div><div className="foot">各任务通过项合计</div></section>
        <section className="panel mini-card"><div className="label">警告项</div><div className="value" style={{ color: '#c5821e' }}>{stats.warnings}</div><div className="foot">各任务警告项合计</div></section>
        <section className="panel mini-card"><div className="label">失败项</div><div className="value" style={{ color: '#d9534f' }}>{stats.failed}</div><div className="foot">各任务失败项合计</div></section>
      </div>
      <div className="panel table-panel">
        <ServerTable module="ops" resource="inspections" columns={columns} pagination={false} />
      </div>
      {result && (
        <Panel title={`巡检报告 · ${result.name}`} style={{ marginTop: 14 }} extra={<Button size="small" onClick={() => setResult(null)}>关闭</Button>}>
          <div className="timeline-list">
            <div className="timeline-item"><span className="timeline-time">通过 {result.passed} 项</span><div>组件健康、etcd 延迟、CoreDNS、CNI、CSI 均正常。</div></div>
            <div className="timeline-item"><span className="timeline-time" style={{ color: '#c5821e' }}>警告 {result.warnings} 项</span><div>node-bj-01 CPU 持续高于 80%；gateway-tls 剩余 44 天到期；fluent-bit 1 个副本未就绪。</div></div>
            <div className="timeline-item"><span className="timeline-time" style={{ color: '#d9534f' }}>失败 {result.failed} 项</span><div>node-sh-13 处于 NotReady 状态，已被隔离调度。</div></div>
          </div>
        </Panel>
      )}
      <Modal title="创建巡检任务" open={createOpen} onCancel={() => setCreateOpen(false)} onOk={submitCreate} confirmLoading={submitting} okText="创建" cancelText="取消" destroyOnClose>
        <Form form={form} layout="vertical" style={{ marginTop: 12 }} initialValues={{ cluster: '全部', schedule: '0 6 * * *', passed: 0, warnings: 0, failed: 0 }}>
          <Form.Item label="任务名称" name="name" rules={[{ required: true, message: '请输入任务名称' }]}><Input /></Form.Item>
          <Form.Item label="集群" name="cluster"><Input /></Form.Item>
          <Form.Item label="调度表达式" name="schedule"><Input placeholder="0 6 * * *" /></Form.Item>
          <Form.Item label="通过项" name="passed"><InputNumber style={{ width: '100%' }} min={0} /></Form.Item>
          <Form.Item label="警告项" name="warnings"><InputNumber style={{ width: '100%' }} min={0} /></Form.Item>
          <Form.Item label="失败项" name="failed"><InputNumber style={{ width: '100%' }} min={0} /></Form.Item>
        </Form>
      </Modal>
    </>
  )
}
