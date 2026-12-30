import { useEffect, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { Button, Form, Input, Modal, Select, message } from 'antd'
import { CloudServerOutlined, UserOutlined, LockOutlined, KeyOutlined } from '@ant-design/icons'
import { fetchProfile, login, request, setAuth as persistAuth } from '../api/client'
import { loadPublicSettings } from '../api/settings.js'
import { useAppStore } from '../store/useAppStore'

export default function Login() {
  const navigate = useNavigate()
  const setAuth = useAppStore((s) => s.setAuth)
  const [loading, setLoading] = useState(false)
  const [providers, setProviders] = useState([])
  const [ldapOpen, setLdapOpen] = useState(false)
  const [ldapLoading, setLdapLoading] = useState(false)
  const [ldapForm] = Form.useForm()
  const [brand, setBrand] = useState({ name: 'KubeMan', sub: 'Kubernetes 管理平台', logo: '', banner: '', consent: '' })
  const [form] = Form.useForm()

  useEffect(() => {
    const hash = new URLSearchParams(window.location.hash.replace(/^#/, ''))
    const token = hash.get('token')
    const error = hash.get('error')
    if (error) {
      message.error(error)
      window.history.replaceState(null, '', window.location.pathname)
    }
    if (token) {
      setAuth(token, null)
      persistAuth(token, null)
      fetchProfile()
        .then((user) => {
          setAuth(token, user)
          persistAuth(token, user)
          window.history.replaceState(null, '', window.location.pathname)
          message.success('登录成功')
          navigate('/overview', { replace: true })
        })
        .catch((err) => {
          setAuth(null, null)
          persistAuth('', null)
          message.error(err.message || '单点登录失败')
        })
    }
    loadPublicSettings().then((map) => {
      setBrand({
        name: map['ui-brand'] || map.platformName || 'KubeMan',
        sub: map['ui-pl'] || 'Kubernetes 管理平台',
        logo: map['ui-logo-light'] || '',
        banner: map['ui-banner-login'] || map['ui-banner-header'] || '',
        consent: map['ui-login-consent'] || '',
      })
    }).catch(() => {})
    request('/auth/providers')
      .then((res) => setProviders(res.data?.providers || []))
      .catch(() => {})
  }, [navigate, setAuth])

  const onFinish = async ({ username, password, otp }) => {
    setLoading(true)
    try {
      const data = await login(username, password, otp)
      setAuth(data.token, data.user)
      message.success('登录成功')
      navigate('/overview', { replace: true })
    } catch (err) {
      message.error(err.message || '登录失败')
    } finally {
      setLoading(false)
    }
  }

  const externalLogin = (provider) => {
    if (provider.mode === 'ldap') {
      ldapForm.resetFields()
      ldapForm.setFieldsValue({ provider: provider.name, username: '', password: '' })
      setLdapOpen(true)
      return
    }
    window.location.assign(provider.loginPath)
  }

  const submitLdap = async () => {
    let values
    try {
      values = await ldapForm.validateFields()
    } catch {
      return
    }
    setLdapLoading(true)
    try {
      const res = await request('/auth/ldap/login', { method: 'POST', body: values })
      const data = res.data || {}
      setAuth(data.token, data.user)
      message.success('登录成功')
      setLdapOpen(false)
      navigate('/overview', { replace: true })
    } catch (err) {
      message.error(err.message || 'LDAP 登录失败')
    } finally {
      setLdapLoading(false)
    }
  }

  return (
    <div
      style={{
        minHeight: '100vh',
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'center',
        background: 'linear-gradient(135deg, #f4f6f9 0%, #e6f2ec 100%)',
      }}
    >
      <div className="panel" style={{ width: 380, padding: '32px 28px' }}>
        {brand.banner && <div style={{ marginBottom: 16, padding: '8px 12px', borderRadius: 8, background: '#fff7e6', color: '#ad6800', fontSize: 12 }}>{brand.banner}</div>}
        <div style={{ display: 'flex', alignItems: 'center', gap: 12, marginBottom: 24 }}>
          <div className="brand-logo">
            {brand.logo ? <img src={brand.logo} alt="logo" style={{ maxHeight: 28, maxWidth: 28, objectFit: 'contain' }} /> : <CloudServerOutlined />}
          </div>
          <div>
            <div style={{ fontSize: 18, fontWeight: 700 }}>{brand.name}</div>
            <div className="muted" style={{ fontSize: 12 }}>{brand.sub}</div>
          </div>
        </div>
        <Form form={form} layout="vertical" onFinish={onFinish} initialValues={{ username: 'admin', password: '' }} requiredMark={false}>
          <Form.Item label="用户名" name="username" rules={[{ required: true, message: '请输入用户名' }]}>
            <Input prefix={<UserOutlined />} placeholder="请输入用户名" size="large" autoComplete="username" />
          </Form.Item>
          <Form.Item label="密码" name="password" rules={[{ required: true, message: '请输入密码' }]}>
            <Input.Password prefix={<LockOutlined />} placeholder="请输入密码" size="large" autoComplete="current-password" />
          </Form.Item>
          <Form.Item label="动态验证码（已开启 MFA 时填写）" name="otp">
            <Input placeholder="6 位动态验证码，未开启 MFA 可留空" size="large" maxLength={6} autoComplete="one-time-code" />
          </Form.Item>
          <Button type="primary" htmlType="submit" size="large" block loading={loading}>
            登录
          </Button>
        </Form>
        {providers.length > 0 && (
          <div style={{ marginTop: 18, borderTop: '1px solid #edf0f3', paddingTop: 16 }}>
            <div className="muted" style={{ fontSize: 12, textAlign: 'center', marginBottom: 10 }}>或使用企业身份登录</div>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
              {providers.map((provider) => (
                <Button key={provider.name} icon={<KeyOutlined />} block onClick={() => externalLogin(provider)}>
                  {provider.displayName || provider.name}
                </Button>
              ))}
            </div>
          </div>
        )}
        {brand.consent && <div className="muted" style={{ fontSize: 12, marginTop: 14, textAlign: 'center', whiteSpace: 'pre-wrap' }}>{brand.consent}</div>}
        {import.meta.env.DEV && (
          <div className="muted" style={{ fontSize: 12, marginTop: 14, textAlign: 'center' }}>
            首次启动请从安全服务日志获取 admin 一次性随机密码
          </div>
        )}
        <div
          style={{
            marginTop: 18,
            padding: '10px 12px',
            borderRadius: 8,
            border: '1px dashed #d9d9d9',
            background: '#fafafa',
            fontSize: 12,
            lineHeight: 1.8,
            color: '#555',
          }}
        >
          <div style={{ fontWeight: 600, marginBottom: 2 }}>游客体验账号（可查看与添加，不可修改或删除）</div>
          <div>
            用户名：<code>guest</code>　密码：<code>admin12345</code>
          </div>
          <Button
            size="small"
            style={{ marginTop: 4 }}
            onClick={() => form.setFieldsValue({ username: 'guest', password: 'admin12345', otp: '' })}
          >
            填入游客账号
          </Button>
        </div>
      </div>
      <Modal title="LDAP / AD 登录" open={ldapOpen} onCancel={() => setLdapOpen(false)} onOk={submitLdap} confirmLoading={ldapLoading} okText="登录" cancelText="取消" destroyOnClose>
        <Form form={ldapForm} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="认证源" name="provider" rules={[{ required: true }]}>
            <Select options={providers.filter((p) => p.mode === 'ldap').map((p) => ({ label: p.displayName || p.name, value: p.name }))} />
          </Form.Item>
          <Form.Item label="用户名" name="username" rules={[{ required: true, message: '请输入用户名' }]}><Input /></Form.Item>
          <Form.Item label="密码" name="password" rules={[{ required: true, message: '请输入密码' }]}><Input.Password /></Form.Item>
        </Form>
      </Modal>
    </div>
  )
}
