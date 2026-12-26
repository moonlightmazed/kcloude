import { useEffect, useMemo, useState } from 'react'
import { Alert, Button, Form, Input, Modal, Select, Segmented, Spin, Table, Tabs, Tag, message } from 'antd'
import {
  CloudUploadOutlined,
  DeleteOutlined,
  DownloadOutlined,
  EditOutlined,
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
  createAlertmanagerSilence,
  deleteAlertmanagerSilence,
  fetchAlertmanagerAlerts,
  fetchAlertmanagerSilences,
  fetchKubernetesEvents,
  fetchMonitoringOverview,
  fetchObservabilityStacks,
  installObservabilityStack,
  syncAlertmanager,
  uninstallObservabilityStack,
} from '../api/observability.js'
import { useAppStore } from '../store/useAppStore'

const fetchAlertRules = resourceFetcher('observability', 'alert-rules')
const fetchAlertEvents = resourceFetcher('observability', 'alert-events')

const ALERT_RULE_EDIT_FIELDS = [
  { name: 'cluster', label: '适用集群' },
  { name: 'namespace', label: '命名空间（可选）' },
  { name: 'expr', label: '告警表达式' },
  { name: 'for', label: '持续时间' },
  { name: 'severity', label: '级别' },
  { name: 'channel', label: '通知渠道' },
]

