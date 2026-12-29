import { useEffect, useState } from 'react'
import { Alert, Button, Form, Input, Modal, Select, Space, Switch, Table, Tabs, Tag, message } from 'antd'
import { PlusOutlined, ReloadOutlined, CloudServerOutlined, ApiOutlined } from '@ant-design/icons'
import { PageHead, Panel, StatusTag } from '../components/ui.jsx'
import { request } from '../api/client'

const PROVIDER_LABELS = { aks: 'Azure AKS', eks: 'Amazon EKS', gke: 'Google GKE' }
const CREDENTIAL_PROVIDERS = [
  { label: 'Microsoft Azure（azure）', value: 'azure' },
  { label: 'Amazon EC2（amazonec2）', value: 'amazonec2' },
  { label: 'Google Compute Engine（gce）', value: 'gce' },
]
const CONFIG_TEMPLATES = {
  aks: JSON.stringify({
    resourceGroup: 'my-rg',
    resourceLocation: 'eastus',
    name: 'my-aks',
    dnsPrefix: 'my-aks',
    kubernetesVersion: '1.29.5',
    nodePools: [{ name: 'system', count: 1, mode: 'System', vmSize: 'Standard_D2s_v5' }],
  }, null, 2),
  eks: JSON.stringify({
    name: 'my-eks',
    region: 'us-east-1',
    kubernetesVersion: '1.29',
    serviceRole: 'arn:aws:iam::123456789012:role/eks-cluster',
    subnets: ['subnet-1', 'subnet-2'],
    nodeGroups: [{ name: 'ng-1', instanceType: 't3.medium', desiredSize: 1, minSize: 1, maxSize: 1 }],
  }, null, 2),
  gke: JSON.stringify({
    name: 'my-gke',
    projectName: 'my-project',
    region: 'us-central1',
    masterVersion: '1.29.5-gke.1000',
    nodePools: [{ name: 'default-pool', initialNodeCount: 1, config: { machineType: 'e2-medium' } }],
  }, null, 2),
}
const CREDENTIAL_TEMPLATES = {
  azure: JSON.stringify({ clientId: '', clientSecret: '', subscriptionId: '', tenantId: '' }, null, 2),
  amazonec2: JSON.stringify({ accessKey: '', secretKey: '', region: 'us-east-1' }, null, 2),
  gce: JSON.stringify({ serviceAccount: '{"client_email":"","private_key":"","token_uri":"https://oauth2.googleapis.com/token"}' }, null, 2),
}

function parseJSONObject(raw, label) {
  try {
    const parsed = JSON.parse(raw)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) throw new Error('必须是 JSON 对象')
    return parsed
  } catch (err) {
    throw new Error(`${label} 不是有效 JSON 对象: ${err.message}`)
  }
}

function conditionSummary(row) {
  const conditions = row?.status?.conditions || []
  const ready = conditions.find((item) => item.type === 'Ready')
  if (!ready) return '-'
  return `${ready.status === 'True' ? 'Ready' : 'NotReady'} · ${ready.reason || ''}`
}

