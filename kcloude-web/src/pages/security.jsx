import { useEffect, useState } from 'react'
import { Button, message, Progress, Modal, Form, Input, Select, Tooltip } from 'antd'
import { UserAddOutlined, SafetyCertificateOutlined, PlusOutlined, CloudDownloadOutlined, KeyOutlined } from '@ant-design/icons'
import { DataTablePage, PageHead, StatusTag, RowActions, ServerTable } from '../components/ui.jsx'
import { createResource, downloadCsv, fetchAll, postJson, runResourceAction } from '../api/client'
import { loadSettings, saveSettings } from '../api/settings.js'
import { resourceFetcher } from '../api/client'
import { useAppStore } from '../store/useAppStore'

const fetchUsers = resourceFetcher('security', 'users')
const fetchTenants = resourceFetcher('security', 'tenants')

/** 编辑用户时只允许修改资料与授权字段；密码、MFA 等由各自的专用入口维护。 */
const USER_EDIT_FIELDS = [
  { name: 'name', label: '显示名称' },
  { name: 'email', label: '邮箱' },
  { name: 'roles', label: '角色（逗号分隔）', kind: 'array' },
  { name: 'clusters', label: '可访问集群（逗号分隔）' },
]
/** 角色名被用户绑定和权限约定引用，创建后不可修改；绑定用户数由平台按用户记录统计，不能手填。 */
const ROLE_EDIT_FIELDS = [
  { name: 'desc', label: '说明' },
  { name: 'permissions', label: '权限范围（备注）' },
]
export function Users() {
  const [roleModal, setRoleModal] = useState(false)
  const [addOpen, setAddOpen] = useState(false)
  const [addForm] = Form.useForm()
  const [submitting, setSubmitting] = useState(false)
  const [idpOpen, setIdpOpen] = useState(false)
  const [idpForm] = Form.useForm()
  const [resetRow, setResetRow] = useState(null)
  const [resetPwd, setResetPwd] = useState('')
  const [resetting, setResetting] = useState(false)
  const [roleCreateOpen, setRoleCreateOpen] = useState(false)
  const [roleForm] = Form.useForm()
  const [savingRole, setSavingRole] = useState(false)

  const submitRole = async () => {
    let v
    try {
      v = await roleForm.validateFields()
    } catch {
      return
    }
    setSavingRole(true)
    try {
      await createResource('security', 'roles', {
        role: v.role.trim(),
        desc: v.desc || '',
        permissions: v.permissions || '',
        builtin: false,
      })
      message.success('角色已创建')
      setRoleCreateOpen(false)
      roleForm.resetFields()
    } catch (err) {
      message.error(err.message || '创建角色失败')
    } finally {
      setSavingRole(false)
    }
  }

  const submitReset = async () => {
    if (resetPwd.length < 6) {
      message.warning('请输入至少 6 位新密码')
      return
    }
    setResetting(true)
    try {
      await runResourceAction('security', 'users', resetRow, 'resetPassword', { password: resetPwd })
      message.success(`已重置 ${resetRow.username} 的密码`)
      setResetRow(null)
      setResetPwd('')
    } catch (err) {
      message.error(err.message || '重置密码失败')
    } finally {
      setResetting(false)
    }
  }

  const submitAddUser = async () => {
    let v
    try {
      v = await addForm.validateFields()
    } catch {
      return
    }
    setSubmitting(true)
    try {
      await createResource('security', 'users', {
        username: v.username,
        name: v.name,
        email: v.email || '',
        roles: String(v.roles || 'developer').split(',').map((x) => x.trim()).filter(Boolean),
        clusters: v.clusters || '全部',
        mfa: false,
        status: 'Active',
        lastLogin: '-',
        password: v.password,
      })
      message.success('用户已创建')
      setAddOpen(false)
      addForm.resetFields()
    } catch (err) {
      message.error(err.message || '创建用户失败')
    } finally {
      setSubmitting(false)
    }
  }

  const openIdp = async () => {
    try {
      const map = await loadSettings()
      idpForm.setFieldsValue({
        oidc: map.oidc?.value ?? true,
        ldap: map.ldap?.value ?? false,
        saml: map.saml?.value ?? false,
        oidcIssuer: map.oidcIssuer?.value || '',
      })
    } catch {
      // ignore
    }
    setIdpOpen(true)
  }

  const submitIdp = async () => {
    let v
    try {
      v = await idpForm.validateFields()
    } catch {
      return
    }
    setSubmitting(true)
    try {
      await saveSettings({ oidc: v.oidc, ldap: v.ldap, saml: v.saml, oidcIssuer: v.oidcIssuer }, 'auth')
      message.success('身份源配置已保存')
      setIdpOpen(false)
    } catch (err) {
      message.error(err.message || '保存失败')
    } finally {
      setSubmitting(false)
    }
  }

  const columns = [
    { title: '用户', dataIndex: 'username', render: (v, r) => <div><div style={{ fontWeight: 600 }}>{v}</div><div className="muted" style={{ fontSize: 12 }}>{r.name} · {r.email}</div></div> },
    { title: '角色', dataIndex: 'roles', render: (v) => (Array.isArray(v) ? v : [v]).filter(Boolean).map((x) => <span className="tag-soft" key={x} style={{ marginRight: 4 }}>{x}</span>) },
    { title: '可访问集群', dataIndex: 'clusters' },
    { title: 'MFA', dataIndex: 'mfa', render: (v) => (v ? <span style={{ color: '#1f8a5b' }}>已开启</span> : <span style={{ color: '#c5821e' }}>未开启</span>) },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '最近登录', dataIndex: 'lastLogin', render: (v) => <span className="muted">{v}</span> },
    {
      title: '操作',
      key: 'op',
      fixed: 'right',
      render: (_, r) => (
        <RowActions
          items={['编辑用户', '重置密码', '重置 MFA', '分配角色', r.status === 'Active' ? '禁用' : '启用']}
          resource={{ module: 'security', resource: 'users', row: r, editFields: USER_EDIT_FIELDS }}
          actionMap={{ 禁用: 'disable', 启用: 'enable', '重置 MFA': 'resetMfa' }}
          onAction={(label) => {
            if (label === '重置密码') { setResetRow(r); setResetPwd(''); return true }
            return false
          }}
        />
      ),
    },
  ]
  return (
    <>
      <DataTablePage
        title="用户与角色"
        desc="管理平台用户、多因素认证与基础账号信息。Rancher 风格的角色模板、全局/集群/项目绑定请使用左侧对应页面。"
        fetchData={fetchUsers}
        module="security"
        resource="users"
        columns={columns}
        searchPlaceholder="搜索用户名 / 邮箱"
        filters={[{ key: 'status', label: '状态' }]}
        extra={
          <>
            <Tooltip title="管理本地、OAuth2、OIDC、LDAP/AD 与 SAML 认证源">
              <Button icon={<KeyOutlined />} href="/security/auth-providers">认证源</Button>
            </Tooltip>
            <Button icon={<SafetyCertificateOutlined />} onClick={() => setRoleModal(true)}>角色管理</Button>
            <Button type="primary" icon={<UserAddOutlined />} onClick={() => setAddOpen(true)}>添加用户</Button>
          </>
        }
      />
      <Modal title="RBAC 角色" open={roleModal} footer={null} onCancel={() => setRoleModal(false)} width={820}>
        <div className="toolbar">
          <Button type="primary" size="small" icon={<PlusOutlined />} onClick={() => setRoleCreateOpen(true)}>新增角色</Button>
        </div>
        <ServerTable
          module="security"
          resource="roles"
          rowKey="role"
          pagination={false}
          columns={[
            { title: '角色', dataIndex: 'role', render: (v, r) => <div><b>{v}</b> {r.builtin && <span className="tag-soft">内置</span>}</div> },
            { title: '说明', dataIndex: 'desc' },
            { title: '权限范围', dataIndex: 'permissions' },
            { title: '绑定用户', dataIndex: 'users' },
            { title: '操作', key: 'op', render: (_, r) => <RowActions items={r.builtin ? ['编辑'] : ['编辑', '删除']} resource={{ module: 'security', resource: 'roles', row: r, editFields: ROLE_EDIT_FIELDS }} /> },
          ]}
        />
      </Modal>
      <Modal title="新增角色" open={roleCreateOpen} onCancel={() => setRoleCreateOpen(false)} onOk={submitRole} confirmLoading={savingRole} okText="创建" cancelText="取消" destroyOnClose>
        <Form form={roleForm} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item
            label="角色名称"
            name="role"
            rules={[{ required: true, message: '请输入角色名称' }]}
            extra="权限按角色名约定：名称中包含模块名（集群 / 工作负载 / 网络 / 存储 / 配置 / 监控 / 运维 / 发布 / 运营）表示可写该模块；包含“只读 / readonly / viewer”则为只读。角色名创建后不可修改。"
          >
            <Input placeholder="例如 工作负载只读、发布运维" />
          </Form.Item>
          <Form.Item label="说明" name="desc"><Input /></Form.Item>
          <Form.Item label="权限范围（备注）" name="permissions" rules={[{ required: true, message: '请输入权限范围' }]}><Input placeholder="例如 工作负载 / 读写（仅作说明，实际权限由角色名约定决定）" /></Form.Item>
        </Form>
      </Modal>
      <Modal title="添加用户" open={addOpen} onCancel={() => setAddOpen(false)} onOk={submitAddUser} confirmLoading={submitting} okText="创建" cancelText="取消" destroyOnClose>
        <Form form={addForm} layout="vertical" style={{ marginTop: 12 }} initialValues={{ roles: 'developer', clusters: '全部', mfa: false }}>
          <Form.Item label="用户名" name="username" rules={[{ required: true, message: '请输入用户名' }]}><Input /></Form.Item>
          <Form.Item label="显示名称" name="name" rules={[{ required: true, message: '请输入显示名称' }]}><Input /></Form.Item>
          <Form.Item label="邮箱" name="email"><Input /></Form.Item>
          <Form.Item label="密码" name="password" rules={[{ required: true, message: '请输入密码' }]}><Input.Password /></Form.Item>
          <Form.Item label="角色（逗号分隔）" name="roles"><Input placeholder="developer, viewer" /></Form.Item>
          <Form.Item label="可访问集群" name="clusters"><Input /></Form.Item>
        </Form>
      </Modal>
      <Modal title="身份源配置（尚未接入，仅保存配置）" open={idpOpen} onCancel={() => setIdpOpen(false)} onOk={submitIdp} confirmLoading={submitting} okText="保存" cancelText="取消" destroyOnClose>
        <Form form={idpForm} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="OIDC / SSO" name="oidc"><Select options={[{ label: '启用', value: true }, { label: '停用', value: false }]} /></Form.Item>
          <Form.Item label="OIDC Issuer URL" name="oidcIssuer"><Input /></Form.Item>
          <Form.Item label="LDAP" name="ldap"><Select options={[{ label: '启用', value: true }, { label: '停用', value: false }]} /></Form.Item>
          <Form.Item label="SAML" name="saml"><Select options={[{ label: '启用', value: true }, { label: '停用', value: false }]} /></Form.Item>
        </Form>
      </Modal>
      <Modal title={`重置密码 · ${resetRow?.username || ''}`} open={Boolean(resetRow)} onCancel={() => setResetRow(null)} onOk={submitReset} confirmLoading={resetting} okText="重置" cancelText="取消" destroyOnClose>
        <div style={{ margin: '12px 0 6px' }}>新密码（至少 6 位）</div>
        <Input.Password value={resetPwd} onChange={(e) => setResetPwd(e.target.value)} placeholder="请输入新密码" />
      </Modal>
    </>
  )
}