const CRD_DEFAULT_SPECS = {
  'prometheus-rules': {
    groups: [{
      name: 'kcloude-example',
      rules: [{ alert: 'ExampleAlert', expr: 'vector(1)', for: '5m', labels: { severity: 'warning' } }],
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
    route: { receiver: 'kcloude-webhook', groupBy: ['alertname', 'namespace'] },
    receivers: [{
      name: 'kcloude-webhook',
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

function StackStatusCard({ component, label, item, busy, onInstall, onUninstall }) {
  const installed = Boolean(item?.installed)
  const ready = Boolean(item?.ready)
  const workloads = Array.isArray(item?.workloads) ? item.workloads : []
  const readyWorkloads = workloads.filter((workload) => workload.ready).length
  const missingCRDs = Array.isArray(item?.crds?.missing) ? item.crds.missing : []
  const job = item?.job
  const pending = job?.status === 'Pending' || busy
  const state = ready ? 'Ready' : installed ? 'Pending' : item?.error ? 'Error' : 'NotInstalled'
  return (
    <section className="panel mini-card">
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8 }}>
        <div className="label"><CloudUploadOutlined /> {label}</div>
        <StatusTag value={state} />
      </div>
      <div className="value" style={{ fontSize: 20 }}>{installed ? (item?.version || '版本未知') : '未安装'}</div>
      <div className="foot">
        CRD {installed && missingCRDs.length === 0 ? '完整' : `缺失 ${missingCRDs.length}`} · 工作负载 {readyWorkloads}/{workloads.length}
      </div>
      {component === 'logging' && (
        <div className="foot">默认 Kafka 采集链路：{item?.ingestConfigured ? '已配置' : '未配置'}</div>
      )}
      {item?.error && <div style={{ color: '#c0392b', fontSize: 12, marginTop: 6 }}>{item.error}</div>}
      {job && <div className="foot">任务 {job.status}：{job.message || '-'}</div>}
      <div style={{ display: 'flex', gap: 8, marginTop: 12 }}>
        {!installed && (
          <Button type="primary" size="small" loading={pending} onClick={onInstall}>安装</Button>
        )}
        {installed && (
          <>
            <Button size="small" loading={pending} onClick={onInstall}>升级/修复</Button>
            <Button danger size="small" loading={pending} onClick={onUninstall}>卸载</Button>
          </>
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

  const runStackAction = async (component, action) => {
    setStackBusy(`${component}:${action}`)
    try {
      if (action === 'install') await installObservabilityStack(clusterId, component)
      else await uninstallObservabilityStack(clusterId, component)
      message.success(`${component === 'monitoring' ? 'Monitoring' : 'Logging'} ${action === 'install' ? '安装任务已提交' : '卸载任务已提交'}`)
      setRefreshTick((tick) => tick + 1)
    } catch (err) {
      message.error(err.message || '组件操作失败')
    } finally {
      setStackBusy('')
    }
  }

  const confirmUninstall = (component, label) => {
    Modal.confirm({
      title: `卸载 ${label}`,
      content: `将卸载集群 ${clusterId} 中的 ${label} Helm release 与 CRD，并清理其系统资源。请输入确认操作。`,
      okText: '确认卸载',
      okButtonProps: { danger: true },
      cancelText: '取消',
      onOk: () => runStackAction(component, 'uninstall'),
    })
  }

  const kpis = overview?.kpis || {}
  const sparklines = overview?.sparklines || {}
  const prometheusCards = overview ? [
    { label: 'CPU 使用率', value: `${numberValue(kpis.cpuPercent).toFixed(1)}%`, points: sparklines.cpuPercent, sub: 'Prometheus 节点指标', color: '#1f8a5b' },
    { label: '内存使用率', value: `${numberValue(kpis.memoryPercent).toFixed(1)}%`, points: sparklines.memoryPercent, sub: 'Prometheus 节点指标', color: '#3b82c4' },
    { label: '磁盘使用率', value: `${numberValue(kpis.diskPercent).toFixed(1)}%`, points: [], sub: '根分区容量', color: '#e8a23a' },
    { label: '网络接收速率', value: `${formatBytes(kpis.networkReceiveBytes)}/s`, points: sparklines.networkReceiveBytes, sub: '节点网络接收', color: '#7c5cbf' },
    { label: '节点数', value: numberValue(kpis.nodes).toFixed(0), points: [], sub: 'kube_node_info', color: '#1f8a5b' },
    { label: 'Pod 数', value: numberValue(kpis.pods).toFixed(0), points: [], sub: 'kube_pod_info', color: '#1f8a5b' },
  ] : []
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
        desc="Monitoring、Grafana、Alertmanager、Prometheus 与 Logging 均为真实组件状态；集群资源指标来自 Prometheus，网关 QPS/P99 属于 Kcloude 自有功能并继续保留。"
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
        <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
          {['monitoring', 'logging'].map((component) => (
            <StackStatusCard
              key={component}
              component={component}
              label={component === 'monitoring' ? 'Monitoring（Prometheus + Grafana + Alertmanager）' : 'Logging（Fluent Bit + Fluentd Operator）'}
              item={stacks?.[component]}
              busy={stackBusy.startsWith(`${component}:`)}
              onInstall={() => runStackAction(component, 'install')}
              onUninstall={() => confirmUninstall(component, component === 'monitoring' ? 'Monitoring' : 'Logging')}
            />
          ))}
        </div>
      </Panel>
      {overviewError && clusterId && <Alert type="warning" showIcon message={overviewError} style={{ marginBottom: 14 }} />}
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
    </>
  )
}

export function AlertRules() {
  const showChannels = async () => {
    try {
      const res = await listResource('observability', 'alert-rules', { page: 1, pageSize: 100 })
      const channels = [...new Set(res.data.map((rule) => rule.channel).filter(Boolean))]
      Modal.info({
        title: '告警规则使用的通知渠道',
        okText: '关闭',
        content: (
          <div style={{ marginTop: 8 }}>
            {channels.length === 0 && <span className="muted">暂无通知渠道</span>}
            {channels.map((channel) => (
              <div key={channel} className="status-row"><span className="dot green" /><span>{channel}</span></div>
            ))}
          </div>
        ),
      })
    } catch (err) {
      message.error(err.message || '加载通知渠道失败')
    }
  }
  const columns = [
    { title: '规则名称', dataIndex: 'name', render: (value) => <b>{value}</b> },
    { title: '适用集群', dataIndex: 'cluster' },
    { title: '命名空间', dataIndex: 'namespace', render: (value) => value || '-' },
    { title: '告警表达式', dataIndex: 'expr', render: (value) => <span className="mono" style={{ fontSize: 12 }}>{value}</span> },
    { title: '持续时间', dataIndex: 'for' },
    { title: '级别', dataIndex: 'severity', render: (value) => <span style={{ color: value === '严重' ? '#d9534f' : value === '警告' ? '#c5821e' : '#5b6875', fontWeight: 600 }}>{value}</span> },
    { title: '通知渠道', dataIndex: 'channel' },
    { title: '引擎', dataIndex: 'engine', render: (value) => <Tag color={value === 'prometheus' ? 'green' : 'default'} bordered={false}>{value === 'prometheus' ? 'PrometheusRule' : 'Kcloude 本地'}</Tag> },
    { title: '同步状态', dataIndex: 'prometheusStatus', render: (value, row) => value === 'Synced' ? <StatusTag value="Ready" /> : <span className="muted">{row.prometheusRuleName ? value || '已同步' : '未同步'}</span> },
    { title: '最近触发', dataIndex: 'lastTriggered', render: (value) => <span className="muted">{value || '-'}</span> },
    {
      title: '操作',
      key: 'op',
      fixed: 'right',
      render: (_, row) => (
        <RowActions
          items={['查看表达式测试', '规则静默 1 小时', '同步到 Prometheus', '取消 Prometheus 同步', '编辑规则', '删除']}
          actionMap={{
            '规则静默 1 小时': 'silence',
            '同步到 Prometheus': 'sync',
            '取消 Prometheus 同步': 'unsync',
          }}
          resource={{ module: 'observability', resource: 'alert-rules', row, editFields: ALERT_RULE_EDIT_FIELDS }}
        />
      ),
    },
  ]
  return (
    <DataTablePage
      title="告警规则"
      desc="Kcloude 自定义规则继续保留本地评估；指定具体集群并把表达式按集群标签限定后，可同步为真实 PrometheusRule，由 Prometheus 评估并由 Alertmanager 处理生命周期。"
      fetchData={fetchAlertRules}
      module="observability"
      resource="alert-rules"
      columns={columns}
      searchPlaceholder="搜索规则 / 表达式 / 命名空间"
      filters={[{ key: 'severity', label: '级别' }, { key: 'status', label: '状态' }, { key: 'engine', label: '引擎' }]}
      extra={<Button onClick={showChannels}>通知渠道</Button>}
      createText="创建告警规则"
      createFields={[
        { name: 'name', label: '规则名称', required: true },
        { name: 'cluster', label: '适用集群', initialValue: '全局', placeholder: '集群名称，或“全局”' },
        { name: 'namespace', label: '命名空间（可选）', placeholder: 'Project 规则建议填写绑定命名空间' },
        { name: 'expr', label: '告警表达式', required: true, placeholder: 'up{cluster="local"} == 0' },
        { name: 'for', label: '持续时间', initialValue: '5 分钟' },
        { name: 'severity', label: '级别', type: 'select', options: ['严重', '警告', '提示'], initialValue: '警告' },
        { name: 'channel', label: '通知渠道', initialValue: '企业微信' },
      ]}
    />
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
    { title: '来源', dataIndex: 'source', render: (value) => value === 'alertmanager' ? 'Alertmanager' : value === 'evaluator' ? 'Kcloude 评估器' : value || '-' },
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
      desc="Alertmanager 事件以 fingerprint + startsAt 幂等写入并在恢复时自动关闭；支持确认、真实 Alertmanager silence 和按集群/命名空间关联日志。"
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
        description="维护真实 monitoring.coreos.com/v1alpha1 AlertmanagerConfig，包含 receiver 与 route；保存前由后端校验 receiver，密钥字段在响应中脱敏。"
        defaultNamespace="default"
        specTemplate={CRD_DEFAULT_SPECS['alertmanager-configs']}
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

function CrdResourceManager({ resource, label, description, defaultNamespace = 'default', fixedNamespace, specTemplate }) {
  const clusterId = useAppStore((state) => state.clusterId)
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)
  const [keyword, setKeyword] = useState('')
  const [open, setOpen] = useState(false)
  const [editing, setEditing] = useState(null)
  const [saving, setSaving] = useState(false)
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

  const openCreate = () => {
    setEditing(null)
    form.resetFields()
    form.setFieldsValue({
      name: '',
      namespace: fixedNamespace || defaultNamespace,
      spec: JSON.stringify(specTemplate || {}, null, 2),
    })
    setOpen(true)
  }

  const openEdit = (row) => {
    setEditing(row)
    form.setFieldsValue({
      name: row.name,
      namespace: row.namespace || fixedNamespace || defaultNamespace,
      spec: JSON.stringify(row.object?.spec || {}, null, 2),
    })
    setOpen(true)
  }

  const submit = async () => {
    let values
    try {
      values = await form.validateFields()
    } catch {
      return
    }
    let spec
    try {
      spec = JSON.parse(values.spec || '{}')
      if (!spec || typeof spec !== 'object' || Array.isArray(spec)) throw new Error('spec must be object')
    } catch {
      message.error('spec 必须是合法 JSON 对象')
      return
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
        width={760}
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
          <Form.Item label="Spec JSON" name="spec" rules={[{ required: true, message: '请输入 spec JSON' }]}>
            <Input.TextArea rows={15} className="mono" style={{ fontSize: 12 }} />
          </Form.Item>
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
        desc="直接管理 Kubernetes 中的 PrometheusRule、ServiceMonitor、PodMonitor 与 AlertmanagerConfig；列表、状态与写入均来自真实 CRD，并通过 impersonation 执行下游 RBAC。"
      />
      {!clusterId && <Alert type="warning" showIcon message="请先在顶部选择集群" style={{ marginBottom: 14 }} />}
      <Tabs
        items={[
          {
            key: 'prometheus-rules',
            label: 'PrometheusRule',
            children: <CrdResourceManager resource="prometheus-rules" label="PrometheusRule" description="Prometheus 原生告警/记录规则，适用于所有符合标签选择器的规则组。" specTemplate={CRD_DEFAULT_SPECS['prometheus-rules']} />,
          },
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
          {
            key: 'alertmanager-configs',
            label: 'AlertmanagerConfig',
            children: <CrdResourceManager resource="alertmanager-configs" label="AlertmanagerConfig" description="声明 Alertmanager receiver 与 route，Prometheus Operator 会合并为 Alertmanager 配置。" specTemplate={CRD_DEFAULT_SPECS['alertmanager-configs']} />,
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
