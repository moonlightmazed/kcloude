import { useEffect, useState } from 'react'
import { Alert, Button, Form, Input, Modal, Select, Space, Switch, Table, Tabs, Tag, message } from 'antd'
import { PlusOutlined, ReloadOutlined, CloudServerOutlined, ApiOutlined, LaptopOutlined, FileTextOutlined, DatabaseOutlined, SafetyCertificateOutlined, HddOutlined, CodeOutlined, SettingOutlined } from '@ant-design/icons'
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

function statusText(value) {
  if (typeof value === 'string') return value
  return value?.phase || value?.status || '-'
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
      const pools = parseJSONArray(values.nodePoolsJson, 'nodePools')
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
    { title: '状态', dataIndex: 'status', render: (value) => <StatusTag value={statusText(value)} /> },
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

function parseJSONArray(raw, label) {
  try {
    const parsed = JSON.parse(raw)
    if (!Array.isArray(parsed)) throw new Error('必须是 JSON 数组')
    return parsed
  } catch (err) {
    throw new Error(`${label} 不是有效 JSON 数组: ${err.message}`)
  }
}

function stringifyJSON(value, fallback = '{}') {
  try {
    return JSON.stringify(value && typeof value === 'object' ? value : JSON.parse(fallback), null, 2)
  } catch {
    return fallback
  }
}

function ProvisionedClusters() {
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)
  const [drivers, setDrivers] = useState([])
  const [versions, setVersions] = useState({ k3s: [], rke2: [] })
  const [createOpen, setCreateOpen] = useState(false)
  const [editRow, setEditRow] = useState(null)
  const [registration, setRegistration] = useState(null)
  const [registrationRow, setRegistrationRow] = useState(null)
  const [submitting, setSubmitting] = useState(false)
  const [createForm] = Form.useForm()
  const [editForm] = Form.useForm()

  const load = async () => {
    setLoading(true)
    try {
      const [clusterRes, driverRes] = await Promise.all([
        request('/provisioning/clusters', { params: { pageSize: 200 } }),
        request('/provisioning/node-drivers', { params: { pageSize: 200 } }),
      ])
      setRows((clusterRes.data || []).filter((item) => !item.hosted))
      setDrivers(driverRes.data || [])
    } catch (err) {
      message.error(err.message || '加载供给集群失败')
    } finally {
      setLoading(false)
    }
  }

  const loadVersions = async (distro) => {
    try {
      const res = await request('/provisioning/kdm/versions', { params: { distro } })
      const list = res.data?.versions || []
      setVersions((prev) => ({ ...prev, [distro]: list }))
      return list
    } catch (err) {
      message.error(err.message || `加载 ${distro} 版本失败`)
      return []
    }
  }

  useEffect(() => {
    load()
    loadVersions('k3s')
    loadVersions('rke2')
  }, [])

  const versionOptions = (distro) => (versions[distro] || []).map((item) => ({ label: item.version || item.name, value: item.version || item.name }))

  const openCreate = () => {
    createForm.resetFields()
    createForm.setFieldsValue({
      distro: 'k3s', kubernetesVersion: versions.k3s?.[0]?.version || versions.k3s?.[0]?.name || '',
      enableNetworkPolicy: true, rkeConfigJson: '{\n  "machineGlobalConfig": {},\n  "machinePools": []\n}',
    })
    setCreateOpen(true)
  }

  const submitCreate = async () => {
    let values
    try { values = await createForm.validateFields() } catch { return }
    setSubmitting(true)
    try {
      const rkeConfig = parseJSONObject(values.rkeConfigJson || '{}', 'rkeConfig')
      const payload = {
        name: values.name,
        description: values.description || '',
        kubernetesVersion: values.kubernetesVersion,
        enableNetworkPolicy: Boolean(values.enableNetworkPolicy),
        rkeConfig,
      }
      if (values.fleetWorkspaceName) payload.fleetWorkspaceName = values.fleetWorkspaceName
      const res = await request('/provisioning/clusters', { method: 'POST', body: payload })
      message.success('供给集群已创建；自定义集群请按注册命令引导节点加入')
      setCreateOpen(false)
      load()
      if (res.data?.registration) {
        setRegistration(res.data.registration)
        setRegistrationRow(res.data)
      }
    } catch (err) {
      message.error(err.message || '创建供给集群失败')
    } finally {
      setSubmitting(false)
    }
  }

  const openEdit = (row) => {
    const distro = row.spec?.distro || (String(row.spec?.kubernetesVersion || '').includes('rke2') ? 'rke2' : 'k3s')
    editForm.setFieldsValue({
      kubernetesVersion: row.spec?.kubernetesVersion || '',
      enableNetworkPolicy: row.spec?.enableNetworkPolicy !== false,
      rkeConfigJson: stringifyJSON(row.spec?.rkeConfig, '{}'),
      description: row.spec?.description || '',
    })
    setEditRow(row)
    loadVersions(distro)
  }

  const submitEdit = async () => {
    let values
    try { values = await editForm.validateFields() } catch { return }
    setSubmitting(true)
    try {
      const rkeConfig = parseJSONObject(values.rkeConfigJson || '{}', 'rkeConfig')
      await request(`/provisioning/clusters/${editRow._id}`, {
        method: 'PUT',
        body: {
          kubernetesVersion: values.kubernetesVersion,
          enableNetworkPolicy: Boolean(values.enableNetworkPolicy),
          rkeConfig,
          description: values.description || '',
        },
      })
      message.success('更新请求已受理，控制器将同步节点 Plan')
      setEditRow(null)
      load()
    } catch (err) {
      message.error(err.message || '更新供给集群失败')
    } finally {
      setSubmitting(false)
    }
  }

  const action = async (row, name) => {
    try {
      if (name === 'delete') {
        await request(`/provisioning/clusters/${row._id}`, { method: 'DELETE' })
        message.success('供给集群已删除')
      } else {
        await request(`/provisioning/clusters/${row._id}/${name}`, { method: 'POST', body: {} })
        message.success(name === 'pause' ? '集群已暂停协调' : name === 'resume' ? '集群已恢复协调' : '已触发同步')
      }
      load()
    } catch (err) {
      message.error(err.message || '操作失败')
    }
  }

  const openRegistration = async (row) => {
    try {
      const res = await request(`/provisioning/clusters/${row._id}/registration`)
      setRegistration(res.data || null)
      setRegistrationRow(row)
    } catch (err) {
      message.error(err.message || '读取注册命令失败')
    }
  }

  const resetRegistration = async () => {
    if (!registrationRow) return
    try {
      const res = await request(`/provisioning/clusters/${registrationRow._id}/registration/reset`, { method: 'POST', body: {} })
      setRegistration(res.data || null)
      message.success('注册 Token 已重置，旧 Token 立即失效')
    } catch (err) {
      message.error(err.message || '重置注册失败')
    }
  }

  const columns = [
    {
      title: '集群', dataIndex: 'name',
      render: (value, row) => (
        <div>
          <div style={{ fontWeight: 600 }}>{value}</div>
          <div className="muted" style={{ fontSize: 12 }}>{row.distro || '-'} · {row.description || '无描述'}</div>
        </div>
      ),
    },
    { title: '状态', dataIndex: 'status', render: (value) => <StatusTag value={statusText(value)} /> },
    { title: '条件', key: 'conditions', render: (_, row) => <span className="muted" style={{ fontSize: 12 }}>{conditionSummary({ status: { conditions: row.status?.conditions } })}</span> },
    { title: '版本', key: 'version', render: (_, row) => <span className="mono">{row.spec?.kubernetesVersion || row.status?.kubernetesVersion || '-'}</span> },
    { title: '节点', key: 'nodes', render: (_, row) => `${row.status?.readyNodes ?? 0}/${row.status?.nodes ?? 0}` },
    {
      title: '网络隔离', key: 'np',
      render: (_, row) => <Tag color={row.spec?.enableNetworkPolicy !== false ? 'green' : 'default'}>{row.spec?.enableNetworkPolicy !== false ? '开启' : '关闭'}</Tag>,
    },
    { title: '创建者', dataIndex: 'creator', render: (value) => <span className="muted">{value || '-'}</span> },
    {
      title: '操作', key: 'op', fixed: 'right',
      render: (_, row) => (
        <Space size={4} wrap>
          <Button type="link" size="small" icon={<CodeOutlined />} onClick={() => openRegistration(row)}>注册命令</Button>
          <Button type="link" size="small" onClick={() => openEdit(row)}>编辑</Button>
          {row.spec?.paused ? (
            <Button type="link" size="small" onClick={() => action(row, 'resume')}>恢复</Button>
          ) : (
            <Button type="link" size="small" onClick={() => action(row, 'pause')}>暂停</Button>
          )}
          <Button type="link" size="small" icon={<ReloadOutlined />} onClick={() => action(row, 'sync')}>同步</Button>
          <Button type="link" size="small" danger onClick={() => Modal.confirm({
            title: `删除供给集群 ${row.name}？`,
            content: '将删除节点 Plan、机器记录、注册 Token 与平台集群记录；下游节点清理失败会记录警告。',
            okText: '删除', okButtonProps: { danger: true },
            onOk: () => action(row, 'delete'),
          })}>删除</Button>
        </Space>
      ),
    },
  ]

  return (
    <>
      <Alert
        type="info" showIcon style={{ marginBottom: 16 }}
        message="RKE2/K3s 供给集群（P8）"
        description="支持 Custom 集群创建、注册命令、节点 Plan、升级/暂停/同步、etcd 快照与轮换、删除。真实节点引导、云机器池与真实快照执行仍未真实验收。"
      />
      <Panel
        title="供给集群"
        extra={<Space><Button icon={<ReloadOutlined />} onClick={load}>刷新列表</Button><Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>创建供给集群</Button></Space>}
      >
        <Table rowKey="_id" size="small" loading={loading} dataSource={rows} columns={columns} pagination={{ pageSize: 10 }} scroll={{ x: 1500 }} />
      </Panel>
      <Modal title="创建供给集群（RKE2 / K3s）" open={createOpen} onCancel={() => setCreateOpen(false)} onOk={submitCreate} confirmLoading={submitting} okText="创建" cancelText="取消" width={760} destroyOnClose forceRender>
        <Form form={createForm} layout="vertical" style={{ marginTop: 12 }}>
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 12 }}>
            <Form.Item label="集群名称" name="name" rules={[{ required: true, message: '请输入集群名称' }]}><Input placeholder="p8-custom-demo" /></Form.Item>
            <Form.Item label="发行版" name="distro" rules={[{ required: true }]}>
              <Select options={[{ label: 'K3s', value: 'k3s' }, { label: 'RKE2', value: 'rke2' }]} onChange={async (value) => {
                const list = await loadVersions(value)
                createForm.setFieldsValue({ kubernetesVersion: list?.[0]?.version || list?.[0]?.name || '' })
              }} />
            </Form.Item>
            <Form.Item label="Kubernetes 版本（KDM）" name="kubernetesVersion" rules={[{ required: true, message: '请选择版本' }]}>
              <Select showSearch options={versionOptions(createForm.getFieldValue('distro') || 'k3s')} />
            </Form.Item>
            <Form.Item label="Fleet Workspace（可选）" name="fleetWorkspaceName"><Input placeholder="fleet-default" /></Form.Item>
            <Form.Item label="启用集群级网络隔离（enableNetworkPolicy）" name="enableNetworkPolicy" valuePropName="checked"><Switch /></Form.Item>
            <Form.Item label="描述" name="description"><Input /></Form.Item>
          </div>
          <Form.Item label="rkeConfig JSON（可选：machinePools / machineGlobalConfig / upgradeStrategy / registries / etcd）" name="rkeConfigJson" rules={[{ required: true, message: '请输入 rkeConfig JSON' }]}>
            <Input.TextArea rows={10} style={{ fontFamily: 'monospace', fontSize: 12 }} />
          </Form.Item>
        </Form>
      </Modal>
      <Modal title={`编辑供给集群 ${editRow?.name || ''}`} open={Boolean(editRow)} onCancel={() => setEditRow(null)} onOk={submitEdit} confirmLoading={submitting} okText="提交更新" cancelText="取消" width={720} destroyOnClose forceRender>
        <Form form={editForm} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="目标 Kubernetes 版本" name="kubernetesVersion" rules={[{ required: true }]}><Input /></Form.Item>
          <Form.Item label="启用集群级网络隔离（enableNetworkPolicy）" name="enableNetworkPolicy" valuePropName="checked"><Switch /></Form.Item>
          <Form.Item label="描述" name="description"><Input /></Form.Item>
          <Form.Item label="rkeConfig JSON" name="rkeConfigJson" rules={[{ required: true }]}>
            <Input.TextArea rows={12} style={{ fontFamily: 'monospace', fontSize: 12 }} />
          </Form.Item>
        </Form>
      </Modal>
      <Modal title={`节点注册命令 · ${registrationRow?.name || ''}`} open={Boolean(registration)} onCancel={() => { setRegistration(null); setRegistrationRow(null) }} footer={[
        <Button key="reset" danger onClick={resetRegistration}>重置注册 Token</Button>,
        <Button key="close" type="primary" onClick={() => { setRegistration(null); setRegistrationRow(null) }}>关闭</Button>,
      ]} width={820} destroyOnClose>
        {registration && (
          <div style={{ display: 'grid', gap: 12 }}>
            <Alert type="warning" showIcon message="Token 仅在本次展示；请妥善保存，重置后旧 Token 立即失效" />
            {[
              ['Server 节点', registration.nodeCommand],
              ['Worker 节点', registration.workerCommand],
              ['Windows 节点', registration.windowsNodeCommand],
              ['Server（insecure，仅测试）', registration.insecureCommand],
            ].map(([label, value]) => (
              <div key={label}>
                <div style={{ fontWeight: 600, marginBottom: 4 }}>{label}</div>
                <Input.TextArea readOnly value={value || ''} autoSize={{ minRows: 2, maxRows: 4 }} style={{ fontFamily: 'monospace', fontSize: 12 }} />
              </div>
            ))}
            <div>
              <div style={{ fontWeight: 600, marginBottom: 4 }}>Agent Manifest</div>
              <Input.TextArea readOnly value={registration.manifest || ''} autoSize={{ minRows: 4, maxRows: 8 }} style={{ fontFamily: 'monospace', fontSize: 12 }} />
            </div>
          </div>
        )}
      </Modal>
    </>
  )
}

