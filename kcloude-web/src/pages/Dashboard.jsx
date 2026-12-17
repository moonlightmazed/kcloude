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
  GlobalOutlined,
  ReloadOutlined,
  ClockCircleOutlined,
  SyncOutlined,
  SafetyCertificateOutlined,
} from '@ant-design/icons'
import { Panel, Ring, StatusTag } from '../components/ui.jsx'
import { clusters as mockClusters, clusterStatusRows, alertEvents as mockEvents } from '../mock/data'
import { useAppStore } from '../store/useAppStore'
import { listResource, runResourceAction } from '../api/client'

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
  const [clusters, setClusters] = useState(mockClusters)
  const [alertEvents, setAlertEvents] = useState(mockEvents)

  useEffect(() => {
    let alive = true
    listResource('cluster', 'clusters', { page: 1, pageSize: 100 })
      .then((r) => { if (alive && r.data.length) setClusters(r.data) })
      .catch(() => {})
    listResource('observability', 'alert-events', { page: 1, pageSize: 4 })
      .then((r) => { if (alive && r.data.length) setAlertEvents(r.data) })
      .catch(() => {})
    return () => { alive = false }
  }, [])

  const cluster = clusters.find((c) => c.id === clusterId || c.name === clusterId) || clusters[0]
  const [checking, setChecking] = useState(false)

  const selfCheck = async () => {
    if (!cluster?._id) {
      message.warning('集群数据尚未加载完成')
      return
    }
    setChecking(true)
    try {
      const res = await runResourceAction('cluster', 'clusters', cluster, 'selfcheck')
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
              Kubernetes {cluster.version} LTS · {cluster.provider} · {cluster.region}
            </div>
            <div className="hero-meta-row">
              <span><ClockCircleOutlined /> 集群已运行 128 天 9 小时</span>
              <span>时钟 CST UTC+08:00</span>
              <span><SyncOutlined /> 更新于 {String(cluster.updatedAt || '').slice(11)}</span>
            </div>
          </div>
        </div>
        <div className="hero-stats">
          <div>
            <div className="hero-stat-label">KubeMan</div>
            <div className="hero-stat-value">v1.0.0</div>
          </div>
          <div>
            <div className="hero-stat-label">节点就绪</div>
            <div className="hero-stat-value">{cluster.readyNodes} / {cluster.nodes}</div>
          </div>
          <div>
            <div className="hero-stat-label">集群状态</div>
            <div className="hero-stat-value" style={{ fontSize: 14 }}>
              <span className={`dot ${cluster.status === 'Healthy' ? 'green' : 'orange'}`} />
              <span style={{ color: cluster.status === 'Healthy' ? '#1f8a5b' : '#c5821e', fontSize: 13 }}>
                {cluster.status === 'Healthy' ? '运行正常' : '1 项需关注'}
              </span>
            </div>
          </div>
          <Button icon={<SafetyCertificateOutlined />} loading={checking} onClick={selfCheck}>
            集群自检
          </Button>
        </div>
      </section>

      <div className="grid stat-grid" style={{ gridTemplateColumns: 'repeat(4, minmax(0, 1fr))', marginBottom: 14 }}>
        <StatCard icon={<ThunderboltOutlined />} title="CPU" percent={cluster.cpu} color="#1f8a5b">
          <div className="stat-title">处理器</div>
          <div className="kv-list">
            <KV k="核心" v={`${cluster.nodes} 核 / ${cluster.nodes * 4} 线程`} />
            <KV k="可分配" v={`${cluster.nodes * 4 - 12} 核`} />
            <KV k="峰值 / 均值" v={`${cluster.cpu + 14}% / ${cluster.cpu}%`} />
          </div>
        </StatCard>
        <StatCard icon={<DatabaseOutlined />} title="内存" percent={cluster.mem} color="#1f8a5b">
          <div className="stat-title">{Math.round((cluster.nodes * 16 * cluster.mem) / 100)} GB / {cluster.nodes * 16} GB</div>
          <div className="kv-list">
            <KV k="可用" v={`${Math.round((cluster.nodes * 16 * (100 - cluster.mem)) / 100)} GB`} />
            <KV k="Swap" v="未启用" />
            <KV k="峰值 / 均值" v={`${cluster.mem + 6}% / ${cluster.mem}%`} />
          </div>
        </StatCard>
        <StatCard icon={<HddOutlined />} title="磁盘" percent={cluster.disk} color="#1f8a5b">
          <div className="stat-title">{cluster.nodes * 2} GB / {cluster.nodes * 4} GB</div>
          <div className="kv-list">
            <KV k="剩余" v={`${cluster.nodes * 2} GB`} />
            <KV k="存储类" v="ceph-rbd-ssd（默认）" />
            <KV k="使用卷" v="32 个 PVC" />
          </div>
          <div className="bar"><i style={{ width: `${cluster.disk}%` }} /></div>
        </StatCard>
        <section className="panel stat-card">
          <div className="stat-card-head"><LineChartOutlined /> 网络</div>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 12, flex: 1, justifyContent: 'center' }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
              <span className="dot green" />
              <div>
                <div className="net-num">↓ 312 B/s</div>
                <div className="net-sub">累计 87.2 MB</div>
              </div>
            </div>
            <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
              <span className="dot blue" />
              <div>
                <div className="net-num">↑ 791 B/s</div>
                <div className="net-sub">累计 52.1 MB</div>
              </div>
            </div>
            <div className="net-sub">峰值 ↓ 312 B/s ↑ 791 B/s</div>
          </div>
        </section>
      </div>

      <div className="grid two-col" style={{ gridTemplateColumns: '1.55fr 1fr' }}>
        <div style={{ display: 'flex', flexDirection: 'column', gap: 14, minWidth: 0 }}>
          <Panel
            title="集群网络"
            icon={<ApiOutlined />}
            extra={<span className="muted" style={{ fontSize: 12 }}>{cluster.nodes} 个节点</span>}
          >
            <div style={{ display: 'flex', gap: 24, flexWrap: 'wrap', fontSize: 12.5, color: '#5b6875', paddingBottom: 10 }}>
              <span><GlobalOutlined /> API Server 入口 <span className="mono" style={{ color: '#1f8a5b', marginLeft: 6 }}>https://10.20.1.11:6443</span></span>
              <span>Pod CIDR <span className="mono" style={{ color: '#1f8a5b', marginLeft: 6 }}>10.244.0.0/16</span></span>
              <span>Service CIDR <span className="mono" style={{ color: '#1f8a5b', marginLeft: 6 }}>10.96.0.0/12</span></span>
            </div>
            <div className="iface">
              <div>
                <div>
                  <b className="mono">eth0</b>
                  <span className="muted mono" style={{ marginLeft: 10 }}>52:55:55:df:ed:e5</span>
                </div>
                <div className="iface-tags">
                  <span className="tag-soft mono">10.20.1.0/24</span>
                  <span className="tag-soft mono">192.168.5.1/24</span>
                  <span className="tag-soft">+ 1 个 IPv6</span>
                </div>
                <div className="muted" style={{ fontSize: 11.5, marginTop: 8 }}>MTU 1500 · 接收 87.2 MB · 发送 52.1 MB</div>
              </div>
              <div style={{ textAlign: 'right', fontSize: 12.5 }}>
                <div>↓ 312 B/s &nbsp; ↑ 791 B/s</div>
                <div className="muted" style={{ fontSize: 11.5, marginTop: 4 }}>CNI Calico v3.29.1</div>
              </div>
            </div>
          </Panel>

          <Panel
            title="KubeMan 控制面"
            icon={<DeploymentUnitOutlined />}
            extra={<span className="muted mono" style={{ fontSize: 12 }}>linux/amd64 · go1.24.0</span>}
          >
            <div className="proc-grid">
              <div className="proc-item"><div className="k">版本</div><div className="v">v1.0.0</div></div>
              <div className="proc-item"><div className="k">提交</div><div className="v">6d63ce2</div></div>
              <div className="proc-item"><div className="k">构建时间</div><div className="v" style={{ fontSize: 12.5 }}>2026/11/1 08:00:00</div></div>
              <div className="proc-item"><div className="k">启动时间</div><div className="v" style={{ fontSize: 12.5 }}>2026/11/1 22:45:02</div></div>
              <div className="proc-item"><div className="k">进程 PID</div><div className="v">766002</div></div>
              <div className="proc-item"><div className="k">进程 CPU</div><div className="v">1.4%</div></div>
              <div className="proc-item"><div className="k">常驻内存</div><div className="v">135.4 MB</div></div>
              <div className="proc-item"><div className="k">Go 堆 / 申请</div><div className="v">90.5 / 120.4 MB</div></div>
            </div>
          </Panel>
        </div>

        <div style={{ display: 'flex', flexDirection: 'column', gap: 14, minWidth: 0 }}>
          <Panel
            title="组件状态"
            icon={<ReloadOutlined />}
            extra={
              <span style={{ fontSize: 12, color: '#c5821e', background: '#fdf5e6', padding: '2px 8px', borderRadius: 6 }}>
                ● 1 项需关注
              </span>
            }
          >
            <div className="status-rows">
              {clusterStatusRows.map((r) => (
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
            <div className="timeline-list">
              {alertEvents.slice(0, 4).map((e) => (
                <div className="timeline-item" key={e.id}>
                  <span className="timeline-time">{e.time.slice(5, 16)}</span>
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
