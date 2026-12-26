import { useCallback, useEffect, useMemo, useState } from 'react'
import { Alert, Button, Form, Input, Modal, Progress, Select, Space, Table, Tag, message } from 'antd'
import { CloudUploadOutlined, HistoryOutlined, PlusOutlined, ReloadOutlined, RollbackOutlined } from '@ant-design/icons'
import {
  PageHead,
  Panel,
  StatusTag,
  RowActions,
  showActionOutput,
  SystemNamespaceTag,
  SystemReadOnlyAction,
  SystemFilterSwitch,
  useShowSystem,
  isSystemNamespace,
} from '../components/ui.jsx'
import {
  createResource,
  fetchAll,
  listResource,
  request,
  runResourceAction,
} from '../api/client'
import { useAppStore } from '../store/useAppStore'

const ACTION_LABELS = {
  install: '安装',
  upgrade: '升级',
  rollback: '回滚',
  uninstall: '卸载',
}

const operationIdOf = (operation) => operation?._id ?? operation?.id

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms))

async function waitForHelmOperation(operation, cluster, timeoutMs = 5 * 60 * 1000) {
  const id = operationIdOf(operation)
  if (!id) throw new Error('Helm 操作已提交，但响应中缺少操作 ID')
  const started = Date.now()
  let last = operation
  while (Date.now() - started < timeoutMs) {
    const res = await request(`/workload/helm-operations/${id}`, { params: cluster ? { cluster } : undefined })
    last = res.data || {}
    if (last.status === 'Succeeded') return last
    if (last.status === 'Failed') throw new Error(last.error || 'Helm 操作失败')
    await sleep(2000)
  }
  throw new Error('Helm 操作仍在执行，请稍后在“最近 Helm 操作”中查看结果')
}

const chartNamesOf = (repo) => {
  const charts = Array.isArray(repo?.charts) ? repo.charts : []
  return [...new Set(charts.map((item) => item?.name).filter(Boolean))]
}

const versionsOf = (repo, chartName) => {
  const charts = Array.isArray(repo?.charts) ? repo.charts : []
  return charts.filter((item) => item?.name === chartName)
}

