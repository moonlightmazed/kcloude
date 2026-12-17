import { useEffect, useState } from 'react'
import { Button, Form, Input, Switch, Select, Tabs, message, Table, Tag, Modal } from 'antd'
import { SaveOutlined, SafetyCertificateOutlined, ApiOutlined, BellOutlined, SettingOutlined, KeyOutlined } from '@ant-design/icons'
import { PageHead, Panel, StatusTag } from '../components/ui.jsx'
import { loadSettings, saveSettings } from '../api/settings.js'

const defaultChannels = [
  { name: '企业微信机器人', type: '企业微信', target: '运维告警群', enabled: true, test: '成功' },
  { name: '邮件通知', type: '邮件', target: 'ops@example.com', enabled: true, test: '成功' },
  { name: '短信网关', type: '短信', target: '值班手机号（3 人）', enabled: true, test: '成功' },
  { name: 'Webhook', type: 'Webhook', target: 'https://hooks.example.com/kube', enabled: false, test: '-' },
]

const defaultTokens = [
  { name: 'CI 流水线', token: 'km_****_8f3a', scope: 'workloads:write, releases:write', createdAt: '2026-11-02 10:00:00', expires: '2027-05-02', status: 'Active' },
  { name: '监控集成', token: 'km_****_2c11', scope: 'metrics:read, alerts:read', createdAt: '2026-10-15 09:20:00', expires: '永不', status: 'Active' },
  { name: '旧版脚本', token: 'km_****_9d02', scope: '*', createdAt: '2026-03-01 14:00:00', expires: '2026-09-01', status: 'Disabled' },
]

