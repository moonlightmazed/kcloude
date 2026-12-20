import { useEffect, useMemo, useState } from 'react'
import { Button, message, Input, Select, Segmented, Spin, Modal } from 'antd'
import { SearchOutlined, DownloadOutlined, ReloadOutlined } from '@ant-design/icons'
import { DataTablePage, PageHead, Panel, StatusTag, Ring, RowActions, ServerTable, doAction, showActionOutput } from '../components/ui.jsx'
import { downloadCsv, fetchAll, fetchMetrics, listResource, resourceFetcher, runResourceAction } from '../api/client'
import { useAppStore } from '../store/useAppStore'

const fetchAlertRules = resourceFetcher('observability', 'alert-rules')
const fetchAlertEvents = resourceFetcher('observability', 'alert-events')

function Sparkline({ points, color = '#1f8a5b', height = 54 }) {
  if (!points || points.length < 2) return <div style={{ height }} />
  const w = 240
  const max = Math.max(...points)
  const min = Math.min(...points)
  const span = max - min || 1
  const coords = points.map((p, i) => `${(i / (points.length - 1)) * w},${height - 6 - ((p - min) / span) * (height - 12)}`).join(' ')
  return (
    <svg viewBox={`0 0 ${w} ${height}`} preserveAspectRatio="none" style={{ width: '100%', height }}>
      <polygon points={`0,${height} ${coords} ${w},${height}`} fill={color} opacity="0.10" />
      <polyline points={coords} fill="none" stroke={color} strokeWidth="2" strokeLinejoin="round" strokeLinecap="round" />
    </svg>
  )
}