export function HostedClusters() {
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)
  const [credentials, setCredentials] = useState([])
  const [drivers, setDrivers] = useState([])
  const [createOpen, setCreateOpen] = useState(false)
  const [editRow, setEditRow] = useState(null)
  const [submitting, setSubmitting] = useState(false)
  const [createForm] = Form.useForm()
  const [editForm] = Form.useForm()

  const load = async () => {
    setLoading(true)
    try {
      const [clusterRes, credRes, driverRes] = await Promise.all([
        request('/provisioning/clusters', { params: { pageSize: 200 } }),
        request('/provisioning/cloud-credentials', { params: { pageSize: 200 } }),
        request('/provisioning/kontainer-drivers', { params: { active: true, pageSize: 200 } }),
      ])
      setRows((clusterRes.data || []).filter((item) => item.hosted))
      setCredentials(credRes.data || [])
      setDrivers(driverRes.data || [])
    } catch (err) {
      message.error(err.message || '加载托管集群失败')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => { load() }, [])

  const openCreate = () => {
    createForm.resetFields()
    createForm.setFieldsValue({ provider: 'aks', import: false, configJson: CONFIG_TEMPLATES.aks })
    setCreateOpen(true)
  }

  const submitCreate = async () => {
    let values
    try { values = await createForm.validateFields() } catch { return }
    setSubmitting(true)
    try {
      const cfg = parseJSONObject(values.configJson, `${values.provider}Config`)
      const payload = {
        name: values.name,
        description: values.description || '',
        cloudCredentialName: values.cloudCredentialName,
        import: Boolean(values.import),
      }
      if (values.fleetWorkspaceName) payload.fleetWorkspaceName = values.fleetWorkspaceName
      payload[`${values.provider}Config`] = cfg
      await request('/provisioning/clusters', { method: 'POST', body: payload })
      message.success(values.import ? '托管集群导入请求已受理，等待控制器同步云端' : '托管集群创建请求已受理，等待控制器调用云 API')
      setCreateOpen(false)
      load()
    } catch (err) {
      message.error(err.message || '创建失败')
    } finally {
      setSubmitting(false)
    }
  }

  const openEdit = (row) => {
    const pools = (row.spec?.nodePools || []).map((pool) => ({
      name: pool.name, count: pool.count, min: pool.min, max: pool.max, autoScaling: Boolean(pool.autoScaling),
    }))
    editForm.setFieldsValue({
      kubernetesVersion: row.spec?.kubernetesVersion || '',
      nodePoolsJson: JSON.stringify(pools, null, 2),
    })
    setEditRow(row)
  }

  const submitEdit = async () => {
    let values
    try { values = await editForm.validateFields() } catch { return }
    setSubmitting(true)
    try {
      const pools = parseJSONObject(values.nodePoolsJson, 'nodePools')
      if (!Array.isArray(pools)) throw new Error('nodePools 必须是数组')
      await request(`/provisioning/clusters/${editRow._id}`, {
        method: 'PUT',
        body: { kubernetesVersion: values.kubernetesVersion, nodePools: pools },
      })
      message.success('更新请求已受理，等待控制器下发云端')
      setEditRow(null)
      load()
    } catch (err) {
      message.error(err.message || '更新失败')
    } finally {
      setSubmitting(false)
    }
  }

  const refresh = async (row) => {
    try {
      await request(`/provisioning/clusters/${row._id}/refresh`, { method: 'POST', body: {} })
      message.success('已同步云端状态')
      load()
    } catch (err) {
      message.error(err.message || '刷新失败')
    }
  }

  const remove = async (row, deleteFromCloud) => {
    try {
      await request(`/provisioning/clusters/${row._id}`, { method: 'DELETE', body: { deleteFromCloud } })
      message.success(deleteFromCloud ? '删除请求已受理，等待控制器删除云端集群' : '已移出平台（保留云端集群）')
      load()
    } catch (err) {
      message.error(err.message || '删除失败')
    }
  }

  const columns = [
    {
      title: '集群', dataIndex: 'name',
      render: (value, row) => (
        <div>
          <div style={{ fontWeight: 600 }}>{value}</div>
          <div className="muted" style={{ fontSize: 12 }}>
            {PROVIDER_LABELS[row.provider] || row.provider} · {row.spec?.cloudCredentialName || '-'}
            {row.spec?.imported ? ' · 导入' : ''}
          </div>
        </div>
      ),
    },
    { title: '状态', dataIndex: 'status', render: (value) => <StatusTag value={value} /> },
    { title: '条件', key: 'conditions', render: (_, row) => <span className="muted" style={{ fontSize: 12 }}>{conditionSummary(row)}</span> },
    {
      title: '版本', key: 'version',
      render: (_, row) => <span className="mono">{row.status?.currentVersion || row.spec?.kubernetesVersion || '-'}</span>,
    },
    { title: '端点', key: 'endpoint', render: (_, row) => <span className="mono" style={{ fontSize: 12 }}>{row.status?.endpoint || '-'}</span> },
    { title: '节点', key: 'nodes', render: (_, row) => row.status?.nodeCount ?? 0 },
    { title: '云凭据', dataIndex: 'cloudCredentialName' },
    {
      title: '操作', key: 'op', fixed: 'right',
      render: (_, row) => (
        <Space size={4} wrap>
          <Button type="link" size="small" icon={<ReloadOutlined />} onClick={() => refresh(row)}>刷新</Button>
          <Button type="link" size="small" onClick={() => openEdit(row)}>更新</Button>
          <Button type="link" size="small" danger onClick={() => Modal.confirm({
            title: `删除托管集群 ${row.name}？`,
            content: '默认同时删除云端集群；控制器会写入删除意图并重试，失败时保留记录可再次删除。',
            okText: '删除云端集群', okButtonProps: { danger: true },
            onOk: () => remove(row, true),
          })}>删除</Button>
          <Button type="link" size="small" onClick={() => Modal.confirm({
            title: `移出平台 ${row.name}？`,
            content: '仅删除平台记录，不删除云端集群。',
            okText: '仅移出平台',
            onOk: () => remove(row, false),
          })}>仅移出</Button>
        </Space>
      ),
    },
  ]

  return (
    <>
      <Alert
        type="warning" showIcon style={{ marginBottom: 16 }}
        message="托管集群云 API 已实现、未真实验收"
        description="AKS/EKS/GKE 通过可配置的云 REST 适配器调用；本地验收使用模拟云 API。真实云凭据、云端集群创建/导入/刷新与 kubeconfig 可用性尚未在真实云环境验证。"
      />
      <Panel
        title="托管集群"
        extra={<Space><Button icon={<ReloadOutlined />} onClick={load}>刷新列表</Button><Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>创建/导入托管集群</Button></Space>}
      >
        <Table rowKey="_id" size="small" loading={loading} dataSource={rows} columns={columns} pagination={{ pageSize: 10 }} scroll={{ x: 1400 }} />
      </Panel>
      <Modal title="创建或导入托管集群" open={createOpen} onCancel={() => setCreateOpen(false)} onOk={submitCreate} confirmLoading={submitting} okText="提交" cancelText="取消" width={760} destroyOnClose>
        <Form form={createForm} layout="vertical" style={{ marginTop: 12 }}>
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr', gap: 12 }}>
            <Form.Item label="平台集群名称" name="name" rules={[{ required: true, message: '请输入集群名称' }]}><Input placeholder="p9-aks-demo" /></Form.Item>
            <Form.Item label="云驱动" name="provider" rules={[{ required: true, message: '请选择云驱动' }]}>
              <Select
                options={drivers.map((item) => ({ label: `${item.displayName || item.name}（${item.name}）`, value: item.name }))}
                onChange={(value) => createForm.setFieldsValue({ configJson: CONFIG_TEMPLATES[value] || '{}' })}
              />
            </Form.Item>
            <Form.Item label="云凭据" name="cloudCredentialName" rules={[{ required: true, message: '请选择云凭据' }]}>
              <Select options={credentials.map((item) => ({ label: `${item.name}（${item.providerType}）`, value: item.name }))} />
            </Form.Item>
            <Form.Item label="Fleet Workspace（可选）" name="fleetWorkspaceName"><Input placeholder="fleet-default" /></Form.Item>
            <Form.Item label="导入已有云集群" name="import" valuePropName="checked"><Switch /></Form.Item>
            <Form.Item label="描述" name="description"><Input /></Form.Item>
          </div>
          <Form.Item label="云集群配置 JSON（aksConfig / eksConfig / gkeConfig）" name="configJson" rules={[{ required: true, message: '请输入配置 JSON' }]}>
            <Input.TextArea rows={12} style={{ fontFamily: 'monospace', fontSize: 12 }} />
          </Form.Item>
        </Form>
      </Modal>
      <Modal title={`更新托管集群 ${editRow?.name || ''}`} open={Boolean(editRow)} onCancel={() => setEditRow(null)} onOk={submitEdit} confirmLoading={submitting} okText="提交更新" cancelText="取消" width={680} destroyOnClose>
        <Form form={editForm} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="目标 Kubernetes 版本" name="kubernetesVersion" rules={[{ required: true, message: '请输入版本' }]}><Input /></Form.Item>
          <Form.Item label="期望节点池（nodePools，[{name,count,min,max,autoScaling}]）" name="nodePoolsJson" rules={[{ required: true, message: '请输入节点池 JSON' }]}>
            <Input.TextArea rows={10} style={{ fontFamily: 'monospace', fontSize: 12 }} />
          </Form.Item>
        </Form>
      </Modal>
    </>
  )
}

