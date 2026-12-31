import { useEffect, useMemo, useState } from 'react'
import { Button, Form, Input, Modal, Select, Space, Table, Tag, message } from 'antd'
import { KeyOutlined, PlusOutlined, ReloadOutlined, SafetyCertificateOutlined, SyncOutlined } from '@ant-design/icons'
import { PageHead, Panel } from '../components/ui.jsx'
import { request } from '../api/client'
import { useAppStore } from '../store/useAppStore'

const KINDS = [
  { label: 'ServiceAccount', value: 'serviceaccount' },
  { label: 'Certificate（TLS）', value: 'certificate' },
  { label: 'Registry Credential', value: 'registrycredential' },
  { label: 'BasicAuth', value: 'basicauth' },
  { label: 'SSHAuth', value: 'sshauth' },
]

export function ProjectCredentials() {
  const cluster = useAppStore((s) => s.clusterId)
  const [rows, setRows] = useState([])
  const [kind, setKind] = useState('')
  const [namespace, setNamespace] = useState('')
  const [loading, setLoading] = useState(false)
  const [open, setOpen] = useState(false)
  const [saving, setSaving] = useState(false)
  const [tokenResult, setTokenResult] = useState(null)
  const [rotateRow, setRotateRow] = useState(null)
  const [rotating, setRotating] = useState(false)
  const [form] = Form.useForm()
  const [rotateForm] = Form.useForm()
  const selectedKind = Form.useWatch('kind', form) || 'serviceaccount'

  const load = async () => {
    if (!cluster) return
    setLoading(true)
    try {
      const res = await request('/config/project-resources', { params: { cluster, ...(namespace ? { namespace } : {}), ...(kind ? { kind } : {}) } })
      setRows(res.data?.items || [])
    } catch (err) {
      setRows([])
      message.error(err.message || '读取 Project 资源失败')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => { load() }, [cluster, kind, namespace])

  const submit = async () => {
    let values
    try { values = await form.validateFields() } catch { return }
    const payload = { ...values, cluster, namespace: values.namespace || 'default' }
    if (values.kind === 'registrycredential') {
      let registries
      try { registries = JSON.parse(values.registries || '{}') } catch {
        message.error('registries 必须是 JSON 对象')
        return
      }
      payload.registries = registries
      delete payload.registriesText
    }
    setSaving(true)
    try {
      await request('/config/project-resources', { method: 'POST', params: { cluster }, body: payload })
      message.success('Project 凭据已创建并写入 Kubernetes')
      setOpen(false)
      form.resetFields()
      await load()
    } catch (err) {
      message.error(err.message || '创建 Project 凭据失败')
    } finally {
      setSaving(false)
    }
  }

  const remove = (row) => {
    Modal.confirm({
      title: '删除 Project 凭据',
      content: `确定删除 ${row.kind} ${row.namespace}/${row.name} 吗？`,
      okText: '删除',
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          await request(`/config/project-resources/${row.kind}/${row.namespace}/${row.name}`, { method: 'DELETE', params: { cluster } })
          message.success('资源已删除')
          await load()
        } catch (err) {
          message.error(err.message || '删除失败')
          throw err
        }
      },
    })
  }

  const createToken = (row) => {
    Modal.confirm({
      title: '创建 ServiceAccount Token',
      content: `为 ${row.namespace}/${row.name} 通过 Kubernetes TokenRequest 创建限时 Token？`,
      okText: '创建',
      onOk: async () => {
        try {
          const res = await request('/config/serviceaccounts/token', {
            method: 'POST',
            params: { cluster },
            body: { namespace: row.namespace, name: row.name, expirationSeconds: 3600 },
          })
          setTokenResult(res.data)
        } catch (err) {
          message.error(err.message || '创建 Token 失败')
          throw err
        }
      },
    })
  }

  const openRotate = (row) => {
    setRotateRow(row)
    rotateForm.resetFields()
    rotateForm.setFieldsValue({
      description: row.description || '',
      certs: row.kind === 'certificate' ? (row.certs || '') : '',
      username: row.kind === 'basicauth' ? (row.username || '') : '',
    })
  }

  const submitRotate = async () => {
    if (!rotateRow) return
    let values
    try { values = await rotateForm.validateFields() } catch { return }
    const payload = { cluster, kind: rotateRow.kind, description: values.description || '' }
    if (rotateRow.kind === 'certificate') {
      payload.certs = values.certs
      payload.key = values.key
    } else if (rotateRow.kind === 'registrycredential') {
      try {
        payload.registries = JSON.parse(values.registries || '{}')
      } catch {
        message.error('registries 必须是 JSON 对象')
        return
      }
    } else if (rotateRow.kind === 'basicauth') {
      payload.username = values.username
      payload.password = values.password
    } else if (rotateRow.kind === 'sshauth') {
      payload.privateKey = values.privateKey
    }
    setRotating(true)
    try {
      await request(`/config/project-resources/${rotateRow.kind}/${rotateRow.namespace}/${rotateRow.name}`, {
        method: 'PUT',
        params: { cluster },
        body: payload,
      })
      message.success('Project 凭据已轮换，Kubernetes Secret 已更新')
      setRotateRow(null)
      rotateForm.resetFields()
      await load()
    } catch (err) {
      message.error(err.message || '轮换凭据失败')
    } finally {
      setRotating(false)
    }
  }

  const columns = [
    { title: '类型', dataIndex: 'kind', render: (v) => <Tag bordered={false} color={v === 'serviceaccount' ? 'blue' : 'default'}>{v}</Tag> },
    { title: '名称', dataIndex: 'name', render: (v, r) => <div><div style={{ fontWeight: 600 }}>{v}</div><div className="muted" style={{ fontSize: 12 }}>{r.namespace}</div></div> },
    {
      title: '摘要', key: 'summary', render: (_, r) => {
        if (r.kind === 'certificate') return <span className="mono">{r.cn || '-'} · 到期 {r.expiresAt || '-'}</span>
        if (r.kind === 'registrycredential') return <span className="mono">{Object.keys(r.registries || {}).filter((k) => k !== '_description').join(', ') || '-'}</span>
        if (r.kind === 'basicauth') return <span className="mono">{r.username || '-'}</span>
        if (r.kind === 'sshauth') return <span className="mono">{r.fingerprint || '-'}</span>
        return <span className="muted">{r.description || '-'}</span>
      },
    },
    { title: '说明', dataIndex: 'description', render: (v, r) => <div style={{ display: 'flex', gap: 6, alignItems: 'center' }}>{r.immutable && <Tag color="orange" bordered={false}>不可变</Tag>}<span>{v || <span className="muted">-</span>}</span></div> },
    {
      title: '操作', key: 'op', width: 260,
      render: (_, r) => (
        <Space size={4}>
          {r.kind === 'serviceaccount' && <Button type="link" size="small" icon={<KeyOutlined />} onClick={() => createToken(r)}>创建 Token</Button>}
          {r.kind !== 'serviceaccount' && !r.immutable && <Button type="link" size="small" icon={<SyncOutlined />} onClick={() => openRotate(r)}>轮换</Button>}
          <Button type="link" size="small" danger onClick={() => remove(r)}>删除</Button>
        </Space>
      ),
    },
  ]

  return (
    <>
      <PageHead title="Project 凭据" desc="Rancher 风格 Project 资源：ServiceAccount、TLS Certificate、Registry Credential、BasicAuth 与 SSHAuth，原生映射到 Kubernetes ServiceAccount 或标准 Secret 类型。" />
      <Panel
        title="Project 凭据资源"
        icon={<SafetyCertificateOutlined />}
        extra={(
          <Space>
            <Button icon={<ReloadOutlined />} onClick={load}>刷新</Button>
            <Button type="primary" icon={<PlusOutlined />} onClick={() => { form.resetFields(); form.setFieldsValue({ kind: 'serviceaccount', namespace: 'default' }); setOpen(true) }}>创建凭据</Button>
          </Space>
        )}
      >
        <div className="toolbar" style={{ marginBottom: 12 }}>
          <Input value={namespace} onChange={(e) => setNamespace(e.target.value)} placeholder="Namespace（留空全部）" style={{ width: 240 }} />
          <Select allowClear value={kind || undefined} onChange={(v) => setKind(v || '')} options={KINDS} placeholder="全部类型" style={{ width: 220 }} />
        </div>
        <Table rowKey={(r) => `${r.kind}/${r.namespace}/${r.name}`} columns={columns} dataSource={rows} loading={loading} size="middle" scroll={{ x: 'max-content' }} />
      </Panel>

      <Modal title="创建 Project 凭据" open={open} onCancel={() => setOpen(false)} onOk={submit} confirmLoading={saving} okText="创建" cancelText="取消" width={620} destroyOnClose>
        <Form form={form} layout="vertical" initialValues={{ kind: 'serviceaccount', namespace: 'default' }} style={{ marginTop: 12 }}>
          <Form.Item label="类型" name="kind" rules={[{ required: true }]}><Select options={KINDS} /></Form.Item>
          <Form.Item label="名称" name="name" rules={[{ required: true }]}><Input /></Form.Item>
          <Form.Item label="Namespace" name="namespace" rules={[{ required: true }]}><Input /></Form.Item>
          <Form.Item label="说明" name="description"><Input /></Form.Item>
          {selectedKind === 'certificate' && (
            <>
              <Form.Item label="证书 PEM（certs）" name="certs" rules={[{ required: true }]}><Input.TextArea rows={5} className="mono" /></Form.Item>
              <Form.Item label="私钥 PEM（只写）" name="key" rules={[{ required: true }]}><Input.TextArea rows={5} className="mono" /></Form.Item>
            </>
          )}
          {selectedKind === 'registrycredential' && (
            <Form.Item label="registries JSON" name="registries" rules={[{ required: true }]} extra='例如 {"registry.example.com":{"username":"u","password":"p","email":"a@example.com"}}'>
              <Input.TextArea rows={6} className="mono" />
            </Form.Item>
          )}
          {selectedKind === 'basicauth' && (
            <>
              <Form.Item label="用户名" name="username" rules={[{ required: true }]}><Input /></Form.Item>
              <Form.Item label="密码（只写）" name="password" rules={[{ required: true }]}><Input.Password /></Form.Item>
            </>
          )}
          {selectedKind === 'sshauth' && <Form.Item label="SSH 私钥（只写）" name="privateKey" rules={[{ required: true }]}><Input.TextArea rows={6} className="mono" /></Form.Item>}
        </Form>
      </Modal>

      <Modal title="ServiceAccount Token（仅显示一次）" open={Boolean(tokenResult)} onCancel={() => setTokenResult(null)} footer={<Button onClick={() => setTokenResult(null)}>关闭</Button>} width={760}>
        {tokenResult && (
          <>
            <div className="muted" style={{ marginBottom: 8 }}>到期时间：{tokenResult.expiresAt}</div>
            <Input.TextArea rows={5} className="mono" value={tokenResult.token} readOnly />
            <div className="muted" style={{ margin: '10px 0 6px' }}>CA 证书（base64）</div>
            <Input.TextArea rows={4} className="mono" value={tokenResult.caCrt} readOnly />
          </>
        )}
      </Modal>
      <Modal
        title={`轮换 Project 凭据 · ${rotateRow?.kind || ''} ${rotateRow?.namespace || ''}/${rotateRow?.name || ''}`}
        open={Boolean(rotateRow)}
        onCancel={() => setRotateRow(null)}
        onOk={submitRotate}
        confirmLoading={rotating}
        okText="轮换"
        cancelText="取消"
        width={640}
        destroyOnClose
      >
        <div className="muted" style={{ margin: '8px 0 12px', fontSize: 12 }}>
          轮换会直接更新 Kubernetes 中的 Secret 数据；immutable Secret 不能轮换。列表不会回显旧私钥、密码或 Token。
        </div>
        <Form form={rotateForm} layout="vertical">
          <Form.Item label="说明" name="description"><Input /></Form.Item>
          {rotateRow?.kind === 'certificate' && (
            <>
              <Form.Item label="证书 PEM（certs）" name="certs" rules={[{ required: true, message: '请输入证书 PEM' }]}><Input.TextArea rows={5} className="mono" /></Form.Item>
              <Form.Item label="新私钥 PEM（只写）" name="key" rules={[{ required: true, message: '请输入新私钥 PEM' }]}><Input.TextArea rows={5} className="mono" /></Form.Item>
            </>
          )}
          {rotateRow?.kind === 'registrycredential' && (
            <Form.Item label="完整 registries JSON（包含新密码）" name="registries" rules={[{ required: true, message: '请输入新的 registries' }]} extra='例如 {"registry.example.com":{"username":"u","password":"new-password","email":"a@example.com"}}'>
              <Input.TextArea rows={7} className="mono" />
            </Form.Item>
          )}
          {rotateRow?.kind === 'basicauth' && (
            <>
              <Form.Item label="用户名" name="username" rules={[{ required: true, message: '请输入用户名' }]}><Input /></Form.Item>
              <Form.Item label="新密码（只写）" name="password" rules={[{ required: true, message: '请输入新密码' }]}><Input.Password /></Form.Item>
            </>
          )}
          {rotateRow?.kind === 'sshauth' && (
            <Form.Item label="新 SSH 私钥（只写）" name="privateKey" rules={[{ required: true, message: '请输入新 SSH 私钥' }]}><Input.TextArea rows={7} className="mono" /></Form.Item>
          )}
        </Form>
      </Modal>
    </>
  )
}