export function HelmApps() {
  const activeCluster = useAppStore((state) => state.clusterId)
  const [showSystem, setShowSystem] = useShowSystem()
  const [rows, setRows] = useState([])
  const [repos, setRepos] = useState([])
  const [operations, setOperations] = useState([])
  const [loading, setLoading] = useState(false)
  const [keyword, setKeyword] = useState('')
  const [modalOpen, setModalOpen] = useState(false)
  const [editingRow, setEditingRow] = useState(null)
  const [saving, setSaving] = useState(false)
  const [runningAction, setRunningAction] = useState('')
  const [historyRow, setHistoryRow] = useState(null)
  const [revisions, setRevisions] = useState([])
  const [historyLoading, setHistoryLoading] = useState(false)
  const [rollingBack, setRollingBack] = useState(false)
  const [logModal, setLogModal] = useState({ open: false, title: '', lines: [], loading: false })
  const [form] = Form.useForm()
  const selectedRepoName = Form.useWatch('repo', form)
  const selectedChartName = Form.useWatch('chart', form)

  const loadOperations = useCallback(async () => {
    try {
      const res = await listResource('workload', 'helm-operations', {
        page: 1,
        pageSize: 100,
        sortField: 'createdAt',
        sortOrder: 'descend',
      })
      setOperations(res.data || [])
    } catch {
      // 操作记录不是列表主数据，失败时保留上一次结果。
    }
  }, [])

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const [appRows, repoRows] = await Promise.all([
        fetchAll('workload', 'helm-apps'),
        fetchAll('workload', 'catalog-repos'),
      ])
      setRows(appRows)
      setRepos(repoRows)
      await loadOperations()
    } catch (err) {
      message.error(err.message || '读取 Helm 应用失败')
    } finally {
      setLoading(false)
    }
  }, [loadOperations])

  useEffect(() => {
    load()
    window.addEventListener('kcloudde:data-changed', load)
    return () => window.removeEventListener('kcloudde:data-changed', load)
  }, [load])

  useEffect(() => {
    if (!operations.some((item) => item.status === 'Pending' || item.status === 'Running')) return undefined
    const timer = setInterval(loadOperations, 2500)
    return () => clearInterval(timer)
  }, [operations, loadOperations])

  const activeRepos = useMemo(() => repos.filter((repo) => repo.status === 'Active' && Array.isArray(repo.charts)), [repos])
  const selectedRepo = useMemo(() => activeRepos.find((repo) => repo.name === selectedRepoName), [activeRepos, selectedRepoName])
  const chartOptions = useMemo(() => chartNamesOf(selectedRepo).map((name) => ({ label: name, value: name })), [selectedRepo])
  const versionOptions = useMemo(
    () => versionsOf(selectedRepo, selectedChartName).map((item) => ({
      label: `${item.version}${item.appVersion ? `（App ${item.appVersion}）` : ''}`,
      value: item.version,
    })),
    [selectedRepo, selectedChartName],
  )

  const selectRepo = (repoName) => {
    const repo = activeRepos.find((item) => item.name === repoName)
    const firstChart = chartNamesOf(repo)[0] || ''
    const firstVersion = versionsOf(repo, firstChart)[0]?.version || ''
    form.setFieldsValue({ chart: firstChart, version: firstVersion })
  }

  const selectChart = (chartName) => {
    const firstVersion = versionsOf(selectedRepo, chartName)[0]?.version || ''
    form.setFieldsValue({ version: firstVersion })
  }

  const openInstall = () => {
    setEditingRow(null)
    form.resetFields()
    const firstRepo = activeRepos[0]
    const firstChart = chartNamesOf(firstRepo)[0] || ''
    form.setFieldsValue({
      releaseName: '',
      namespace: 'default',
      cluster: activeCluster || useAppStore.getState().clusterId || '',
      repo: firstRepo?.name || '',
      chart: firstChart,
      version: versionsOf(firstRepo, firstChart)[0]?.version || '',
      values: '{}',
    })
    setModalOpen(true)
  }

  const openUpgrade = (row) => {
    setEditingRow(row)
    form.resetFields()
    const repo = activeRepos.find((item) => item.name === row.repo)
    const chartName = repo ? (chartNamesOf(repo).includes(row.chart) ? row.chart : chartNamesOf(repo)[0]) : (row.chart || '')
    form.setFieldsValue({
      releaseName: row.name,
      namespace: row.namespace || 'default',
      cluster: row.cluster || activeCluster || '',
      repo: repo?.name || '',
      chart: chartName,
      version: versionsOf(repo, chartName)[0]?.version || row.version || '',
      values: '',
    })
    setModalOpen(true)
  }

  const submit = async () => {
    let values
    try { values = await form.validateFields() } catch { return }
    setSaving(true)
    try {
      if (editingRow) {
        const payload = {
          repo: values.repo,
          chart: values.chart,
          version: values.version,
        }
        // 升级时留空 values 表示复用上一版本用户 values。
        if (String(values.values || '').trim()) payload.values = values.values
        const res = await runResourceAction('workload', 'helm-apps', editingRow, 'upgrade', payload)
        setRunningAction(`正在升级 ${editingRow.namespace}/${editingRow.name}…`)
        const done = await waitForHelmOperation(res?.operation, editingRow.cluster)
        message.success(`Helm 应用 ${editingRow.name} 升级成功，revision ${done?.result?.release?.revision || done?.result?.release?.version || '-'}`)
      } else {
        setRunningAction(`正在安装 ${values.namespace}/${values.releaseName}…`)
        const operation = await createResource('workload', 'helm-operations', {
          action: 'install',
          release: values.releaseName.trim(),
          namespace: values.namespace.trim(),
          cluster: values.cluster.trim(),
          repo: values.repo,
          chart: values.chart,
          version: values.version,
          values: values.values || '{}',
          description: 'Installed by Kcloude',
        })
        const done = await waitForHelmOperation(operation, values.cluster.trim())
        message.success(`Helm 应用 ${values.releaseName.trim()} 安装成功，状态 ${done?.result?.release?.status || 'deployed'}`)
      }
      setModalOpen(false)
      setEditingRow(null)
      form.resetFields()
      await load()
    } catch (err) {
      message.error(err.message || (editingRow ? '升级失败' : '安装失败'))
      await loadOperations()
    } finally {
      setSaving(false)
      setRunningAction('')
    }
  }

  const loadHistory = async (row) => {
    setHistoryRow(row)
    setRevisions([])
    setHistoryLoading(true)
    try {
      const res = await runResourceAction('workload', 'helm-apps', row, 'history')
      setRevisions(res.revisions || [])
    } catch (err) {
      message.error(err.message || '读取 Helm 版本历史失败')
      setHistoryRow(null)
    } finally {
      setHistoryLoading(false)
    }
  }

  const rollback = (row, revision) => {
    Modal.confirm({
      title: `回滚 Helm 应用 · ${row.name}`,
      content: `确定回滚到 revision ${revision} 吗？Helm 会创建新的 revision 并把集群资源恢复到目标版本配置。`,
      okText: '提交回滚',
      okButtonProps: { danger: true },
      onOk: async () => {
        setRollingBack(true)
        try {
          const res = await runResourceAction('workload', 'helm-apps', row, 'rollback', { revision })
          const done = await waitForHelmOperation(res?.operation, row.cluster)
          message.success(`已回滚到 revision ${revision}，新 revision ${done?.result?.release?.revision || '-'}`)
          setHistoryRow(null)
          await load()
        } catch (err) {
          message.error(err.message || '回滚失败')
          await loadOperations()
          throw err
        } finally {
          setRollingBack(false)
        }
      },
    })
  }

  const uninstall = (row) => {
    Modal.confirm({
      title: `卸载 Helm 应用 · ${row.name}`,
      content: `确定卸载 ${row.cluster}/${row.namespace}/${row.name} 吗？将调用 Helm SDK 删除真实 Release 资源和 Release Secret。`,
      okText: '提交卸载',
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          const res = await runResourceAction('workload', 'helm-apps', row, 'uninstall')
          await waitForHelmOperation(res?.operation, row.cluster)
          message.success('Helm 应用已卸载')
          await load()
        } catch (err) {
          message.error(err.message || '卸载失败')
          await loadOperations()
          throw err
        }
      },
    })
  }

  const showOperationLogs = async (operation) => {
    setLogModal({ open: true, title: `Helm 操作日志 · ${operation.name}`, lines: [], loading: true })
    try {
      const res = await runResourceAction('workload', 'helm-operations', operation, 'logs')
      setLogModal({ open: true, title: `Helm 操作日志 · ${operation.name}`, lines: res.lines || [], loading: false })
    } catch (err) {
      setLogModal({ open: false, title: '', lines: [], loading: false })
      message.error(err.message || '读取操作日志失败')
    }
  }

  const retryOperation = async (operation) => {
    try {
      const retried = await runResourceAction('workload', 'helm-operations', operation, 'retry')
      const done = await waitForHelmOperation(retried, operation.cluster)
      message.success(`${ACTION_LABELS[done.action] || done.action || 'Helm'}操作重试成功`)
      await load()
    } catch (err) {
      message.error(err.message || '重试 Helm 操作失败')
      await loadOperations()
    }
  }

  const filtered = useMemo(() => {
    const visible = showSystem ? rows : rows.filter((row) => !isSystemNamespace(row.namespace))
    const kw = keyword.trim().toLowerCase()
    if (!kw) return visible
    return visible.filter((row) => [row.name, row.namespace, row.cluster, row.chart, row.repo, row.status, row.version]
      .some((value) => String(value || '').toLowerCase().includes(kw)))
  }, [rows, keyword, showSystem])

  const columns = [
    {
      title: '应用名称', dataIndex: 'name',
      render: (value, row) => <div><div style={{ display: 'flex', alignItems: 'center' }}><span style={{ fontWeight: 600 }}>{value}</span><SystemNamespaceTag namespace={row.namespace} /></div><div className="muted" style={{ fontSize: 12 }}>{row.namespace} · {row.cluster}</div></div>,
    },
    { title: 'Chart', dataIndex: 'chart', render: (value, row) => <span><span className="mono">{value}</span><span className="muted"> · {row.repo || '-'}</span></span> },
    { title: 'Chart 版本', dataIndex: 'version', render: (value, row) => <span className="mono">{value || '-'}{row.revision ? ` · rev ${row.revision}` : ''}</span> },
    { title: '应用版本', dataIndex: 'appVersion', render: (value) => value || '-' },
    { title: '状态', dataIndex: 'status', render: (value) => <StatusTag value={value || 'pending'} /> },
    { title: '更新时间', dataIndex: 'updated', render: (value) => <span className="muted">{value || '-'}</span> },
    {
      title: '操作', key: 'op', fixed: 'right', width: 330,
      render: (_, row) => {
        if (isSystemNamespace(row.namespace)) return <SystemReadOnlyAction />
        return (
          <RowActions
            items={['查看 YAML', '查看 Values', '版本历史', '升级', '回滚', '卸载']}
            resource={{ module: 'workload', resource: 'helm-apps', row }}
            onAction={async (label) => {
              if (label === '查看 Values') {
                await showActionOutput('workload', 'helm-apps', row, 'values', 'Helm Values')
                return true
              }
              if (label === '版本历史' || label === '回滚') {
                await loadHistory(row)
                return true
              }
              if (label === '升级') {
                openUpgrade(row)
                return true
              }
              if (label === '卸载') {
                uninstall(row)
                return true
              }
              return false
            }}
          />
        )
      },
    },
  ]

  const operationColumns = [
    {
      title: '操作', dataIndex: 'name',
      render: (value, row) => (
        <div>
          <Tag bordered={false} color={row.action === 'uninstall' ? 'red' : row.action === 'rollback' ? 'orange' : 'blue'}>
            {ACTION_LABELS[row.action] || row.action}
          </Tag>
          <span className="muted mono" style={{ fontSize: 11 }}>{String(value || '').slice(-14)}</span>
        </div>
      ),
    },
    {
      title: 'Release', dataIndex: 'release',
      render: (value, row) => <div><span style={{ fontWeight: 600 }}>{value || '-'}</span><div className="muted" style={{ fontSize: 12 }}>{row.namespace}/{row.cluster}</div></div>,
    },
    { title: 'Chart', dataIndex: 'chart', render: (value, row) => <span className="mono">{value || '-'}{row.version ? ` ${row.version}` : ''}</span> },
    {
      title: '状态', dataIndex: 'status',
      render: (value, row) => (
        <div style={{ minWidth: 130 }}>
          <StatusTag value={value || 'Pending'} />
          {(value === 'Running' || value === 'Pending') && <Progress percent={Number(row.progress || 0)} size="small" showInfo={false} style={{ marginTop: 4 }} />}
        </div>
      ),
    },
    {
      title: '结果 / 错误', dataIndex: 'error',
      render: (value, row) => value
        ? <span style={{ color: '#c0392b', fontSize: 12 }}>{value}</span>
        : <span className="muted" style={{ fontSize: 12 }}>{row.status === 'Succeeded' ? `完成于 ${row.finishedAt || '-'}` : (row.message || '-')}</span>,
    },
    { title: '创建时间', dataIndex: 'createdAt', render: (value) => <span className="muted" style={{ fontSize: 12 }}>{value || '-'}</span> },
    {
      title: '操作', key: 'op', width: 150,
      render: (_, row) => (
        <Space size={2}>
          <Button type="link" size="small" icon={<HistoryOutlined />} onClick={() => showOperationLogs(row)}>日志</Button>
          {row.status === 'Failed' && <Button type="link" size="small" onClick={() => retryOperation(row)}>重试</Button>}
        </Space>
      ),
    },
  ]

  return (
    <>
      <PageHead
        title="Helm 应用"
        desc="通过 Helm 操作队列异步执行真实 install/upgrade/rollback/uninstall；用户身份由队列保留并继续使用 Kubernetes impersonation，下游 RBAC 是最终权限边界。"
        extra={(
          <Space>
            <SystemFilterSwitch checked={showSystem} onChange={setShowSystem} />
            <Button icon={<ReloadOutlined />} onClick={load}>刷新</Button>
            <Button type="primary" icon={<PlusOutlined />} onClick={openInstall}>安装 Helm 应用</Button>
          </Space>
        )}
      />
      <Alert
        type="info"
        showIcon
        message="安装/升级/回滚/卸载会创建 Helm 操作任务，由后台队列调用 Helm SDK；values、history 与 Release 状态始终从真实 helm.sh/release.v1 Secret 读取。"
        style={{ marginBottom: 12 }}
      />
      <Panel
        title="已安装 Release"
        icon={<CloudUploadOutlined />}
        extra={<Input allowClear value={keyword} onChange={(event) => setKeyword(event.target.value)} placeholder="搜索应用 / Chart / Namespace" style={{ width: 280 }} />}
      >
        <Table
          rowKey={(row) => `${row.cluster}/${row.namespace}/${row.name}`}
          columns={columns}
          dataSource={filtered}
          loading={loading}
          size="middle"
          scroll={{ x: 'max-content' }}
          pagination={{ pageSize: 20, showSizeChanger: true }}
        />
      </Panel>

      <Panel
        title="最近 Helm 操作"
        icon={<CloudUploadOutlined />}
        style={{ marginTop: 14 }}
        extra={<Button size="small" icon={<ReloadOutlined />} onClick={loadOperations}>刷新操作</Button>}
      >
        <Table
          rowKey={(row) => row._id ?? row.name}
          columns={operationColumns}
          dataSource={operations}
          loading={loading}
          size="small"
          scroll={{ x: 'max-content' }}
          pagination={{ pageSize: 8, hideOnSinglePage: true }}
        />
      </Panel>

      <Modal
        title={editingRow ? `升级 Helm 应用 · ${editingRow.namespace}/${editingRow.name}` : '安装 Helm 应用'}
        open={modalOpen}
        onCancel={() => { if (!saving) { setModalOpen(false); setEditingRow(null) } }}
        onOk={submit}
        confirmLoading={saving}
        okText={saving ? (runningAction || '操作执行中…') : (editingRow ? '提交升级' : '提交安装')}
        cancelText="取消"
        maskClosable={!saving}
        width={700}
        destroyOnClose
      >
        {saving && <Alert type="info" showIcon message={runningAction || 'Helm 操作执行中'} description="操作正在后台执行并等待 Kubernetes 资源就绪，完成后会自动刷新列表。" style={{ marginBottom: 12 }} />}
        {!activeRepos.length && (
          <Alert type="warning" showIcon message="当前没有已成功刷新的 Catalog 仓库" description="请先在「Helm Chart 仓库」添加并刷新 HTTP、OCI 或 Git Catalog。" style={{ marginBottom: 12 }} />
        )}
        <Form form={form} layout="vertical" style={{ marginTop: 12 }} disabled={saving}>
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
            <Form.Item label="Release 名称" name="releaseName" rules={[{ required: true, message: '请输入 Release 名称' }]}><Input disabled={Boolean(editingRow)} placeholder="例如 nginx-demo" /></Form.Item>
            <Form.Item label="Namespace" name="namespace" rules={[{ required: true, message: '请输入 Namespace' }]}><Input disabled={Boolean(editingRow)} /></Form.Item>
            <Form.Item label="集群" name="cluster" rules={[{ required: true, message: '请输入集群' }]}><Input disabled={Boolean(editingRow)} /></Form.Item>
            <Form.Item label="Catalog 仓库" name="repo" rules={[{ required: true, message: '请选择 Catalog 仓库' }]}>
              <Select
                showSearch
                optionFilterProp="label"
                placeholder="选择仓库"
                onChange={selectRepo}
                options={activeRepos.map((repo) => ({ label: `${repo.name}（${repo.chartCount || 0} Charts）`, value: repo.name }))}
              />
            </Form.Item>
            <Form.Item label="Chart" name="chart" rules={[{ required: true, message: '请选择 Chart' }]}>
              <Select showSearch optionFilterProp="label" placeholder="选择 Chart" onChange={selectChart} options={chartOptions} />
            </Form.Item>
            <Form.Item label="版本" name="version" rules={[{ required: true, message: '请选择版本' }]}>
              <Select showSearch optionFilterProp="label" placeholder="选择版本" options={versionOptions} />
            </Form.Item>
          </div>
          <Form.Item
            label={editingRow ? '升级 values YAML（留空复用上一版本用户 values）' : 'Values YAML'}
            name="values"
            extra="必须为合法 YAML 对象；Chart 默认值由 Helm 合并，values.schema.json 由 Helm 校验。"
          >
            <Input.TextArea rows={10} className="mono" placeholder="replicaCount: 1" />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        title={`Helm 版本历史 · ${historyRow?.namespace || ''}/${historyRow?.name || ''}`}
        open={Boolean(historyRow)}
        onCancel={() => setHistoryRow(null)}
        footer={<Button onClick={() => setHistoryRow(null)}>关闭</Button>}
        width={860}
      >
        <Table
          rowKey={(row) => row.revision}
          loading={historyLoading || rollingBack}
          dataSource={revisions}
          pagination={false}
          size="small"
          columns={[
            { title: 'Revision', dataIndex: 'revision', render: (value) => <b>{value}</b> },
            { title: 'Chart', dataIndex: 'chart' },
            { title: '版本', dataIndex: 'version' },
            { title: '应用版本', dataIndex: 'appVersion', render: (value) => value || '-' },
            { title: '状态', dataIndex: 'status', render: (value) => <StatusTag value={value} /> },
            { title: '更新时间', dataIndex: 'updated', render: (value) => <span className="muted">{value || '-'}</span> },
            {
              title: '操作', key: 'op',
              render: (_, revision) => (
                historyRow && Number(revision.revision) !== Number(historyRow.revision)
                  ? <Button type="link" size="small" icon={<RollbackOutlined />} onClick={() => rollback(historyRow, revision.revision)}>回滚到此版本</Button>
                  : <span className="muted">当前版本</span>
              ),
            },
          ]}
        />
      </Modal>

      <Modal
        title={logModal.title}
        open={logModal.open}
        onCancel={() => setLogModal({ open: false, title: '', lines: [], loading: false })}
        footer={<Button onClick={() => setLogModal({ open: false, title: '', lines: [], loading: false })}>关闭</Button>}
        width={820}
      >
        {logModal.loading ? (
          <div className="muted" style={{ padding: 20 }}>正在读取 Helm 操作日志…</div>
        ) : (
          <pre className="mono" style={{ margin: 0, padding: 12, borderRadius: 8, background: '#f7f9fb', whiteSpace: 'pre-wrap', maxHeight: 480, overflow: 'auto' }}>
            {(logModal.lines || []).join('\n')}
          </pre>
        )}
      </Modal>
    </>
  )
}