export function Tenants() {
  const columns = [
    { title: '租户', dataIndex: 'name', render: (v, r) => <div><div style={{ fontWeight: 600 }}>{v}</div><div className="muted mono" style={{ fontSize: 12 }}>{r.code}</div></div> },
    { title: '负责人', dataIndex: 'owner' },
    { title: '命名空间', dataIndex: 'namespaces', render: (v) => <span className="mono" style={{ fontSize: 12 }}>{v}</span> },
    { title: '集群', dataIndex: 'clusters' },
    { title: 'CPU 配额', dataIndex: 'cpuQuota' },
    { title: '内存配额', dataIndex: 'memQuota' },
    // 租户用量尚未接入采集，没有数据时显示“未采集”而不是手填的百分比。
    {
      title: 'CPU 使用',
      dataIndex: 'cpuUsed',
      render: (v) => (typeof v === 'number' ? <Progress percent={v} size="small" strokeColor={v > 80 ? '#d9534f' : '#1f8a5b'} style={{ minWidth: 120 }} /> : <span className="muted">未采集</span>),
    },
    {
      title: '内存使用',
      dataIndex: 'memUsed',
      render: (v) => (typeof v === 'number' ? <Progress percent={v} size="small" strokeColor={v > 80 ? '#d9534f' : '#1f8a5b'} style={{ minWidth: 120 }} /> : <span className="muted">未采集</span>),
    },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '操作', key: 'op', fixed: 'right', render: (_, r) => <RowActions items={['查看配额', '调整配额', '删除']} resource={{ module: 'security', resource: 'tenants', row: r }} /> },
  ]
  return (
    <DataTablePage
      title="多租户"
      desc="租户直接映射为 Rancher Project：一个租户可绑定多个集群，保存后会在每个集群物化同名 Project；命名空间、配额与成员在项目相关页面管理。"
      fetchData={fetchTenants}
      module="security"
      resource="tenants"
      columns={columns}
      searchPlaceholder="搜索租户 / 负责人"
      filters={[{ key: 'status', label: '状态' }]}
      createText="创建租户"
      createFields={[
        { name: 'name', label: '租户名称', required: true },
        { name: 'code', label: '编码', required: true },
        { name: 'owner', label: '负责人' },
        { name: 'namespaces', label: '命名空间（说明字段）', initialValue: '' },
        { name: 'clusters', label: '绑定集群（逗号分隔，或填“全部”）', initialValue: useAppStore.getState().clusterId || '全部' },
        { name: 'cpuQuota', label: 'CPU 配额（Project 汇总配置）', initialValue: '40 核' },
        { name: 'memQuota', label: '内存配额（Project 汇总配置）', initialValue: '80 GiB' },
        { name: 'status', label: '状态', type: 'select', options: ['Active', 'Suspended'], initialValue: 'Active' },
      ]}
    />
  )
}

