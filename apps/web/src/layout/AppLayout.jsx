import { useEffect, useMemo, useState } from 'react'
import { Outlet, useLocation, useNavigate } from 'react-router-dom'
import { Menu, Select, Badge, Dropdown, Tooltip, Modal, message, Form, Input, Button, Alert } from 'antd'
import {
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  BellOutlined,
  UserOutlined,
  LogoutOutlined,
  SettingOutlined,
  CloudServerOutlined,
} from '@ant-design/icons'
import { menuGroups, routeTitles } from '../menu'
import { useAppStore } from '../store/useAppStore'
import { fetchOverview, listResource, fetchProfile, updateProfile, setupMfa, enableMfa, disableMfa, logout as revokeSession, getToken, setAuth as persistAuth } from '../api/client'
import { loadSettings } from '../api/settings.js'

export default function AppLayout() {
  const { pathname } = useLocation()
  const navigate = useNavigate()
  const { collapsed, toggleCollapsed, sidebarOpen, setSidebarOpen, clusterId, setClusterId, user, logout, autoRefresh } = useAppStore()
  const [platformName, setPlatformName] = useState('KubeMan')
  const [brand, setBrand] = useState({ sub: 'Kubernetes 管理平台', logo: '', headerBanner: '', footerBanner: '', links: [] })
  const [clusters, setClusters] = useState([])
  const [firingCount, setFiringCount] = useState(0)
  const [profileOpen, setProfileOpen] = useState(false)
  const [profileForm] = Form.useForm()
  const [savingProfile, setSavingProfile] = useState(false)
  const [profileMfa, setProfileMfa] = useState(Boolean(user?.mfa))
  const [mfaOpen, setMfaOpen] = useState(false)
  const [mfaMode, setMfaMode] = useState('enable')
  const [mfaSetup, setMfaSetup] = useState(null)
  const [mfaCode, setMfaCode] = useState('')
  const [mfaBusy, setMfaBusy] = useState(false)

  const completeLogout = async () => {
    let result = {}
    try {
      result = await revokeSession()
    } catch (err) {
      message.error(err.message || '服务端注销失败，仍将退出本地会话')
    }
    logout()
    if (result?.idpRedirectUrl) {
      window.location.assign(result.idpRedirectUrl)
      return
    }
    if (result?.postForm) {
      document.open()
      document.write(result.postForm)
      document.close()
      return
    }
    navigate('/login', { replace: true })
  }

  const openProfile = async () => {
    setProfileOpen(true)
    try {
      const profile = await fetchProfile()
      profileForm.setFieldsValue({
        name: profile.name || '',
        email: profile.email || '',
        password: '',
      })
      setProfileMfa(Boolean(profile.mfa))
      const merged = { ...(useAppStore.getState().user || {}), ...profile }
      persistAuth(getToken(), merged)
      useAppStore.setState({ user: merged })
    } catch (err) {
      profileForm.setFieldsValue({
        name: user?.name || '',
        email: user?.email || '',
        password: '',
      })
      message.error(err.message || '加载个人资料失败')
    }
  }

  const submitProfile = async () => {
    let v
    try {
      v = await profileForm.validateFields()
    } catch {
      return
    }
    setSavingProfile(true)
    try {
      const payload = { name: v.name.trim(), email: (v.email || '').trim() }
      if (v.password) {
        payload.oldPassword = v.oldPassword || ''
        payload.password = v.password
        payload.mfaCode = v.mfaCode || ''
      }
      const updated = await updateProfile(payload)
      const merged = { ...(useAppStore.getState().user || {}), ...updated }
      persistAuth(getToken(), merged)
      useAppStore.setState({ user: merged })
      setProfileOpen(false)
      if (v.password) {
        // 修改密码会使服务端吊销当前会话的令牌，继续留在页面只会收到一串 401，直接回到登录页。
        message.success('密码已更新，请使用新密码重新登录')
        completeLogout()
        return
      }
      message.success('个人资料已更新')
    } catch (err) {
      message.error(err.message || '更新个人资料失败')
    } finally {
      setSavingProfile(false)
    }
  }

  // 平台强制 MFA 且当前用户尚未绑定时，只放行个人中心；这里引导用户完成绑定，期间不渲染业务页面。
  const mfaRequired = user?.status === 'MFARequired'

  useEffect(() => {
    if (mfaRequired && !mfaOpen && !mfaBusy) startEnableMfa()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mfaRequired, mfaOpen])

  const loadClusters = () => {
    listResource('cluster', 'clusters', { page: 1, pageSize: 100 })
      .then((r) => {
        const rawAccess = useAppStore.getState().user?.clusters
        const allowAll = !rawAccess || rawAccess === '全部' || rawAccess === '*'
        const allowedList = allowAll
          ? r.data
          : r.data.filter((c) => String(rawAccess).split(/[,，;；]/).map((x) => x.trim()).includes(c.name || c.id))
        setClusters(allowedList)
        const current = useAppStore.getState().clusterId
        if (allowedList.length && !allowedList.some((c) => (c.id || c.name) === current)) {
          const preferred = useAppStore.getState().defaultCluster
          const hit = allowedList.find((c) => (c.id || c.name) === preferred)
          const target = hit || allowedList[0]
          setClusterId(target.id || target.name)
          window.dispatchEvent(new Event('kcloudde:data-changed'))
        }
      })
      .catch(() => {})
  }

  useEffect(() => {
    let alive = true
    loadSettings()
      .then((map) => {
        if (!alive) return
        const name = map['ui-brand']?.value || map.platformName?.value || 'KubeMan'
        setPlatformName(name)
        document.title = `${name} · ${map['ui-pl']?.value || 'Kubernetes 管理平台'}`
        let links = []
        const rawLinks = map['ui-custom-links']?.value
        if (typeof rawLinks === 'string' && rawLinks.trim()) {
          try {
            const parsed = JSON.parse(rawLinks)
            if (Array.isArray(parsed)) links = parsed.filter((item) => item && item.url)
          } catch {
            links = rawLinks.split(/\n+/).map((line) => line.trim()).filter(Boolean).map((line) => {
              const [label, url] = line.split(/\s*[|,，]\s*/)
              return url ? { label, url } : { label: line, url: line }
            })
          }
        }
        setBrand({
          sub: map['ui-pl']?.value || 'Kubernetes 管理平台',
          logo: map['ui-logo-light']?.value || map['ui-logo-dark']?.value || '',
          headerBanner: map['ui-banner-header']?.value || map['ui-banners']?.value || '',
          footerBanner: map['ui-banner-footer']?.value || '',
          links,
        })
        if (map['ui-theme']?.value) document.documentElement.dataset.uiTheme = String(map['ui-theme'].value)
        if (map['ui-offline-preferred']?.value) window.localStorage.setItem('kcloude.ui.offlinePreferred', 'true')
        const auto = map.autoRefresh?.value
        if (typeof auto === 'boolean') useAppStore.setState({ autoRefresh: auto })
        const def = map.defaultCluster?.value
        if (typeof def === 'string') useAppStore.setState({ defaultCluster: def })
      })
      .catch(() => {})
    return () => { alive = false }
  }, [])

  useEffect(() => {
    if (!autoRefresh) return undefined
    const timer = setInterval(() => {
      window.dispatchEvent(new Event('kcloudde:data-changed'))
    }, 30000)
    return () => clearInterval(timer)
  }, [autoRefresh])

  useEffect(() => {
    let alive = true
    // 首次进入以及数据变化（例如导入集群）后都刷新集群选择器，否则新导入的集群不会出现在下拉框里。
    loadClusters()
    const onChanged = () => loadClusters()
    window.addEventListener('kcloudde:data-changed', onChanged)
    fetchOverview()
      .then((d) => {
        if (alive) setFiringCount(d.firingAlerts || 0)
      })
      .catch(() => {})
    return () => {
      alive = false
      window.removeEventListener('kcloudde:data-changed', onChanged)
    }
  }, [])

  const items = useMemo(() => {
    const out = []
    const roleNames = (user?.roles || []).map((r) => String(r).toLowerCase())
    const isAdmin = roleNames.some((r) => ['admin', 'platform-admin'].includes(r))
    const isGuest = roleNames.includes('guest')
    const hiddenForRole = new Set()
    if (!isAdmin && !isGuest) {
      hiddenForRole.add('/settings')
      hiddenForRole.add('/security/users')
      hiddenForRole.add('/security/tenants')
      hiddenForRole.add('/security/checks')
    }
    menuGroups.forEach((g) => {
      const visibleItems = g.items.filter((i) => !hiddenForRole.has(i.key))
      if (!visibleItems.length) return
      if (!g.label) {
        out.push(...visibleItems.map((i) => ({ key: i.key, icon: i.icon, label: i.label })))
      } else {
        out.push({
          key: g.key,
          type: 'group',
          label: g.label,
          children: visibleItems.map((i) => ({ key: i.key, icon: i.icon, label: i.label })),
        })
      }
    })
    return out
  }, [user])

  const startEnableMfa = async () => {
    setMfaBusy(true)
    try {
      const res = await setupMfa()
      setMfaMode('enable')
      setMfaSetup(res)
      setMfaCode('')
      setMfaOpen(true)
    } catch (err) {
      message.error(err.message || '初始化 MFA 失败')
    } finally {
      setMfaBusy(false)
    }
  }

  const startDisableMfa = () => {
    setMfaMode('disable')
    setMfaSetup(null)
    setMfaCode('')
    setMfaOpen(true)
  }

  const submitMfa = async () => {
    const code = mfaCode.trim()
    if (code.length < 6) {
      message.warning('请输入 6 位动态验证码')
      return
    }
    setMfaBusy(true)
    try {
      const updated = mfaMode === 'enable' ? await enableMfa(code) : await disableMfa(code)
      setProfileMfa(Boolean(updated.mfa))
      const merged = { ...(useAppStore.getState().user || {}), ...updated }
      persistAuth(getToken(), merged)
      useAppStore.setState({ user: merged })
      message.success(mfaMode === 'enable' ? 'MFA 已启用' : 'MFA 已关闭')
      setMfaOpen(false)
      setMfaSetup(null)
      setMfaCode('')
    } catch (err) {
      message.error(err.message || 'MFA 操作失败')
    } finally {
      setMfaBusy(false)
    }
  }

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
            {brand.logo ? <img src={brand.logo} alt="logo" style={{ maxHeight: 28, maxWidth: 28, objectFit: 'contain' }} /> : <CloudServerOutlined />}
          </div>
          {!collapsed && (
            <div>
              <div className="brand-name">{platformName}</div>
              <div className="brand-sub">{brand.sub}</div>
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
        {brand.headerBanner && <div style={{ padding: '6px 16px', background: '#fff7e6', color: '#ad6800', fontSize: 12 }}>{brand.headerBanner}</div>}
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
                window.dispatchEvent(new Event('kcloudde:data-changed'))
                message.success(`已切换到集群 ${v}`)
              }}
              style={{ width: 136 }}
              size="small"
              suffixIcon={<CloudServerOutlined />}
              options={clusters.map((c) => ({ label: c.name, value: c.id || c.name }))}
            />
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
                  ...((user?.roles || []).some((r) => ['admin', 'platform-admin', 'guest'].includes(String(r).toLowerCase())) ? [{ key: 'settings', icon: <SettingOutlined />, label: '系统设置' }] : []),
                  { type: 'divider' },
                  { key: 'logout', icon: <LogoutOutlined />, label: '退出登录', danger: true },
                ],
                onClick: ({ key }) => {
                  if (key === 'settings') navigate('/settings')
                  else if (key === 'logout') {
                    completeLogout()
                  } else openProfile()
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
          {mfaRequired ? (
            <Alert
              type="warning"
              showIcon
              message="请先绑定多因素认证（MFA）"
              description="平台已启用强制 MFA，绑定完成前无法访问其他功能。请按弹窗提示使用认证器完成绑定；如暂时无法绑定，可退出登录后联系管理员。"
            />
          ) : (
            <Outlet />
          )}
        </main>
        {(brand.footerBanner || brand.links.length > 0) && (
          <footer style={{ padding: '8px 16px', borderTop: '1px solid #edf0f3', fontSize: 12, display: 'flex', gap: 12, flexWrap: 'wrap', color: '#6b7785' }}>
            {brand.footerBanner && <span>{brand.footerBanner}</span>}
            {brand.links.map((link, index) => <a key={index} href={link.url} target="_blank" rel="noreferrer">{link.label || link.url}</a>)}
          </footer>
        )}
      </div>
      <Modal title="个人中心" open={profileOpen} onCancel={() => setProfileOpen(false)} onOk={submitProfile} confirmLoading={savingProfile} okText="保存" cancelText="取消" width={460}>
        <Form form={profileForm} layout="vertical" style={{ marginTop: 12 }}>
          <div className="kv-row"><span className="k">用户名</span><span className="v">{username}</span></div>
          <div className="kv-row"><span className="k">角色</span><span className="v">{Array.isArray(user?.roles) ? user.roles.join(', ') : user?.role || '-'}</span></div>
          <div className="kv-row" style={{ marginBottom: 12 }}><span className="k">可访问集群</span><span className="v">{user?.clusters || '全部'}</span></div>
          <Form.Item label="显示名称" name="name" rules={[{ required: true, message: '请输入显示名称' }]}><Input /></Form.Item>
          <Form.Item label="邮箱" name="email" rules={[{ type: 'email', message: '邮箱格式无效' }]}><Input /></Form.Item>
          <Form.Item
            label="新密码（留空不修改）"
            name="password"
            rules={[{ validator: (_, v) => (!v || String(v).length >= 6 ? Promise.resolve() : Promise.reject(new Error('密码至少 6 位'))) }]}
          >
            <Input.Password autoComplete="new-password" placeholder="留空表示不修改密码" />
          </Form.Item>
          <Form.Item label="当前密码（修改密码时必填）" name="oldPassword">
            <Input.Password autoComplete="current-password" placeholder="仅修改密码时填写" />
          </Form.Item>
          <Form.Item label="MFA 动态码（已启用 MFA 时填写）" name="mfaCode">
            <Input maxLength={6} placeholder="6 位动态验证码" />
          </Form.Item>
        </Form>
        <div className="kv-row" style={{ marginTop: 4 }}>
          <span className="k">多因素认证 (MFA)</span>
          <span className="v" style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            {profileMfa ? '已开启' : '未开启'}
            {profileMfa
              ? <Button size="small" danger loading={mfaBusy} onClick={startDisableMfa}>关闭 MFA</Button>
              : <Button size="small" type="primary" loading={mfaBusy} onClick={startEnableMfa}>启用 MFA</Button>}
          </span>
        </div>
      </Modal>
      <Modal
        title={mfaMode === 'enable' ? '启用多因素认证 (MFA)' : '关闭多因素认证 (MFA)'}
        open={mfaOpen}
        onCancel={() => {
          // 平台强制绑定时不能跳过，只能完成绑定或退出登录。
          if (mfaRequired && mfaMode === 'enable') return
          setMfaOpen(false); setMfaSetup(null); setMfaCode('')
        }}
        onOk={submitMfa}
        confirmLoading={mfaBusy}
        okText={mfaMode === 'enable' ? '验证并启用' : '验证并关闭'}
        cancelText="取消"
        width={520}
        destroyOnClose
        closable={!(mfaRequired && mfaMode === 'enable')}
        maskClosable={!(mfaRequired && mfaMode === 'enable')}
        cancelButtonProps={mfaRequired && mfaMode === 'enable' ? { style: { display: 'none' } } : undefined}
      >
        {mfaRequired && mfaMode === 'enable' && (
          <Alert
            type="warning"
            showIcon
            style={{ marginBottom: 12 }}
            message="平台要求所有账号绑定 MFA"
            description="绑定完成后即可正常使用平台。"
          />
        )}
        {mfaMode === 'enable' && mfaSetup && (
          <div style={{ marginBottom: 12 }}>
            <p style={{ marginTop: 4 }}>请把以下密钥添加到认证器（Google Authenticator / Microsoft Authenticator 等），或手动使用 otpauth 地址：</p>
            <div className="mono" style={{ wordBreak: 'break-all', marginBottom: 6 }}>密钥：{mfaSetup.secret}</div>
            <div className="muted mono" style={{ fontSize: 12, wordBreak: 'break-all', marginBottom: 8 }}>{mfaSetup.otpauthUrl}</div>
            <p>输入认证器生成的 6 位验证码完成启用：</p>
          </div>
        )}
        {mfaMode === 'disable' && (
          <div style={{ marginBottom: 12 }}>请输入认证器中的 6 位动态验证码以确认关闭 MFA：</div>
        )}
        <Input
          value={mfaCode}
          onChange={(e) => setMfaCode(e.target.value.replace(/\D/g, '').slice(0, 6))}
          maxLength={6}
          placeholder="6 位动态验证码"
          autoComplete="one-time-code"
        />
      </Modal>
    </div>
  )
}