export function Monitoring() {
  const clusterId = useAppStore((s) => s.clusterId)
  const [range, setRange] = useState('1h')
  const [refreshing, setRefreshing] = useState(false)
  const [clusters, setClusters] = useState([])
  const [metrics, setMetrics] = useState({ qps: 0, p99: 0, qpsSeries: [], p99Series: [], firingAlerts: 0, namespaces: [] })
  const [refreshTick, setRefreshTick] = useState(0)

  const load = async (selectedRange) => {
    const [res, m] = await Promise.all([
      listResource('cluster', 'clusters', { page: 1, pageSize: 100 }),
      fetchMetrics(selectedRange),
    ])
    setClusters(res.data)
    setMetrics(m)
    return {
      clusters: res.data.length,
      nodes: res.data.reduce((acc, c) => acc + (Number(c.nodes) || 0), 0),
      pods: res.data.reduce((acc, c) => acc + (Number(c.pods) || 0), 0),
      firingAlerts: m.firingAlerts ?? 0,
    }
  }

  useEffect(() => {
    const onChanged = () => setRefreshTick((t) => t + 1)
    window.addEventListener('kcloudde:data-changed', onChanged)
    return () => window.removeEventListener('kcloudde:data-changed', onChanged)
  }, [])

  useEffect(() => {
    load(range).catch(() => {})
  }, [range, clusterId, refreshTick])

  const refresh = async () => {
    setRefreshing(true)
    try {
      const res = await load(range)
      message.success(`指标已刷新：集群 ${res.clusters ?? 0}，节点 ${res.nodes ?? 0}，Pod ${res.pods ?? 0}，触发告警 ${res.firingAlerts ?? 0}`)
    } catch (err) {
      message.error(err.message || '刷新失败')
    } finally {
      setRefreshing(false)
    }
  }

  const avg = (key) => (clusters.length ? Math.round(clusters.reduce((acc, c) => acc + (Number(c[key]) || 0), 0) / clusters.length) : 0)
  const qpsText = Number(metrics.qps || 0).toLocaleString('zh-CN', { maximumFractionDigits: 2 })
  return (
    <>
      <PageHead
        title="监控中心"
        desc="查看集群、节点与工作负载的资源趋势，统一接入 Prometheus 指标与自定义业务指标。"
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
      <div className="grid stat-grid" style={{ gridTemplateColumns: 'repeat(4, minmax(0, 1fr))', marginBottom: 14 }}>
        {[
          { label: 'CPU 使用率', value: `${avg('cpu')}%`, pts: clusters.map((c) => Number(c.cpu) || 0), sub: `集群平均 · ${clusters.length} 个集群` },
          { label: '内存使用率', value: `${avg('mem')}%`, pts: clusters.map((c) => Number(c.mem) || 0), sub: `集群平均 · ${clusters.length} 个集群` },
          { label: '请求 QPS', value: qpsText, pts: metrics.qpsSeries, sub: '入口网关实时请求' },
          { label: 'P99 延迟', value: `${Math.round(Number(metrics.p99) || 0)} ms`, pts: metrics.p99Series, sub: '近 15 分钟网关请求' },
        ].map((s) => (
          <section className="panel mini-card" key={s.label}>
            <div className="label">{s.label}</div>
            <div style={{ display: 'flex', alignItems: 'flex-end', justifyContent: 'space-between', gap: 10 }}>
              <div>
                <div className="value">{s.value}</div>
                <div className="foot">{s.sub}</div>
              </div>
              <div style={{ flex: 1, minWidth: 80 }}><Sparkline points={s.pts} /></div>
            </div>
          </section>
        ))}
      </div>
      <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
        <Panel title="命名空间资源用量（Top 5）">
          <div className="status-rows">
            {metrics.namespaces.length === 0 && <span className="muted">暂无命名空间数据</span>}
            {metrics.namespaces.map((n) => (
              <div className="status-row" key={n.name} style={{ gap: 14 }}>
                <span className="name mono" style={{ width: 90, flexBasis: 90 }}>{n.name}</span>
                <div style={{ flex: 1 }}>
                  <div className="kv-row"><span className="k">CPU</span><span className="v">{n.cpu}%</span></div>
                  <div className="bar"><i style={{ width: `${n.cpu}%` }} /></div>
                </div>
                <div style={{ flex: 1 }}>
                  <div className="kv-row"><span className="k">内存</span><span className="v">{n.mem}%</span></div>
                  <div className="bar"><i style={{ width: `${n.mem}%` }} /></div>
                </div>
              </div>
            ))}
          </div>
        </Panel>
        <Panel title="集群资源水位">
          <div style={{ display: 'flex', justifyContent: 'space-around', flexWrap: 'wrap', gap: 18, padding: '8px 0' }}>
            {clusters.length === 0 && <span className="muted">暂无集群数据</span>}
            {clusters.slice(0, 4).map((c) => (
              <div key={c._id ?? c.name} style={{ textAlign: 'center' }}>
                <Ring percent={Number(c.cpu) || 0} label="CPU" color={Number(c.mem) > 80 ? '#d9534f' : '#1f8a5b'} />
                <div style={{ marginTop: 8, fontSize: 13, fontWeight: 600 }}>{c.name}</div>
                <div className="muted" style={{ fontSize: 12 }}>{c.nodes} 节点 · {c.pods} Pod · 内存 {c.mem}%</div>
              </div>
            ))}
          </div>
        </Panel>
      </div>
    </>
  )
}