function MachineConfigs() {
  const [provider, setProvider] = useState('amazonec2')
  const [providers, setProviders] = useState([])
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)
  const [createOpen, setCreateOpen] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [form] = Form.useForm()

  const loadProviders = async () => {
    try {
      const res = await request('/provisioning/node-drivers', { params: { pageSize: 200 } })
      const list = res.data || []
      setProviders(list)
      if (list.length && !list.some((item) => item.name === provider)) setProvider(list[0].name)
    } catch { /* fallback */ }
  }

  const load = async (targetProvider = provider) => {
    setLoading(true)
    try {
      const res = await request(`/provisioning/machine-configs/${targetProvider}`, { params: { pageSize: 200 } })
      setRows(res.data || [])
    } catch (err) {
      setRows([])
      message.error(err.message || '加载机器配置失败')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => { loadProviders() }, [])
  useEffect(() => { load(provider) }, [provider])

  const submitCreate = async () => {
    let values
    try { values = await form.validateFields() } catch { return }
    setSubmitting(true)
    try {
      const fields = parseJSONObject(values.fieldsJson || '{}', 'fields')
      await request(`/provisioning/machine-configs/${provider}`, {
        method: 'POST', body: { name: values.name, description: values.description || '', fields },
      })
      message.success('机器配置已创建')
      setCreateOpen(false)
      load(provider)
    } catch (err) {
      message.error(err.message || '创建机器配置失败')
    } finally {
      setSubmitting(false)
    }
  }

  const remove = async (row) => {
    try {
      await request(`/provisioning/machine-configs/${provider}/${row._id}`, { method: 'DELETE' })
      message.success('机器配置已删除')
      load(provider)
    } catch (err) {
      message.error(err.message || '删除机器配置失败')
    }
  }

  const columns = [
    { title: '名称', dataIndex: 'name', render: (value) => <b>{value}</b> },
    { title: 'Provider', dataIndex: 'provider', render: (value) => <Tag>{value}</Tag> },
    { title: '说明', dataIndex: 'description' },
    { title: '字段', dataIndex: 'fields', render: (value) => <span className="mono" style={{ fontSize: 12 }}>{Object.keys(value || {}).join(', ') || '-'}</span> },
    { title: '创建者', dataIndex: 'creator' },
    { title: '操作', key: 'op', render: (_, row) => <Button type="link" size="small" danger onClick={() => Modal.confirm({ title: `删除机器配置 ${row.name}？`, onOk: () => remove(row) })}>删除</Button> },
  ]

  return (
    <>
      <Alert type="warning" showIcon style={{ marginBottom: 16 }} message="机器配置（P8）已实现、未真实验收" description="字段按驱动 schema 校验；仅创建者与管理员可见；被机器池引用时删除返回 409。" />
      <Panel
        title="机器配置"
        extra={<Space>
          <Select style={{ width: 220 }} value={provider} onChange={setProvider} options={(providers.length ? providers : [{ name: 'amazonec2' }, { name: 'azure' }, { name: 'google' }, { name: 'custom' }, { name: 'rke2' }, { name: 'k3s' }]).map((item) => ({ label: `${item.displayName || item.name}（${item.name}）`, value: item.name }))} />
          <Button icon={<ReloadOutlined />} onClick={() => load(provider)}>刷新</Button>
          <Button type="primary" icon={<PlusOutlined />} onClick={() => { form.resetFields(); form.setFieldsValue({ fieldsJson: '{}' }); setCreateOpen(true) }}>创建机器配置</Button>
        </Space>}
      >
        <Table rowKey="_id" size="small" loading={loading} dataSource={rows} columns={columns} pagination={false} scroll={{ x: 900 }} />
      </Panel>
      <Modal title={`创建机器配置 · ${provider}`} open={createOpen} onCancel={() => setCreateOpen(false)} onOk={submitCreate} confirmLoading={submitting} okText="创建" cancelText="取消" width={680} destroyOnClose>
        <Form form={form} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input placeholder="p8-machine-config" /></Form.Item>
          <Form.Item label="说明" name="description"><Input /></Form.Item>
          <Form.Item label="字段 JSON（fields）" name="fieldsJson" rules={[{ required: true }]}>
            <Input.TextArea rows={10} style={{ fontFamily: 'monospace', fontSize: 12 }} />
          </Form.Item>
        </Form>
      </Modal>
    </>
  )
}

