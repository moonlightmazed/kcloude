import { useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { Button, Form, Input, message } from 'antd'
import { CloudServerOutlined, UserOutlined, LockOutlined } from '@ant-design/icons'
import { login } from '../api/client'
import { useAppStore } from '../store/useAppStore'

export default function Login() {
  const navigate = useNavigate()
  const setAuth = useAppStore((s) => s.setAuth)
  const [loading, setLoading] = useState(false)

  const onFinish = async ({ username, password }) => {
    setLoading(true)
    try {
      const data = await login(username, password)
      setAuth(data.token, data.user)
      message.success('登录成功')
      navigate('/overview', { replace: true })
    } catch (err) {
      message.error(err.message || '登录失败')
    } finally {
      setLoading(false)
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
        <div style={{ display: 'flex', alignItems: 'center', gap: 12, marginBottom: 24 }}>
          <div className="brand-logo">
            <CloudServerOutlined />
          </div>
          <div>
            <div style={{ fontSize: 18, fontWeight: 700 }}>KubeMan</div>
            <div className="muted" style={{ fontSize: 12 }}>Kubernetes 管理平台</div>
          </div>
        </div>
        <Form layout="vertical" onFinish={onFinish} initialValues={{ username: 'admin', password: '' }} requiredMark={false}>
          <Form.Item label="用户名" name="username" rules={[{ required: true, message: '请输入用户名' }]}>
            <Input prefix={<UserOutlined />} placeholder="请输入用户名" size="large" autoComplete="username" />
          </Form.Item>
          <Form.Item label="密码" name="password" rules={[{ required: true, message: '请输入密码' }]}>
            <Input.Password prefix={<LockOutlined />} placeholder="请输入密码" size="large" autoComplete="current-password" />
          </Form.Item>
          <Button type="primary" htmlType="submit" size="large" block loading={loading}>
            登录
          </Button>
        </Form>
        <div className="muted" style={{ fontSize: 12, marginTop: 14, textAlign: 'center' }}>
          演示账号：admin / admin123
        </div>
      </div>
    </div>
  )
}
