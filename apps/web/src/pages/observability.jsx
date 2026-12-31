import { useEffect, useMemo, useState } from 'react'
import { Alert, Button, Checkbox, Form, Input, Modal, Popconfirm, Select, Segmented, Spin, Table, Tabs, Tag, message } from 'antd'
import {
  BellOutlined,
  CloudUploadOutlined,
  DeleteOutlined,
  DownloadOutlined,
  EditOutlined,
  LineChartOutlined,
  PlusOutlined,
  ReloadOutlined,
  SearchOutlined,
  SyncOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons'
import { DataTablePage, PageHead, Panel, RowActions, StatusTag, showActionOutput } from '../components/ui.jsx'
import {
  createResource,
  downloadCsv,
  fetchAll,
  fetchMetrics,
  listResource,
  removeLiveResource,
  resourceFetcher,
  runResourceAction,
  updateLiveResource,
} from '../api/client'
import {
  configureObservabilityStack,
  createAlertmanagerSilence,
  createGrafanaTicket,
  deleteAlertmanagerSilence,
  fetchAlertmanagerAlerts,
  fetchAlertmanagerSilences,
  fetchKubernetesEvents,
  fetchMonitoringOverview,
  fetchObservabilityStacks,
  installObservabilityStack,
  removeObservabilityCrds,
  syncAlertmanager,
  uninstallObservabilityStack,
} from '../api/observability.js'
import { useAppStore } from '../store/useAppStore'

const fetchAlertEvents = resourceFetcher('observability', 'alert-events')

const CRD_DEFAULT_SPECS = {
  'prometheus-rules': {
    groups: [{
      name: 'kcloude-example',
      rules: [{ alert: 'ExampleAlert', expr: 'vector(1)', for: '5m', labels: { severity: 'warning' }, annotations: { summary: '示例告警' } }],
    }],
  },
  'service-monitors': {
    selector: { matchLabels: { app: 'example-app' } },
    endpoints: [{ port: 'metrics', interval: '30s' }],
  },
  'pod-monitors': {
    selector: { matchLabels: { app: 'example-app' } },
    podMetricsEndpoints: [{ port: 'metrics', interval: '30s' }],
  },
  'alertmanager-configs': {
    route: { receiver: 'ops', groupBy: ['namespace'], groupWait: '30s', groupInterval: '5m', repeatInterval: '12h', matchers: [] },
    receivers: [{
      name: 'ops',
      webhookConfigs: [{ url: 'https://example.com/webhook', sendResolved: true }],
    }],
  },
  'log-flows': {
    match: [{ select: {} }],
    filters: [{ record_transformer: { records: [{ cluster: 'local' }] } }],
    outputRefs: ['example-output'],
  },
  'log-outputs': {
    kafka: { brokers: 'kafka:9092', default_topic: 'kcloudde.logs', format: { type: 'json' } },
  },
  'cluster-log-flows': {
    match: [{ select: {} }],
    filters: [{ record_transformer: { records: [{ cluster: 'local' }] } }],
    globalOutputRefs: ['example-cluster-output'],
  },
  'cluster-log-outputs': {
    elasticsearch: { host: 'elasticsearch.example.com', port: 9200, scheme: 'http' },
  },
}

function numberValue(value) {
  const number = Number(value)
  return Number.isFinite(number) ? number : 0
}

function formatBytes(value) {
  let bytes = numberValue(value)
  if (bytes < 1024) return `${bytes.toFixed(0)} B`
  const units = ['KiB', 'MiB', 'GiB', 'TiB']
  let index = -1
  do {
    bytes /= 1024
    index += 1
  } while (bytes >= 1024 && index < units.length - 1)
  return `${bytes.toFixed(bytes >= 10 ? 1 : 2)} ${units[index]}`
}

function formatCores(value) {
  return `${numberValue(value).toFixed(3)} 核`
}

function displayTime(value) {
  if (!value) return '-'
  const text = String(value)
  if (/^\d{4}-\d{2}-\d{2}[ T]\d{2}:\d{2}:\d{2}$/.test(text)) return text.replace('T', ' ')
  const parsed = new Date(text)
  if (Number.isNaN(parsed.getTime())) return text
  return parsed.toLocaleString('zh-CN', { hour12: false })
}

function formatLocalDateTime(date) {
  const pad = (n) => String(n).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`
}

function buildTimeWindow(range, customStart = '', customEnd = '') {
  if (range === 'all') return {}
  if (range === 'custom') {
    return { start: customStart.trim() || undefined, end: customEnd.trim() || undefined }
  }
  const hours = { '1h': 1, '6h': 6, '24h': 24, '7d': 24 * 7 }[range] || 1
  const end = new Date()
  const start = new Date(end.getTime() - hours * 3600 * 1000)
  return { start: formatLocalDateTime(start), end: formatLocalDateTime(end) }
}

function formatMatchers(matchers) {
  if (!Array.isArray(matchers) || matchers.length === 0) return '-'
  return matchers.map((matcher) => `${matcher.name || '?'}=${matcher.value ?? '?'}`).join(', ')
}

function conditionTags(object) {
  const conditions = object?.status?.conditions
  if (!Array.isArray(conditions) || conditions.length === 0) {
    return <span className="muted">暂无状态</span>
  }
  return (
    <div style={{ display: 'flex', gap: 4, flexWrap: 'wrap' }}>
      {conditions.slice(0, 3).map((condition, index) => (
        <Tag
          key={`${condition.type || 'condition'}-${index}`}
          color={condition.status === 'True' ? 'green' : condition.status === 'False' ? 'red' : 'default'}
          bordered={false}
        >
          {condition.type || 'Condition'}: {condition.status || '-'}
        </Tag>
      ))}
    </div>
  )
}

function Sparkline({ points, color = '#1f8a5b', height = 54 }) {
  if (!points || points.length < 2) return <div style={{ height }} />
  const width = 240
  const max = Math.max(...points)
  const min = Math.min(...points)
  const span = max - min || 1
  const coords = points.map((point, index) => `${(index / (points.length - 1)) * width},${height - 6 - ((point - min) / span) * (height - 12)}`).join(' ')
  return (
    <svg viewBox={`0 0 ${width} ${height}`} preserveAspectRatio="none" style={{ width: '100%', height }}>
      <polygon points={`0,${height} ${coords} ${width},${height}`} fill={color} opacity="0.10" />
      <polyline points={coords} fill="none" stroke={color} strokeWidth="2" strokeLinejoin="round" strokeLinecap="round" />
    </svg>
  )
}

const STACK_LABELS = {
  monitoring: 'Monitoring（Prometheus + Grafana + Alertmanager）',
  logging: 'Logging（Fluent Bit + Logging Operator）',
  'alerting-drivers': '告警驱动（MS Teams / 阿里云短信）',
}

// 集群级默认通知的初始模板：Alertmanager 根配置，接收没有命名空间标签的告警。
const DEFAULT_ALERTMANAGER_CONFIG = `global:
  resolve_timeout: 5m
route:
  receiver: ops
  group_by: ['namespace']
  group_wait: 30s
  group_interval: 5m
  repeat_interval: 12h
receivers:
  - name: ops
    email_configs:
      - to: ops@example.com
`

function StackStatusCard({ component, item, busy, onInstall, onUninstall, onRemoveCrds, extra = [] }) {
  const installed = Boolean(item?.installed)
  const ready = Boolean(item?.ready)
  const workloads = Array.isArray(item?.workloads) ? item.workloads : []
  const readyWorkloads = workloads.filter((workload) => workload.ready).length
  const missingCRDs = Array.isArray(item?.crds?.missing) ? item.crds.missing : []
  const crdsInstalled = Boolean(item?.crdsInstalled)
  const hasCRDs = component !== 'alerting-drivers'
  const job = item?.job
  const pending = job?.status === 'Pending' || busy
  const state = ready ? 'Ready' : installed ? 'Pending' : item?.error ? 'Error' : 'NotInstalled'
  return (
    <section className="panel mini-card">
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8 }}>
        <div className="label"><CloudUploadOutlined /> {STACK_LABELS[component] || component}</div>
        <StatusTag value={state} />
      </div>
      <div className="value" style={{ fontSize: 20 }}>
        {installed ? (item?.version || '版本未知') : hasCRDs && crdsInstalled ? '未安装（CRD 保留）' : '未安装'}
      </div>
      <div className="foot">
        {hasCRDs ? `CRD ${crdsInstalled ? '已安装' : '未安装'}${installed && missingCRDs.length ? `（缺少 ${missingCRDs.length} 个）` : ''}` : '无 CRD'}
        {' · '}工作负载 {readyWorkloads}/{workloads.length}
      </div>
      {component === 'logging' && (
        <div className="foot">默认 Kafka 采集链路：{item?.ingestConfigured ? '已配置' : '未配置'}</div>
      )}
      {item?.error && <div style={{ color: '#c0392b', fontSize: 12, marginTop: 6 }}>{item.error}</div>}
      {job && <div className="foot">任务 {job.status}：{job.message || '-'}</div>}
      <div style={{ display: 'flex', gap: 8, marginTop: 12, flexWrap: 'wrap' }}>
        {!installed && (
          <Button type="primary" size="small" loading={pending} onClick={onInstall}>安装</Button>
        )}
        {installed && (
          <>
            <Button size="small" loading={pending} onClick={onInstall}>升级/修复</Button>
            <Button danger size="small" loading={pending} onClick={onUninstall}>卸载</Button>
            {extra}
          </>
        )}
        {!installed && hasCRDs && crdsInstalled && (
          <Popconfirm
            title="删除 CRD"
            description="将卸载 CRD chart 并删除其清单内的 CRD，集群中全部告警规则、日志流水线等自定义资源会一并删除。"
            okText="删除 CRD"
            okButtonProps={{ danger: true }}
            cancelText="取消"
            onConfirm={onRemoveCrds}
          >
            <Button danger size="small" loading={pending}>删除 CRD</Button>
          </Popconfirm>
        )}
      </div>
    </section>
  )
}

export function Monitoring() {
  const clusterId = useAppStore((state) => state.clusterId)
  const [range, setRange] = useState('1h')
  const [refreshing, setRefreshing] = useState(false)
  const [clusters, setClusters] = useState([])
  const [stacks, setStacks] = useState(null)
  const [stackError, setStackError] = useState('')
  const [overview, setOverview] = useState(null)
  const [overviewError, setOverviewError] = useState('')
  const [gatewayMetrics, setGatewayMetrics] = useState(null)
  const [stackBusy, setStackBusy] = useState('')
  const [refreshTick, setRefreshTick] = useState(0)
  const [notifyOpen, setNotifyOpen] = useState(false)
  const [notifyForm] = Form.useForm()

  const load = async (selectedRange) => {
    let clusterRows = clusters
    try {
      const response = await listResource('cluster', 'clusters', { page: 1, pageSize: 100 })
      clusterRows = response.data || []
      setClusters(clusterRows)
    } catch {
      clusterRows = []
    }
    if (!clusterId) {
      setStacks(null)
      setOverview(null)
      setGatewayMetrics(null)
      setStackError('')
      setOverviewError('请先在顶部选择一个已导入的集群')
      return { stackOk: false, overviewOk: false, clusterCount: clusterRows.length }
    }
    const [stackResult, overviewResult, gatewayResult] = await Promise.allSettled([
      fetchObservabilityStacks(clusterId),
      fetchMonitoringOverview(clusterId, selectedRange),
      fetchMetrics(selectedRange),
    ])
    let stackOk = false
    if (stackResult.status === 'fulfilled') {
      setStacks(stackResult.value)
      setStackError('')
      stackOk = true
    } else {
      setStacks(null)
      setStackError(stackResult.reason?.message || '读取组件状态失败')
    }
    let overviewOk = false
    if (overviewResult.status === 'fulfilled') {
      setOverview(overviewResult.value)
      setOverviewError('')
      overviewOk = true
    } else {
      setOverview(null)
      setOverviewError(overviewResult.reason?.message || 'Prometheus 指标不可用')
    }
    if (gatewayResult.status === 'fulfilled') setGatewayMetrics(gatewayResult.value)
    else setGatewayMetrics(null)
    return { stackOk, overviewOk, clusterCount: clusterRows.length }
  }

  useEffect(() => {
    const onChanged = () => setRefreshTick((tick) => tick + 1)
    window.addEventListener('kcloudde:data-changed', onChanged)
    return () => window.removeEventListener('kcloudde:data-changed', onChanged)
  }, [])

  useEffect(() => {
    load(range).catch(() => {})
  }, [range, clusterId, refreshTick])

  const refresh = async () => {
    setRefreshing(true)
    try {
      const result = await load(range)
      if (result.overviewOk) message.success('监控仪表盘已按真实 Prometheus 指标刷新')
      else message.warning(result.overviewOk === false ? '刷新完成，但监控指标不可用，请检查 Monitoring 组件或 Prometheus 连接' : '刷新完成')
    } catch (err) {
      message.error(err.message || '刷新失败')
    } finally {
      setRefreshing(false)
    }
  }

  const runStackAction = async (component, action, values) => {
    setStackBusy(`${component}:${action}`)
    try {
      if (action === 'install') await installObservabilityStack(clusterId, component, undefined, values)
      else if (action === 'remove-crds') await removeObservabilityCrds(clusterId, component)
      else if (action === 'configure') await configureObservabilityStack(clusterId, component, values)
      else await uninstallObservabilityStack(clusterId, component)
      const labels = { install: '安装任务已提交', uninstall: '卸载任务已提交', 'remove-crds': '删除 CRD 任务已提交', configure: '配置更新任务已提交' }
      message.success(labels[action] || '任务已提交')
      setRefreshTick((tick) => tick + 1)
    } catch (err) {
      message.error(err.message || '组件操作失败')
    } finally {
      setStackBusy('')
    }
  }

  // 卸载只移除 Helm release：命名空间、CRD 以及用户创建的告警规则、日志流水线都会保留。
  const confirmUninstall = (component) => {
    Modal.confirm({
      title: `卸载 ${STACK_LABELS[component] || component}`,
      content: `将卸载集群 ${clusterId} 中该组件的 Helm release。系统命名空间、CRD，以及已创建的告警规则、日志流水线等自定义资源都会保留；需要彻底清理时再使用「删除 CRD」。`,
      okText: '确认卸载',
      okButtonProps: { danger: true },
      cancelText: '取消',
      onOk: () => runStackAction(component, 'uninstall'),
    })
  }

  const openDefaultNotify = () => {
    const current = stacks?.monitoring?.userOverrides?.['alertmanager.config']
    notifyForm.setFieldsValue({ config: typeof current === 'string' && current.trim() ? current : DEFAULT_ALERTMANAGER_CONFIG })
    setNotifyOpen(true)
  }

  const saveDefaultNotify = async () => {
    const values = await notifyForm.validateFields().catch(() => null)
    if (!values) return
    setNotifyOpen(false)
    await runStackAction('monitoring', 'configure', { 'alertmanager.config': values.config })
  }

  const openGrafana = async () => {
    try {
      const ticket = await createGrafanaTicket(clusterId)
      window.open(`${ticket.path}?ticket=${encodeURIComponent(ticket.ticket)}`, '_blank', 'noopener')
    } catch (err) {
      message.error(err.message || '无法打开 Grafana')
    }
  }

  const kpis = overview?.kpis || {}
  const sparklines = overview?.sparklines || {}
  const restricted = Boolean(overview?.restricted)
  // 后端对没有数据的指标返回 null：显示为「—」，与真实的 0 区分。
  const kpiText = (value, format) => (value === null || value === undefined ? '—' : format(value))
  const percentText = (value) => `${numberValue(value).toFixed(1)}%`
  const countText = (value) => numberValue(value).toFixed(0)
  const prometheusCards = overview ? (restricted ? [
    { label: 'Project CPU 使用', value: kpiText(kpis.projectCPU, formatCores), points: [], sub: kpis.projectCPUPercent == null ? 'Project 内容器 CPU' : `占 Project 请求量 ${percentText(kpis.projectCPUPercent)}`, color: '#1f8a5b' },
    { label: 'Project 内存使用', value: kpiText(kpis.projectMemory, formatBytes), points: [], sub: kpis.projectMemoryPercent == null ? 'Project 内容器内存' : `占 Project 请求量 ${percentText(kpis.projectMemoryPercent)}`, color: '#3b82c4' },
    { label: 'Project Pod 数', value: kpiText(kpis.pods, countText), points: [], sub: 'kube_pod_info（Project 内）', color: '#1f8a5b' },
  ] : [
    { label: 'CPU 使用率', value: kpiText(kpis.cpuPercent, percentText), points: sparklines.cpuPercent, sub: 'Prometheus 节点指标', color: '#1f8a5b' },
    { label: '内存使用率', value: kpiText(kpis.memoryPercent, percentText), points: sparklines.memoryPercent, sub: 'Prometheus 节点指标', color: '#3b82c4' },
    { label: '磁盘使用率', value: kpiText(kpis.diskPercent, percentText), points: [], sub: '根分区容量', color: '#e8a23a' },
    { label: '网络接收速率', value: kpiText(kpis.networkReceiveBytes, (value) => `${formatBytes(value)}/s`), points: sparklines.networkReceiveBytes, sub: '节点网络接收', color: '#7c5cbf' },
    { label: '节点数', value: kpiText(kpis.nodes, countText), points: [], sub: 'kube_node_info', color: '#1f8a5b' },
    { label: 'Pod 数', value: kpiText(kpis.pods, countText), points: [], sub: 'kube_pod_info', color: '#1f8a5b' },
  ]) : []
  const gatewayCards = gatewayMetrics ? [
    {
      label: '网关请求 QPS',
      value: numberValue(gatewayMetrics.qps).toLocaleString('zh-CN', { maximumFractionDigits: 2 }),
      points: gatewayMetrics.qpsSeries,
      sub: 'Kcloude 自有 API 网关指标',
      color: '#5b6875',
    },
    {
      label: '网关 P99 延迟',
      value: `${Math.round(numberValue(gatewayMetrics.p99))} ms`,
      points: gatewayMetrics.p99Series,
      sub: 'Kcloude 自有 API 网关指标',
      color: '#d9534f',
    },
  ] : []
  const cards = [...prometheusCards, ...gatewayCards]
  const usesResourceRequests = overview?.resourceMetricSource === 'requests'
  const resourceMetricNote = usesResourceRequests
    ? '当前集群没有可用的 cAdvisor 容器使用量，以下展示 kube-state-metrics 的真实 CPU / 内存资源请求。'
    : '以下展示 Prometheus 采集的容器 CPU / 内存使用量。'

  return (
    <>
      <PageHead
        title="监控中心"
        desc="Monitoring、Grafana、Alertmanager、Prometheus 与 Logging 均为真实组件状态；资源指标优先取集群内 Prometheus，未安装组件时回退到 PROMETHEUS_URL，网关 QPS/P99 属于 Kcloude 自有功能并继续保留。"
        extra={
          <>
            <Segmented
              options={[
                { label: '近 1 小时', value: '1h' },
                { label: '近 6 小时', value: '6h' },
                { label: '近 24 小时', value: '24h' },
              ]}
              value={range}
              onChange={setRange}
            />
            <Button icon={<ReloadOutlined />} loading={refreshing} onClick={refresh}>刷新</Button>
          </>
        }
      />
      {!clusterId && <Alert type="warning" showIcon message="请先在顶部选择已导入集群" style={{ marginBottom: 14 }} />}
      <Panel title="可观测性组件与采集链路" icon={<CloudUploadOutlined />} style={{ marginBottom: 14 }}>
        {stackError && <Alert type="warning" showIcon message={stackError} style={{ marginBottom: 12 }} />}
        <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(290px, 1fr))', gap: 12 }}>
          {['monitoring', 'logging', 'alerting-drivers'].map((component) => (
            <StackStatusCard
              key={component}
              component={component}
              item={stacks?.[component]}
              busy={stackBusy.startsWith(`${component}:`)}
              onInstall={() => runStackAction(component, 'install')}
              onUninstall={() => confirmUninstall(component)}
              onRemoveCrds={() => runStackAction(component, 'remove-crds')}
              extra={component === 'monitoring' ? [
                <Button key="grafana" size="small" icon={<LineChartOutlined />} onClick={openGrafana}>打开 Grafana</Button>,
                <Button key="notify" size="small" icon={<BellOutlined />} onClick={openDefaultNotify}>默认通知</Button>,
              ] : []}
            />
          ))}
        </div>
      </Panel>
      {overviewError && clusterId && <Alert type="warning" showIcon message={overviewError} style={{ marginBottom: 14 }} />}
      {overview?.restricted && (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 14 }}
          message="当前账号只统计所属 Project 内的指标；节点、磁盘、网络等集群级指标不在可访问范围内，显示为「—」。"
        />
      )}
      {overview?.source === 'external' && (
        <Alert type="info" showIcon style={{ marginBottom: 14 }} message="当前指标来自外部 Prometheus（PROMETHEUS_URL），集群内未安装 Monitoring 组件。" />
      )}
      {cards.length > 0 && (
        <div className="grid stat-grid" style={{ gridTemplateColumns: 'repeat(auto-fit, minmax(190px, 1fr))', marginBottom: 14 }}>
          {cards.map((card) => (
            <section className="panel mini-card" key={card.label}>
              <div className="label">{card.label}</div>
              <div style={{ display: 'flex', alignItems: 'flex-end', justifyContent: 'space-between', gap: 10 }}>
                <div>
                  <div className="value">{card.value}</div>
                  <div className="foot">{card.sub}</div>
                </div>
                <div style={{ flex: 1, minWidth: 60 }}><Sparkline points={card.points} color={card.color} /></div>
              </div>
            </section>
          ))}
        </div>
      )}
      {overview && <div className="muted" style={{ fontSize: 12, margin: '0 0 10px' }}>{resourceMetricNote}</div>}
      <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
        <Panel title="命名空间资源用量（Top 5）">
          <Table
            rowKey="name"
            size="small"
            pagination={false}
            dataSource={overview?.namespaces || []}
            locale={{ emptyText: overviewError ? 'Prometheus 指标不可用' : '暂无命名空间指标' }}
            columns={[
              { title: 'Namespace', dataIndex: 'name', render: (value) => <span className="mono">{value}</span> },
              { title: usesResourceRequests ? 'CPU 请求' : 'CPU 使用', dataIndex: 'cpuCores', render: (value) => formatCores(value) },
              { title: usesResourceRequests ? '内存请求' : '内存使用', dataIndex: 'memoryBytes', render: (value) => formatBytes(value) },
            ]}
          />
        </Panel>
        <Panel title="工作负载资源用量（Top 20）">
          <Table
            rowKey={(row) => `${row.namespace}/${row.pod}`}
            size="small"
            pagination={{ pageSize: 8, hideOnSinglePage: true }}
            dataSource={overview?.workloads || []}
            locale={{ emptyText: overviewError ? 'Prometheus 指标不可用' : '暂无工作负载指标' }}
            columns={[
              { title: 'Namespace', dataIndex: 'namespace' },
              { title: 'Pod', dataIndex: 'pod', render: (value) => <span className="mono">{value}</span> },
              { title: usesResourceRequests ? 'CPU 请求' : 'CPU 使用', dataIndex: 'cpuCores', render: (value) => formatCores(value) },
              { title: usesResourceRequests ? '内存请求' : '内存使用', dataIndex: 'memoryBytes', render: (value) => formatBytes(value) },
            ]}
          />
        </Panel>
      </div>
      <Modal
        title="集群级默认通知（Alertmanager）"
        open={notifyOpen}
        onCancel={() => setNotifyOpen(false)}
        onOk={saveDefaultNotify}
        okText="保存并生效"
        cancelText="取消"
        width={720}
        destroyOnClose
      >
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 10 }}
          message="这是 Alertmanager 的根配置：接收没有命名空间标签的告警（例如节点级告警），以及未被各命名空间 AlertmanagerConfig 接管的告警。保存后通过 Helm 升级生效，并随组件升级保留。"
        />
        <Form form={notifyForm} layout="vertical">
          <Form.Item name="config" rules={[{ required: true, message: '请输入 Alertmanager 配置' }]} extra="YAML 格式，与 chart 的 alertmanager.config 相同。">
            <Input.TextArea rows={16} className="mono" style={{ fontSize: 12 }} />
          </Form.Item>
        </Form>
      </Modal>
    </>
  )
}

export function AlertRules() {
  const clusterId = useAppStore((state) => state.clusterId)
  return (
    <>
      <PageHead
        title="告警规则"
        desc="告警规则就是集群中的 PrometheusRule，由 Prometheus 统一评估；触发后的通知与静默由 Alertmanager 决定（通知配置见「Alertmanager」页）。"
      />
      {!clusterId && <Alert type="warning" showIcon message="请先在顶部选择集群" style={{ marginBottom: 14 }} />}
      <CrdResourceManager
        resource="prometheus-rules"
        label="PrometheusRule"
        description="列表、状态与写入均来自集群中的真实 PrometheusRule；表达式留空的规则不会保存，更复杂的写法请切换到 JSON 编辑。"
        specTemplate={CRD_DEFAULT_SPECS['prometheus-rules']}
        editor={prometheusRuleEditor}
      />
    </>
  )
}

export function AlertEvents() {
  const ackAll = async () => {
    try {
      const rows = await fetchAll('observability', 'alert-events', { filters: { status: 'Firing' } })
      if (!rows.length) {
        message.info('当前没有待确认的告警')
        return
      }
      for (const row of rows) {
        await runResourceAction('observability', 'alert-events', row, 'ack')
      }
      message.success(`已确认 ${rows.length} 条告警`)
    } catch (err) {
      message.error(err.message || '确认告警失败')
    }
  }

  const columns = [
    { title: '触发时间', dataIndex: 'time', width: 170, render: (value) => <span className="muted">{value}</span> },
    { title: '规则', dataIndex: 'rule', render: (value) => <b>{value}</b> },
    { title: '告警对象', dataIndex: 'target', render: (value) => <span className="mono" style={{ fontSize: 12 }}>{value}</span> },
    { title: '集群', dataIndex: 'cluster' },
    { title: '命名空间', dataIndex: 'namespace', render: (value) => value || '-' },
    { title: '级别', dataIndex: 'severity', render: (value) => <span style={{ color: value === '严重' ? '#d9534f' : '#c5821e', fontWeight: 600 }}>{value}</span> },
    { title: '当前值', dataIndex: 'value' },
    { title: '状态', dataIndex: 'status', render: (value, row) => <div style={{ display: 'flex', gap: 4 }}><StatusTag value={value} />{row.silenced && <Tag color="orange" bordered={false}>已静默</Tag>}</div> },
    { title: '来源', dataIndex: 'source', render: (value) => value === 'alertmanager' ? 'Alertmanager' : value || '-' },
    {
      title: '操作',
      key: 'op',
      render: (_, row) => (
        <RowActions
          items={['查看详情', '静默 1 小时', '查看关联日志', '删除']}
          resource={{ module: 'observability', resource: 'alert-events', row }}
          actionMap={{ '静默 1 小时': 'silence' }}
          onAction={async (label) => {
            if (label === '查看关联日志') {
              await showActionOutput('observability', 'alert-events', row, 'related-logs', '关联日志')
              return true
            }
            return false
          }}
        />
      ),
    },
  ]
  return (
    <DataTablePage
      title="告警事件"
      desc="记录 Alertmanager 中告警的生命周期（触发、静默、恢复），恢复只记录一次；支持确认、创建真实的 Alertmanager Silence 与按集群/命名空间关联日志。Kubernetes 平台事件请在「事件中心」查看。"
      fetchData={fetchAlertEvents}
      module="observability"
      resource="alert-events"
      columns={columns}
      searchPlaceholder="搜索规则 / 对象 / 集群 / 命名空间"
      filters={[{ key: 'status', label: '状态' }, { key: 'severity', label: '级别' }, { key: 'cluster', label: '集群' }]}
      extra={<Button onClick={ackAll}>全部确认</Button>}
    />
  )
}

export function Logs() {
  const clusterId = useAppStore((state) => state.clusterId)
  const [clusterFilter, setClusterFilter] = useState(clusterId || 'all')
  const [clusterList, setClusterList] = useState([])
  const [namespaceFilter, setNamespaceFilter] = useState('')
  const [pod, setPod] = useState('all')
  const [level, setLevel] = useState('ALL')
  const [kw, setKw] = useState('')
  const [timeRange, setTimeRange] = useState('1h')
  const [customStart, setCustomStart] = useState('')
  const [customEnd, setCustomEnd] = useState('')
  const [sort, setSort] = useState('time:descend')
  const [rows, setRows] = useState([])
  const [total, setTotal] = useState(0)
  const [fallback, setFallback] = useState('')
  const [loading, setLoading] = useState(false)
  const [podList, setPodList] = useState([])
  const [reloadTick, setReloadTick] = useState(0)
  const [exporting, setExporting] = useState(false)
  const [page, setPage] = useState(1)
  const LOG_PAGE_SIZE = 100
  const levels = ['ALL', 'INFO', 'WARN', 'ERROR', 'DEBUG']

  useEffect(() => {
    setClusterFilter(clusterId || 'all')
  }, [clusterId])

  useEffect(() => {
    listResource('cluster', 'clusters', { page: 1, pageSize: 100 })
      .then((response) => setClusterList(response.data || []))
      .catch(() => {})
  }, [])

  const selectedCluster = clusterFilter === 'all' ? undefined : clusterFilter
  const { start, end } = buildTimeWindow(timeRange, customStart, customEnd)
  const logFilters = {
    cluster: selectedCluster,
    namespace: namespaceFilter.trim() || undefined,
    level: level === 'ALL' ? undefined : level,
    pod: pod === 'all' ? undefined : pod,
    start,
    end,
  }
  const [sortField, sortOrder] = sort.split(':')

  useEffect(() => {
    setPage(1)
  }, [clusterFilter, namespaceFilter, pod, level, kw, timeRange, customStart, customEnd, sort])

  useEffect(() => {
    if (!selectedCluster) {
      setPodList([])
      return
    }
    let alive = true
    listResource('observability', 'logs', {
      page: 1,
      pageSize: 100,
      filters: { cluster: selectedCluster, namespace: namespaceFilter.trim() || undefined },
    }).then((response) => {
      if (alive) setPodList([...new Set((response.data || []).map((item) => item.pod).filter(Boolean))])
    }).catch(() => {})
    return () => { alive = false }
  }, [selectedCluster, namespaceFilter, reloadTick])

  useEffect(() => {
    if (!selectedCluster) {
      setRows([])
      setTotal(0)
      setFallback('')
      return
    }
    let alive = true
    setLoading(true)
    listResource('observability', 'logs', {
      page,
      pageSize: LOG_PAGE_SIZE,
      sortField,
      sortOrder,
      keyword: kw,
      filters: logFilters,
    }).then((response) => {
      if (!alive) return
      setRows(response.data || [])
      setTotal(response.total || 0)
      setFallback(response.fallback || '')
    }).catch((error) => {
      if (alive) message.error(error.message || '日志检索失败')
    }).finally(() => {
      if (alive) setLoading(false)
    })
    return () => { alive = false }
  }, [selectedCluster, namespaceFilter, pod, level, kw, timeRange, customStart, customEnd, sort, reloadTick, page])

  const exportLogs = async () => {
    setExporting(true)
    try {
      const data = await fetchAll('observability', 'logs', {
        keyword: kw,
        sortField,
        sortOrder,
        filters: logFilters,
      })
      downloadCsv(`logs-${Date.now()}.csv`, [
        { key: 'time', label: '时间' },
        { key: 'level', label: '级别' },
        { key: 'cluster', label: '集群' },
        { key: 'namespace', label: '命名空间' },
        { key: 'pod', label: 'Pod' },
        { key: 'container', label: '容器' },
        { key: 'msg', label: '内容' },
      ], data)
      message.success(`已导出 ${data.length} 条日志`)
    } catch (err) {
      message.error(err.message || '导出失败')
    } finally {
      setExporting(false)
    }
  }

  const podOptions = useMemo(
    () => [{ label: '全部 Pod', value: 'all' }, ...podList.map((item) => ({ label: item, value: item }))],
    [podList],
  )
  const clusterOptions = useMemo(
    () => [{ label: '全部可访问集群', value: 'all' }, ...clusterList.map((item) => ({ label: item.name, value: item.name }))],
    [clusterList],
  )
  const pageCount = Math.max(1, Math.ceil(total / LOG_PAGE_SIZE))

  return (
    <>
      <PageHead
        title="日志中心"
        desc="检索经 Fluent Bit / Logging Operator 采集的日志，支持集群、命名空间、Pod、级别、关键字、时间范围和排序；Elasticsearch 异常时自动回退 MySQL。"
        extra={
          <>
            <Button icon={<DownloadOutlined />} loading={exporting} onClick={exportLogs}>导出</Button>
            <Button icon={<ReloadOutlined />} onClick={() => setReloadTick((tick) => tick + 1)}>刷新</Button>
          </>
        }
      />
      {!clusterId && <Alert type="warning" showIcon message="请先在顶部选择集群" style={{ marginBottom: 14 }} />}
      {fallback === 'mysql' && (
        <Alert
          type="warning"
          showIcon
          message="Elasticsearch 暂不可用，当前结果已回退到 MySQL 日志存储"
          style={{ marginBottom: 14 }}
        />
      )}
      <div className="grid stat-grid" style={{ gridTemplateColumns: 'repeat(4, minmax(0, 1fr))', marginBottom: 14 }}>
        <section className="panel mini-card"><div className="label">当前检索结果</div><div className="value">{total}</div><div className="foot">本页 {rows.length} 条 · {fallback === 'mysql' ? 'MySQL 回退' : 'ES 优先 / MySQL 兜底'}</div></section>
        <section className="panel mini-card"><div className="label">ERROR 级别</div><div className="value" style={{ color: '#d9534f' }}>{rows.filter((item) => item.level === 'ERROR').length}</div><div className="foot">本页 {rows.length} 条中统计</div></section>
        <section className="panel mini-card"><div className="label">涉及 Pod 数</div><div className="value">{podList.length}</div><div className="foot">当前集群和命名空间下</div></section>
        <section className="panel mini-card"><div className="label">WARN 级别</div><div className="value" style={{ color: '#c5821e' }}>{rows.filter((item) => item.level === 'WARN').length}</div><div className="foot">本页 {rows.length} 条中统计</div></section>
      </div>
      <Panel title="日志检索" icon={<SearchOutlined />} bodyStyle={{ paddingTop: 12 }}>
        <div className="toolbar" style={{ flexWrap: 'wrap', rowGap: 8 }}>
          <Select value={clusterFilter} onChange={setClusterFilter} style={{ width: 170 }} options={clusterOptions} />
          <Input value={namespaceFilter} onChange={(event) => setNamespaceFilter(event.target.value)} allowClear placeholder="命名空间" style={{ width: 160 }} />
          <Select value={pod} onChange={setPod} style={{ width: 200 }} options={podOptions} />
          <Select value={level} onChange={setLevel} style={{ width: 110 }} options={levels.map((item) => ({ label: item, value: item }))} />
          <Select
            value={timeRange}
            onChange={setTimeRange}
            style={{ width: 130 }}
            options={[
              { label: '近 1 小时', value: '1h' },
              { label: '近 6 小时', value: '6h' },
              { label: '近 24 小时', value: '24h' },
              { label: '近 7 天', value: '7d' },
              { label: '全部时间', value: 'all' },
              { label: '自定义', value: 'custom' },
            ]}
          />
          <Select
            value={sort}
            onChange={setSort}
            style={{ width: 150 }}
            options={[
              { label: '时间最新优先', value: 'time:descend' },
              { label: '时间最早优先', value: 'time:ascend' },
              { label: '按 Pod', value: 'pod:ascend' },
              { label: '按级别', value: 'level:ascend' },
            ]}
          />
          {timeRange === 'custom' && (
            <>
              <Input value={customStart} onChange={(event) => setCustomStart(event.target.value)} placeholder="开始 YYYY-MM-DD HH:mm:ss" style={{ width: 210 }} />
              <Input value={customEnd} onChange={(event) => setCustomEnd(event.target.value)} placeholder="结束 YYYY-MM-DD HH:mm:ss" style={{ width: 210 }} />
            </>
          )}
          <Input.Search allowClear placeholder="搜索关键字，例如 panic / timeout" style={{ width: 260 }} onSearch={setKw} />
          <span className="spacer" />
          {loading ? <Spin size="small" /> : <span className="muted" style={{ fontSize: 12 }}>共 {total} 条</span>}
          <Button size="small" disabled={page <= 1 || loading} onClick={() => setPage((current) => current - 1)}>上一页</Button>
          <span className="muted" style={{ fontSize: 12 }}>第 {page} / {pageCount} 页</span>
          <Button size="small" disabled={page >= pageCount || loading} onClick={() => setPage((current) => current + 1)}>下一页</Button>
        </div>
        <div className="log-view">
          {!loading && rows.length === 0 && <div className="muted">没有匹配的日志</div>}
          {rows.map((item, index) => (
            <div key={item.id || index}>
              <span className="muted">{item.time}</span>{' '}
              <span className={`lvl-${String(item.level || '').toLowerCase()}`}>[{item.level}]</span>{' '}
              {item.cluster && <Tag bordered={false}>{item.cluster}</Tag>}
              {item.namespace && <Tag bordered={false}>{item.namespace}</Tag>}
              <span style={{ color: '#8fb8a3' }}>{item.pod}{item.container ? `/${item.container}` : ''}</span>{' '}
              {item.msg}
            </div>
          ))}
        </div>
      </Panel>
    </>
  )
}

export function Alertmanager() {
  const clusterId = useAppStore((state) => state.clusterId)
  const [alerts, setAlerts] = useState([])
  const [silences, setSilences] = useState([])
  const [loading, setLoading] = useState(false)
  const [loadError, setLoadError] = useState('')
  const [syncBusy, setSyncBusy] = useState(false)
  const [silenceOpen, setSilenceOpen] = useState(false)
  const [creating, setCreating] = useState(false)
  const [silenceForm] = Form.useForm()
  const [driverPresets, setDriverPresets] = useState(null)

  // MS Teams / 阿里云短信的 webhook 预设地址依赖「告警驱动」组件，未安装时不展示。
  useEffect(() => {
    if (!clusterId) {
      setDriverPresets(null)
      return
    }
    fetchObservabilityStacks(clusterId)
      .then((stacks) => setDriverPresets(stacks?.['alerting-drivers']?.installed ? stacks['alerting-drivers'].webhookPresets || null : null))
      .catch(() => setDriverPresets(null))
  }, [clusterId])

  const load = async () => {
    if (!clusterId) return
    setLoading(true)
    const [alertResult, silenceResult] = await Promise.allSettled([
      fetchAlertmanagerAlerts(clusterId),
      fetchAlertmanagerSilences(clusterId),
    ])
    const errors = []
    if (alertResult.status === 'fulfilled') setAlerts(alertResult.value.data || [])
    else errors.push(alertResult.reason?.message || '读取 Alertmanager 告警失败')
    if (silenceResult.status === 'fulfilled') setSilences(silenceResult.value.data || [])
    else errors.push(silenceResult.reason?.message || '读取 Alertmanager silence 失败')
    setLoadError(errors.join('；'))
    setLoading(false)
  }

  useEffect(() => {
    load().catch(() => setLoading(false))
  }, [clusterId])

  const syncNow = async () => {
    if (!clusterId) return
    setSyncBusy(true)
    try {
      const result = await syncAlertmanager(clusterId)
      message.success(`Alertmanager 已同步：新增 ${result.created || 0}，更新 ${result.updated || 0}，恢复 ${result.resolved || 0}`)
      await load()
    } catch (err) {
      message.error(err.message || '同步 Alertmanager 失败')
    } finally {
      setSyncBusy(false)
    }
  }

  const openCreateSilence = () => {
    silenceForm.resetFields()
    silenceForm.setFieldsValue({ duration: '1h', comment: 'Kcloude 手动静默' })
    setSilenceOpen(true)
  }

  const submitSilence = async () => {
    let values
    try {
      values = await silenceForm.validateFields()
    } catch {
      return
    }
    const payload = {
      cluster: clusterId,
      alertname: values.alertname.trim(),
      duration: (values.duration || '1h').trim(),
      comment: (values.comment || 'Kcloude 手动静默').trim(),
    }
    for (const key of ['namespace', 'pod', 'instance']) {
      const value = values[key]?.trim()
      if (value) payload[key] = value
    }
    setCreating(true)
    try {
      await createAlertmanagerSilence(payload)
      message.success('Alertmanager silence 已创建')
      setSilenceOpen(false)
      await load()
    } catch (err) {
      message.error(err.message || '创建 silence 失败')
    } finally {
      setCreating(false)
    }
  }

  const removeSilence = (row) => {
    Modal.confirm({
      title: '删除 Alertmanager silence',
      content: `确定删除 silence ${row.id} 吗？删除后命中该规则的告警会重新通知。`,
      okText: '删除',
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          await deleteAlertmanagerSilence(clusterId, row.id)
          message.success('silence 已删除')
          await load()
        } catch (err) {
          message.error(err.message || '删除 silence 失败')
          throw err
        }
      },
    })
  }

  const alertColumns = [
    { title: '规则', dataIndex: 'rule', render: (value) => <b>{value}</b> },
    { title: '状态', dataIndex: 'status', render: (value) => <StatusTag value={value} /> },
    { title: '级别', dataIndex: 'severity' },
    { title: '集群', dataIndex: 'cluster' },
    { title: '命名空间', dataIndex: 'namespace', render: (value) => value || '-' },
    { title: '对象', dataIndex: 'target', render: (value) => <span className="mono">{value}</span> },
    { title: '当前值', dataIndex: 'value' },
    { title: '开始时间', dataIndex: 'startsAt', render: (value, row) => displayTime(row.time || value) },
    { title: '静默/抑制', key: 'suppressed', render: (_, row) => row.silenced ? <Tag color="orange" bordered={false}>已静默</Tag> : row.inhibitedBy?.length ? <Tag color="default" bordered={false}>已抑制</Tag> : '-' },
    { title: 'Receivers', dataIndex: 'receivers', render: (value) => Array.isArray(value) && value.length ? value.join(', ') : '-' },
  ]
  const silenceColumns = [
    { title: 'Silence ID', dataIndex: 'id', render: (value) => <span className="mono" style={{ fontSize: 12 }}>{value}</span> },
    { title: 'Matchers', dataIndex: 'matchers', render: formatMatchers },
    { title: '创建人', dataIndex: 'createdBy' },
    { title: '开始', dataIndex: 'startsAt', render: displayTime },
    { title: '结束', dataIndex: 'endsAt', render: displayTime },
    { title: '备注', dataIndex: 'comment' },
    { title: '操作', key: 'op', render: (_, row) => <Button danger type="link" size="small" icon={<DeleteOutlined />} onClick={() => removeSilence(row)}>删除</Button> },
  ]

  return (
    <>
      <PageHead
        title="Alertmanager"
        desc="直接读取集群内 Alertmanager v2 Alerts/Silences，并管理真实 AlertmanagerConfig；Prometheus 负责评估，Alertmanager 负责路由、静默与恢复。"
        extra={<Button icon={<SyncOutlined />} loading={syncBusy} disabled={!clusterId} onClick={syncNow}>同步到告警事件</Button>}
      />
      {!clusterId && <Alert type="warning" showIcon message="请先在顶部选择集群" style={{ marginBottom: 14 }} />}
      {loadError && <Alert type="warning" showIcon message={loadError} style={{ marginBottom: 14 }} />}
      <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
        <Panel title="当前告警" extra={<Button size="small" icon={<ReloadOutlined />} loading={loading} onClick={load}>刷新</Button>}>
          <Table
            rowKey={(row) => row.id || row.fingerprint || `${row.rule}-${row.startsAt}`}
            size="small"
            loading={loading}
            pagination={{ pageSize: 6, hideOnSinglePage: true }}
            dataSource={alerts}
            locale={{ emptyText: alertDisabledMessage(loadError, '当前没有来自 Alertmanager 的活跃告警') }}
            columns={alertColumns}
            scroll={{ x: 'max-content' }}
          />
        </Panel>
        <Panel title="Silences" extra={<Button type="primary" size="small" icon={<PlusOutlined />} disabled={!clusterId} onClick={openCreateSilence}>创建静默</Button>}>
          <Table
            rowKey="id"
            size="small"
            loading={loading}
            pagination={{ pageSize: 6, hideOnSinglePage: true }}
            dataSource={silences}
            locale={{ emptyText: '当前没有 Alertmanager silence' }}
            columns={silenceColumns}
            scroll={{ x: 'max-content' }}
          />
        </Panel>
      </div>
      <CrdResourceManager
        resource="alertmanager-configs"
        label="AlertmanagerConfig"
        description="通知配置：维护集群中的 AlertmanagerConfig（接收器 + 根路由）。只处理所在命名空间的告警；MS Teams、阿里云短信需要先在「监控中心」安装告警驱动。更复杂的写法请切换到 JSON 编辑。"
        defaultNamespace="default"
        specTemplate={CRD_DEFAULT_SPECS['alertmanager-configs']}
        editor={alertmanagerConfigEditor}
        editorContext={{ presets: driverPresets }}
      />
      <Modal title="创建 Alertmanager silence" open={silenceOpen} onCancel={() => setSilenceOpen(false)} onOk={submitSilence} confirmLoading={creating} okText="创建" cancelText="取消" destroyOnClose>
        <Form form={silenceForm} layout="vertical" style={{ marginTop: 12 }} initialValues={{ duration: '1h', comment: 'Kcloude 手动静默' }}>
          <Form.Item label="Alertname" name="alertname" rules={[{ required: true, message: '请输入 Alertname' }]}><Input placeholder="例如 HighCPU" /></Form.Item>
          <Form.Item label="命名空间（可选）" name="namespace"><Input placeholder="Project 命名空间" /></Form.Item>
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 12 }}>
            <Form.Item label="Pod（可选）" name="pod"><Input /></Form.Item>
            <Form.Item label="Instance（可选）" name="instance"><Input /></Form.Item>
          </div>
          <Form.Item label="静默时长" name="duration" rules={[{ required: true, message: '请输入静默时长' }]} extra="支持 Go duration 或中文时长，例如 1h / 30 分钟，范围 1 分钟到 7 天。">
            <Input placeholder="1h" />
          </Form.Item>
          <Form.Item label="备注" name="comment"><Input.TextArea rows={2} /></Form.Item>
        </Form>
      </Modal>
    </>
  )
}

function alertDisabledMessage(error, fallbackText) {
  return error ? 'Alertmanager 暂不可用' : fallbackText
}

// CrdResourceManager 直接管理集群中的实时 CRD 资源。
// 传入 editor 时提供「表单 / JSON」双模式编辑：表单只覆盖常见写法，
// 解析不了的对象自动回退到 JSON，保存时不会丢字段。
function CrdResourceManager({ resource, label, description, defaultNamespace = 'default', fixedNamespace, specTemplate, editor, editorContext }) {
  const clusterId = useAppStore((state) => state.clusterId)
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)
  const [keyword, setKeyword] = useState('')
  const [open, setOpen] = useState(false)
  const [editing, setEditing] = useState(null)
  const [saving, setSaving] = useState(false)
  const [mode, setMode] = useState('json')
  const [form] = Form.useForm()

  const load = async () => {
    if (!clusterId) {
      setRows([])
      return
    }
    setLoading(true)
    try {
      const response = await listResource('observability', resource, {
        page: 1,
        pageSize: 100,
        filters: fixedNamespace ? { namespace: fixedNamespace } : undefined,
      })
      setRows(response.data || [])
    } catch (err) {
      message.error(err.message || `读取 ${label} 失败`)
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    load().catch(() => setLoading(false))
  }, [clusterId, resource])

  const fillForm = (name, namespace, spec) => {
    form.resetFields()
    const values = editor?.fromSpec?.(spec)
    form.setFieldsValue({
      name,
      namespace,
      spec: JSON.stringify(spec || {}, null, 2),
      ...(values || {}),
    })
    setMode(editor && values ? 'form' : 'json')
  }

  const openCreate = () => {
    setEditing(null)
    fillForm('', fixedNamespace || defaultNamespace, specTemplate || {})
    setOpen(true)
  }

  const openEdit = (row) => {
    setEditing(row)
    fillForm(row.name, row.namespace || fixedNamespace || defaultNamespace, row.object?.spec || {})
    setOpen(true)
  }

  const switchMode = async (next) => {
    if (next === mode) return
    if (next === 'json') {
      const values = await form.validateFields().catch(() => null)
      if (!values) return
      form.setFieldValue('spec', JSON.stringify(editor.toSpec(values), null, 2))
      setMode('json')
      return
    }
    try {
      const spec = JSON.parse(form.getFieldValue('spec') || '{}')
      const values = editor.fromSpec(spec)
      if (!values) {
        message.warning('该对象的写法超出了表单支持的范围，请继续使用 JSON 编辑')
        return
      }
      form.setFieldsValue(values)
      setMode('form')
    } catch {
      message.error('spec 不是合法的 JSON')
    }
  }

  const submit = async () => {
    let values
    try {
      values = await form.validateFields()
    } catch {
      return
    }
    let spec
    if (editor && mode === 'form') {
      spec = editor.toSpec(values)
    } else {
      try {
        spec = JSON.parse(values.spec || '{}')
        if (!spec || typeof spec !== 'object' || Array.isArray(spec)) throw new Error('spec must be object')
      } catch {
        message.error('spec 必须是合法 JSON 对象')
        return
      }
    }
    const namespace = (fixedNamespace || values.namespace || defaultNamespace).trim()
    const payload = {
      cluster: clusterId,
      namespace,
      name: (editing?.name || values.name || '').trim(),
      spec,
    }
    setSaving(true)
    try {
      if (editing) {
        await updateLiveResource('observability', resource, editing, payload)
        message.success(`${label} ${payload.name} 已更新`)
      } else {
        await createResource('observability', resource, payload)
        message.success(`${label} ${payload.name} 已创建`)
      }
      setOpen(false)
      setEditing(null)
      await load()
    } catch (err) {
      message.error(err.message || `${label} 保存失败`)
    } finally {
      setSaving(false)
    }
  }

  const removeRow = (row) => {
    Modal.confirm({
      title: `删除 ${label}`,
      content: `确定删除 ${row.namespace}/${row.name} 吗？该操作会直接删除 Kubernetes 中的真实 CRD 资源。`,
      okText: '删除',
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          await removeLiveResource('observability', resource, row)
          message.success(`${label} 已删除`)
          await load()
        } catch (err) {
          message.error(err.message || `${label} 删除失败`)
          throw err
        }
      },
    })
  }

  const filtered = useMemo(() => {
    const needle = keyword.trim().toLowerCase()
    if (!needle) return rows
    return rows.filter((row) => [row.name, row.namespace, row.kind].some((value) => String(value || '').toLowerCase().includes(needle)))
  }, [rows, keyword])

  const specField = (
    <Form.Item label="Spec JSON" name="spec" rules={[{ required: true, message: '请输入 spec JSON' }]}>
      <Input.TextArea rows={15} className="mono" style={{ fontSize: 12 }} />
    </Form.Item>
  )

  return (
    <>
      <Panel
        title={label}
        icon={<ThunderboltOutlined />}
        style={{ marginTop: 14 }}
        extra={<Button type="primary" size="small" icon={<PlusOutlined />} disabled={!clusterId} onClick={openCreate}>创建</Button>}
      >
        {description && <div className="muted" style={{ fontSize: 12, marginBottom: 10 }}>{description}</div>}
        <div className="toolbar">
          <Input
            allowClear
            prefix={<SearchOutlined />}
            placeholder={`搜索 ${label} 名称 / 命名空间`}
            style={{ width: 260 }}
            value={keyword}
            onChange={(event) => setKeyword(event.target.value)}
          />
          <span className="spacer" />
          <Button size="small" icon={<ReloadOutlined />} loading={loading} onClick={load}>刷新</Button>
        </div>
        <Table
          rowKey={(row) => `${row.cluster}/${row.namespace}/${row.name}`}
          size="small"
          loading={loading}
          dataSource={filtered}
          pagination={{ pageSize: 8, hideOnSinglePage: true }}
          locale={{ emptyText: clusterId ? `当前集群没有 ${label}` : '请先选择集群' }}
          columns={[
            { title: '名称', dataIndex: 'name', render: (value) => <b className="mono">{value}</b> },
            { title: '命名空间', dataIndex: 'namespace', render: (value) => value || '-' },
            { title: 'Kind', dataIndex: 'kind' },
            ...(editor?.columns || []),
            { title: '状态', key: 'status', render: (_, row) => conditionTags(row.object) },
            {
              title: '操作',
              key: 'op',
              render: (_, row) => (
                <div style={{ display: 'flex' }}>
                  <Button type="link" size="small" icon={<EditOutlined />} onClick={() => openEdit(row)}>编辑</Button>
                  <Button type="link" size="small" danger icon={<DeleteOutlined />} onClick={() => removeRow(row)}>删除</Button>
                </div>
              ),
            },
          ]}
          scroll={{ x: 'max-content' }}
        />
      </Panel>
      <Modal
        title={editing ? `编辑 ${label} · ${editing.name}` : `创建 ${label}`}
        open={open}
        onCancel={() => { setOpen(false); setEditing(null) }}
        onOk={submit}
        confirmLoading={saving}
        okText="保存"
        cancelText="取消"
        width={820}
        destroyOnClose
      >
        <Form form={form} layout="vertical" style={{ marginTop: 12 }}>
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 12 }}>
            <Form.Item label="名称" name="name" rules={[{ required: true, message: '请输入资源名称' }]}>
              <Input disabled={Boolean(editing)} placeholder="DNS-1123 名称" />
            </Form.Item>
            <Form.Item label="命名空间" name="namespace" rules={[{ required: true, message: '请输入命名空间' }]}>
              <Input disabled={Boolean(editing) || Boolean(fixedNamespace)} />
            </Form.Item>
          </div>
          {editor ? (
            <>
              <div style={{ display: 'flex', justifyContent: 'flex-end', marginBottom: 8 }}>
                <Segmented
                  options={[{ label: '表单', value: 'form' }, { label: 'JSON', value: 'json' }]}
                  value={mode}
                  onChange={switchMode}
                />
              </div>
              {mode === 'form' ? editor.render(form, editorContext) : specField}
            </>
          ) : specField}
        </Form>
      </Modal>
    </>
  )
}

export function MonitoringResources() {
  const clusterId = useAppStore((state) => state.clusterId)
  return (
    <>
      <PageHead
        title="监控资源"
        desc="直接管理 Kubernetes 中的 ServiceMonitor 与 PodMonitor；列表、状态与写入均来自真实 CRD，并通过 impersonation 执行下游 RBAC。告警规则与通知配置分别在各自的页面维护。"
      />
      {!clusterId && <Alert type="warning" showIcon message="请先在顶部选择集群" style={{ marginBottom: 14 }} />}
      <Tabs
        items={[
          {
            key: 'service-monitors',
            label: 'ServiceMonitor',
            children: <CrdResourceManager resource="service-monitors" label="ServiceMonitor" description="声明 Service 端点抓取配置，Prometheus Operator 会自动转换为 scrape config。" specTemplate={CRD_DEFAULT_SPECS['service-monitors']} />,
          },
          {
            key: 'pod-monitors',
            label: 'PodMonitor',
            children: <CrdResourceManager resource="pod-monitors" label="PodMonitor" description="声明 Pod 端点抓取配置，适用于没有 Service 的 Pod 指标采集。" specTemplate={CRD_DEFAULT_SPECS['pod-monitors']} />,
          },
        ]}
      />
    </>
  )
}

function LoggingInstancesPanel() {
  const clusterId = useAppStore((state) => state.clusterId)
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    if (!clusterId) {
      setRows([])
      return
    }
    let alive = true
    setLoading(true)
    listResource('observability', 'logging-instances', { page: 1, pageSize: 100 })
      .then((response) => {
        if (alive) {
          setRows(response.data || [])
          setError('')
        }
      })
      .catch((err) => { if (alive) setError(err.message || '读取 Logging 实例失败') })
      .finally(() => { if (alive) setLoading(false) })
    return () => { alive = false }
  }, [clusterId])
  return (
    <>
      {error && <Alert type="warning" showIcon message={error} style={{ marginBottom: 10 }} />}
      <Table
        rowKey="name"
        size="small"
        loading={loading}
        pagination={false}
        dataSource={rows}
        locale={{ emptyText: '当前集群没有 Logging 实例（请先安装 Logging 组件）' }}
        columns={[
          { title: 'Logging', dataIndex: 'name', render: (value) => <b>{value}</b> },
          { title: 'controlNamespace', key: 'controlNamespace', render: (_, row) => row.spec?.controlNamespace || '-' },
          { title: 'Fluent Bit', key: 'fluentbit', render: (_, row) => row.spec?.fluentbit ? '已配置' : '默认' },
          { title: 'Fluentd', key: 'fluentd', render: (_, row) => row.spec?.fluentd ? '已配置' : '默认' },
          { title: '状态', key: 'status', render: (_, row) => conditionTags({ status: row.status || {} }) },
        ]}
        scroll={{ x: 'max-content' }}
      />
    </>
  )
}

export function LoggingPipelines() {
  const clusterId = useAppStore((state) => state.clusterId)
  const [stacks, setStacks] = useState(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState('')
  const [refreshTick, setRefreshTick] = useState(0)

  useEffect(() => {
    if (!clusterId) {
      setStacks(null)
      setError('')
      return
    }
    fetchObservabilityStacks(clusterId)
      .then((result) => { setStacks(result); setError('') })
      .catch((err) => { setStacks(null); setError(err.message || '读取 Logging 组件状态失败') })
  }, [clusterId, refreshTick])

  const runAction = async (action) => {
    setBusy(action)
    try {
      if (action === 'install') await installObservabilityStack(clusterId, 'logging')
      else await uninstallObservabilityStack(clusterId, 'logging')
      message.success(action === 'install' ? 'Logging 安装任务已提交' : 'Logging 卸载任务已提交')
      setRefreshTick((tick) => tick + 1)
    } catch (err) {
      message.error(err.message || 'Logging 组件操作失败')
    } finally {
      setBusy('')
    }
  }

  const confirmUninstall = () => {
    Modal.confirm({
      title: '卸载 Logging',
      content: '将卸载 Logging Operator chart 和 CRD，并清理系统资源。',
      okText: '确认卸载',
      okButtonProps: { danger: true },
      onOk: () => runAction('uninstall'),
    })
  }

  return (
    <>
      <PageHead
        title="日志采集"
        desc="使用 Fluent Bit + Fluentd Logging Operator 采集 Pod 日志；Flow/Output 与 ClusterFlow/ClusterOutput 直接落为 logging.banzaicloud.io/v1beta1 真实资源，默认 Kafka 链路仅在配置 LOGGING_KAFKA_BROKERS 后创建。"
      />
      {!clusterId && <Alert type="warning" showIcon message="请先在顶部选择集群" style={{ marginBottom: 14 }} />}
      {error && <Alert type="warning" showIcon message={error} style={{ marginBottom: 14 }} />}
      <Panel title="Logging 组件状态" icon={<CloudUploadOutlined />} style={{ marginBottom: 14 }}>
        <div style={{ maxWidth: 520 }}>
          <StackStatusCard
            component="logging"
            label="Logging Operator"
            item={stacks?.logging}
            busy={Boolean(busy)}
            onInstall={() => runAction('install')}
            onUninstall={confirmUninstall}
          />
        </div>
      </Panel>
      <Tabs
        items={[
          {
            key: 'log-outputs',
            label: 'Output',
            children: <CrdResourceManager resource="log-outputs" label="Output" description="命名空间级日志输出，只能配置一个输出类型（kafka/elasticsearch/http 等）；敏感字段在响应中脱敏。" defaultNamespace="default" specTemplate={CRD_DEFAULT_SPECS['log-outputs']} />,
          },
          {
            key: 'log-flows',
            label: 'Flow',
            children: <CrdResourceManager resource="log-flows" label="Flow" description="命名空间级日志路由，引用同命名空间 Output；match 与 outputRefs 必须非空。" defaultNamespace="default" specTemplate={CRD_DEFAULT_SPECS['log-flows']} />,
          },
          {
            key: 'cluster-log-outputs',
            label: 'ClusterOutput',
            children: <CrdResourceManager resource="cluster-log-outputs" label="ClusterOutput" description="由 Logging controlNamespace 中集中管理的集群级输出；kcloude- 前缀保留给平台托管采集链路。" defaultNamespace="cattle-logging-system" fixedNamespace="cattle-logging-system" specTemplate={CRD_DEFAULT_SPECS['cluster-log-outputs']} />,
          },
          {
            key: 'cluster-log-flows',
            label: 'ClusterFlow',
            children: <CrdResourceManager resource="cluster-log-flows" label="ClusterFlow" description="集群级日志路由，globalOutputRefs 引用 ClusterOutput，负责跨命名空间日志分发。" defaultNamespace="cattle-logging-system" fixedNamespace="cattle-logging-system" specTemplate={CRD_DEFAULT_SPECS['cluster-log-flows']} />,
          },
          {
            key: 'logging-instances',
            label: 'Logging 实例状态',
            children: <LoggingInstancesPanel />,
          },
        ]}
      />
    </>
  )
}

export function EventsCenter() {
  const clusterId = useAppStore((state) => state.clusterId)
  const [rows, setRows] = useState([])
  const [total, setTotal] = useState(0)
  const [page, setPage] = useState(1)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [namespace, setNamespace] = useState('')
  const [kind, setKind] = useState('')
  const [name, setName] = useState('')
  const [eventType, setEventType] = useState('')
  const [range, setRange] = useState('24h')
  const [keyword, setKeyword] = useState('')
  const [reloadTick, setReloadTick] = useState(0)
  const PAGE_SIZE = 20

  useEffect(() => {
    setPage(1)
  }, [namespace, kind, name, eventType, range, keyword, clusterId])

  useEffect(() => {
    if (!clusterId) {
      setRows([])
      setTotal(0)
      return
    }
    let alive = true
    setLoading(true)
    const window = buildTimeWindow(range)
    fetchKubernetesEvents({
      cluster: clusterId,
      namespace: namespace.trim() || undefined,
      kind: kind || undefined,
      name: name.trim() || undefined,
      type: eventType || undefined,
      keyword: keyword.trim() || undefined,
      start: window.start,
      end: window.end,
      page,
      pageSize: PAGE_SIZE,
    }).then((result) => {
      if (!alive) return
      setRows(result.data || [])
      setTotal(result.total || 0)
      setError('')
    }).catch((err) => {
      if (alive) {
        setRows([])
        setTotal(0)
        setError(err.message || '读取 Kubernetes Events 失败')
      }
    }).finally(() => {
      if (alive) setLoading(false)
    })
    return () => { alive = false }
  }, [clusterId, namespace, kind, name, eventType, range, keyword, page, reloadTick])

  const kindOptions = [
    'Pod', 'Deployment', 'StatefulSet', 'DaemonSet', 'Job', 'CronJob',
    'Service', 'Node', 'Namespace', 'PersistentVolumeClaim', 'Ingress',
  ].map((item) => ({ label: item, value: item }))

  const eventTypeColor = (value) => value === 'Warning' ? 'red' : value === 'Normal' ? 'green' : 'blue'

  return (
    <>
      <PageHead
        title="事件中心"
        desc="直接读取集群 core/v1 Events，支持按集群、命名空间、资源类型/名称、事件类型、关键字与时间过滤，并关联同一时间窗口内相符的告警与日志。"
        extra={<Button icon={<ReloadOutlined />} onClick={() => setReloadTick((tick) => tick + 1)}>刷新</Button>}
      />
      {!clusterId && <Alert type="warning" showIcon message="请先在顶部选择集群" style={{ marginBottom: 14 }} />}
      {error && <Alert type="warning" showIcon message={error} style={{ marginBottom: 14 }} />}
      <Panel title="Kubernetes Events" icon={<SearchOutlined />}>
        <div className="toolbar" style={{ flexWrap: 'wrap', rowGap: 8 }}>
          <Input value={namespace} onChange={(event) => setNamespace(event.target.value)} allowClear placeholder="命名空间" style={{ width: 160 }} />
          <Select value={kind} onChange={setKind} allowClear placeholder="资源类型" style={{ width: 180 }} options={kindOptions} />
          <Input value={name} onChange={(event) => setName(event.target.value)} allowClear placeholder="资源名称" style={{ width: 180 }} />
          <Select
            value={eventType}
            onChange={setEventType}
            allowClear
            placeholder="事件类型"
            style={{ width: 130 }}
            options={[{ label: 'Warning', value: 'Warning' }, { label: 'Normal', value: 'Normal' }]}
          />
          <Select
            value={range}
            onChange={setRange}
            style={{ width: 130 }}
            options={[
              { label: '近 1 小时', value: '1h' },
              { label: '近 6 小时', value: '6h' },
              { label: '近 24 小时', value: '24h' },
              { label: '近 7 天', value: '7d' },
              { label: '全部时间', value: 'all' },
            ]}
          />
          <Input.Search allowClear placeholder="搜索原因 / 消息 / 对象" style={{ width: 240 }} onSearch={setKeyword} />
          <span className="spacer" />
          {loading ? <Spin size="small" /> : <span className="muted" style={{ fontSize: 12 }}>共 {total} 条</span>}
        </div>
        <Table
          rowKey={(row) => row.id || `${row.namespace}/${row.resourceName}`}
          size="small"
          loading={loading}
          dataSource={rows}
          pagination={{
            current: page,
            pageSize: PAGE_SIZE,
            total,
            showSizeChanger: false,
            onChange: setPage,
            showTotal: (count) => `共 ${count} 条`,
          }}
          locale={{ emptyText: clusterId ? '没有匹配的 Kubernetes Event' : '请先选择集群' }}
          expandable={{
            expandedRowRender: (row) => {
              const alerts = Array.isArray(row.relatedAlerts) ? row.relatedAlerts : []
              const logs = row.relatedLogs || { count: 0, samples: [] }
              return (
                <div style={{ padding: '4px 8px' }}>
                  <div style={{ marginBottom: 8 }}>
                    <b>关联告警</b>{' '}
                    {alerts.length === 0 && <span className="muted">无</span>}
                    {alerts.map((alert) => (
                      <Tag key={alert.id || alert.rule} color="orange" bordered={false}>
                        {alert.rule || 'Alert'} · {alert.status || '-'} · {alert.time || '-'}
                      </Tag>
                    ))}
                  </div>
                  <div style={{ marginBottom: 8 }}>
                    <b>关联日志</b> <span className="muted">共 {logs.count || 0} 条</span>
                    {(logs.samples || []).map((sample) => (
                      <div key={sample.id || sample.time} className="mono" style={{ fontSize: 12 }}>
                        {sample.time} [{sample.level}] {sample.pod}: {sample.msg}
                      </div>
                    ))}
                  </div>
                  <pre className="mono" style={{ margin: 0, fontSize: 11, whiteSpace: 'pre-wrap' }}>
                    {JSON.stringify(row.object || {}, null, 2)}
                  </pre>
                </div>
              )
            },
          }}
          columns={[
            { title: '最近时间', dataIndex: 'lastTime', width: 170, render: (value) => <span className="muted">{value || '-'}</span> },
            { title: '类型', dataIndex: 'type', width: 90, render: (value) => <Tag color={eventTypeColor(value)} bordered={false}>{value || '-'}</Tag> },
            { title: '原因', dataIndex: 'reason', width: 140, render: (value) => <b>{value}</b> },
            { title: '资源', key: 'resource', render: (_, row) => <span className="mono">{row.resourceKind}/{row.resourceName}</span> },
            { title: '命名空间', dataIndex: 'namespace', render: (value) => value || '-' },
            { title: '消息', dataIndex: 'message', render: (value) => <span style={{ whiteSpace: 'normal' }}>{value}</span> },
            { title: '次数', dataIndex: 'count', width: 70 },
            { title: '来源', dataIndex: 'source', width: 130 },
            {
              title: '关联',
              key: 'associations',
              width: 150,
              render: (_, row) => `告警 ${Array.isArray(row.relatedAlerts) ? row.relatedAlerts.length : 0} · 日志 ${row.relatedLogs?.count || 0}`,
            },
          ]}
          scroll={{ x: 'max-content' }}
        />
      </Panel>
    </>
  )
}

const emptyAlertRule = () => ({ kind: 'alert', name: '', expr: '', for: '5m', severity: 'warning', summary: '' })

// PrometheusRule 表单只覆盖「单规则组 + alert/record + severity/summary」这一常见写法；
// 多规则组或带高级字段的对象回退到 JSON 编辑。
const prometheusRuleEditor = {
  fromSpec: (spec) => {
    const groups = Array.isArray(spec?.groups) ? spec.groups : []
    if (groups.length > 1) return null
    const group = groups[0] || {}
    if (Object.keys(group).some((key) => !['name', 'interval', 'rules'].includes(key))) return null
    const rules = (group.rules || []).map((rule) => {
      const supported = ['alert', 'record', 'expr', 'for', 'labels', 'annotations']
      if (Object.keys(rule).some((key) => !supported.includes(key))) return null
      const labels = rule.labels || {}
      const annotations = rule.annotations || {}
      if (Object.keys(labels).some((key) => key !== 'severity')) return null
      if (Object.keys(annotations).some((key) => key !== 'summary')) return null
      return {
        kind: rule.alert ? 'alert' : 'record',
        name: rule.alert || rule.record || '',
        expr: rule.expr || '',
        for: rule.for || '',
        severity: labels.severity || 'warning',
        summary: annotations.summary || '',
      }
    })
    if (rules.some((rule) => rule === null)) return null
    return {
      groupName: group.name || '',
      interval: group.interval || '',
      rules: rules.length ? rules : [emptyAlertRule()],
    }
  },
  toSpec: (values) => {
    const rules = (values.rules || [])
      .filter((rule) => rule?.expr?.trim())
      .map((rule) => {
        const name = (rule.name || '').trim()
        const isRecord = rule.kind === 'record'
        const result = { [isRecord ? 'record' : 'alert']: name, expr: rule.expr.trim() }
        if (rule.for) result.for = rule.for
        if (!isRecord) {
          if (rule.severity) result.labels = { severity: rule.severity }
          if (rule.summary) result.annotations = { summary: rule.summary }
        }
        return result
      })
    const group = { name: (values.groupName || '').trim() || 'kcloude-rules', rules }
    if (values.interval?.trim()) group.interval = values.interval.trim()
    return { groups: [group] }
  },
  columns: [
    {
      title: '规则数',
      key: 'ruleCount',
      render: (_, row) => (row.object?.spec?.groups || []).reduce((total, group) => total + (group.rules?.length || 0), 0),
    },
    {
      title: '规则组',
      key: 'groups',
      render: (_, row) => (
        <span className="mono" style={{ fontSize: 12 }}>
          {(row.object?.spec?.groups || []).map((group) => group.name).filter(Boolean).join(', ') || '-'}
        </span>
      ),
    },
  ],
  render: () => <PrometheusRuleFields />,
}

function PrometheusRuleFields() {
  return (
    <>
      <div style={{ display: 'grid', gridTemplateColumns: '2fr 1fr', gap: 12 }}>
        <Form.Item label="规则组名称" name="groupName" rules={[{ required: true, message: '请输入规则组名称' }]} extra="同一个 PrometheusRule 内的规则组名称不能重复。">
          <Input placeholder="例如 kcloude-node-rules" />
        </Form.Item>
        <Form.Item label="评估间隔（可选）" name="interval"><Input placeholder="30s" /></Form.Item>
      </div>
      <Form.List name="rules">
        {(fields, { add, remove }) => (
          <>
            {fields.map((field) => (
              <div key={field.key} style={{ border: '1px solid #e5e7eb', borderRadius: 8, padding: 12, marginBottom: 10 }}>
                <div style={{ display: 'grid', gridTemplateColumns: '130px 1fr 110px', gap: 8 }}>
                  <Form.Item name={[field.name, 'kind']} label="类型">
                    <Select options={[{ value: 'alert', label: '告警 alert' }, { value: 'record', label: '记录 record' }]} />
                  </Form.Item>
                  <Form.Item name={[field.name, 'name']} label="名称" rules={[{ required: true, message: '请输入规则名称' }]}>
                    <Input placeholder="例如 NodeNotReady" />
                  </Form.Item>
                  <Form.Item name={[field.name, 'for']} label="for"><Input placeholder="5m" /></Form.Item>
                </div>
                <Form.Item name={[field.name, 'expr']} label="PromQL 表达式" rules={[{ required: true, message: '请输入 PromQL 表达式' }]}>
                  <Input.TextArea rows={2} className="mono" style={{ fontSize: 12 }} placeholder="up == 0" />
                </Form.Item>
                <div style={{ display: 'grid', gridTemplateColumns: '170px 1fr', gap: 8 }}>
                  <Form.Item name={[field.name, 'severity']} label="labels.severity">
                    <Select options={[{ value: 'warning', label: 'warning' }, { value: 'critical', label: 'critical' }, { value: 'info', label: 'info' }, { value: '', label: '不设置' }]} />
                  </Form.Item>
                  <Form.Item name={[field.name, 'summary']} label="annotations.summary">
                    <Input placeholder="告警摘要，支持 {{ $labels.xxx }} 模板" />
                  </Form.Item>
                </div>
                <Button type="link" size="small" danger icon={<DeleteOutlined />} onClick={() => remove(field.name)}>删除规则</Button>
              </div>
            ))}
            <Button icon={<PlusOutlined />} onClick={() => add(emptyAlertRule())}>添加规则</Button>
          </>
        )}
      </Form.List>
    </>
  )
}

const RECEIVER_TYPES = [
  { value: 'email', label: '邮件 Email' },
  { value: 'slack', label: 'Slack' },
  { value: 'webhook', label: 'Webhook' },
  { value: 'pagerduty', label: 'PagerDuty' },
  { value: 'opsgenie', label: 'OpsGenie' },
  { value: 'null', label: '不发送（null）' },
]

const WEBHOOK_DRIVER_PRESETS = { msTeams: 'MS Teams', alibabaSMS: '阿里云短信' }

const emptyReceiver = () => ({ name: '', type: 'webhook', url: '', sendResolved: true })

const RECEIVER_CONFIG_KEYS = {
  email: { key: 'emailConfigs', fields: ['to', 'from', 'smarthost'] },
  slack: { key: 'slackConfigs', fields: ['channel', 'apiURL'] },
  webhook: { key: 'webhookConfigs', fields: ['url', 'sendResolved'] },
  pagerduty: { key: 'pagerdutyConfigs', fields: ['routingKey'] },
  opsgenie: { key: 'opsgenieConfigs', fields: ['apiKey'] },
}

function secretRef(text) {
  const [name, ...rest] = String(text || '').split('/')
  return { name: (name || '').trim(), key: (rest.join('/') || 'value').trim() }
}

function receiverToForm(receiver) {
  const keys = Object.keys(receiver || {}).filter((key) => key !== 'name')
  const base = { name: receiver?.name || '' }
  if (keys.length === 0) return { ...base, type: 'null' }
  if (keys.length !== 1) return null
  const known = Object.values(RECEIVER_CONFIG_KEYS).find((item) => item.key === keys[0])
  if (!known) return null
  const entries = receiver[keys[0]]
  if (!Array.isArray(entries) || entries.length !== 1) return null
  const entry = entries[0] || {}
  if (Object.keys(entry).some((field) => !known.fields.includes(field))) return null
  switch (known.key) {
    case 'emailConfigs':
      return { ...base, type: 'email', to: entry.to || '', from: entry.from || '', smarthost: entry.smarthost || '' }
    case 'slackConfigs':
      return { ...base, type: 'slack', channel: entry.channel || '', apiURL: entry.apiURL ? `${entry.apiURL.name}/${entry.apiURL.key}` : '' }
    case 'webhookConfigs':
      return { ...base, type: 'webhook', url: entry.url || '', sendResolved: entry.sendResolved !== false }
    case 'pagerdutyConfigs':
      return { ...base, type: 'pagerduty', routingKey: entry.routingKey || '' }
    default:
      return { ...base, type: 'opsgenie', apiKey: entry.apiKey || '' }
  }
}

// AlertmanagerConfig 表单：接收器列表 + 根路由，与 Rancher 的 Route/Receiver 表单对应。
// 更复杂的写法（嵌套路由、抑制规则、多端点）回退到 JSON 编辑。
const alertmanagerConfigEditor = {
  fromSpec: (spec) => {
    const route = spec?.route || {}
    const routeKeys = ['receiver', 'groupBy', 'groupWait', 'groupInterval', 'repeatInterval', 'matchers']
    if (Object.keys(route).some((key) => !routeKeys.includes(key))) return null
    if ((spec?.inhibitRules || []).length) return null
    const rawReceivers = spec?.receivers || []
    const receivers = rawReceivers.map(receiverToForm)
    if (receivers.some((receiver) => receiver === null)) return null
    return {
      routeReceiver: route.receiver || receivers[0]?.name || 'null',
      groupBy: route.groupBy || ['namespace'],
      groupWait: route.groupWait || '30s',
      groupInterval: route.groupInterval || '5m',
      repeatInterval: route.repeatInterval || '12h',
      matchers: (route.matchers || []).map((matcher) => `${matcher.name || ''}${matcher.matchType === '=~' ? '=~' : '='}${matcher.value ?? ''}`),
      receivers: receivers.length ? receivers : [emptyReceiver()],
    }
  },
  toSpec: (values) => {
    const receivers = (values.receivers || [])
      .filter((item) => item?.name?.trim())
      .map((item) => {
        const receiver = { name: item.name.trim() }
        switch (item.type) {
          case 'email':
            receiver.emailConfigs = [{ to: item.to || '', from: item.from || '', smarthost: item.smarthost || '' }]
            break
          case 'slack':
            receiver.slackConfigs = [{ channel: item.channel || '', ...(item.apiURL ? { apiURL: secretRef(item.apiURL) } : {}) }]
            break
          case 'webhook':
            receiver.webhookConfigs = [{ url: item.url || '', sendResolved: item.sendResolved !== false }]
            break
          case 'pagerduty':
            receiver.pagerdutyConfigs = [{ routingKey: item.routingKey || '' }]
            break
          case 'opsgenie':
            receiver.opsgenieConfigs = [{ apiKey: item.apiKey || '' }]
            break
          default:
            break
        }
        return receiver
      })
    const matchers = (values.matchers || []).map((text) => String(text).trim()).filter(Boolean).map((text) => {
      const index = text.indexOf('=')
      if (index < 0) return { name: text, value: '', matchType: '=' }
      const name = text.slice(0, index).trim()
      const raw = text.slice(index + 1)
      return raw.startsWith('~') ? { name, value: raw.slice(1), matchType: '=~' } : { name, value: raw, matchType: '=' }
    })
    return {
      route: {
        receiver: (values.routeReceiver || 'null').trim(),
        groupBy: values.groupBy || [],
        groupWait: values.groupWait || '30s',
        groupInterval: values.groupInterval || '5m',
        repeatInterval: values.repeatInterval || '12h',
        matchers,
      },
      receivers,
    }
  },
  columns: [
    {
      title: '接收器',
      key: 'receivers',
      render: (_, row) => (row.object?.spec?.receivers || []).map((receiver) => receiver.name).filter(Boolean).join(', ') || '-',
    },
    { title: '根路由 →', key: 'route', render: (_, row) => row.object?.spec?.route?.receiver || '-' },
  ],
  render: (form, context) => <AlertmanagerConfigFields form={form} presets={context?.presets} />,
}

function AlertmanagerConfigFields({ form, presets }) {
  const receivers = Form.useWatch('receivers', form) || []
  const receiverOptions = receivers
    .map((receiver, index) => ({ value: (receiver?.name || '').trim(), label: receiver?.name?.trim() || `接收器 ${index + 1}` }))
    .filter((option) => option.value)
  return (
    <>
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 10 }}
        message="AlertmanagerConfig 只处理所在命名空间的告警（与 Rancher 一致）；没有命名空间标签的告警请在「监控中心」配置默认通知。"
      />
      <Form.List name="receivers">
        {(fields, { add, remove }) => (
          <>
            {fields.map((field) => {
              const type = receivers[field.name]?.type || 'webhook'
              return (
                <div key={field.key} style={{ border: '1px solid #e5e7eb', borderRadius: 8, padding: 12, marginBottom: 10 }}>
                  <div style={{ display: 'grid', gridTemplateColumns: '1fr 170px', gap: 8 }}>
                    <Form.Item name={[field.name, 'name']} label="接收器名称" rules={[{ required: true, message: '请输入接收器名称' }]}>
                      <Input placeholder="例如 ops-team" />
                    </Form.Item>
                    <Form.Item name={[field.name, 'type']} label="类型">
                      <Select options={RECEIVER_TYPES} />
                    </Form.Item>
                  </div>
                  {type === 'email' && (
                    <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr 1fr', gap: 8 }}>
                      <Form.Item name={[field.name, 'to']} label="收件人" rules={[{ required: true, message: '请输入收件人' }]}><Input placeholder="ops@example.com" /></Form.Item>
                      <Form.Item name={[field.name, 'from']} label="发件人"><Input placeholder="alertmanager@example.com" /></Form.Item>
                      <Form.Item name={[field.name, 'smarthost']} label="SMTP 地址"><Input placeholder="smtp.example.com:587" /></Form.Item>
                    </div>
                  )}
                  {type === 'slack' && (
                    <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 8 }}>
                      <Form.Item name={[field.name, 'channel']} label="Channel" rules={[{ required: true, message: '请输入 Channel' }]}><Input placeholder="#alerts 或 CHANNEL_ID" /></Form.Item>
                      <Form.Item name={[field.name, 'apiURL']} label="API 地址（Secret 名/键）" extra="与 AlertmanagerConfig 同命名空间的 Secret，例如 slack-token/api-url"><Input placeholder="slack-token/api-url" /></Form.Item>
                    </div>
                  )}
                  {type === 'webhook' && (
                    <>
                      <Form.Item name={[field.name, 'url']} label="Webhook 地址" rules={[{ required: true, message: '请输入 Webhook 地址' }]}>
                        <Input placeholder="https://example.com/hook" />
                      </Form.Item>
                      <div style={{ display: 'flex', alignItems: 'center', gap: 8, marginBottom: 8, flexWrap: 'wrap' }}>
                        <Form.Item name={[field.name, 'sendResolved']} valuePropName="checked" noStyle><Checkbox>同时发送恢复通知</Checkbox></Form.Item>
                        {presets && (
                          <>
                            <span className="muted" style={{ fontSize: 12 }}>驱动预设：</span>
                            {Object.entries(presets).map(([key, url]) => (
                              <Button key={key} size="small" onClick={() => form.setFieldValue(['receivers', field.name, 'url'], url)}>
                                {WEBHOOK_DRIVER_PRESETS[key] || key}
                              </Button>
                            ))}
                          </>
                        )}
                      </div>
                    </>
                  )}
                  {type === 'pagerduty' && (
                    <Form.Item name={[field.name, 'routingKey']} label="Integration Routing Key" rules={[{ required: true, message: '请输入 Routing Key' }]}><Input /></Form.Item>
                  )}
                  {type === 'opsgenie' && (
                    <Form.Item name={[field.name, 'apiKey']} label="OpsGenie API Key" rules={[{ required: true, message: '请输入 API Key' }]}><Input /></Form.Item>
                  )}
                  {type === 'null' && <div className="muted" style={{ fontSize: 12, marginBottom: 8 }}>不发送任何通知，仅作为占位接收器。</div>}
                  <Button type="link" size="small" danger icon={<DeleteOutlined />} onClick={() => remove(field.name)}>删除接收器</Button>
                </div>
              )
            })}
            <Button icon={<PlusOutlined />} onClick={() => add(emptyReceiver())}>添加接收器</Button>
          </>
        )}
      </Form.List>
      <div style={{ marginTop: 12, paddingTop: 10, borderTop: '1px solid #e5e7eb' }}>
        <div className="label" style={{ marginBottom: 8 }}>根路由</div>
        <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 8 }}>
          <Form.Item name="routeReceiver" label="接收器" rules={[{ required: true, message: '请选择接收器' }]} extra="从上方的接收器中选择。">
            <Select options={receiverOptions} />
          </Form.Item>
          <Form.Item name="groupBy" label="group_by" extra="按这些标签分组后合并发送。">
            <Select mode="tags" placeholder="namespace" options={['namespace', 'alertname', 'severity', 'pod', 'instance'].map((value) => ({ value, label: value }))} />
          </Form.Item>
        </div>
        <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr 1fr', gap: 8 }}>
          <Form.Item name="groupWait" label="group_wait"><Input placeholder="30s" /></Form.Item>
          <Form.Item name="groupInterval" label="group_interval"><Input placeholder="5m" /></Form.Item>
          <Form.Item name="repeatInterval" label="repeat_interval"><Input placeholder="12h" /></Form.Item>
        </div>
        <Form.Item name="matchers" label="匹配条件 matchers" extra="格式 name=value 或 name=~正则；留空表示该命名空间的全部告警。">
          <Select mode="tags" placeholder="severity=critical" />
        </Form.Item>
      </div>
    </>
  )
}
