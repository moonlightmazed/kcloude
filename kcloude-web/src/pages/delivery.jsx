import { useState } from 'react'
import { Button, message, Progress, Modal, Form, Input } from 'antd'
import { SyncOutlined, BranchesOutlined, RocketOutlined } from '@ant-design/icons'
import { DataTablePage, PageHead, StatusTag, RowActions, ServerTable, doAction, showActionOutput } from '../components/ui.jsx'
import { createResource, listResource, resourceFetcher } from '../api/client'
import { useAppStore } from '../store/useAppStore'

const fetchGitOps = resourceFetcher('delivery', 'gitops-apps')

export function GitOps() {
  const showRepos = async () => {
    try {
      const res = await listResource('delivery', 'gitops-apps', { page: 1, pageSize: 100 })
      const repos = new Map()
      res.data.forEach((r) => {
        if (!repos.has(r.repo)) repos.set(r.repo, [])
        repos.get(r.repo).push(`${r.name}（${r.path}）`)
      })
      Modal.info({
        title: 'Git 仓库连接',
        width: 600,
        okText: '关闭',
        content: (
          <div style={{ marginTop: 8 }}>
            {[...repos.entries()].map(([repo, apps]) => (
              <div key={repo} style={{ padding: '6px 0', borderBottom: '1px solid #f0f2f5' }}>
                <div className="mono" style={{ fontSize: 12 }}>{repo}</div>
                <div className="muted" style={{ fontSize: 12 }}>{apps.join('、')}</div>
              </div>
            ))}
          </div>
        ),
      })
    } catch (err) {
      message.error(err.message || '加载仓库连接失败')
    }
  }
  const columns = [
    { title: '应用', dataIndex: 'name', render: (v, r) => <div><div style={{ fontWeight: 600 }}>{v}</div><div className="muted" style={{ fontSize: 12 }}>{r.cluster}</div></div> },
    { title: 'Git 仓库', dataIndex: 'repo', render: (v, r) => <div><div className="mono" style={{ fontSize: 12 }}>{v}</div><div className="muted" style={{ fontSize: 12 }}>路径 {r.path}</div></div> },
    { title: '当前修订', dataIndex: 'revision', render: (v) => <span className="tag-soft mono">{v}</span> },
    { title: '同步状态', dataIndex: 'sync', render: (v) => <StatusTag value={v} /> },
    { title: '健康状态', dataIndex: 'health', render: (v) => <StatusTag value={v} /> },
    { title: '最近同步', dataIndex: 'updated', render: (v) => <span className="muted">{v}</span> },
    { title: '操作', key: 'op', fixed: 'right', render: (_, r) => <div style={{ display: 'flex' }}><Button type="link" size="small" icon={<SyncOutlined />} onClick={() => doAction('delivery', 'gitops-apps', r, 'sync', undefined, '同步成功')}>同步</Button><RowActions items={['查看差异对比', '查看 YAML', '回滚', '删除']} resource={{ module: 'delivery', resource: 'gitops-apps', row: r }} actionMap={{ 回滚: 'rollback' }} onAction={async (label) => { if (label === '查看差异对比') { await showActionOutput('delivery', 'gitops-apps', r, 'diff', '差异对比'); return true } return false }} /></div> },
  ]
  return (
    <DataTablePage
      title="GitOps"
      desc="以 Git 仓库为唯一真相源，持续同步集群声明式配置，提供差异对比与一键回滚。"
      fetchData={fetchGitOps}
      module="delivery"
      resource="gitops-apps"
      columns={columns}
      searchPlaceholder="搜索应用 / 仓库"
      filters={[{ key: 'sync', label: '同步状态' }, { key: 'health', label: '健康状态' }]}
      extra={<Button icon={<BranchesOutlined />} onClick={showRepos}>仓库连接</Button>}
      createText="接入 Git 应用"
      createFields={[
        { name: 'name', label: '应用名称', required: true },
        { name: 'repo', label: 'Git 仓库', required: true, placeholder: 'git@git.example.com:team/deploy.git' },
        { name: 'path', label: '路径', initialValue: 'k8s/prod' },
        { name: 'cluster', label: '集群', required: true, initialValue: useAppStore.getState().clusterId || '' },
        { name: 'revision', label: '当前修订', initialValue: 'main' },
        { name: 'sync', label: '同步状态', type: 'select', options: ['Synced', 'OutOfSync'], initialValue: 'OutOfSync' },
        { name: 'health', label: '健康状态', type: 'select', options: ['Healthy', 'Progressing', 'Degraded'], initialValue: 'Progressing' },
        { name: 'updated', label: '最近同步', placeholder: '2026-12-17 12:00:00' },
      ]}
    />
  )
}