export function KontainerDrivers() {
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)
  const [createOpen, setCreateOpen] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [form] = Form.useForm()

  const load = async () => {
    setLoading(true)
    try {
      const res = await request('/provisioning/kontainer-drivers', { params: { pageSize: 200 } })
      setRows(res.data || [])
    } catch (err) {
      message.error(err.message || '加载驱动失败')
    } finally {
      setLoading(false)
    }
  }
  useEffect(() => { load() }, [])

  const action = async (row, name) => {
    try {
      if (name === 'delete') {
        await request(`/provisioning/kontainer-drivers/${row._id}`, { method: 'DELETE' })
      } else {
        await request(`/provisioning/kontainer-drivers/${row._id}/${name}`, { method: 'POST', body: {} })
      }
      message.success('驱动操作完成')
      load()
    } catch (err) {
      message.error(err.message || '驱动操作失败')
    }
  }

  const submitCreate = async () => {
    let values
    try { values = await form.validateFields() } catch { return }
    setSubmitting(true)
    try {
      await request('/provisioning/kontainer-drivers', { method: 'POST', body: values })
      message.success('动态驱动已创建并尝试下载元数据')
      setCreateOpen(false)
      form.resetFields()
      load()
    } catch (err) {
      message.error(err.message || '创建驱动失败')
    } finally {
      setSubmitting(false)
    }
  }

  const columns = [
    {
      title: '驱动', dataIndex: 'name',
      render: (value, row) => (
        <div>
          <div style={{ fontWeight: 600 }}>{row.displayName || value}</div>
          <div className="muted" style={{ fontSize: 12 }}>{value}{row.builtin ? ' · 内置' : ' · 动态'}</div>
        </div>
      ),
    },
    { title: '启用', dataIndex: 'active', render: (value) => <Tag color={value ? 'green' : 'default'}>{value ? '启用' : '停用'}</Tag> },
    { title: '来源', dataIndex: 'url', render: (value, row) => <span className="mono" style={{ fontSize: 12 }}>{value || (row.builtin ? '内置' : '-')}</span> },
    { title: '字段数', key: 'fields', render: (_, row) => (row.schema || []).length },
    { title: '最近刷新', dataIndex: 'refreshedAt', render: (value) => <span className="muted" style={{ fontSize: 12 }}>{value || '-'}</span> },
    { title: '最近错误', dataIndex: 'lastError', render: (value) => <span style={{ color: value ? '#d9534f' : undefined, fontSize: 12 }}>{value || '-'}</span> },
    {
      title: '操作', key: 'op', fixed: 'right',
      render: (_, row) => (
        <Space size={4} wrap>
          <Button type="link" size="small" onClick={() => action(row, row.active ? 'deactivate' : 'activate')}>{row.active ? '停用' : '启用'}</Button>
          <Button type="link" size="small" onClick={() => action(row, 'refresh')}>刷新</Button>
          {!row.builtin && <Button type="link" size="small" danger onClick={() => action(row, 'delete')}>删除</Button>}
        </Space>
      ),
    },
  ]

  return (
    <>
      <Alert
        type="warning" showIcon style={{ marginBottom: 16 }}
        message="Kontainer 驱动管理已实现、未真实验收"
        description="内置 aks/eks/gke 可启停不可删除；动态驱动刷新会下载元数据并校验校验和。停用的驱动不会出现在托管集群创建表单中。"
      />
      <Panel
        title="Kontainer 驱动"
        extra={<Space><Button icon={<ReloadOutlined />} onClick={load}>刷新列表</Button><Button type="primary" icon={<PlusOutlined />} onClick={() => setCreateOpen(true)}>新增动态驱动</Button></Space>}
      >
        <Table rowKey="_id" size="small" loading={loading} dataSource={rows} columns={columns} pagination={false} scroll={{ x: 1100 }} />
      </Panel>
      <Modal title="新增动态 Kontainer 驱动" open={createOpen} onCancel={() => setCreateOpen(false)} onOk={submitCreate} confirmLoading={submitting} okText="创建" cancelText="取消" destroyOnClose>
        <Form form={form} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="驱动名称" name="name" rules={[{ required: true, message: '请输入驱动名称' }]}><Input placeholder="my-hosted-driver" /></Form.Item>
          <Form.Item label="显示名称" name="displayName"><Input /></Form.Item>
          <Form.Item label="元数据 URL" name="url" rules={[{ required: true, message: '请输入 URL' }]}><Input placeholder="https://example.com/driver.json" /></Form.Item>
          <Form.Item label="SHA-256 校验和（可选）" name="checksum"><Input placeholder="sha256:..." /></Form.Item>
        </Form>
      </Modal>
    </>
  )
}