function ClusterTemplates() {
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)
  const [createOpen, setCreateOpen] = useState(false)
  const [editRow, setEditRow] = useState(null)
  const [revisions, setRevisions] = useState(null)
  const [revisionTemplate, setRevisionTemplate] = useState(null)
  const [fromTemplate, setFromTemplate] = useState(null)
  const [submitting, setSubmitting] = useState(false)
  const [form] = Form.useForm()
  const [revisionForm] = Form.useForm()
  const [createClusterForm] = Form.useForm()

  const defaultSpec = JSON.stringify({
    clusterSpec: { name: '{{ .clusterName }}', kubernetesVersion: 'v1.32.5+k3s1', enableNetworkPolicy: true, rkeConfig: { machineGlobalConfig: {}, machinePools: [] } },
    questions: [{ variable: 'clusterName', label: '集群名称', type: 'string', required: true, default: 'p8-from-template' }],
    members: [],
  }, null, 2)

  const load = async () => {
    setLoading(true)
    try {
      const res = await request('/provisioning/cluster-templates', { params: { pageSize: 200 } })
      setRows(res.data || [])
    } catch (err) {
      message.error(err.message || '加载集群模板失败')
    } finally {
      setLoading(false)
    }
  }
  useEffect(() => { load() }, [])

  const openCreate = () => {
    form.resetFields()
    form.setFieldsValue({ specJson: defaultSpec })
    setCreateOpen(true)
  }

  const submitCreate = async () => {
    let values
    try { values = await form.validateFields() } catch { return }
    setSubmitting(true)
    try {
      const spec = parseJSONObject(values.specJson, 'spec')
      await request('/provisioning/cluster-templates', {
        method: 'POST',
        body: { name: values.name, displayName: values.displayName || values.name, description: values.description || '', spec },
      })
      message.success('集群模板已创建')
      setCreateOpen(false)
      load()
    } catch (err) {
      message.error(err.message || '创建模板失败')
    } finally {
      setSubmitting(false)
    }
  }

  const openEdit = (row) => {
    form.resetFields()
    form.setFieldsValue({
      name: row.name, displayName: row.displayName || row.name, description: row.description || '',
      specJson: stringifyJSON(row.spec, '{}'),
    })
    setEditRow(row)
  }

  const submitEdit = async () => {
    let values
    try { values = await form.validateFields() } catch { return }
    setSubmitting(true)
    try {
      const spec = parseJSONObject(values.specJson, 'spec')
      await request(`/provisioning/cluster-templates/${editRow._id}`, {
        method: 'PUT',
        body: { displayName: values.displayName || editRow.name, description: values.description || '', spec },
      })
      message.success('集群模板已更新')
      setEditRow(null)
      load()
    } catch (err) {
      message.error(err.message || '更新模板失败')
    } finally {
      setSubmitting(false)
    }
  }

  const remove = async (row) => {
    try {
      await request(`/provisioning/cluster-templates/${row._id}`, { method: 'DELETE' })
      message.success('集群模板已删除')
      load()
    } catch (err) {
      message.error(err.message || '删除模板失败')
    }
  }

  const openRevisions = async (row) => {
    try {
      const res = await request('/provisioning/cluster-template-revisions', { params: { templateName: row.name, pageSize: 200 } })
      setRevisions(res.data || [])
      setRevisionTemplate(row)
      revisionForm.resetFields()
      revisionForm.setFieldsValue({ specJson: stringifyJSON(row.spec, '{}') })
    } catch (err) {
      message.error(err.message || '加载模板修订失败')
    }
  }

  const createRevision = async () => {
    let values
    try { values = await revisionForm.validateFields() } catch { return }
    setSubmitting(true)
    try {
      const spec = parseJSONObject(values.specJson, 'spec')
      await request('/provisioning/cluster-template-revisions', {
        method: 'POST', body: { templateName: revisionTemplate.name, spec },
      })
      message.success('模板修订已创建')
      openRevisions(revisionTemplate)
    } catch (err) {
      message.error(err.message || '创建修订失败')
    } finally {
      setSubmitting(false)
    }
  }

  const openFromTemplate = (row) => {
    createClusterForm.resetFields()
    createClusterForm.setFieldsValue({ templateName: row.name, revision: row.defaultRevision || 1, answersJson: '{}' })
    setFromTemplate(row)
  }

  const submitFromTemplate = async () => {
    let values
    try { values = await createClusterForm.validateFields() } catch { return }
    setSubmitting(true)
    try {
      const answers = parseJSONObject(values.answersJson || '{}', 'answers')
      await request('/provisioning/clusters/fromTemplate', {
        method: 'POST',
        body: { templateName: values.templateName, revision: Number(values.revision) || 1, answers, name: values.name },
      })
      message.success('已从模板创建供给集群')
      setFromTemplate(null)
      load()
    } catch (err) {
      message.error(err.message || '从模板创建失败')
    } finally {
      setSubmitting(false)
    }
  }

  const columns = [
    { title: '模板', dataIndex: 'name', render: (value, row) => (<div><div style={{ fontWeight: 600 }}>{row.displayName || value}</div><div className="muted" style={{ fontSize: 12 }}>{value}</div></div>) },
    { title: '说明', dataIndex: 'description' },
    { title: '默认修订', dataIndex: 'defaultRevision', render: (value) => `rev${value || 1}` },
    { title: '成员', dataIndex: 'members', render: (value) => (value || []).length },
    { title: '操作', key: 'op', render: (_, row) => (
      <Space size={4} wrap>
        <Button type="link" size="small" onClick={() => openFromTemplate(row)}>用模板创建</Button>
        <Button type="link" size="small" onClick={() => openRevisions(row)}>修订</Button>
        <Button type="link" size="small" onClick={() => openEdit(row)}>编辑</Button>
        <Button type="link" size="small" danger onClick={() => Modal.confirm({ title: `删除模板 ${row.name}？`, content: '修订会一并删除。', onOk: () => remove(row) })}>删除</Button>
      </Space>
    ) },
  ]

  return (
    <>
      <Alert type="warning" showIcon style={{ marginBottom: 16 }} message="集群模板（P8）已实现、未真实验收" description="模板包含 clusterSpec、questions 与 members；修订会记录问题默认值；fromTemplate 创建校验必填问答。" />
      <Panel title="集群模板" extra={<Space><Button icon={<ReloadOutlined />} onClick={load}>刷新列表</Button><Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>创建模板</Button></Space>}>
        <Table rowKey="_id" size="small" loading={loading} dataSource={rows} columns={columns} pagination={false} scroll={{ x: 1000 }} />
      </Panel>
      <Modal title={editRow ? `编辑模板 ${editRow.name}` : '创建集群模板'} open={createOpen || Boolean(editRow)} onCancel={() => { setCreateOpen(false); setEditRow(null) }} onOk={editRow ? submitEdit : submitCreate} confirmLoading={submitting} okText={editRow ? '保存' : '创建'} cancelText="取消" width={760} destroyOnClose>
        <Form form={form} layout="vertical" style={{ marginTop: 12 }}>
          {!editRow && <Form.Item label="模板名称" name="name" rules={[{ required: true, message: '请输入模板名称' }]}><Input placeholder="p8-template" /></Form.Item>}
          <Form.Item label="显示名称" name="displayName"><Input /></Form.Item>
          <Form.Item label="说明" name="description"><Input /></Form.Item>
          <Form.Item label="spec JSON（clusterSpec / questions / members）" name="specJson" rules={[{ required: true }]}>
            <Input.TextArea rows={14} style={{ fontFamily: 'monospace', fontSize: 12 }} />
          </Form.Item>
        </Form>
      </Modal>
      <Modal title={`模板修订 · ${revisionTemplate?.name || ''}`} open={Boolean(revisionTemplate)} onCancel={() => setRevisionTemplate(null)} footer={null} width={760} destroyOnClose>
        {revisionTemplate && (
          <div style={{ display: 'grid', gap: 12 }}>
            <Table rowKey="_id" size="small" pagination={false} dataSource={revisions || []} columns={[
              { title: '修订', dataIndex: 'revision', render: (value) => `rev${value}` },
              { title: '问题数', dataIndex: 'questions', render: (value) => (value || []).length },
              { title: '创建者', dataIndex: 'createdBy' },
              { title: '时间', dataIndex: 'createdAt' },
            ]} />
            <Form form={revisionForm} layout="vertical">
              <Form.Item label="新修订 spec JSON" name="specJson" rules={[{ required: true }]}>
                <Input.TextArea rows={10} style={{ fontFamily: 'monospace', fontSize: 12 }} />
              </Form.Item>
              <Button type="primary" loading={submitting} onClick={createRevision}>创建修订</Button>
            </Form>
          </div>
        )}
      </Modal>
      <Modal title={`从模板创建集群 · ${fromTemplate?.name || ''}`} open={Boolean(fromTemplate)} onCancel={() => setFromTemplate(null)} onOk={submitFromTemplate} confirmLoading={submitting} okText="创建" cancelText="取消" width={640} destroyOnClose>
        <Form form={createClusterForm} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="模板" name="templateName" rules={[{ required: true }]}><Input disabled /></Form.Item>
          <Form.Item label="修订" name="revision" rules={[{ required: true }]}><Input type="number" /></Form.Item>
          <Form.Item label="集群名称" name="name" rules={[{ required: true, message: '请输入集群名称' }]}><Input placeholder="p8-from-template" /></Form.Item>
          <Form.Item label="问答回答 JSON（answers）" name="answersJson"><Input.TextArea rows={8} style={{ fontFamily: 'monospace', fontSize: 12 }} /></Form.Item>
        </Form>
      </Modal>
    </>
  )
}

