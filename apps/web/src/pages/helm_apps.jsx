import { useCallback, useEffect, useMemo, useState } from 'react'
import { Alert, Button, Form, Input, InputNumber, Modal, Progress, Select, Space, Switch, Table, Tag, message } from 'antd'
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

const parseAnnotations = (text) => {
  const raw = String(text || '').trim()
  if (!raw) return {}
  let parsed
  try {
    parsed = JSON.parse(raw)
  } catch {
    throw new Error('annotations 必须是合法的 JSON 对象')
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    throw new Error('annotations 必须是 JSON 对象')
  }
  return parsed
}

const defaultChartRow = (repo, releaseName = '') => {
  const firstChart = chartNamesOf(repo)[0] || ''
  return {
    repo: repo?.name || '',
    chart: firstChart,
    version: versionsOf(repo, firstChart)[0]?.version || '',
    releaseName,
    description: '',
    values: '',
    annotations: '',
    force: false,
    resetValues: false,
  }
}

export function HelmApps() {
  const activeCluster = useAppStore((state) => state.clusterId)
  const [showSystem, setShowSystem] = useShowSystem()
  const [rows, setRows] = useState([])
  const [repos, setRepos] = useState([])
  const [projects, setProjects] = useState([])
  const [projectFilter, setProjectFilter] = useState('')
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
  const [uninstallRow, setUninstallRow] = useState(null)
  const [uninstalling, setUninstalling] = useState(false)
  const [logModal, setLogModal] = useState({ open: false, title: '', lines: [], loading: false })
  const [form] = Form.useForm()
  const [uninstallForm] = Form.useForm()
  const watchedCharts = Form.useWatch('charts', form) || []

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
      const [appRows, repoRows, projectRows] = await Promise.all([
        fetchAll('workload', 'helm-apps', projectFilter ? { projectId: projectFilter } : {}),
        fetchAll('workload', 'catalog-repos'),
        fetchAll('security', 'projects').catch(() => []),
      ])
      setRows(appRows)
      setRepos(repoRows)
      setProjects(projectRows)
      await loadOperations()
    } catch (err) {
      message.error(err.message || '读取 Helm 应用失败')
    } finally {
      setLoading(false)
    }
  }, [loadOperations, projectFilter])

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

  const activeRepos = useMemo(
    () => repos.filter((repo) => repo.enabled !== false && Array.isArray(repo.charts) && repo.charts.length > 0),
    [repos],
  )
  const projectOptions = useMemo(
    () => projects.map((project) => ({
      label: `${project.displayName || project.name || project.code}（${project.cluster || '-'}）`,
      value: project._id ?? project.id,
    })),
    [projects],
  )

  const repoByName = (name) => activeRepos.find((repo) => repo.name === name)

  const selectChartRepo = (index, repoName) => {
    const repo = repoByName(repoName)
    const firstChart = chartNamesOf(repo)[0] || ''
    form.setFieldValue(['charts', index, 'chart'], firstChart)
    form.setFieldValue(['charts', index, 'version'], versionsOf(repo, firstChart)[0]?.version || '')
  }

  const selectChartName = (index, repoName, chartName) => {
    const repo = repoByName(repoName)
    form.setFieldValue(['charts', index, 'version'], versionsOf(repo, chartName)[0]?.version || '')
  }

  const openInstall = () => {
    setEditingRow(null)
    form.resetFields()
    const firstRepo = activeRepos[0]
    form.setFieldsValue({
      namespace: 'default',
      cluster: activeCluster || useAppStore.getState().clusterId || '',
      projectId: undefined,
      timeout: '5m',
      wait: false,
      noHooks: false,
      disableOpenAPIValidation: false,
      charts: [defaultChartRow(firstRepo)],
    })
    setModalOpen(true)
  }

  const openUpgrade = (row) => {
    setEditingRow(row)
    form.resetFields()
    const repo = activeRepos.find((item) => item.name === row.repo)
    const chartName = repo ? (chartNamesOf(repo).includes(row.chart) ? row.chart : chartNamesOf(repo)[0]) : (row.chart || '')
    const version = versionsOf(repo, chartName).some((item) => item.version === row.version)
      ? row.version
      : (versionsOf(repo, chartName)[0]?.version || row.version || '')
    form.setFieldsValue({
      namespace: row.namespace || 'default',
      cluster: row.cluster || activeCluster || '',
      projectId: row.projectId || undefined,
      timeout: '5m',
      wait: false,
      noHooks: false,
      disableOpenAPIValidation: false,
      takeOwnership: false,
      cleanupOnFail: false,
      historyMax: 5,
      charts: [{
        ...defaultChartRow(repo, row.name),
        repo: repo?.name || row.repo || '',
        chart: chartName,
        version,
        values: '',
      }],
    })
    setModalOpen(true)
  }

  const buildChartPayload = (row, { requireReleaseName = false } = {}) => {
    const releaseName = String(row.releaseName || '').trim()
    if (requireReleaseName && !releaseName) throw new Error('升级操作每个 chart 都必须填写 Release 名称')
    const item = {
      repo: row.repo,
      chartName: row.chart,
      version: row.version,
    }
    if (releaseName) item.releaseName = releaseName
    if (String(row.description || '').trim()) item.description = row.description.trim()
    if (String(row.values || '').trim()) item.values = row.values
    const annotations = parseAnnotations(row.annotations)
    if (Object.keys(annotations).length) item.annotations = annotations
    if (row.force) item.force = true
    if (row.resetValues) item.resetValues = true
    return item
  }

  const submit = async () => {
    let values
    try { values = await form.validateFields() } catch { return }
    setSaving(true)
    try {
      const charts = (values.charts || []).map((row) => buildChartPayload(row, { requireReleaseName: Boolean(editingRow) }))
      if (!charts.length) throw new Error('至少需要一个 Chart')
      const common = {
        charts,
        namespace: String(values.namespace || 'default').trim(),
        timeout: values.timeout || '5m',
        wait: Boolean(values.wait),
        noHooks: Boolean(values.noHooks),
        disableOpenAPIValidation: Boolean(values.disableOpenAPIValidation),
      }
      if (values.projectId) common.projectId = values.projectId
      if (editingRow) {
        const payload = {
          ...common,
          takeOwnership: Boolean(values.takeOwnership),
          cleanupOnFail: Boolean(values.cleanupOnFail),
          historyMax: Number(values.historyMax) || 5,
        }
        const res = await runResourceAction('workload', 'helm-apps', editingRow, 'upgrade', payload)
        setRunningAction(`正在升级 ${editingRow.namespace}/${editingRow.name}…`)
        const done = await waitForHelmOperation(res?.operation, editingRow.cluster)
        const releases = done?.result?.releases || []
        message.success(`Helm 升级成功，共 ${releases.length || 1} 个 Release`)
      } else {
        setRunningAction(`正在安装 ${common.namespace} 中的 ${charts.length} 个 Chart…`)
        const operation = await createResource('workload', 'helm-operations', {
          action: 'install',
          cluster: String(values.cluster || '').trim(),
          ...common,
        })
        const done = await waitForHelmOperation(operation, String(values.cluster || '').trim())
        const releases = done?.result?.releases || []
        message.success(`Helm 安装成功，共 ${releases.length || charts.length} 个 Release`)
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
      content: `确定回滚到 revision ${revision} 吗？将读取目标 revision 的 Chart 与用户 values，通过 helm upgrade 生成新 revision（不再调用 Helm 原生 rollback）。`,
      okText: '提交回滚',
      okButtonProps: { danger: true },
      onOk: async () => {
        setRollingBack(true)
        try {
          const res = await runResourceAction('workload', 'helm-apps', row, 'rollback', { revision })
          const done = await waitForHelmOperation(res?.operation, row.cluster)
          message.success(`已回滚到 revision ${revision}，新 revision ${done?.result?.newRevision || done?.result?.release?.revision || '-'}`)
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

  const openUninstall = (row) => {
    setUninstallRow(row)
    uninstallForm.setFieldsValue({
      dryRun: false,
      keepHistory: false,
      noHooks: false,
      timeout: '5m',
      description: 'Uninstalled by Kcloude',
    })
  }

  const submitUninstall = async () => {
    let values
    try { values = await uninstallForm.validateFields() } catch { return }
    setUninstalling(true)
    try {
      const res = await runResourceAction('workload', 'helm-apps', uninstallRow, 'uninstall', {
        dryRun: Boolean(values.dryRun),
        keepHistory: Boolean(values.keepHistory),
        noHooks: Boolean(values.noHooks),
        timeout: values.timeout || '5m',
        description: values.description || 'Uninstalled by Kcloude',
      })
      const done = await waitForHelmOperation(res?.operation, uninstallRow.cluster)
      if (values.dryRun) {
        message.success('卸载 dryRun 已完成，未产生任何变更')
      } else {
        message.success('Helm 应用已卸载')
      }
      setUninstallRow(null)
      await load()
    } catch (err) {
      message.error(err.message || '卸载失败')
      await loadOperations()
    } finally {
      setUninstalling(false)
    }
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
                openUninstall(row)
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
        extra={(
          <Space>
            <Select
              allowClear
              showSearch
              optionFilterProp="label"
              placeholder="按 Project 筛选"
              style={{ width: 240 }}
              value={projectFilter || undefined}
              onChange={(value) => setProjectFilter(value || '')}
              options={projectOptions}
            />
            <Input allowClear value={keyword} onChange={(event) => setKeyword(event.target.value)} placeholder="搜索应用 / Chart / Namespace" style={{ width: 260 }} />
          </Space>
        )}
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
        width={900}
        destroyOnClose
      >
        {saving && <Alert type="info" showIcon message={runningAction || 'Helm 操作执行中'} description="操作正在后台执行并等待 Kubernetes 资源就绪，完成后会自动刷新列表。" style={{ marginBottom: 12 }} />}
        {!activeRepos.length && (
          <Alert type="warning" showIcon message="当前没有可用（已启用且含 Chart）的 Catalog 仓库" description="请先在「Helm Chart 仓库」启用并刷新 HTTP、OCI 或 Git Catalog。" style={{ marginBottom: 12 }} />
        )}
        <Form form={form} layout="vertical" style={{ marginTop: 12 }} disabled={saving}>
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr 1fr' }}>
            <Form.Item label="Namespace" name="namespace" rules={[{ required: true, message: '请输入 Namespace' }]}><Input disabled={Boolean(editingRow)} /></Form.Item>
            <Form.Item label="集群" name="cluster" rules={[{ required: true, message: '请输入集群' }]}><Input disabled={Boolean(editingRow)} /></Form.Item>
            <Form.Item label="Project（可选）" name="projectId">
              <Select allowClear showSearch optionFilterProp="label" placeholder="选择 Project" options={projectOptions} />
            </Form.Item>
          </div>
          <Form.List name="charts">
            {(fields, { add, remove }) => (
              <div>
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 8 }}>
                  <b>Charts（按顺序执行，CRD Chart 请放在前面）</b>
                  <Button size="small" icon={<PlusOutlined />} onClick={() => add(defaultChartRow(activeRepos[0]))}>添加 Chart</Button>
                </div>
                {fields.map((field) => {
                  const row = watchedCharts[field.name] || {}
                  const repo = repoByName(row.repo)
                  const chartOptions = chartNamesOf(repo).map((name) => ({ label: name, value: name }))
                  const versionOptions = versionsOf(repo, row.chart).map((item) => ({
                    label: `${item.version}${item.appVersion ? `（App ${item.appVersion}）` : ''}`,
                    value: item.version,
                  }))
                  return (
                    <div key={field.key} style={{ border: '1px solid #e6ebf1', borderRadius: 8, padding: 10, marginBottom: 10 }}>
                      <div className="grid" style={{ gridTemplateColumns: '1.2fr 1fr 1fr 1fr', gap: 8 }}>
                        <Form.Item label="Catalog 仓库" name={[field.name, 'repo']} rules={[{ required: true, message: '选择仓库' }]} style={{ marginBottom: 8 }}>
                          <Select
                            showSearch
                            optionFilterProp="label"
                            onChange={(value) => selectChartRepo(field.name, value)}
                            options={activeRepos.map((item) => ({ label: `${item.name}（${item.chartCount || 0} Charts）`, value: item.name }))}
                          />
                        </Form.Item>
                        <Form.Item label="Chart" name={[field.name, 'chart']} rules={[{ required: true, message: '选择 Chart' }]} style={{ marginBottom: 8 }}>
                          <Select showSearch optionFilterProp="label" onChange={(value) => selectChartName(field.name, row.repo, value)} options={chartOptions} />
                        </Form.Item>
                        <Form.Item label="版本" name={[field.name, 'version']} rules={[{ required: true, message: '选择版本' }]} style={{ marginBottom: 8 }}>
                          <Select showSearch optionFilterProp="label" options={versionOptions} />
                        </Form.Item>
                        <Form.Item
                          label="Release 名称"
                          name={[field.name, 'releaseName']}
                          rules={editingRow ? [{ required: true, message: '请输入 Release 名称' }] : []}
                          style={{ marginBottom: 8 }}
                        >
                          <Input placeholder={editingRow ? '必填' : '留空自动生成'} />
                        </Form.Item>
                      </div>
                      <div className="grid" style={{ gridTemplateColumns: '1fr 1fr', gap: 8 }}>
                        <Form.Item label="描述" name={[field.name, 'description']} style={{ marginBottom: 8 }}>
                          <Input placeholder="可选" />
                        </Form.Item>
                        <Form.Item label="Annotations（JSON 对象）" name={[field.name, 'annotations']} style={{ marginBottom: 8 }}>
                          <Input placeholder='{"example.com/key":"value"}' />
                        </Form.Item>
                      </div>
                      <Form.Item label="Values YAML" name={[field.name, 'values']} style={{ marginBottom: 8 }}>
                        <Input.TextArea rows={4} className="mono" placeholder="replicaCount: 1" />
                      </Form.Item>
                      {editingRow && (
                        <Space size={20} style={{ marginBottom: 4 }}>
                          <Form.Item label="force" name={[field.name, 'force']} valuePropName="checked" style={{ marginBottom: 0 }}>
                            <Switch />
                          </Form.Item>
                          <Form.Item label="resetValues" name={[field.name, 'resetValues']} valuePropName="checked" style={{ marginBottom: 0 }}>
                            <Switch />
                          </Form.Item>
                        </Space>
                      )}
                      <div>
                        <Button type="text" danger disabled={fields.length <= 1} onClick={() => remove(field.name)}>删除 Chart</Button>
                      </div>
                    </div>
                  )
                })}
              </div>
            )}
          </Form.List>
          <div className="grid" style={{ gridTemplateColumns: '1fr 1fr 1fr 1fr', gap: 12 }}>
            <Form.Item label="timeout" name="timeout"><Input placeholder="5m" /></Form.Item>
            <Form.Item label="wait" name="wait" valuePropName="checked"><Switch /></Form.Item>
            <Form.Item label="noHooks" name="noHooks" valuePropName="checked"><Switch /></Form.Item>
            <Form.Item label="disableOpenAPIValidation" name="disableOpenAPIValidation" valuePropName="checked"><Switch /></Form.Item>
          </div>
          {editingRow && (
            <div className="grid" style={{ gridTemplateColumns: '1fr 1fr 1fr', gap: 12 }}>
              <Form.Item label="takeOwnership" name="takeOwnership" valuePropName="checked"><Switch /></Form.Item>
              <Form.Item label="cleanupOnFail" name="cleanupOnFail" valuePropName="checked"><Switch /></Form.Item>
              <Form.Item label="historyMax" name="historyMax"><InputNumber style={{ width: '100%' }} min={1} /></Form.Item>
            </div>
          )}
          <div className="muted" style={{ fontSize: 12 }}>
            {editingRow
              ? '升级恒为「不存在则安装」（install=true）；未填 values 使用 Chart 默认值，不再隐式复用上一版本 values；resetValues=true 重置为 Chart 默认值。'
              : '单 Chart 且 Release 名称为空时由 Helm 自动生成名称；多 Chart 按数组顺序逐个执行，失败即停并报告已完成项。'}
          </div>
        </Form>
      </Modal>

      <Modal
        title={`卸载 Helm 应用 · ${uninstallRow?.namespace || ''}/${uninstallRow?.name || ''}`}
        open={Boolean(uninstallRow)}
        onCancel={() => { if (!uninstalling) setUninstallRow(null) }}
        onOk={submitUninstall}
        confirmLoading={uninstalling}
        okText="提交卸载"
        okButtonProps={{ danger: true }}
        cancelText="取消"
        width={560}
        destroyOnClose
      >
        <Form form={uninstallForm} layout="vertical" style={{ marginTop: 12 }} disabled={uninstalling}>
          <div className="grid" style={{ gridTemplateColumns: '1fr 1fr 1fr', gap: 12 }}>
            <Form.Item label="dryRun" name="dryRun" valuePropName="checked"><Switch /></Form.Item>
            <Form.Item label="keepHistory" name="keepHistory" valuePropName="checked"><Switch /></Form.Item>
            <Form.Item label="noHooks" name="noHooks" valuePropName="checked"><Switch /></Form.Item>
          </div>
          <Form.Item label="timeout" name="timeout"><Input placeholder="5m" /></Form.Item>
          <Form.Item label="description" name="description"><Input /></Form.Item>
          <div className="muted" style={{ fontSize: 12 }}>dryRun=true 不产生任何变更且不删除应用记录；keepHistory=true 保留 Release 历史；只卸载当前行对应的 Release，不删除命名空间。</div>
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
