import { useEffect, useState } from 'react'
import { Button, Form, Input, InputNumber, Switch, Select, Tabs, message, Table, Tag, Modal, Tooltip } from 'antd'
import { SaveOutlined, SafetyCertificateOutlined, ApiOutlined, BellOutlined, SettingOutlined, KeyOutlined, PlusOutlined } from '@ant-design/icons'
import { PageHead, Panel, StatusTag } from '../components/ui.jsx'
import { loadSettings, saveSettings, testNotification, fetchApiTokens, createApiToken, revokeApiToken, fetchLicense, saveLicense, removeLicense, testWebhook } from '../api/settings.js'
import { listResource } from '../api/client.js'

export default function Settings() {
  const [basicForm] = Form.useForm()
  const [authForm] = Form.useForm()
  const [tab, setTab] = useState('basic')
  const [channels, setChannels] = useState([])
  const [tokens, setTokens] = useState([])
  const [clusters, setClusters] = useState([])
  const [license, setLicense] = useState({ edition: '未配置', expires: '-', daysLeft: null, status: '未配置', nodes: '-', users: '-', features: [] })
  const [webhookOpen, setWebhookOpen] = useState(false)
  const [webhookUrl, setWebhookUrl] = useState('')
  const [webhookTesting, setWebhookTesting] = useState(false)
  const [saving, setSaving] = useState(false)
  const [channelOpen, setChannelOpen] = useState(false)
  const [channelForm] = Form.useForm()
  const channelType = Form.useWatch('type', channelForm)
  const [savingChannel, setSavingChannel] = useState(false)
  const [licenseOpen, setLicenseOpen] = useState(false)
  const [licenseForm] = Form.useForm()
  const [savingLicense, setSavingLicense] = useState(false)
  const [tokenOpen, setTokenOpen] = useState(false)
  const [tokenForm] = Form.useForm()
  const [savingToken, setSavingToken] = useState(false)

  useEffect(() => {
    let alive = true
    fetchLicense()
      .then((data) => { if (alive) setLicense((prev) => ({ ...prev, ...data })) })
      .catch(() => {})
    listResource('cluster', 'clusters', { page: 1, pageSize: 100 })
      .then((r) => { if (alive) setClusters(r.data || []) })
      .catch(() => {})
    loadSettings()
      .then((map) => {
        if (!alive) return
        basicForm.setFieldsValue({
          platformName: map.platformName?.value ?? 'KubeMan',
          defaultCluster: map.defaultCluster?.value ?? '',
          sessionTimeout: map.sessionTimeout?.value ?? '8 小时',
          auditRetention: map.auditRetention?.value ?? '365 天',
          autoRefresh: map.autoRefresh?.value ?? true,
        })
        authForm.setFieldsValue({
          passwordPolicy: map.passwordPolicy?.value ?? '强',
          mfa: map.mfa?.value ?? true,
          'password-min-length': map['password-min-length']?.value ?? 12,
          'auth-user-session-ttl-minutes': map['auth-user-session-ttl-minutes']?.value ?? 960,
          'auth-user-session-idle-ttl-minutes': map['auth-user-session-idle-ttl-minutes']?.value ?? 960,
          'auth-token-max-ttl-minutes': map['auth-token-max-ttl-minutes']?.value ?? 129600,
          'kubeconfig-default-token-ttl-minutes': map['kubeconfig-default-token-ttl-minutes']?.value ?? 43200,
          'kubeconfig-generate-token': map['kubeconfig-generate-token']?.value ?? true,
          'no-default-admin': map['no-default-admin']?.value ?? '',
        })
        if (Array.isArray(map.notifyChannels?.value)) setChannels(map.notifyChannels.value)
        if (map.webhookUrl?.value) setWebhookUrl(map.webhookUrl.value)
      })
      .catch(() => {})
    fetchApiTokens()
      .then((list) => { if (alive) setTokens(list) })
      .catch(() => {})
    return () => {
      alive = false
    }
  }, [basicForm, authForm])

  const saveSection = async (values, category, label) => {
    setSaving(true)
    try {
      await saveSettings(values, category)
      message.success(`${label}已保存`)
    } catch (err) {
      message.error(err.message || '保存失败')
    } finally {
      setSaving(false)
    }
  }

  const saveBasic = (values) => saveSection(values, 'basic', '基础设置')
  const saveAuth = (values) => saveSection(values, 'auth', '认证设置')

  const sendTest = async (row) => {
    try {
      const res = await testNotification(row)
      setChannels(Array.isArray(res.channels) ? res.channels : channels.map((c) => (c.name === row.name ? { ...c, test: '成功' } : c)))
      message.success(`测试消息已通过「${row.name}」发送`)
    } catch (err) {
      message.error(err.message || '发送失败')
    }
  }

  const submitChannel = async () => {
    let v
    try {
      v = await channelForm.validateFields()
    } catch {
      return
    }
    const name = v.name.trim()
    const target = v.target.trim()
    if (v.type === '邮件' && !target.includes('@')) {
      message.warning('邮件通知目标必须是邮箱地址')
      return
    }
    if (['Webhook', '企业微信', 'WeCom', 'Slack'].includes(v.type) && !/^https?:\/\//.test(target)) {
      message.warning(`${v.type} 目标必须是 http(s) 地址`)
      return
    }
    if (v.type === '短信' && !/^\+?[0-9][0-9 -]{4,}$/.test(target)) {
      message.warning('短信目标必须是有效手机号')
      return
    }
    if (v.type === 'PagerDuty' && target.length < 8) {
      message.warning('PagerDuty 目标应为 Events API v2 Routing Key')
      return
    }
    if (channels.some((c) => c.name === name)) {
      message.warning('渠道名称已存在')
      return
    }
    setSavingChannel(true)
    try {
      const next = [...channels, { name, type: v.type, target, enabled: v.enabled !== false, test: '-' }]
      await saveSettings({ notifyChannels: next }, 'notify')
      setChannels(next)
      message.success('通知渠道已添加')
      setChannelOpen(false)
      channelForm.resetFields()
    } catch (err) {
      message.error(err.message || '添加失败')
    } finally {
      setSavingChannel(false)
    }
  }

  const removeChannel = async (row) => {
    try {
      const next = channels.filter((c) => c.name !== row.name)
      await saveSettings({ notifyChannels: next }, 'notify')
      setChannels(next)
      message.success('通知渠道已删除')
    } catch (err) {
      message.error(err.message || '删除失败')
    }
  }

  const submitToken = async () => {
    let v
    try {
      v = await tokenForm.validateFields()
    } catch {
      return
    }
    setSavingToken(true)
    try {
      const res = await createApiToken({ description: v.description.trim(), clusterId: v.clusterId || '', ttlMinutes: v.ttlMinutes || 0 })
      setTokens(Array.isArray(res.tokens) ? res.tokens : [...tokens, res.token].filter(Boolean))
      setTokenOpen(false)
      tokenForm.resetFields()
      setTokens(Array.isArray(res.tokens) ? res.tokens : [...tokens, res.token].filter(Boolean))
      if (res.rawToken) {
        Modal.info({
          title: 'API Token（仅显示一次，请及时保存）',
          width: 560,
          okText: '我已保存',
          content: <div className="mono" style={{ wordBreak: 'break-all', marginTop: 8 }}>{res.rawToken}</div>,
        })
      }
      message.success('已创建 API Token')
    } catch (err) {
      message.error(err.message || '创建失败')
    } finally {
      setSavingToken(false)
    }
  }

  const revokeToken = async (row) => {
    try {
      const res = await revokeApiToken(row.token)
      setTokens(Array.isArray(res.tokens) ? res.tokens : tokens.map((t) => (t.token === row.token ? { ...t, status: 'Disabled' } : t)))
      message.success('已吊销')
    } catch (err) {
      message.error(err.message || '吊销失败')
    }
  }

  const saveWebhook = async () => {
    const url = webhookUrl.trim()
    if (url && !/^https?:\/\//.test(url)) {
      message.warning('Webhook 地址必须以 http:// 或 https:// 开头')
      return
    }
    try {
      await saveSettings({ webhookUrl: url }, 'api')
      setWebhookUrl(url)
      message.success(url ? 'Webhook 订阅已保存' : 'Webhook 订阅已取消')
      setWebhookOpen(false)
    } catch (err) {
      message.error(err.message || '保存失败')
    }
  }

  const sendWebhookTest = async () => {
    const url = webhookUrl.trim()
    if (!/^https?:\/\//.test(url)) {
      message.warning('请输入 http(s) Webhook 地址')
      return
    }
    setWebhookTesting(true)
    try {
      const res = await testWebhook(url)
      message.success(`Webhook 测试成功（HTTP ${res.status || 200}）`)
    } catch (err) {
      message.error(err.message || 'Webhook 测试失败')
    } finally {
      setWebhookTesting(false)
    }
  }

  const openLicense = () => {
    licenseForm.setFieldsValue({
      edition: license.edition && license.edition !== '未配置' ? license.edition : '企业版',
      expires: license.expires && license.expires !== '-' ? license.expires : '',
      nodes: license.nodes && license.nodes !== '-' ? license.nodes : '',
      users: license.users && license.users !== '-' ? license.users : '',
      features: (license.features || []).join('\n'),
    })
    setLicenseOpen(true)
  }

  const submitLicense = async () => {
    let v
    try {
      v = await licenseForm.validateFields()
    } catch {
      return
    }
    setSavingLicense(true)
    try {
      const res = await saveLicense({
        edition: v.edition,
        expires: v.expires || '-',
        nodes: v.nodes || '-',
        users: v.users || '-',
        features: v.features || '',
      })
      setLicense((prev) => ({ ...prev, ...res }))
      message.success('许可证已导入')
      setLicenseOpen(false)
    } catch (err) {
      message.error(err.message || '导入许可证失败')
    } finally {
      setSavingLicense(false)
    }
  }

  const clearLicense = () => {
    Modal.confirm({
      title: '移除许可证',
      content: '确定移除当前许可证配置吗？',
      okText: '确认移除',
      cancelText: '取消',
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          const res = await removeLicense()
          setLicense((prev) => ({ ...prev, ...res }))
          message.success('许可证已移除')
        } catch (err) {
          message.error(err.message || '移除许可证失败')
          throw err
        }
      },
    })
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
              <Select placeholder="选择真实集群" options={clusters.map((c) => ({ label: c.name, value: c.id || c.name }))} />
            </Form.Item>
            <Form.Item label="会话超时" name="sessionTimeout"><Input /></Form.Item>
            <Form.Item label="审计日志留存" name="auditRetention" extra="例如 365 天、90d、2 周；填“永久”则不自动清理。超过留存期的日志每小时清理一次。"><Input placeholder="365 天" /></Form.Item>
            <Form.Item label="界面自动刷新（30 秒）" name="autoRefresh" valuePropName="checked"><Switch /></Form.Item>
            <Button type="primary" htmlType="submit" icon={<SaveOutlined />} loading={saving}>保存设置</Button>
          </Form>
        )}
        {tab === 'auth' && (
          <Form form={authForm} layout="vertical" style={{ maxWidth: 560 }} onFinish={saveAuth}>
            <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr', marginBottom: 0 }}>
              <Form.Item label="密码策略" name="passwordPolicy"><Select options={['基础', '标准', '强'].map((v) => ({ label: v, value: v }))} /></Form.Item>
              <Form.Item label="强制所有用户绑定 MFA" name="mfa" valuePropName="checked" extra="开启后，尚未绑定动态码的账号登录后只能进入个人中心完成绑定（含 admin）。">
                <Switch />
              </Form.Item>
            </div>
            <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr', marginBottom: 0 }}>
              <Form.Item label="密码最小长度" name="password-min-length"><InputNumber min={8} max={128} style={{ width: '100%' }} /></Form.Item>
              <Form.Item label="API Token 最大 TTL（分钟）" name="auth-token-max-ttl-minutes"><InputNumber min={1} max={5256000} style={{ width: '100%' }} /></Form.Item>
              <Form.Item label="用户会话 TTL（分钟）" name="auth-user-session-ttl-minutes"><InputNumber min={1} max={525600} style={{ width: '100%' }} /></Form.Item>
              <Form.Item label="用户会话空闲 TTL（分钟）" name="auth-user-session-idle-ttl-minutes"><InputNumber min={1} max={525600} style={{ width: '100%' }} /></Form.Item>
              <Form.Item label="kubeconfig Token 默认 TTL（分钟）" name="kubeconfig-default-token-ttl-minutes"><InputNumber min={1} max={525600} style={{ width: '100%' }} /></Form.Item>
              <Form.Item label="生成 kubeconfig 内嵌 Token" name="kubeconfig-generate-token" valuePropName="checked"><Switch /></Form.Item>
            </div>
            <Form.Item label="no-default-admin（非空则启动不创建内置 admin）" name="no-default-admin"><Input placeholder="留空表示允许创建内置 admin" /></Form.Item>
            <div className="muted" style={{ fontSize: 12, marginBottom: 12 }}>OIDC、LDAP、SAML 等身份源请在「用户与角色 → 认证源」中管理。</div>
            <Button type="primary" htmlType="submit" icon={<SaveOutlined />} loading={saving}>保存</Button>
          </Form>
        )}
        {tab === 'notify' && (
          <>
            <div className="toolbar">
              <Button type="primary" icon={<PlusOutlined />} onClick={() => setChannelOpen(true)}>添加渠道</Button>
              <span className="muted" style={{ fontSize: 12 }}>共 {channels.length} 个通知渠道，保存后可发送测试消息</span>
            </div>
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
                { title: '操作', key: 'op', render: (_, r) => (
                  <div style={{ display: 'flex' }}>
                    <Button type="link" size="small" onClick={() => sendTest(r)}>发送测试</Button>
                    <Button type="link" size="small" danger onClick={() => removeChannel(r)}>删除</Button>
                  </div>
                ) },
              ]}
            />
          </>
        )}
        {tab === 'license' && (
          <div style={{ maxWidth: 620 }}>
            <div className="toolbar">
              <Button type="primary" icon={<SafetyCertificateOutlined />} onClick={openLicense}>导入许可证</Button>
              {license.edition !== '未配置' && <Button danger onClick={clearLicense}>移除授权</Button>}
            </div>
            <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr', marginBottom: 14 }}>
              <section className="panel mini-card">
                <div className="label"><SafetyCertificateOutlined /> 授权类型</div>
                <div className="value">{license.edition || '未配置'}</div>
                <div className="foot">授权 {license.nodes || '-'} · {license.users || '-'}</div>
              </section>
              <section className="panel mini-card">
                <div className="label"><KeyOutlined /> 到期时间</div>
                <div className="value">{license.expires || '-'}</div>
                <div className="foot">
                  {license.daysLeft != null ? `剩余 ${license.daysLeft} 天 · ` : ''}
                  <Tag color={license.status === '有效' ? 'green' : license.status === '已过期' ? 'red' : 'default'} bordered={false}>{license.status || '未配置'}</Tag>
                </div>
              </section>
            </div>
            <Panel title="功能许可" icon={<SettingOutlined />}>
              {(license.features || []).length === 0 && <span className="muted">暂无功能许可信息</span>}
              {(license.features || []).map((f) => (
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
              <Button type="primary" icon={<ApiOutlined />} onClick={() => { tokenForm.resetFields(); setTokenOpen(true) }}>创建 API Token</Button>
              <Button icon={<BellOutlined />} onClick={() => setWebhookOpen(true)}>Webhook 订阅</Button>
              {webhookUrl && <span className="muted" style={{ fontSize: 12 }}>当前 Webhook：{webhookUrl}</span>}
            </div>
            <Table
              rowKey="token"
              size="middle"
              pagination={false}
              dataSource={tokens}
              columns={[
                { title: '描述', dataIndex: 'description', render: (v, r) => <b>{v || r.name}</b> },
                { title: 'Token', dataIndex: 'token', render: (v) => <span className="mono">{v}</span> },
                { title: '集群范围', dataIndex: 'clusterName', render: (v, r) => <span className="mono" style={{ fontSize: 12 }}>{v || r.clusters || '全部'}</span> },
                { title: '创建时间', dataIndex: 'createdAt', render: (v) => <span className="muted">{v}</span> },
                { title: '到期时间', dataIndex: 'expires', render: (v, r) => r.expiresAt || v || '永不' },
                { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
                { title: '操作', key: 'op', render: (_, r) => <Button type="link" size="small" danger disabled={r.status === 'Disabled'} onClick={() => revokeToken(r)}>吊销</Button> },
              ]}
            />
          </div>
        )}
      </div>
      <Modal title="Webhook 订阅" open={webhookOpen} onCancel={() => setWebhookOpen(false)} onOk={saveWebhook} okText="保存" cancelText="取消">
        <div style={{ margin: '12px 0 6px' }}>事件 Webhook 地址（留空表示取消订阅）</div>
        <div style={{ display: 'flex', gap: 8 }}>
          <Input value={webhookUrl} onChange={(e) => setWebhookUrl(e.target.value)} placeholder="https://example.com/webhook" />
          <Button onClick={sendWebhookTest} loading={webhookTesting}>发送测试</Button>
        </div>
      </Modal>
      <Modal title="创建 API Token" open={tokenOpen} onCancel={() => setTokenOpen(false)} onOk={submitToken} confirmLoading={savingToken} okText="创建" cancelText="取消" destroyOnClose>
        <Form form={tokenForm} layout="vertical" style={{ marginTop: 12 }} initialValues={{ description: `API Token ${tokens.length + 1}`, clusterId: '', ttlMinutes: 0 }}>
          <Form.Item label="描述" name="description" rules={[{ required: true, message: '请输入 Token 描述' }]}><Input /></Form.Item>
          <Form.Item label="集群范围（可选）" name="clusterId" extra="留空表示继承创建者全部权限与集群范围；选择集群后 Token 只能访问该集群。">
            <Select allowClear options={clusters.map((c) => ({ label: c.name, value: c.clusterId || c.id || c.name }))} />
          </Form.Item>
          <Form.Item label="TTL（分钟，0 表示永不过期）" name="ttlMinutes" extra="不能超过系统设置中的 API Token 最大 TTL。">
            <InputNumber min={0} max={5256000} style={{ width: '100%' }} />
          </Form.Item>
        </Form>
      </Modal>
      <Modal title="导入许可证" open={licenseOpen} onCancel={() => setLicenseOpen(false)} onOk={submitLicense} confirmLoading={savingLicense} okText="导入" cancelText="取消" destroyOnClose>
        <Form form={licenseForm} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="授权类型" name="edition" rules={[{ required: true, message: '请输入授权类型' }]}><Input placeholder="例如 企业版" /></Form.Item>
          <Form.Item label="到期时间" name="expires"><Input placeholder="YYYY-MM-DD，留空表示不限期" /></Form.Item>
          <Form.Item label="授权节点数" name="nodes"><Input placeholder="例如 64 或不限" /></Form.Item>
          <Form.Item label="授权用户数" name="users"><Input placeholder="例如 100 或不限" /></Form.Item>
          <Form.Item label="功能许可（换行或逗号分隔）" name="features"><Input.TextArea rows={4} placeholder={'多集群管理\n多租户与计费'} /></Form.Item>
        </Form>
      </Modal>
      <Modal title="添加通知渠道" open={channelOpen} onCancel={() => setChannelOpen(false)} onOk={submitChannel} confirmLoading={savingChannel} okText="保存" cancelText="取消" destroyOnClose>
        <Form form={channelForm} layout="vertical" style={{ marginTop: 12 }} initialValues={{ type: '邮件', enabled: true }}>
          <Form.Item label="渠道名称" name="name" rules={[{ required: true, message: '请输入渠道名称' }]}><Input placeholder="例如 运维告警群" /></Form.Item>
          <Form.Item label="类型" name="type" rules={[{ required: true, message: '请选择类型' }]}>
            <Select options={['邮件', '短信', '企业微信', 'WeCom', 'Webhook', 'Slack', 'PagerDuty'].map((x) => ({ label: x, value: x }))} />
          </Form.Item>
          <Form.Item
            label="目标"
            name="target"
            rules={[{ required: true, message: '请输入目标地址' }]}
            extra={{
              邮件: '接收通知的邮箱地址；SMTP 依赖由 SMTP_HOST/SMTP_PORT/SMTP_USER/SMTP_PASSWORD/SMTP_FROM 配置。',
              Webhook: '接收 JSON POST 的 http(s) 地址；URL 中的 token 只用于投递，不会写入审计。',
              企业微信: '企业微信群机器人 Webhook 地址，请求体使用企业微信 text 消息格式。',
              WeCom: '与“企业微信”相同的群机器人 Webhook 地址。',
              Slack: 'Slack Incoming Webhook URL。',
              PagerDuty: 'PagerDuty Events API v2 Routing Key，测试会发送 trigger 事件。',
              短信: '手机号；需要通过 SMS_WEBHOOK_URL 配置短信服务商桥接，未配置时测试会返回依赖错误。',
            }[channelType] || '邮箱 / 手机号 / PagerDuty Routing Key / http(s) Webhook 地址'}
          >
            <Input placeholder={channelType === 'PagerDuty' ? 'PagerDuty Routing Key' : '邮箱 / 手机号 / http(s) Webhook 地址'} />
          </Form.Item>
          <Form.Item label="状态" name="enabled"><Select options={[{ label: '启用', value: true }, { label: '停用', value: false }]} /></Form.Item>
        </Form>
      </Modal>
    </>
  )
}