function Machines() {
  const [rows, setRows] = useState([])
  const [clusters, setClusters] = useState([])
  const [clusterFilter, setClusterFilter] = useState('')
  const [loading, setLoading] = useState(false)
  const [registerOpen, setRegisterOpen] = useState(false)
  const [sshKeys, setSshKeys] = useState(null)
  const [submitting, setSubmitting] = useState(false)
  const [form] = Form.useForm()

  const load = async (filter = clusterFilter) => {
    setLoading(true)
    try {
      const [machineRes, clusterRes] = await Promise.all([
        request('/provisioning/machines', { params: { cluster: filter || undefined, pageSize: 200 } }),
        request('/provisioning/clusters', { params: { pageSize: 200 } }),
      ])
      setRows(machineRes.data || [])
      setClusters((clusterRes.data || []).filter((item) => !item.hosted))
    } catch (err) {
      message.error(err.message || '加载机器失败')
    } finally {
      setLoading(false)
    }
  }
  useEffect(() => { load('') }, [])
  useEffect(() => { load(clusterFilter) }, [clusterFilter])

  const register = async () => {
    let values
    try { values = await form.validateFields() } catch { return }
    setSubmitting(true)
    try {
      await request('/provisioning/machines', { method: 'POST', body: values })
      message.success('非托管节点已登记')
      setRegisterOpen(false)
      load(clusterFilter)
    } catch (err) {
      message.error(err.message || '登记非托管节点失败')
    } finally {
      setSubmitting(false)
    }
  }

  const action = async (row, name) => {
    try {
      if (name === 'sshkeys') {
        const res = await request(`/provisioning/machines/${row._id}/sshkeys`)
        setSshKeys(res.data || {})
        return
      }
      await request(`/provisioning/machines/${row._id}/${name}`, { method: 'POST', body: {} })
      message.success('节点操作已完成')
      load(clusterFilter)
    } catch (err) {
      message.error(err.message || '节点操作失败')
    }
  }

  const columns = [
    { title: '机器', dataIndex: 'name', render: (value, row) => (<div><div style={{ fontWeight: 600 }}>{value}</div><div className="muted" style={{ fontSize: 12 }}>{row.cluster} · {row.role || '-'} · {row.provider || '-'}</div></div>) },
    { title: '节点', dataIndex: 'nodeName', render: (value) => <span className="mono">{value || '-'}</span> },
    { title: '状态', dataIndex: 'status', render: (value) => <StatusTag value={statusText(value)} /> },
    { title: 'IP', key: 'ip', render: (_, row) => <span className="mono">{row.internalIP || row.externalIP || '-'}</span> },
    { title: '版本', dataIndex: 'version', render: (value) => <span className="mono">{value || '-'}</span> },
    { title: '托管', dataIndex: 'managed', render: (value) => <Tag color={value === false ? 'default' : 'blue'}>{value === false ? '非托管' : '托管'}</Tag> },
    { title: '操作', key: 'op', fixed: 'right', render: (_, row) => (
      <Space size={4} wrap>
        <Button type="link" size="small" onClick={() => action(row, 'cordon')}>cordon</Button>
        <Button type="link" size="small" onClick={() => action(row, 'uncordon')}>uncordon</Button>
        <Button type="link" size="small" onClick={() => action(row, 'drain')}>drain</Button>
        <Button type="link" size="small" onClick={() => action(row, 'sshkeys')}>SSH 密钥</Button>
        <Button type="link" size="small" danger onClick={() => Modal.confirm({ title: `强制删除机器 ${row.name}？`, onOk: () => action(row, 'forceDelete') })}>强制删除</Button>
      </Space>
    ) },
  ]

  return (
    <>
      <Alert type="warning" showIcon style={{ marginBottom: 16 }} message="机器管理（P8）已实现、未真实验收" description="节点动作调用 cluster 内部节点 API；云机器强制删除仅记录云驱动清理日志；SSH 密钥下载会写审计。" />
      <Panel
        title="机器"
        extra={<Space>
          <Select allowClear placeholder="按供给集群过滤" style={{ width: 220 }} value={clusterFilter || undefined} onChange={(value) => setClusterFilter(value || '')} options={clusters.map((item) => ({ label: item.name, value: item.name }))} />
          <Button icon={<ReloadOutlined />} onClick={() => load(clusterFilter)}>刷新</Button>
          <Button type="primary" icon={<PlusOutlined />} onClick={() => { form.resetFields(); setRegisterOpen(true) }}>登记非托管节点</Button>
        </Space>}
      >
        <Table rowKey="_id" size="small" loading={loading} dataSource={rows} columns={columns} pagination={{ pageSize: 10 }} scroll={{ x: 1400 }} />
      </Panel>
      <Modal title="登记非托管节点" open={registerOpen} onCancel={() => setRegisterOpen(false)} onOk={register} confirmLoading={submitting} okText="登记" cancelText="取消" destroyOnClose>
        <Form form={form} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="供给集群" name="cluster" rules={[{ required: true }]}><Select options={clusters.map((item) => ({ label: item.name, value: item.name }))} /></Form.Item>
          <Form.Item label="节点名称（集群中已存在的 Node）" name="nodeName" rules={[{ required: true }]}><Input /></Form.Item>
          <Form.Item label="External IP（可选）" name="externalIP"><Input /></Form.Item>
        </Form>
      </Modal>
      <Modal title={`机器 SSH 密钥 · ${sshKeys?.machine?.name || ''}`} open={Boolean(sshKeys)} onCancel={() => setSshKeys(null)} footer={<Button type="primary" onClick={() => setSshKeys(null)}>关闭</Button>} width={720} destroyOnClose>
        {sshKeys && (
          <div style={{ display: 'grid', gap: 12 }}>
            <Alert type="warning" showIcon message={sshKeys.warning || 'SSH 密钥仅 cluster-owner 可下载，本次操作已写审计'} />
            {(sshKeys.sshKeys || []).length === 0 ? <div className="muted">没有可下载的 SSH 密钥</div> : (sshKeys.sshKeys || []).map((item) => (
              <div key={item.name}>
                <div style={{ fontWeight: 600, marginBottom: 4 }}>{item.name}</div>
                <Input.TextArea readOnly value={item.value || ''} autoSize={{ minRows: 3, maxRows: 8 }} style={{ fontFamily: 'monospace', fontSize: 12 }} />
              </div>
            ))}
          </div>
        )}
      </Modal>
    </>
  )
}

