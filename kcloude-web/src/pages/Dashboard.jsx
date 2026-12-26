import { useEffect, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { Button, Modal, message } from 'antd'
import {
  CloudServerOutlined,
  ThunderboltOutlined,
  DatabaseOutlined,
  HddOutlined,
  LineChartOutlined,
  ApiOutlined,
  DeploymentUnitOutlined,
  ReloadOutlined,
  ClockCircleOutlined,
  SyncOutlined,
  SafetyCertificateOutlined,
} from '@ant-design/icons'
import { Panel, Ring, StatusTag } from '../components/ui.jsx'
import { useAppStore } from '../store/useAppStore'
import { fetchMetrics, fetchOverview, listResource, runResourceAction } from '../api/client'

function StatCard({ icon, title, percent, children, color }) {
  return (
    <section className="panel stat-card">
      <div className="stat-card-head">
        {icon}
        {title}
      </div>
      <div className="stat-card-body">
        <Ring percent={percent} color={color} />
        <div style={{ flex: 1, minWidth: 0 }}>{children}</div>
      </div>
    </section>
  )
}

function KV({ k, v }) {
  return (
    <div className="kv-row">
      <span className="k">{k}</span>
      <span className="v" title={String(v)}>{v}</span>
    </div>
  )
}

export default function Dashboard() {
  const navigate = useNavigate()
  const { clusterId } = useAppStore()
  const [clusters, setClusters] = useState([])
  const [alertEvents, setAlertEvents] = useState([])
  const [services, setServices] = useState([])
  const [overview, setOverview] = useState({})
  const [metrics, setMetrics] = useState({ qps: 0, p99: 0 })
  const [loaded, setLoaded] = useState(false)
  const [checking, setChecking] = useState(false)
  const [refreshTick, setRefreshTick] = useState(0)

  useEffect(() => {
    const onChanged = () => setRefreshTick((t) => t + 1)
    window.addEventListener('kcloudde:data-changed', onChanged)
    return () => window.removeEventListener('kcloudde:data-changed', onChanged)
  }, [])

  useEffect(() => {
    let alive = true
    listResource('cluster', 'clusters', { page: 1, pageSize: 100 })
      .then((r) => { if (alive) setClusters(r.data) })
      .catch(() => {})
      .finally(() => { if (alive) setLoaded(true) })
    // 最新告警排在最前（服务端默认按时间倒序，这里显式指定以防万一）。
    listResource('observability', 'alert-events', { page: 1, pageSize: 4, sortField: 'time', sortOrder: 'descend' })
      .then((r) => { if (alive) setAlertEvents(r.data) })
      .catch(() => {})
    listResource('network', 'services', { page: 1, pageSize: 100 })
      .then((r) => { if (alive) setServices(r.data) })
      .catch(() => {})
    fetchOverview()
      .then((d) => { if (alive) setOverview(d || {}) })
      .catch(() => {})
    fetchMetrics()
      .then((d) => { if (alive) setMetrics(d || { qps: 0, p99: 0 }) })
      .catch(() => {})
    return () => { alive = false }
  }, [clusterId, refreshTick])

  const cluster = clusters.find((c) => c.id === clusterId || c.name === clusterId) || clusters[0]

  const selfCheck = async () => {
    if (!cluster?._id) {
      message.warning('集群数据尚未加载完成')
      return
    }
    setChecking(true)
    try {
      const res = await runResourceAction('cluster', 'clusters', cluster, 'selfcheck')
      const refreshed = await listResource('cluster', 'clusters', { page: 1, pageSize: 100 })
      setClusters(refreshed.data)
      if (res.issues?.length) {
        Modal.warning({ title: `集群自检 · ${res.cluster}`, content: `结果：${res.result}。需要关注：${res.issues.join('；')}（${res.checkedAt}）` })
      } else {
        Modal.success({ title: `集群自检 · ${res.cluster}`, content: `检查通过，未发现异常。（${res.checkedAt}）` })
      }
    } catch (err) {
      message.error(err.message || '集群自检失败')
    } finally {
      setChecking(false)
    }
  }

  if (!cluster) {
    return (
      <Panel title="集群概览">
        <span className="muted">{loaded ? '暂无集群数据' : '正在加载集群数据...'}</span>
      </Panel>
    )
  }

  const firing = Number(overview.firingAlerts ?? metrics.firingAlerts ?? 0)
  const degradedDeployments = Number(overview.degradedDeployments ?? 0)
  const unhealthyPods = Number(overview.unhealthyPods ?? 0)
  const unhealthyServices = overview.unhealthyServices != null
    ? Number(overview.unhealthyServices)
    : services.filter((s) => !s.endpoints || String(s.endpoints).startsWith('0')).length
  const serviceTotal = Number(overview.services ?? services.length)
  const workloadOk = degradedDeployments === 0 && unhealthyPods === 0
  const networkOk = unhealthyServices === 0
  const statusRows = [
    { name: '节点就绪', ok: Number(cluster.readyNodes) === Number(cluster.nodes), state: `${cluster.readyNodes ?? '-'} / ${cluster.nodes ?? '-'}`, detail: '来自集群数据' },
    { name: '工作负载', ok: workloadOk, state: `${overview.deployments ?? '-'} 个 Deployment`, detail: workloadOk ? `${overview.pods ?? '-'} 个 Pod 运行正常` : `Degraded ${degradedDeployments} 个 · 异常 Pod ${unhealthyPods} 个` },
    { name: '网络服务', ok: networkOk, state: `${overview.services ?? services.length} 个 Service`, detail: serviceTotal === 0 ? '当前没有 Service 数据' : networkOk ? '全部 Service 端点正常' : `异常端点 Service ${unhealthyServices} 个` },
    { name: '触发告警', ok: firing === 0, state: `${firing} 条`, detail: '来自可观测性模块' },
  ]

  return (
    <>
      <section className="panel hero" style={{ marginBottom: 14 }}>
        <div className="hero-left">
          <div className="hero-icon">
            <CloudServerOutlined />
          </div>
          <div>
            <div className="hero-name">{cluster.name}</div>
            <div className="hero-meta">
              Kubernetes {cluster.version || '-'} · {cluster.provider || '-'} · {cluster.region || '-'}
            </div>
            <div className="hero-meta-row">
              <span><DeploymentUnitOutlined /> 环境 {cluster.env || '-'}</span>
              <span><SyncOutlined /> 同步于 {String(cluster.lastSyncAt || cluster.updatedAt || '-')}</span>
            </div>
          </div>
        </div>
        <div className="hero-stats">
          <div>
            <div className="hero-stat-label">节点就绪</div>
            <div className="hero-stat-value">{cluster.readyNodes} / {cluster.nodes}</div>
          </div>
          <div>
            <div className="hero-stat-label">Pod 数</div>
            <div className="hero-stat-value">{cluster.pods}</div>
          </div>
          <div>
            <div className="hero-stat-label">集群状态</div>
            <div className="hero-stat-value" style={{ fontSize: 14 }}>
              <span className={`dot ${cluster.status === 'Healthy' ? 'green' : 'orange'}`} />
              <span style={{ color: cluster.status === 'Healthy' ? '#1f8a5b' : '#c5821e', fontSize: 13 }}>
                {cluster.status || '-'}
              </span>
            </div>
          </div>
          <Button icon={<SafetyCertificateOutlined />} loading={checking} onClick={selfCheck}>
            集群自检
          </Button>
        </div>
      </section>

      <div className="grid stat-grid" style={{ gridTemplateColumns: 'repeat(4, minmax(0, 1fr))', marginBottom: 14 }}>
        <StatCard icon={<ThunderboltOutlined />} title="CPU" percent={Number(cluster.cpu) || 0} color="#1f8a5b">
          <div className="stat-title">处理器</div>
          <div className="kv-list">
            <KV k="使用率" v={`${cluster.cpu ?? 0}%`} />
            <KV k="节点" v={`${cluster.readyNodes ?? '-'} / ${cluster.nodes ?? '-'}`} />
            <KV k="Pod" v={cluster.pods ?? '-'} />
          </div>
        </StatCard>
        <StatCard icon={<DatabaseOutlined />} title="内存" percent={Number(cluster.mem) || 0} color="#1f8a5b">
          <div className="stat-title">内存使用率 {cluster.mem ?? 0}%</div>
          <div className="kv-list">
            <KV k="已使用" v={`${cluster.mem ?? 0}%`} />
            <KV k="可用" v={`${Math.max(0, 100 - (Number(cluster.mem) || 0))}%`} />
            <KV k="来源" v="集群资源监控" />
          </div>
        </StatCard>
        <StatCard icon={<HddOutlined />} title="磁盘" percent={Number(cluster.disk) || 0} color="#9aa5b1">
          {/* 节点磁盘用量尚未接入采集：没有数据时如实显示“未采集”，而不是画一条 0% 的环。 */}
          {Number(cluster.disk) > 0 ? (
            <div className="kv-list">
              <KV k="使用率" v={`${cluster.disk}%`} />
              <KV k="集群" v={cluster.name} />
            </div>
          ) : (
            <div>
              <div className="stat-title">未采集</div>
              <div className="muted" style={{ fontSize: 12 }}>节点磁盘用量尚未接入指标采集</div>
            </div>
          )}
        </StatCard>
        <section className="panel stat-card">
          <div className="stat-card-head"><LineChartOutlined /> 平台 API 网关</div>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 12, flex: 1, justifyContent: 'center' }}>
            <div>
              <div className="net-num">{Number(metrics.qps || 0).toLocaleString('zh-CN', { maximumFractionDigits: 2 })} QPS</div>
              <div className="net-sub">平台自身 API 请求速率</div>
            </div>
            <div>
              <div className="net-num">{Math.round(Number(metrics.p99) || 0)} ms</div>
              <div className="net-sub">P99 延迟</div>
            </div>
            <div className="net-sub">触发告警 {firing} 条</div>
          </div>
        </section>
      </div>

      <div className="grid two-col" style={{ gridTemplateColumns: '1.55fr 1fr' }}>
        <div style={{ display: 'flex', flexDirection: 'column', gap: 14, minWidth: 0 }}>
          {overview.partial && (
            <div className="muted" style={{ fontSize: 12 }}>部分模块未在限时内返回数据，以上数字可能不完整，请稍后刷新。</div>
          )}
          <Panel
            title="网络服务"
            icon={<ApiOutlined />}
            extra={<span className="muted" style={{ fontSize: 12 }}>{services.length} 个服务</span>}
          >
            {services.length === 0 && <span className="muted">暂无服务数据</span>}
            <div className="status-rows">
              {services.slice(0, 6).map((s) => (
                <div className="status-row" key={s._id ?? s.name}>
                  <span className="dot green" />
                  <span className="name mono">{s.name}</span>
                  <span className="state">
                    <b>{s.type}</b>
                    <span className="muted" style={{ marginLeft: 8 }}>{s.namespace} · {s.clusterIP}:{s.ports}</span>
                  </span>
                </div>
              ))}
            </div>
          </Panel>

          <Panel
            title="集群详情"
            icon={<DeploymentUnitOutlined />}
            extra={<span className="muted mono" style={{ fontSize: 12 }}>{cluster.id}</span>}
          >
            <div className="proc-grid">
              <div className="proc-item"><div className="k">名称</div><div className="v">{cluster.name}</div></div>
              <div className="proc-item"><div className="k">环境</div><div className="v">{cluster.env || '-'}</div></div>
              <div className="proc-item"><div className="k">来源</div><div className="v">{cluster.provider || '-'}</div></div>
              <div className="proc-item"><div className="k">地域</div><div className="v">{cluster.region || '-'}</div></div>
              <div className="proc-item"><div className="k">版本</div><div className="v">{cluster.version || '-'}</div></div>
              <div className="proc-item"><div className="k">节点</div><div className="v">{cluster.readyNodes} / {cluster.nodes}</div></div>
              <div className="proc-item"><div className="k">Pod</div><div className="v">{cluster.pods ?? '-'}</div></div>
              <div className="proc-item"><div className="k">最近同步</div><div className="v" style={{ fontSize: 12.5 }}>{cluster.lastSyncAt || cluster.updatedAt || '-'}</div></div>
            </div>
          </Panel>
        </div>

        <div style={{ display: 'flex', flexDirection: 'column', gap: 14, minWidth: 0 }}>
          <Panel title="资源状态" icon={<ReloadOutlined />}>
            <div className="status-rows">
              {statusRows.map((r) => (
                <div className="status-row" key={r.name}>
                  <span className={`dot ${r.ok ? 'green' : 'orange'}`} />
                  <span className="name">{r.name}</span>
                  <span className="state">
                    <b style={{ color: r.ok ? undefined : '#c5821e' }}>{r.state}</b>
                    <span className="muted" style={{ marginLeft: 8 }}>{r.detail}</span>
                  </span>
                </div>
              ))}
            </div>
          </Panel>

          <Panel
            title="最近告警"
            icon={<ClockCircleOutlined />}
            extra={
              <a style={{ fontSize: 12 }} onClick={() => navigate('/observability/events')}>
                查看全部
              </a>
            }
          >
            {alertEvents.length === 0 && <span className="muted">暂无告警事件</span>}
            <div className="timeline-list">
              {alertEvents.slice(0, 4).map((e) => (
                <div className="timeline-item" key={e.id}>
                  <span className="timeline-time">{String(e.time || '').slice(5, 16)}</span>
                  <div style={{ flex: 1, minWidth: 0 }}>
                    <div style={{ fontWeight: 500 }}>{e.rule}</div>
                    <div className="muted" style={{ fontSize: 12, marginTop: 2 }}>{e.cluster} · {e.target}</div>
                  </div>
                  <StatusTag value={e.status} />
                </div>
              ))}
            </div>
          </Panel>
        </div>
      </div>
    </>
  )
}