export function AuditLogs() {
  const [forwardOpen, setForwardOpen] = useState(false)
  const [forwardForm] = Form.useForm()
  const [exporting, setExporting] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [stats, setStats] = useState({ total: 0, sensitive: 0, denied: 0, retention: '365 天' })

  useEffect(() => {
    loadSettings()
      .then((map) => setStats((s) => ({ ...s, retention: map.auditRetention?.value || '365 天' })))
      .catch(() => {})
  }, [])

  const computeAuditStats = (rows) => {
    setStats((s) => ({
      ...s,
      total: rows.length,
      sensitive: rows.filter((r) => /删除|重置|禁用|启用|扩容|重启|回滚|升级|恢复|卸载|关闭|申请|创建/.test(String(r.action || ''))).length,
      denied: rows.filter((r) => r.result === '拒绝').length,
    }))
  }

  const exportLogs = async () => {
    setExporting(true)
    try {
      const rows = await fetchAll('security', 'audit-logs')
      downloadCsv(`audit-logs-${Date.now()}.csv`, [
        { key: 'time', label: '时间' }, { key: 'user', label: '操作人' }, { key: 'ip', label: '来源 IP' },
        { key: 'action', label: '操作' }, { key: 'resource', label: '资源' }, { key: 'cluster', label: '集群' },
        { key: 'result', label: '结果' }, { key: 'detail', label: '详情' },
      ], rows)
      message.success(`已导出 ${rows.length} 条审计日志`)
    } catch (err) {
      message.error(err.message || '导出失败')
    } finally {
      setExporting(false)
    }
  }

  const openForward = async () => {
    try {
      const map = await loadSettings()
      forwardForm.setFieldsValue({
        auditForward: map.auditForward?.value ?? false,
        auditForwardUrl: map.auditForwardUrl?.value || '',
        auditForwardType: map.auditForwardType?.value || 'SIEM',
      })
    } catch {
      // ignore
    }
    setForwardOpen(true)
  }

  const submitForward = async () => {
    let v
    try {
      v = await forwardForm.validateFields()
    } catch {
      return
    }
    setSubmitting(true)
    try {
      await saveSettings({ auditForward: Boolean(v.auditForward), auditForwardUrl: v.auditForwardUrl || '', auditForwardType: v.auditForwardType || 'SIEM' }, 'security')
      message.success('转发设置已保存')
      setForwardOpen(false)
    } catch (err) {
      message.error(err.message || '保存失败')
    } finally {
      setSubmitting(false)
    }
  }

  const columns = [
    { title: '时间', dataIndex: 'time', width: 170, render: (v) => <span className="muted">{v}</span> },
    { title: '操作人', dataIndex: 'user', render: (v) => <b>{v}</b> },
    { title: '来源 IP', dataIndex: 'ip', render: (v) => <span className="mono">{v}</span> },
    { title: '操作', dataIndex: 'action', render: (v) => <span className="tag-soft">{v}</span> },
    { title: '资源', dataIndex: 'resource', render: (v) => <span className="mono" style={{ fontSize: 12 }}>{v}</span> },
    { title: '集群', dataIndex: 'cluster' },
    { title: '结果', dataIndex: 'result', render: (v) => <StatusTag value={v} /> },
    { title: '详情', dataIndex: 'detail', render: (v) => <span className="muted">{v}</span> },
  ]
  return (
    <>
      <PageHead
        title="审计日志"
        desc="记录平台与集群内的所有敏感操作，包含操作人、来源 IP、目标资源与结果，支持导出与合规留存。"
        extra={
          <>
            <Button icon={<CloudDownloadOutlined />} loading={exporting} onClick={exportLogs}>导出日志</Button>
            <Button onClick={openForward}>转发设置</Button>
          </>
        }
      />
      <div className="grid stat-grid" style={{ gridTemplateColumns: 'repeat(4, minmax(0, 1fr))', marginBottom: 14 }}>
        <section className="panel mini-card"><div className="label">审计日志总数</div><div className="value">{stats.total}</div><div className="foot">来自安全模块审计表</div></section>
        <section className="panel mini-card"><div className="label">敏感操作</div><div className="value">{stats.sensitive}</div><div className="foot">全部已记录来源与结果</div></section>
        <section className="panel mini-card"><div className="label">被拒绝操作</div><div className="value">{stats.denied}</div><div className="foot">RBAC 校验失败</div></section>
        <section className="panel mini-card"><div className="label">日志留存</div><div className="value">{stats.retention}</div><div className="foot">来自系统设置</div></section>
      </div>
      <div className="panel table-panel">
        <ServerTable module="security" resource="audit-logs" columns={columns} rowKey={(r) => r._id ?? r.id} pageSize={10} onData={computeAuditStats} />
      </div>
      <Modal title="审计日志转发设置" open={forwardOpen} onCancel={() => setForwardOpen(false)} onOk={submitForward} confirmLoading={submitting} okText="保存" cancelText="取消" destroyOnClose>
        <Form form={forwardForm} layout="vertical" style={{ marginTop: 12 }} initialValues={{ auditForward: false, auditForwardType: 'SIEM' }}>
          <Form.Item label="启用转发" name="auditForward"><Select options={[{ label: '启用', value: true }, { label: '停用', value: false }]} /></Form.Item>
          <Form.Item label="转发类型" name="auditForwardType"><Select options={['SIEM', 'Syslog', 'Kafka', 'Webhook'].map((x) => ({ label: x, value: x }))} /></Form.Item>
          <Form.Item label="转发地址" name="auditForwardUrl"><Input placeholder="例如 https://siem.example.com/ingest" /></Form.Item>
        </Form>
      </Modal>
    </>
  )
}