function Snapshots() {
  const [clusters, setClusters] = useState([])
  const [clusterId, setClusterId] = useState('')
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)
  const [snapshotName, setSnapshotName] = useState('')
  const [services, setServices] = useState('etcd,kube-apiserver,kube-controller-manager,kube-scheduler,kubelet')
  const [submitting, setSubmitting] = useState(false)

  const loadClusters = async () => {
    try {
      const res = await request('/provisioning/clusters', { params: { pageSize: 200 } })
      const list = (res.data || []).filter((item) => !item.hosted)
      setClusters(list)
      if (list.length && !clusterId) setClusterId(list[0]._id)
    } catch (err) {
      message.error(err.message || '加载供给集群失败')
    }
  }

  const loadSnapshots = async (id = clusterId) => {
    if (!id) { setRows([]); return }
    setLoading(true)
    try {
      const res = await request(`/provisioning/clusters/${id}/etcd-snapshots`, { params: { pageSize: 200 } })
      setRows(res.data || [])
    } catch (err) {
      message.error(err.message || '加载快照失败')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => { loadClusters() }, [])
  useEffect(() => { loadSnapshots(clusterId) }, [clusterId])

  const createSnapshot = async () => {
    if (!clusterId) return
    setSubmitting(true)
    try {
      await request(`/provisioning/clusters/${clusterId}/etcd-snapshots`, { method: 'POST', body: snapshotName ? { name: snapshotName } : {} })
      message.success('快照创建意图已提交，等待节点执行并回报')
      setSnapshotName('')
      loadSnapshots(clusterId)
    } catch (err) {
      message.error(err.message || '创建快照失败')
    } finally {
      setSubmitting(false)
    }
  }

  const removeSnapshot = async (row) => {
    try {
      await request(`/provisioning/clusters/${clusterId}/etcd-snapshots/${encodeURIComponent(row.name)}`, { method: 'DELETE' })
      message.success('快照已删除')
      loadSnapshots(clusterId)
    } catch (err) {
      message.error(err.message || '删除快照失败')
    }
  }

  const restore = async (row) => {
    try {
      await request(`/provisioning/clusters/${clusterId}/restore`, { method: 'POST', body: { snapshotName: row.name } })
      message.success('恢复意图已提交，等待节点执行并回报')
      loadSnapshots(clusterId)
    } catch (err) {
      message.error(err.message || '恢复失败')
    }
  }

  const rotateCerts = async () => {
    if (!clusterId) return
    setSubmitting(true)
    try {
      const list = services.split(',').map((item) => item.trim()).filter(Boolean)
      await request(`/provisioning/clusters/${clusterId}/rotateCertificates`, { method: 'POST', body: { services: list } })
      message.success('证书轮换意图已提交，等待节点执行并回报')
    } catch (err) {
      message.error(err.message || '证书轮换失败')
    } finally {
      setSubmitting(false)
    }
  }

  const rotateKeys = async () => {
    if (!clusterId) return
    setSubmitting(true)
    try {
      await request(`/provisioning/clusters/${clusterId}/rotateEncryptionKeys`, { method: 'POST', body: {} })
      message.success('加密密钥轮换意图已提交，等待节点执行并回报')
    } catch (err) {
      message.error(err.message || '加密密钥轮换失败')
    } finally {
      setSubmitting(false)
    }
  }

  const columns = [
    { title: '快照', dataIndex: 'name', render: (value) => <b>{value}</b> },
    { title: '状态', dataIndex: 'status', render: (value) => <StatusTag value={statusText(value)} /> },
    { title: 'Generation', dataIndex: 'generation' },
    { title: '位置', dataIndex: 'location', render: (value) => <span className="mono" style={{ fontSize: 12 }}>{value || '-'}</span> },
    { title: '创建者', dataIndex: 'createdBy' },
    { title: '时间', dataIndex: 'createdAt' },
    { title: '操作', key: 'op', render: (_, row) => (
      <Space size={4}>
        <Button type="link" size="small" onClick={() => Modal.confirm({ title: `从快照 ${row.name} 恢复？`, content: '恢复意图会递增 generation，由节点执行并回报；未回报前不会伪造成功。', onOk: () => restore(row) })}>恢复</Button>
        <Button type="link" size="small" danger onClick={() => Modal.confirm({ title: `删除快照 ${row.name}？`, onOk: () => removeSnapshot(row) })}>删除</Button>
      </Space>
    ) },
  ]

  return (
    <>
      <Alert type="warning" showIcon style={{ marginBottom: 16 }} message="etcd 快照与轮换（P8）已实现、未真实验收" description="快照、恢复、证书与加密密钥轮换目前为意图、条件与节点回报回填；真实执行由引导 Agent 在节点完成，S3 与 KMS 未真实验收。" />
      <Panel
        title="etcd 快照与轮换"
        extra={<Space>
          <Select placeholder="选择供给集群" style={{ width: 240 }} value={clusterId || undefined} onChange={setClusterId} options={clusters.map((item) => ({ label: item.name, value: item._id }))} />
          <Input placeholder="快照名称（可选）" value={snapshotName} onChange={(e) => setSnapshotName(e.target.value)} style={{ width: 180 }} />
          <Button type="primary" loading={submitting} disabled={!clusterId} onClick={createSnapshot}>创建快照</Button>
          <Button icon={<ReloadOutlined />} onClick={() => loadSnapshots(clusterId)}>刷新</Button>
        </Space>}
      >
        <div style={{ display: 'flex', gap: 8, marginBottom: 12, flexWrap: 'wrap' }}>
          <Input value={services} onChange={(e) => setServices(e.target.value)} style={{ maxWidth: 520 }} placeholder="轮换证书服务（逗号分隔）" />
          <Button loading={submitting} disabled={!clusterId} onClick={rotateCerts}>轮换证书</Button>
          <Button loading={submitting} disabled={!clusterId} onClick={rotateKeys}>轮换加密密钥</Button>
        </div>
        <Table rowKey="_id" size="small" loading={loading} dataSource={rows} columns={columns} pagination={{ pageSize: 10 }} scroll={{ x: 1000 }} />
      </Panel>
    </>
  )
}

