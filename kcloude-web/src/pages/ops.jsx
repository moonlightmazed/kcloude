import { useState } from 'react'
import { Button, message, Modal, Form, Input } from 'antd'
import { PlusOutlined, PlayCircleOutlined, DatabaseOutlined } from '@ant-design/icons'
import { DataTablePage, PageHead, StatusTag, RowActions, ServerTable, doAction, showActionOutput } from '../components/ui.jsx'
import { createResource, request, resourceFetcher } from '../api/client'
import { useAppStore } from '../store/useAppStore'

const fetchBackups = resourceFetcher('ops', 'backups')

const BACKUP_EDIT_FIELDS = [
  { name: 'namespace', label: '范围（命名空间，填“全部”表示所有命名空间）' },
  { name: 'schedule', label: '调度表达式（5 段 cron）' },
  { name: 'retention', label: '保留期（如 7 天 / 30d，或“永久”）' },
]

export function Backup() {
  const showRepos = async () => {
    try {
      const cluster = useAppStore.getState().clusterId || ''
      const res = await request('/ops/backup-repository', { params: cluster ? { cluster } : undefined })
      const repo = res.data || {}
      Modal.info({
        title: '备份仓库',
        okText: '关闭',
        content: (
          <div style={{ marginTop: 8 }}>
            <div className="kv-row"><span className="k">策略数量</span><span className="v">{repo.strategyCount ?? 0}</span></div>
            <div className="kv-row"><span className="k">覆盖集群</span><span className="v">{(repo.clusters || []).join('、') || '-'}</span></div>
            <div className="kv-row"><span className="k">备份总大小</span><span className="v">{Number(repo.totalSize || 0).toFixed(1)} GiB</span></div>
            <div className="kv-row"><span className="k">存储位置</span><span className="v mono">{repo.location || '未配置'}</span></div>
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
    { title: '操作', key: 'op', fixed: 'right', render: (_, r) => <div style={{ display: 'flex' }}><Button type="link" size="small" icon={<PlayCircleOutlined />} onClick={() => doAction('ops', 'backups', r, 'run', undefined, '已在后台执行备份，稍后刷新查看结果')}>立即备份</Button><RowActions items={['恢复到新 PVC', '暂停/启用', '查看备份记录', '编辑策略', '删除']} resource={{ module: 'ops', resource: 'backups', row: r, editFields: BACKUP_EDIT_FIELDS }} actionMap={{ '恢复到新 PVC': 'restore', '暂停/启用': 'toggle' }} /></div> },
  ]
  return (
    <>
      <DataTablePage
        title="备份恢复"
        desc="按命名空间定时为 PVC 创建 VolumeSnapshot（需集群安装 snapshot-controller），按保留期自动清理旧快照，并可从快照恢复出新的 PVC。"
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
          { name: 'namespace', label: '范围（命名空间，填“全部”表示所有命名空间）', required: true, placeholder: 'default 或 全部' },
          { name: 'cluster', label: '集群', required: true, initialValue: useAppStore.getState().clusterId || '' },
          { name: 'schedule', label: '调度表达式（5 段 cron）', required: true, initialValue: '0 2 * * *', placeholder: '0 2 * * *' },
          { name: 'retention', label: '保留期', initialValue: '7 天', placeholder: '7 天 / 30d / 2 周 / 永久' },
        ]}
      />
    </>
  )
}

export function Inspection() {
  const [createOpen, setCreateOpen] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [form] = Form.useForm()
  const [stats, setStats] = useState({ total: 0, passed: 0, warnings: 0, failed: 0 })

  const computeInspectionStats = (rows) => {
    setStats({
      total: rows.length,
      passed: rows.reduce((acc, r) => acc + (Number(r.passed) || 0), 0),
      warnings: rows.reduce((acc, r) => acc + (Number(r.warnings) || 0), 0),
      failed: rows.reduce((acc, r) => acc + (Number(r.failed) || 0), 0),
    })
  }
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
        passed: 0,
        warnings: 0,
        failed: 0,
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
    { title: '操作', key: 'op', fixed: 'right', render: (_, r) => <div style={{ display: 'flex' }}><Button type="link" size="small" onClick={() => showActionOutput('ops', 'inspections', r, 'report', '巡检报告')}>查看报告</Button><RowActions items={['立即执行', '编辑调度', '删除']} resource={{ module: 'ops', resource: 'inspections', row: r, editFields: [{ name: 'cluster', label: '集群（或“全部”）' }, { name: 'schedule', label: '调度表达式（5 段 cron）' }] }} actionMap={{ 立即执行: 'run' }} /></div> },
  ]
  return (
    <>
      <PageHead
        title="巡检任务"
        desc="定时检查节点就绪与资源压力、异常 Pod 与频繁重启、Deployment 就绪、PVC 绑定情况，输出可追踪的巡检报告。"
        extra={<Button type="primary" icon={<PlusOutlined />} onClick={() => setCreateOpen(true)}>创建巡检</Button>}
      />
      <div className="grid stat-grid" style={{ gridTemplateColumns: 'repeat(4, minmax(0, 1fr))', marginBottom: 14 }}>
        <section className="panel mini-card"><div className="label">巡检任务数</div><div className="value">{stats.total}</div><div className="foot">来自巡检任务表</div></section>
        <section className="panel mini-card"><div className="label">通过项</div><div className="value" style={{ color: '#1f8a5b' }}>{stats.passed}</div><div className="foot">各任务通过项合计</div></section>
        <section className="panel mini-card"><div className="label">警告项</div><div className="value" style={{ color: '#c5821e' }}>{stats.warnings}</div><div className="foot">各任务警告项合计</div></section>
        <section className="panel mini-card"><div className="label">失败项</div><div className="value" style={{ color: '#d9534f' }}>{stats.failed}</div><div className="foot">各任务失败项合计</div></section>
      </div>
      <div className="panel table-panel">
        <ServerTable module="ops" resource="inspections" columns={columns} pagination={false} onData={computeInspectionStats} />
      </div>
      <Modal title="创建巡检任务" open={createOpen} onCancel={() => setCreateOpen(false)} onOk={submitCreate} confirmLoading={submitting} okText="创建" cancelText="取消" destroyOnClose>
        <Form form={form} layout="vertical" style={{ marginTop: 12 }} initialValues={{ cluster: '全部', schedule: '0 6 * * *' }}>
          <Form.Item label="任务名称" name="name" rules={[{ required: true, message: '请输入任务名称' }]}><Input /></Form.Item>
          <Form.Item label="集群" name="cluster" extra="填集群名称只巡检该集群，填“全部”巡检所有集群。"><Input placeholder="全部" /></Form.Item>
          <Form.Item label="调度表达式" name="schedule" rules={[{ required: true, message: '请输入调度表达式' }]} extra="5 段 cron，例如每天 06:00 执行：0 6 * * *"><Input placeholder="0 6 * * *" /></Form.Item>
        </Form>
      </Modal>
    </>
  )
}