export function CloudCredentials() {
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)
  const [createOpen, setCreateOpen] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [form] = Form.useForm()

  const load = async () => {
    setLoading(true)
    try {
      const res = await request('/provisioning/cloud-credentials', { params: { pageSize: 200 } })
      setRows(res.data || [])
    } catch (err) {
      message.error(err.message || '加载云凭据失败')
    } finally {
      setLoading(false)
    }
  }
  useEffect(() => { load() }, [])

  const submit = async () => {
    let values
    try { values = await form.validateFields() } catch { return }
    setSubmitting(true)
    try {
      const data = parseJSONObject(values.dataJson, '凭据数据')
      await request('/provisioning/cloud-credentials', {
        method: 'POST',
        body: { name: values.name, description: values.description || '', providerType: values.providerType, data },
      })
      message.success('云凭据已创建（响应脱敏）')
      setCreateOpen(false)
      form.resetFields()
      load()
    } catch (err) {
      message.error(err.message || '创建云凭据失败')
    } finally {
      setSubmitting(false)
    }
  }

  const remove = async (row) => {
    try {
      await request(`/provisioning/cloud-credentials/${row._id}`, { method: 'DELETE' })
      message.success('云凭据已删除')
      load()
    } catch (err) {
      message.error(err.message || '删除失败')
    }
  }

  const columns = [
    { title: '名称', dataIndex: 'name', render: (value) => <b>{value}</b> },
    { title: '类型', dataIndex: 'providerType', render: (value) => <Tag>{value}</Tag> },
    { title: '说明', dataIndex: 'description' },
    { title: '字段', dataIndex: 'dataKeys', render: (value) => <span className="mono" style={{ fontSize: 12 }}>{(value || []).join(', ')}</span> },
    {
      title: '操作', key: 'op', fixed: 'right',
      render: (_, row) => <Button type="link" size="small" danger onClick={() => Modal.confirm({ title: `删除云凭据 ${row.name}？`, onOk: () => remove(row) })}>删除</Button>,
    },
  ]

  return (
    <>
      <Alert type="info" showIcon style={{ marginBottom: 16 }} message="云凭据仅创建者与管理员可见，响应中的字段值始终脱敏" />
      <Panel
        title="云凭据"
        extra={<Space><Button icon={<ReloadOutlined />} onClick={load}>刷新列表</Button><Button type="primary" icon={<PlusOutlined />} onClick={() => { form.resetFields(); form.setFieldsValue({ providerType: 'azure', dataJson: CREDENTIAL_TEMPLATES.azure }); setCreateOpen(true) }}>创建云凭据</Button></Space>}
      >
        <Table rowKey="_id" size="small" loading={loading} dataSource={rows} columns={columns} pagination={{ pageSize: 10 }} />
      </Panel>
      <Modal title="创建云凭据" open={createOpen} onCancel={() => setCreateOpen(false)} onOk={submit} confirmLoading={submitting} okText="创建" cancelText="取消" width={680} destroyOnClose>
        <Form form={form} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="凭据名称" name="name" rules={[{ required: true, message: '请输入凭据名称' }]}><Input placeholder="p9-azure-cred" /></Form.Item>
          <Form.Item label="凭据类型" name="providerType" rules={[{ required: true }]}>
            <Select options={CREDENTIAL_PROVIDERS} onChange={(value) => form.setFieldsValue({ dataJson: CREDENTIAL_TEMPLATES[value] || '{}' })} />
          </Form.Item>
          <Form.Item label="说明" name="description"><Input /></Form.Item>
          <Form.Item label="凭据数据 JSON（提交后 AES-256-GCM 加密，响应脱敏）" name="dataJson" rules={[{ required: true }]}>
            <Input.TextArea rows={10} style={{ fontFamily: 'monospace', fontSize: 12 }} />
          </Form.Item>
        </Form>
      </Modal>
    </>
  )
}

export default function Provisioning({ initialTab = 'clusters' }) {
  return (
    <>
      <PageHead
        title="集群供给（RKE2/K3s 与托管集群）"
        desc="托管集群与 Kontainer 驱动（P9）；云 API 已实现、未真实验收。自定义 RKE2/K3s 供给 API 已提供，前端页面待补齐。"
        extra={<Tag icon={<CloudServerOutlined />}>P9 托管集群</Tag>}
      />
      <Tabs
        defaultActiveKey={initialTab}
        items={[
          { key: 'clusters', label: <span><CloudServerOutlined /> 托管集群</span>, children: <HostedClusters /> },
          { key: 'drivers', label: <span><ApiOutlined /> Kontainer 驱动</span>, children: <KontainerDrivers /> },
          { key: 'credentials', label: '云凭据', children: <CloudCredentials /> },
        ]}
      />
    </>
  )
}