export function AlertRules() {
  const showChannels = async () => {
    try {
      const res = await listResource('observability', 'alert-rules', { page: 1, pageSize: 100 })
      const channels = [...new Set(res.data.map((r) => r.channel).filter(Boolean))]
      Modal.info({
        title: '通知渠道',
        okText: '关闭',
        content: (
          <div style={{ marginTop: 8 }}>
            {channels.length === 0 && <span className="muted">暂无通知渠道</span>}
            {channels.map((c) => (
              <div key={c} className="status-row"><span className="dot green" /><span>{c}</span></div>
            ))}
          </div>
        ),
      })
    } catch (err) {
      message.error(err.message || '加载通知渠道失败')
    }
  }
  const columns = [
    { title: '规则名称', dataIndex: 'name', render: (v) => <b>{v}</b> },
    { title: '适用集群', dataIndex: 'cluster' },
    { title: '告警表达式', dataIndex: 'expr', render: (v) => <span className="mono" style={{ fontSize: 12 }}>{v}</span> },
    { title: '持续时间', dataIndex: 'for' },
    { title: '级别', dataIndex: 'severity', render: (v) => <span style={{ color: v === '严重' ? '#d9534f' : v === '警告' ? '#c5821e' : '#5b6875', fontWeight: 600 }}>{v}</span> },
    { title: '通知渠道', dataIndex: 'channel' },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '最近触发', dataIndex: 'lastTriggered', render: (v) => <span className="muted">{v}</span> },
    { title: '操作', key: 'op', fixed: 'right', render: (_, r) => <div style={{ display: 'flex' }}><Button type="link" size="small" onClick={() => doAction('observability', 'alert-rules', r, 'silence', undefined, '已静默 1 小时')}>静默</Button><RowActions items={['编辑规则', '查看表达式测试', '删除']} resource={{ module: 'observability', resource: 'alert-rules', row: r }} onAction={async (label) => { if (label === '查看表达式测试') { await showActionOutput('observability', 'alert-rules', r, 'test', '表达式测试'); return true } return false }} /></div> },
  ]
  return (
    <DataTablePage
      title="告警规则"
        desc="配置 PromQL 规则（返回非零即命中）、级别、持续时间和通知渠道；实际通知渠道在系统设置中统一配置。"
      fetchData={fetchAlertRules}
      module="observability"
      resource="alert-rules"
      columns={columns}
      searchPlaceholder="搜索规则 / 表达式"
      filters={[{ key: 'severity', label: '级别' }, { key: 'status', label: '状态' }]}
      extra={<Button onClick={showChannels}>通知渠道</Button>}
      createText="创建告警规则"
      createFields={[
        { name: 'name', label: '规则名称', required: true },
        { name: 'cluster', label: '适用集群', initialValue: '全局' },
        { name: 'expr', label: '告警表达式', required: true, placeholder: 'node_cpu_usage_ratio > 0.85' },
        { name: 'for', label: '持续时间', initialValue: '5 分钟' },
        { name: 'severity', label: '级别', type: 'select', options: ['严重', '警告', '提示'], initialValue: '警告' },
        { name: 'channel', label: '通知渠道', initialValue: '企业微信' },
        { name: 'status', label: '状态', type: 'select', options: ['Normal', 'Firing'], initialValue: 'Normal' },
        { name: 'lastTriggered', label: '最近触发', initialValue: '-' },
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
    { title: '触发时间', dataIndex: 'time', width: 170, render: (v) => <span className="muted">{v}</span> },
    { title: '规则', dataIndex: 'rule', render: (v) => <b>{v}</b> },
    { title: '告警对象', dataIndex: 'target', render: (v) => <span className="mono" style={{ fontSize: 12 }}>{v}</span> },
    { title: '集群', dataIndex: 'cluster' },
    { title: '级别', dataIndex: 'severity', render: (v) => <span style={{ color: v === '严重' ? '#d9534f' : '#c5821e', fontWeight: 600 }}>{v}</span> },
    { title: '当前值', dataIndex: 'value' },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '操作', key: 'op', render: (_, r) => <RowActions items={['查看详情', '静默', '查看关联日志', '删除']} resource={{ module: 'observability', resource: 'alert-events', row: r }} actionMap={{ 静默: 'silence' }} onAction={async (label) => { if (label === '查看关联日志') { await showActionOutput('observability', 'alert-events', r, 'related-logs', '关联日志'); return true } return false }} /> },
  ]
  return (
    <DataTablePage
      title="告警事件"
      desc="查看正在触发与已恢复的告警事件，支持静默、抑制和跳转排查。"
      fetchData={fetchAlertEvents}
      module="observability"
      resource="alert-events"
      columns={columns}
      searchPlaceholder="搜索规则 / 对象 / 集群"
      filters={[{ key: 'status', label: '状态' }, { key: 'severity', label: '级别' }]}
      extra={<Button onClick={ackAll}>全部确认</Button>}
    />
  )
}