export function SecurityChecks() {
  const [scanning, setScanning] = useState(false)
  const [stats, setStats] = useState({ total: 0, pass: 0, warn: 0, fail: 0, high: 0, mid: 0, score: 0 })

  const computeStats = (rows) => {
    const pass = rows.filter((r) => r.status === 'Pass').length
    const warn = rows.filter((r) => r.status === 'Warn').length
    const fail = rows.filter((r) => r.status === 'Fail').length
    const high = rows.filter((r) => r.severity === '高危' && r.status !== 'Pass').length
    const mid = rows.filter((r) => r.severity === '中危' && r.status !== 'Pass').length
    setStats({ total: rows.length, pass, warn, fail, high, mid, score: rows.length ? Math.round(((pass + warn * 0.5) / rows.length) * 100) : 0 })
  }
  const rescan = async () => {
    setScanning(true)
    try {
      const res = await postJson('/security/scan')
      Modal.success({
        title: '安全扫描完成',
        content: `共扫描 ${res.total} 项：通过 ${res.pass}，警告 ${res.warn}，失败 ${res.fail}。（${res.scannedAt}）`,
      })
    } catch (err) {
      message.error(err.message || '扫描失败')
    } finally {
      setScanning(false)
    }
  }
  const columns = [
    { title: '类别', dataIndex: 'category', render: (v) => <span className="tag-soft">{v}</span> },
    { title: '检查项', dataIndex: 'item', render: (v) => <b>{v}</b> },
    { title: '对象', dataIndex: 'target', render: (v) => <span className="mono" style={{ fontSize: 12 }}>{v}</span> },
    { title: '级别', dataIndex: 'severity', render: (v) => <span style={{ color: v === '高危' ? '#d9534f' : v === '中危' ? '#c5821e' : '#5b6875', fontWeight: 600 }}>{v}</span> },
    { title: '结果', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '发现', dataIndex: 'finding' },
    { title: '建议', dataIndex: 'suggestion', render: (v) => <span className="muted">{v}</span> },
  ]
  return (
    <>
      <PageHead
        title="安全检查"
        desc="当前覆盖特权容器、Root 用户、资源 limits、镜像标签和 NetworkPolicy 覆盖率检查。"
        extra={
          <Button type="primary" icon={<PlusOutlined />} loading={scanning} onClick={rescan}>重新扫描</Button>
        }
      />
      <div className="grid stat-grid" style={{ gridTemplateColumns: 'repeat(4, minmax(0, 1fr))', marginBottom: 14 }}>
        <section className="panel mini-card"><div className="label">安全评分</div><div className="value" style={{ color: '#1f8a5b' }}>{stats.score} / 100</div><div className="foot">通过 {stats.pass} · 警告 {stats.warn} · 失败 {stats.fail}</div></section>
        <section className="panel mini-card"><div className="label">高危问题</div><div className="value" style={{ color: '#d9534f' }}>{stats.high}</div><div className="foot">高危且未通过项</div></section>
        <section className="panel mini-card"><div className="label">中危问题</div><div className="value" style={{ color: '#c5821e' }}>{stats.mid}</div><div className="foot">中危且未通过项</div></section>
        <section className="panel mini-card"><div className="label">检查项总数</div><div className="value">{stats.total}</div><div className="foot">来自安全检查表</div></section>
      </div>
      <div className="panel table-panel">
        <ServerTable module="security" resource="checks" columns={columns} rowKey={(r) => r._id ?? (r.item + r.target)} pagination={false} onData={computeStats} />
      </div>
    </>
  )
}
