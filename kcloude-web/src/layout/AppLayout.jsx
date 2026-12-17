import { useEffect, useMemo, useState } from 'react'
import { Outlet, useLocation, useNavigate } from 'react-router-dom'
import { Menu, Select, Badge, Dropdown, Tooltip, Modal, message } from 'antd'
import {
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  BellOutlined,
  TranslationOutlined,
  BgColorsOutlined,
  UserOutlined,
  LogoutOutlined,
  SettingOutlined,
  CloudServerOutlined,
} from '@ant-design/icons'
import { menuGroups, routeTitles } from '../menu'
import { useAppStore } from '../store/useAppStore'
import { clusters as mockClusters } from '../mock/data'
import { fetchOverview, listResource } from '../api/client'

export default function AppLayout() {
  const { pathname } = useLocation()
  const navigate = useNavigate()
  const { collapsed, toggleCollapsed, sidebarOpen, setSidebarOpen, clusterId, setClusterId, user, logout } = useAppStore()
  const [clusters, setClusters] = useState(mockClusters)
  const [firingCount, setFiringCount] = useState(0)
  const [profileOpen, setProfileOpen] = useState(false)

  useEffect(() => {
    let alive = true
    listResource('cluster', 'clusters', { page: 1, pageSize: 100 })
      .then((r) => {
        if (alive && r.data.length) setClusters(r.data)
      })
      .catch(() => {})
    fetchOverview()
      .then((d) => {
        if (alive) setFiringCount(d.firingAlerts || 0)
      })
      .catch(() => {})
    return () => {
      alive = false
    }
  }, [])

  const items = useMemo(() => {
    const out = []
    menuGroups.forEach((g) => {
      if (!g.label) {
        out.push(...g.items.map((i) => ({ key: i.key, icon: i.icon, label: i.label })))
      } else {
        out.push({
          key: g.key,
          type: 'group',
          label: g.label,
          children: g.items.map((i) => ({ key: i.key, icon: i.icon, label: i.label })),
        })
      }
    })
    return out
  }, [])

  const title = routeTitles[pathname] || '概览'
  const selectedKey = routeTitles[pathname] ? pathname : '/overview'
  const displayName = user?.name || user?.username || 'admin'
  const username = user?.username || 'admin'

  return (
    <div className="app-shell">
      {sidebarOpen && <div className="sidebar-mask" onClick={() => setSidebarOpen(false)} />}
      <aside className={`sidebar ${collapsed ? 'collapsed' : ''} ${sidebarOpen ? 'mobile-open' : ''}`}>
        <div className="brand">
          <div className="brand-logo">
            <CloudServerOutlined />
          </div>
          {!collapsed && (
            <div>
              <div className="brand-name">KubeMan</div>
              <div className="brand-sub">Kubernetes 管理平台</div>
            </div>
          )}
        </div>
        <Menu
          mode="inline"
          className="sidebar-menu"
          inlineCollapsed={collapsed}
          selectedKeys={[selectedKey]}
          items={items}
          onClick={({ key }) => {
            navigate(key)
            setSidebarOpen(false)
          }}
        />
        <div className="sidebar-foot">
          <span className="collapse-btn" onClick={toggleCollapsed}>
            {collapsed ? <MenuUnfoldOutlined /> : <MenuFoldOutlined />}
          </span>
        </div>
      </aside>

      <div className="main">
        <header className="topbar">
          <div className="topbar-left">
            <MenuUnfoldOutlined className="menu-trigger" onClick={() => setSidebarOpen(true)} />
            <span className="topbar-title">{title}</span>
          </div>
          <div className="topbar-right">
            <Select
              value={clusterId}
              onChange={(v) => {
                setClusterId(v)
                message.success(`已切换到集群 ${v}`)
              }}
              style={{ width: 136 }}
              size="small"
              suffixIcon={<CloudServerOutlined />}
              options={clusters.map((c) => ({ label: c.name, value: c.id || c.name }))}
            />
            <Tooltip title="语言">
              <span className="icon-btn" onClick={() => message.info('当前仅支持中文')}>
                <TranslationOutlined />
              </span>
            </Tooltip>
            <Tooltip title="主题">
              <span className="icon-btn" onClick={() => message.info('当前仅支持浅色主题')}>
                <BgColorsOutlined />
              </span>
            </Tooltip>
            <Tooltip title="通知">
              <span className="icon-btn" onClick={() => navigate('/observability/events')}>
                <Badge count={firingCount} size="small" offset={[2, -2]}>
                  <BellOutlined style={{ fontSize: 15 }} />
                </Badge>
              </span>
            </Tooltip>
            <Dropdown
              trigger={['click']}
              menu={{
                items: [
                  { key: 'profile', icon: <UserOutlined />, label: '个人中心' },
                  { key: 'settings', icon: <SettingOutlined />, label: '系统设置' },
                  { type: 'divider' },
                  { key: 'logout', icon: <LogoutOutlined />, label: '退出登录', danger: true },
                ],
                onClick: ({ key }) => {
                  if (key === 'settings') navigate('/settings')
                  else if (key === 'logout') {
                    logout()
                    navigate('/login', { replace: true })
                  } else setProfileOpen(true)
                },
              }}
            >
              <div className="user-chip">
                <div className="user-avatar">{displayName.slice(0, 1).toUpperCase()}</div>
                <span className="user-name">{username}</span>
              </div>
            </Dropdown>
          </div>
        </header>
        <main className="page-body">
          <Outlet />
        </main>
      </div>
      <Modal title="个人中心" open={profileOpen} onCancel={() => setProfileOpen(false)} footer={null} width={420}>
        <div style={{ marginTop: 12 }}>
          <div className="kv-row"><span className="k">用户名</span><span className="v">{username}</span></div>
          <div className="kv-row"><span className="k">显示名称</span><span className="v">{displayName}</span></div>
          <div className="kv-row"><span className="k">角色</span><span className="v">{Array.isArray(user?.roles) ? user.roles.join(', ') : user?.role || '-'}</span></div>
          <div className="kv-row"><span className="k">可访问集群</span><span className="v">{user?.clusters || '全部'}</span></div>
        </div>
      </Modal>
    </div>
  )
}