export function Releases() {
  const [createOpen, setCreateOpen] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [stats, setStats] = useState({ today: 0, success: 0, rollback: 0, running: 0, runningText: '当前无进行中发布', rate: '0.0', total: 0 })
  const [form] = Form.useForm()

  const computeStats = (rows) => {
    const today = new Date().toLocaleDateString('sv-SE')
    const todayRows = rows.filter((r) => String(r.time || '').startsWith(today))
    const done = rows.filter((r) => r.status === '已发布' || r.status === '已回滚')
    const published = done.filter((r) => r.status === '已发布').length
    const runningRows = rows.filter((r) => r.status === '发布中')
    const active = runningRows[0]
    setStats({
      today: todayRows.length,
      success: todayRows.filter((r) => r.status === '已发布').length,
      rollback: todayRows.filter((r) => r.status === '已回滚').length,
      running: runningRows.length,
      runningText: active ? `${active.app} ${active.strategy} ${active.progress}` : '当前无进行中发布',
      rate: done.length ? ((published / done.length) * 100).toFixed(1) : '0.0',
      total: rows.length,
    })
  }
  const showPromote = async () => {
    try {
      const res = await listResource('delivery', 'releases', { page: 1, pageSize: 100 })
      Modal.info({
        title: '环境晋级流程',
        width: 560,
        okText: '关闭',
        content: (
          <div style={{ marginTop: 8 }}>
            {res.data.slice(0, 6).map((r) => (
              <div key={r._id ?? r.app} className="status-row">
                <span className="name">{r.app}</span>
                <span className="muted">{r.cluster} · {r.revision}</span>
                <StatusTag value={r.status} />
              </div>
            ))}
          </div>
        ),
      })
    } catch (err) {
      message.error(err.message || '加载发布单失败')
    }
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
      await createResource('delivery', 'releases', {
        app: v.app, namespace: v.namespace, cluster: v.cluster, strategy: v.strategy || '滚动发布',
        revision: v.revision, image: (v.image || '').trim(), operator: v.operator || 'admin',
        progress: '0%', status: '发布中',
        time: new Date().toLocaleString('sv-SE'),
      })
      message.success('发布单已创建')
      setCreateOpen(false)
      form.resetFields()
    } catch (err) {
      message.error(err.message || '创建失败')
    } finally {
      setSubmitting(false)
    }
  }
  const columns = [
    { title: '应用', dataIndex: 'app', render: (v, r) => <div><div style={{ fontWeight: 600 }}>{v}</div><div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.cluster}</div></div> },
    { title: '发布策略', dataIndex: 'strategy', render: (v) => <span className="tag-soft">{v}</span> },
    { title: '版本', dataIndex: 'revision', render: (v) => <span className="mono">{v}</span> },
    { title: '进度', dataIndex: 'progress', render: (v) => <Progress percent={parseInt(v, 10)} size="small" style={{ minWidth: 120 }} strokeColor="#1f8a5b" /> },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '操作人', dataIndex: 'operator' },
    { title: '开始时间', dataIndex: 'time', render: (v) => <span className="muted">{v}</span> },
    { title: '操作', key: 'op', fixed: 'right', render: (_, r) => <div style={{ display: 'flex' }}><Button type="link" size="small" onClick={() => doAction('delivery', 'releases', r, 'rollback', undefined, '已回滚到上一版本')}>回滚</Button><RowActions items={['查看发布详情', '暂停发布', '查看日志', '删除']} resource={{ module: 'delivery', resource: 'releases', row: r }} actionMap={{ 暂停发布: 'pause' }} onAction={async (label) => { if (label === '查看日志') { await showActionOutput('delivery', 'releases', r, 'logs', '发布日志'); return true } return false }} /></div> },
  ]
  return (
    <>
      <PageHead
        title="发布管理"
        desc="支持滚动发布、蓝绿发布与金丝雀发布，控制流量比例，发布失败可自动回滚。"
        extra={
          <>
            <Button icon={<SyncOutlined />} onClick={showPromote}>环境晋级</Button>
            <Button type="primary" icon={<RocketOutlined />} onClick={() => setCreateOpen(true)}>创建发布单</Button>
          </>
        }
      />
      <div className="grid stat-grid" style={{ gridTemplateColumns: 'repeat(4, minmax(0, 1fr))', marginBottom: 14 }}>
        <section className="panel mini-card"><div className="label">今日发布</div><div className="value">{stats.today}</div><div className="foot">成功 {stats.success} · 回滚 {stats.rollback}</div></section>
        <section className="panel mini-card"><div className="label">进行中</div><div className="value" style={{ color: '#1f8a5b' }}>{stats.running}</div><div className="foot">{stats.runningText}</div></section>
        <section className="panel mini-card"><div className="label">发布成功率</div><div className="value">{stats.rate}%</div><div className="foot">已发布 / 已回滚记录</div></section>
        <section className="panel mini-card"><div className="label">发布单总数</div><div className="value">{stats.total}</div><div className="foot">来自发布记录表</div></section>
      </div>
      <div className="panel table-panel">
        <ServerTable module="delivery" resource="releases" columns={columns} rowKey={(r) => r._id ?? (r.app + r.cluster)} pagination={false} onData={computeStats} />
      </div>
      <Modal title="创建发布单" open={createOpen} onCancel={() => setCreateOpen(false)} onOk={submitCreate} confirmLoading={submitting} okText="创建" cancelText="取消" destroyOnClose>
        <Form form={form} layout="vertical" style={{ marginTop: 12 }} initialValues={{ namespace: 'default', cluster: useAppStore.getState().clusterId || '', strategy: '滚动发布', operator: useAppStore.getState().user?.username || '' }}>
          <Form.Item label="应用" name="app" rules={[{ required: true, message: '请输入应用' }]}><Input /></Form.Item>
          <Form.Item label="命名空间" name="namespace"><Input /></Form.Item>
          <Form.Item label="集群" name="cluster"><Input /></Form.Item>
          <Form.Item label="发布策略" name="strategy"><Input /></Form.Item>
          <Form.Item label="版本" name="revision" rules={[{ required: true, message: '请输入版本' }]}><Input placeholder="v1.0.0" /></Form.Item>
          <Form.Item label="发布镜像" name="image" rules={[{ required: true, message: '请输入镜像地址' }]}><Input placeholder="registry.local/app:v1.0.0" /></Form.Item>
          <Form.Item label="操作人" name="operator"><Input /></Form.Item>
        </Form>
      </Modal>
    </>
  )
}