export default function Settings() {
  const [basicForm] = Form.useForm()
  const [authForm] = Form.useForm()
  const [tab, setTab] = useState('basic')
  const [settings, setSettings] = useState({})
  const [channels, setChannels] = useState(defaultChannels)
  const [tokens, setTokens] = useState(defaultTokens)
  const [webhookOpen, setWebhookOpen] = useState(false)
  const [webhookUrl, setWebhookUrl] = useState('')
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    let alive = true
    loadSettings()
      .then((map) => {
        if (!alive) return
        setSettings(map)
        basicForm.setFieldsValue({
          platformName: map.platformName?.value ?? 'KubeMan',
          defaultCluster: map.defaultCluster?.value ?? 'prod-sh',
          sessionTimeout: map.sessionTimeout?.value ?? '8 小时',
          auditRetention: map.auditRetention?.value ?? '365 天',
          autoRefresh: map.autoRefresh?.value ?? true,
        })
        authForm.setFieldsValue({
          passwordPolicy: map.passwordPolicy?.value ?? '强',
          mfa: map.mfa?.value ?? true,
          oidc: map.oidc?.value ?? true,
          oidcIssuer: map.oidcIssuer?.value ?? 'https://sso.example.com/realms/main',
          ldap: map.ldap?.value ?? false,
          admission: map.admission?.value ?? true,
        })
        if (Array.isArray(map.notifyChannels?.value)) setChannels(map.notifyChannels.value)
        if (Array.isArray(map.apiTokens?.value)) setTokens(map.apiTokens.value)
        if (map.webhookUrl?.value) setWebhookUrl(map.webhookUrl.value)
      })
      .catch(() => {})
    return () => {
      alive = false
    }
  }, [basicForm, authForm])

  const saveBasic = async (values) => {
    setSaving(true)
    try {
      await saveSettings(values, 'basic')
      message.success('基础设置已保存')
    } catch (err) {
      message.error(err.message || '保存失败')
    } finally {
      setSaving(false)
    }
  }

  const saveAuth = async (values) => {
    setSaving(true)
    try {
      await saveSettings(values, 'auth')
      message.success('认证设置已保存')
    } catch (err) {
      message.error(err.message || '保存失败')
    } finally {
      setSaving(false)
    }
  }

  const sendTest = async (row) => {
    try {
      const next = channels.map((c) => (c.name === row.name ? { ...c, test: '成功' } : c))
      await saveSettings({ notifyChannels: next }, 'notify')
      setChannels(next)
      message.success(`测试消息已通过「${row.name}」发送`)
    } catch (err) {
      message.error(err.message || '发送失败')
    }
  }

  const createToken = async () => {
    try {
      const suffix = Math.random().toString(16).slice(2, 6)
      const now = new Date().toLocaleString('sv-SE')
      const next = [
        ...tokens,
        { name: `API Token ${tokens.length + 1}`, token: `km_****_${suffix}`, scope: '*', createdAt: now, expires: '永不', status: 'Active' },
      ]
      await saveSettings({ apiTokens: next }, 'api')
      setTokens(next)
      message.success('已创建 API Token')
    } catch (err) {
      message.error(err.message || '创建失败')
    }
  }

  const revokeToken = async (row) => {
    try {
      const next = tokens.map((t) => (t.token === row.token ? { ...t, status: 'Disabled' } : t))
      await saveSettings({ apiTokens: next }, 'api')
      setTokens(next)
      message.success('已吊销')
    } catch (err) {
      message.error(err.message || '吊销失败')
    }
  }

  const saveWebhook = async () => {
    try {
      await saveSettings({ webhookUrl: webhookUrl.trim() }, 'api')
      message.success('Webhook 订阅已保存')
      setWebhookOpen(false)
    } catch (err) {
      message.error(err.message || '保存失败')
    }
  }

  return (
    <>
      <PageHead title="系统设置" desc="配置平台基础信息、认证与安全、通知渠道、开放 API 与许可证。" />
      <div className="panel" style={{ padding: '6px 16px 18px' }}>
        <Tabs
          activeKey={tab}
          onChange={setTab}
          items={[
            { key: 'basic', label: '基础设置' },
            { key: 'auth', label: '认证与安全' },
            { key: 'notify', label: '通知渠道' },
            { key: 'license', label: '许可证' },
            { key: 'api', label: '开放 API' },
          ]}
        />
        {tab === 'basic' && (
          <Form
            form={basicForm}
            layout="vertical"
            style={{ maxWidth: 560 }}
            onFinish={saveBasic}
          >
            <Form.Item label="平台名称" name="platformName"><Input /></Form.Item>
            <Form.Item label="默认集群" name="defaultCluster">
              <Select options={['prod-sh', 'prod-bj', 'staging', 'dev'].map((v) => ({ label: v, value: v }))} />
            </Form.Item>
            <Form.Item label="会话超时" name="sessionTimeout"><Input /></Form.Item>
            <Form.Item label="审计日志留存" name="auditRetention"><Input /></Form.Item>
            <Form.Item label="界面自动刷新（30 秒）" name="autoRefresh" valuePropName="checked"><Switch /></Form.Item>
            <Button type="primary" htmlType="submit" icon={<SaveOutlined />} loading={saving}>保存设置</Button>
          </Form>
        )}
        {tab === 'auth' && (
          <Form form={authForm} layout="vertical" style={{ maxWidth: 560 }} onFinish={saveAuth}>
            <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr', marginBottom: 0 }}>
              <Form.Item label="密码策略" name="passwordPolicy"><Select options={['基础', '标准', '强'].map((v) => ({ label: v, value: v }))} /></Form.Item>
              <Form.Item label="多因素认证 (MFA)" name="mfa" valuePropName="checked"><Switch /></Form.Item>
            </div>
            <Form.Item label="OIDC / SSO 单点登录" name="oidc" valuePropName="checked"><Switch /></Form.Item>
            <Form.Item label="OIDC Issuer URL" name="oidcIssuer"><Input /></Form.Item>
            <Form.Item label="LDAP / SAML" name="ldap" valuePropName="checked"><Switch /></Form.Item>
            <Form.Item label="Kubernetes 准入策略（OPA / Kyverno）" name="admission" valuePropName="checked"><Switch /></Form.Item>
            <Button type="primary" htmlType="submit" icon={<SaveOutlined />} loading={saving}>保存</Button>
          </Form>
        )}
        {tab === 'notify' && (
          <Table
            rowKey="name"
            size="middle"
            pagination={false}
            dataSource={channels}
            columns={[
              { title: '渠道名称', dataIndex: 'name', render: (v) => <b>{v}</b> },
              { title: '类型', dataIndex: 'type', render: (v) => <span className="tag-soft">{v}</span> },
              { title: '目标', dataIndex: 'target' },
              { title: '状态', dataIndex: 'enabled', render: (v) => (v ? <StatusTag value="Active" /> : <StatusTag value="Disabled" />) },
              { title: '最近测试', dataIndex: 'test' },
              { title: '操作', key: 'op', render: (_, r) => <Button type="link" size="small" onClick={() => sendTest(r)}>发送测试</Button> },
            ]}
          />
        )}
        {tab === 'license' && (
          <div style={{ maxWidth: 620 }}>
            <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr', marginBottom: 14 }}>
              <section className="panel mini-card"><div className="label"><SafetyCertificateOutlined /> 授权类型</div><div className="value">企业版</div><div className="foot">授权 64 个节点 · 不限用户</div></section>
              <section className="panel mini-card"><div className="label"><KeyOutlined /> 到期时间</div><div className="value">2027-12-31</div><div className="foot">剩余 379 天 · <Tag color="green" bordered={false}>正常</Tag></div></section>
            </div>
            <Panel title="功能许可" icon={<SettingOutlined />}>
              {['多集群管理', '多租户与计费', 'GitOps 与发布管理', '高级安全合规检查', '灾备与恢复演练', '工单与开放 API'].map((f) => (
                <div key={f} className="status-row">
                  <span className="dot green" />
                  <span style={{ flex: 1 }}>{f}</span>
                  <span style={{ color: '#1f8a5b', fontSize: 12 }}>已授权</span>
                </div>
              ))}
            </Panel>
          </div>
        )}
        {tab === 'api' && (
          <div style={{ maxWidth: 720 }}>
            <div className="toolbar">
              <Button type="primary" icon={<ApiOutlined />} onClick={createToken}>创建 API Token</Button>
              <Button icon={<BellOutlined />} onClick={() => setWebhookOpen(true)}>Webhook 订阅</Button>
              {webhookUrl && <span className="muted" style={{ fontSize: 12 }}>当前 Webhook：{webhookUrl}</span>}
            </div>
            <Table
              rowKey="token"
              size="middle"
              pagination={false}
              dataSource={tokens}
              columns={[
                { title: '名称', dataIndex: 'name', render: (v) => <b>{v}</b> },
                { title: 'Token', dataIndex: 'token', render: (v) => <span className="mono">{v}</span> },
                { title: '权限范围', dataIndex: 'scope', render: (v) => <span className="mono" style={{ fontSize: 12 }}>{v}</span> },
                { title: '创建时间', dataIndex: 'createdAt', render: (v) => <span className="muted">{v}</span> },
                { title: '到期时间', dataIndex: 'expires' },
                { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
                { title: '操作', key: 'op', render: (_, r) => <Button type="link" size="small" danger disabled={r.status === 'Disabled'} onClick={() => revokeToken(r)}>吊销</Button> },
              ]}
            />
          </div>
        )}
      </div>
      <Modal title="Webhook 订阅" open={webhookOpen} onCancel={() => setWebhookOpen(false)} onOk={saveWebhook} okText="保存" cancelText="取消">
        <div style={{ margin: '12px 0 6px' }}>事件 Webhook 地址</div>
        <Input value={webhookUrl} onChange={(e) => setWebhookUrl(e.target.value)} placeholder="https://hooks.example.com/kube" />
      </Modal>
    </>
  )
}