export function Logs() {
  const [pod, setPod] = useState('all')
  const [level, setLevel] = useState('ALL')
  const [kw, setKw] = useState('')
  const [rows, setRows] = useState([])
  const [total, setTotal] = useState(0)
  const [loading, setLoading] = useState(false)
  const [podList, setPodList] = useState([])
  const [reloadTick, setReloadTick] = useState(0)
  const [exporting, setExporting] = useState(false)
  const levels = ['ALL', 'INFO', 'WARN', 'ERROR']

  const exportLogs = async () => {
    setExporting(true)
    try {
      const data = await fetchAll('observability', 'logs', {
        keyword: kw,
        filters: { level: level === 'ALL' ? undefined : level, pod: pod === 'all' ? undefined : pod },
      })
      downloadCsv(`logs-${Date.now()}.csv`, [
        { key: 'time', label: '时间' }, { key: 'level', label: '级别' }, { key: 'pod', label: 'Pod' }, { key: 'msg', label: '内容' },
      ], data)
      message.success(`已导出 ${data.length} 条日志`)
    } catch (err) {
      message.error(err.message || '导出失败')
    } finally {
      setExporting(false)
    }
  }

  useEffect(() => {
    let alive = true
    listResource('observability', 'logs', { page: 1, pageSize: 100 })
      .then((r) => {
        if (alive) setPodList([...new Set(r.data.map((l) => l.pod))])
      })
      .catch(() => {})
    return () => {
      alive = false
    }
  }, [])

  useEffect(() => {
    let alive = true
    setLoading(true)
    listResource('observability', 'logs', {
      page: 1,
      pageSize: 100,
      keyword: kw,
      filters: { level: level === 'ALL' ? undefined : level, pod: pod === 'all' ? undefined : pod },
    })
      .then((r) => {
        if (alive) {
          setRows(r.data)
          setTotal(r.total || 0)
        }
      })
      .catch((e) => {
        if (alive) message.error(e.message || '日志检索失败')
      })
      .finally(() => {
        if (alive) setLoading(false)
      })
    return () => {
      alive = false
    }
  }, [pod, level, kw, reloadTick])

  const podOpts = useMemo(() => [{ label: '全部 Pod', value: 'all' }, ...podList.map((p) => ({ label: p, value: p }))], [podList])

  return (
    <>
      <PageHead
        title="日志中心"
        desc="集中检索已采集到平台的日志，支持按 Pod、级别、集群和关键字过滤。"
        extra={
          <>
            <Button icon={<DownloadOutlined />} loading={exporting} onClick={exportLogs}>导出</Button>
            <Button icon={<ReloadOutlined />} onClick={() => setReloadTick((t) => t + 1)}>刷新</Button>
          </>
        }
      />
      <div className="grid stat-grid" style={{ gridTemplateColumns: 'repeat(4, minmax(0, 1fr))', marginBottom: 14 }}>
        <section className="panel mini-card"><div className="label">当前检索结果</div><div className="value">{total}</div><div className="foot">本页 {rows.length} 条 · 来自日志接口</div></section>
        <section className="panel mini-card"><div className="label">ERROR 级别</div><div className="value" style={{ color: '#d9534f' }}>{rows.filter((l) => l.level === 'ERROR').length}</div><div className="foot">本页 {rows.length} 条中统计</div></section>
        <section className="panel mini-card"><div className="label">涉及 Pod 数</div><div className="value">{podList.length}</div><div className="foot">当前有日志的 Pod</div></section>
        <section className="panel mini-card"><div className="label">WARN 级别</div><div className="value" style={{ color: '#c5821e' }}>{rows.filter((l) => l.level === 'WARN').length}</div><div className="foot">本页 {rows.length} 条中统计</div></section>
      </div>
      <Panel title="日志检索" icon={<SearchOutlined />} bodyStyle={{ paddingTop: 12 }}>
        <div className="toolbar">
          <Select
            value={pod}
            onChange={setPod}
            style={{ width: 280 }}
            options={podOpts}
          />
          <Select value={level} onChange={setLevel} style={{ width: 120 }} options={levels.map((l) => ({ label: l, value: l }))} />
          <Input.Search allowClear placeholder="搜索关键字，例如 panic / timeout" style={{ width: 280 }} onSearch={setKw} />
          <span className="spacer" />
          {loading ? <Spin size="small" /> : <span className="muted" style={{ fontSize: 12 }}>共 {total} 条 · 本页 {rows.length} 条</span>}
        </div>
        <div className="log-view">
          {!loading && rows.length === 0 && <div className="muted">没有匹配的日志</div>}
          {rows.map((l, i) => (
            <div key={i}>
              <span className="muted">{l.time}</span>{' '}
              <span className={`lvl-${String(l.level || '').toLowerCase()}`}>[{l.level}]</span>{' '}
              <span style={{ color: '#8fb8a3' }}>{l.pod}</span> {l.msg}
            </div>
          ))}
        </div>
      </Panel>
    </>
  )
}