export default function Provisioning({ initialTab = 'clusters' }) {
  return (
    <>
      <PageHead
        title="集群供给（RKE2/K3s 与托管集群）"
        desc="RKE2/K3s 供给集群、机器配置、集群模板、机器、etcd 快照与轮换，以及托管集群/Kontainer 驱动/云凭据。"
        extra={<Tag icon={<CloudServerOutlined />}>P8 / P9</Tag>}
      />
      <Tabs
        defaultActiveKey={initialTab}
        destroyOnHidden
        items={[
          { key: 'clusters', label: <span><CloudServerOutlined /> 托管集群</span>, children: <HostedClusters /> },
          { key: 'provisioned', label: <span><CloudServerOutlined /> 供给集群</span>, children: <ProvisionedClusters /> },
          { key: 'machine-configs', label: <span><SettingOutlined /> 机器配置</span>, children: <MachineConfigs /> },
          { key: 'templates', label: <span><FileTextOutlined /> 集群模板</span>, children: <ClusterTemplates /> },
          { key: 'machines', label: <span><LaptopOutlined /> 机器</span>, children: <Machines /> },
          { key: 'snapshots', label: <span><DatabaseOutlined /> 快照与轮换</span>, children: <Snapshots /> },
          { key: 'drivers', label: <span><ApiOutlined /> Kontainer 驱动</span>, children: <KontainerDrivers /> },
          { key: 'credentials', label: '云凭据', children: <CloudCredentials /> },
        ]}
      />
    </>
  )
}
