import { useState } from 'react'
import { Button, message, Progress, Modal, Form, Input, Select, Tooltip } from 'antd'
import { SyncOutlined, BranchesOutlined, RocketOutlined } from '@ant-design/icons'
import { DataTablePage, PageHead, StatusTag, RowActions, ServerTable, doAction, showActionOutput } from '../components/ui.jsx'
import { createResource, listResource, resourceFetcher } from '../api/client'
import { useAppStore } from '../store/useAppStore'

const fetchGitOps = resourceFetcher('delivery', 'gitops-apps')

const GITOPS_EDIT_FIELDS = [
  { name: 'repo', label: 'Git 仓库' },
  { name: 'path', label: '清单路径' },
  { name: 'revision', label: '跟踪的分支 / 标签 / 提交' },
  { name: 'autoSync', label: '自动同步' },
  { name: 'prune', label: '清理 Git 中已移除的资源' },
]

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
    {
      title: '跟踪分支 / 已同步提交',
      dataIndex: 'revision',
      // revision 是用户配置的分支/标签；syncedCommit 才是最近一次实际同步到的提交。
      render: (v, r) => (
        <span>
          <span className="tag-soft mono">{v || 'HEAD'}</span>
          {r.syncedCommit && <span className="muted mono" style={{ fontSize: 12, marginLeft: 6 }}>{String(r.syncedCommit).slice(0, 8)}</span>}
          {r.autoSync === false && <span className="muted" style={{ fontSize: 12, marginLeft: 6 }}>手动同步</span>}
        </span>
      ),
    },
    { title: '同步状态', dataIndex: 'sync', render: (v) => <StatusTag value={v} /> },
    { title: '健康状态', dataIndex: 'health', render: (v) => <StatusTag value={v} /> },
    { title: '最近同步', dataIndex: 'updated', render: (v) => <span className="muted">{v}</span> },
    {
      title: '操作',
      key: 'op',
      fixed: 'right',
      render: (_, r) => (
        <RowActions
          items={['查看差异对比', '编辑', '同步', '回滚到上一提交', '查看 YAML', '删除']}
          resource={{ module: 'delivery', resource: 'gitops-apps', row: r, editFields: GITOPS_EDIT_FIELDS }}
          actionMap={{ 同步: 'sync', 回滚到上一提交: 'rollback' }}
        />
      ),
    },
  ]
  return (
    <DataTablePage
      title="Kcloude GitOps（自有模式）"
      desc="Kcloude 自有单集群 GitOps：以 Git 仓库 YAML 为准同步到目标集群，支持差异对比、自动同步与回滚；此页面不是 Rancher Fleet，多集群 Fleet 请使用「Fleet 多集群 GitOps」。"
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
        // 同步状态、健康状态与同步时间由同步流程维护，不能在创建时填写。
        { name: 'revision', label: '跟踪的分支 / 标签 / 提交', initialValue: 'main' },
        { name: 'autoSync', label: '自动同步', type: 'select', options: [true, false], initialValue: true },
        { name: 'prune', label: '清理 Git 中已移除的资源', type: 'select', options: [true, false], initialValue: true },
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
    // 回滚会改写 rollbackAt 而保留原始发布时间 time，所以“今日”按两者中较晚的一个算。
    const lastActiveAt = (r) => [String(r.time || ''), String(r.rollbackAt || '')].sort().pop()
    const todayRows = rows.filter((r) => lastActiveAt(r).startsWith(today))
    const rolledBackToday = todayRows.filter((r) => String(r.rollbackAt || '').startsWith(today))
    // 今日成功 = 今天发布且已就绪、并且不是回滚产生的记录。
    const succeededToday = todayRows.filter((r) => r.status === '已发布' && !String(r.rollbackAt || '').startsWith(today)).length
    const published = rows.filter((r) => r.status === '已发布').length
    const supersededByRollback = rows.filter((r) => r.status === '已被回滚').length
    const done = published + supersededByRollback
    // 回滚本身也是一次进行中的滚动发布。
    const runningRows = rows.filter((r) => r.status === '发布中' || r.status === '已回滚到此版本')
    const paused = rows.filter((r) => r.status === '已暂停').length
    const active = runningRows[0]
    setStats({
      today: todayRows.length,
      success: succeededToday,
      rollback: rolledBackToday.length,
      running: runningRows.length,
      runningText: active ? `${active.app} ${active.strategy} ${active.progress}` : (paused ? `当前有 ${paused} 个发布处于暂停状态` : '当前无进行中发布'),
      rate: done ? ((published / done) * 100).toFixed(1) : '0.0',
      total: rows.length,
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
      await createResource('delivery', 'releases', {
        app: v.app, namespace: v.namespace, cluster: v.cluster, strategy: '滚动发布',
        revision: (v.revision || '').trim(), image: (v.image || '').trim(),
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
  // spec.paused 是 Deployment 级状态：只有进行中 / 已暂停的记录才能暂停或继续，
  // 在一条已发布的历史记录上“暂停”实际上会暂停另一次滚动。
  const releaseActions = (_, r) => {
    const pausable = r.status === '发布中' || r.status === '已暂停'
    const pauseLabel = r.status === '已暂停' ? '继续发布' : '暂停发布'
    const items = ['查看发布详情', ...(pausable ? [pauseLabel] : []), '查看日志']
    // 进行中、已暂停以及当前线上的版本，镜像本来就是集群里的镜像，回滚到它没有意义；
    // 只有已被取代 / 已被回滚的历史版本才需要（也能够）回滚上线。
    const canRollback = Boolean(r.image) && (r.status === '已被取代' || r.status === '已被回滚')
    return (
      <div style={{ display: 'flex' }}>
        <Tooltip title={r.image && !canRollback ? '该版本就是集群当前运行的镜像，无需回滚' : ''}>
          <Button type="link" size="small" disabled={!canRollback} onClick={() => doAction('delivery', 'releases', r, 'rollback', undefined, '已将该应用镜像回滚到此版本')}>回滚到此版本</Button>
        </Tooltip>
        <RowActions
          items={items}
          resource={{ module: 'delivery', resource: 'releases', row: r }}
          actionMap={{ [pauseLabel]: 'pause' }}
          onAction={async (label) => {
            if (label === '查看日志') {
              await showActionOutput('delivery', 'releases', r, 'logs', '发布日志')
              return true
            }
            return false
          }}
        />
      </div>
    )
  }
  const columns = [
    { title: '应用', dataIndex: 'app', render: (v, r) => <div><div style={{ fontWeight: 600 }}>{v}</div><div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.cluster}</div></div> },
    { title: '发布策略', dataIndex: 'strategy', render: (v) => <span className="tag-soft">{v}</span> },
    { title: '版本', dataIndex: 'revision', render: (v) => <span className="mono">{v}</span> },
    { title: '进度', dataIndex: 'progress', render: (v) => <Progress percent={parseInt(v, 10)} size="small" style={{ minWidth: 120 }} strokeColor="#1f8a5b" /> },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '操作人', dataIndex: 'operator' },
    { title: '开始时间', dataIndex: 'time', render: (v) => <span className="muted">{v}</span> },
    { title: '操作', key: 'op', fixed: 'right', render: releaseActions },
  ]
  return (
    <>
      <PageHead
        title="Kcloude 发布管理（自有模式）"
        desc="Kcloude 自有发布台账：创建发布单会更新目标 Deployment 镜像并跟踪滚动结果，可回滚任一历史版本；此功能不属于 Rancher Fleet。"
        extra={<Button type="primary" icon={<RocketOutlined />} onClick={() => setCreateOpen(true)}>创建发布单</Button>}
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
        <Form form={form} layout="vertical" style={{ marginTop: 12 }} initialValues={{ namespace: 'default', cluster: useAppStore.getState().clusterId || '', strategy: '滚动发布' }}>
          <Form.Item label="应用（Deployment 名称）" name="app" rules={[{ required: true, message: '请输入应用' }]}><Input /></Form.Item>
          <Form.Item label="命名空间" name="namespace" rules={[{ required: true, message: '请输入命名空间' }]}><Input /></Form.Item>
          <Form.Item label="集群" name="cluster" rules={[{ required: true, message: '请输入集群' }]}><Input /></Form.Item>
          <Form.Item label="发布策略" name="strategy"><Select options={['滚动发布']} /></Form.Item>
          <Form.Item label="版本号" name="revision" extra="同一应用的版本号不能重复；留空则按时间自动生成。"><Input placeholder="v1.0.0" /></Form.Item>
          <Form.Item label="发布镜像" name="image" rules={[{ required: true, message: '请输入镜像地址' }]}><Input placeholder="registry.local/app:v1.0.0" /></Form.Item>
        </Form>
      </Modal>
    </>
  )
}
