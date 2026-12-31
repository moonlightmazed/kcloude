import { useState } from 'react'
import { Button, Checkbox, Form, Input, message, Modal, Select } from 'antd'
import { PlusOutlined } from '@ant-design/icons'
import { DataTablePage, RowActions, showActionOutput } from '../components/ui.jsx'
import { IngressConfigModal, ServiceConfigModal } from '../components/network_spec.jsx'
import { createResource, request, resourceFetcher, updateResource } from '../api/client'
import { useAppStore } from '../store/useAppStore'

const fetchServices = resourceFetcher('network', 'services')
const fetchIngresses = resourceFetcher('network', 'ingresses')
const fetchPolicies = resourceFetcher('network', 'policies')

const POLICY_RULE_EXAMPLE = '[{"from":[{"podSelector":{"app":"web"}},{"ipBlock":{"cidr":"10.0.0.0/8"}}],"ports":[{"protocol":"TCP","port":80}]}]'
const POLICY_EGRESS_EXAMPLE = '[{"to":[{"podSelector":{"app":"db"}},{"ipBlock":{"cidr":"10.0.0.0/8"}}],"ports":[{"protocol":"TCP","port":5432}]}]'

export function Services() {
  const [serviceOpen, setServiceOpen] = useState(false)
  const [serviceRow, setServiceRow] = useState(null)
  const columns = [
    { title: '名称', dataIndex: 'name', render: (v, r) => <div><div style={{ fontWeight: 600 }}>{v}</div><div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.cluster}</div></div> },
    { title: '类型', dataIndex: 'type', render: (v) => <span className="tag-soft">{v}</span> },
    { title: 'ClusterIP', dataIndex: 'clusterIP', render: (v) => <span className="mono">{v}</span> },
    { title: '端口', dataIndex: 'ports', render: (v) => <span className="mono">{v}</span> },
    { title: '选择器', dataIndex: 'selector', render: (v) => <span className="mono" style={{ fontSize: 12 }}>{v}</span> },
    { title: '端点', dataIndex: 'endpoints', render: (v) => <span style={{ color: String(v).startsWith('0') ? '#d9534f' : undefined }}>{v}</span> },
    {
      title: '操作',
      key: 'op',
      fixed: 'right',
      render: (_, r) => (
        <RowActions
          items={['查看 YAML', '编辑配置', '删除']}
          resource={{ module: 'network', resource: 'services', row: r }}
          onAction={(label) => {
            if (label === '编辑配置') {
              setServiceRow(r)
              setServiceOpen(true)
              return true
            }
            return false
          }}
        />
      ),
    },
  ]
  return (
    <>
    <DataTablePage
      title="Service 管理"
      desc="管理 ClusterIP、NodePort、LoadBalancer 与 Headless Service；支持完整 portSpecs、targetPort/nodePort、流量策略、会话亲和、IP 族及 LoadBalancer 选项。"
      fetchData={fetchServices}
      module="network"
      resource="services"
      columns={columns}
      searchPlaceholder="搜索 Service / IP"
      filters={[{ key: 'type', label: '类型' }, { key: 'cluster', label: '集群' }, { key: 'namespace', label: '命名空间' }]}
      createText="创建 Service"
      onCreate={() => { setServiceRow(null); setServiceOpen(true) }}
    />
    <ServiceConfigModal open={serviceOpen} row={serviceRow} onClose={() => { setServiceOpen(false); setServiceRow(null) }} />
    </>
  )
}

export function Ingresses() {
  const [ingressOpen, setIngressOpen] = useState(false)
  const [ingressRow, setIngressRow] = useState(null)
  const showControllers = async () => {
    try {
      const cluster = useAppStore.getState().clusterId || ''
      const res = await request('/network/controllers', { params: cluster ? { cluster } : undefined })
      const controllers = res.data || []
      Modal.info({
        title: '网关与控制器',
        okText: '关闭',
        content: (
          <div style={{ marginTop: 8 }}>
            {controllers.length === 0 && <span className="muted">暂无 IngressClass 数据</span>}
            {controllers.map((ctrl) => (
              <div key={ctrl.name} className="status-row">
                <span className="dot green" /><span className="name">{ctrl.name}</span>
                <span className="muted">
                  {ctrl.ingresses} 个 Ingress · 集群 {(ctrl.clusters || []).join('、') || '-'} · 入口 {(ctrl.addresses || []).join('、') || '-'}
                </span>
              </div>
            ))}
          </div>
        ),
      })
    } catch (err) {
      message.error(err.message || '加载控制器失败')
    }
  }
  const columns = [
    { title: '名称', dataIndex: 'name', render: (v, r) => <div><div style={{ fontWeight: 600 }}>{v}</div><div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.cluster}</div></div> },
    { title: '域名', dataIndex: 'hosts', render: (v) => <span className="mono">{v}</span> },
    { title: 'IngressClass', dataIndex: 'class', render: (v) => <span className="tag-soft">{v}</span> },
    { title: 'TLS', dataIndex: 'tls', render: (v) => <span style={{ color: String(v).startsWith('启用') ? '#1f8a5b' : '#c5821e' }}>{v}</span> },
    { title: '后端', dataIndex: 'backend', render: (v) => <span className="mono">{v}</span> },
    { title: '入口地址', dataIndex: 'addresses', render: (v) => <span className="mono">{v}</span> },
    { title: '创建时长', dataIndex: 'age' },
    {
      title: '操作',
      key: 'op',
      fixed: 'right',
      render: (_, r) => (
        <div style={{ display: 'flex' }}>
          <Button type="link" size="small" onClick={() => showActionOutput('network', 'ingresses', r, 'tls', 'TLS 证书')}>TLS 证书</Button>
          <RowActions
            items={['查看 YAML', '编辑配置', '删除']}
            resource={{ module: 'network', resource: 'ingresses', row: r }}
            onAction={(label) => {
              if (label === '编辑配置') {
                setIngressRow(r)
                setIngressOpen(true)
                return true
              }
              return false
            }}
          />
        </div>
      ),
    },
  ]
  return (
    <>
      <DataTablePage
      title="Ingress 管理"
      desc="配置域名路由、多路径/多后端、TLS 证书与默认后端，统一管理 Ingress Controller。"
      fetchData={fetchIngresses}
      module="network"
      resource="ingresses"
      columns={columns}
      searchPlaceholder="搜索名称 / 域名"
      filters={[{ key: 'cluster', label: '集群' }, { key: 'class', label: 'Class' }]}
      extra={<Button icon={<PlusOutlined />} onClick={showControllers}>网关与控制器</Button>}
      createText="创建 Ingress"
      onCreate={() => { setIngressRow(null); setIngressOpen(true) }}
      />
      <IngressConfigModal open={ingressOpen} row={ingressRow} onClose={() => { setIngressOpen(false); setIngressRow(null) }} />
    </>
  )
}

export function NetworkPolicies() {
  const cluster = useAppStore((s) => s.clusterId)
  const [form] = Form.useForm()
  const [open, setOpen] = useState(false)
  const [editing, setEditing] = useState(null)
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)

  const openCreate = () => {
    setEditing(null)
    form.resetFields()
    form.setFieldsValue({
      name: '',
      namespace: 'default',
      cluster: cluster || useAppStore.getState().clusterId || '',
      podSelector: '全部 Pod',
      policyTypes: ['Ingress'],
      ingressRules: '[]',
      egressRules: '[]',
      confirmDenyAll: false,
    })
    setOpen(true)
  }

  const openEdit = async (row) => {
    setEditing(row)
    setOpen(true)
    setLoading(true)
    form.resetFields()
    try {
      const res = await request(`/k8s/resources/networking.k8s.io/v1/networkpolicies/${encodeURIComponent(row.name)}`, {
        params: { cluster: row.cluster || cluster, namespace: row.namespace },
      })
      const spec = res.data?.spec || {}
      const labels = spec.podSelector?.matchLabels || {}
      const selector = Object.entries(labels).map(([key, value]) => `${key}=${value}`).join(', ') || '全部 Pod'
      form.setFieldsValue({
        name: row.name,
        namespace: row.namespace || 'default',
        cluster: row.cluster || cluster || '',
        podSelector: selector,
        policyTypes: Array.isArray(spec.policyTypes) && spec.policyTypes.length ? spec.policyTypes : ['Ingress'],
        ingressRules: JSON.stringify(spec.ingress || [], null, 2),
        egressRules: JSON.stringify(spec.egress || [], null, 2),
        confirmDenyAll: false,
      })
      if (Array.isArray(spec.podSelector?.matchExpressions) && spec.podSelector.matchExpressions.length) {
        message.info('该策略包含 matchExpressions；此处只编辑 matchLabels 与规则，保存时不会清除既有 matchExpressions。')
      }
    } catch (err) {
      message.error(err.message || '读取 NetworkPolicy 失败')
      setOpen(false)
      setEditing(null)
    } finally {
      setLoading(false)
    }
  }

  const parseRules = (raw, label) => {
    try {
      const value = JSON.parse(String(raw || '[]'))
      if (!Array.isArray(value)) throw new Error('must be array')
      return value
    } catch {
      message.error(`${label} 必须是合法的 JSON 数组`)
      return null
    }
  }

  const submit = async () => {
    let values
    try { values = await form.validateFields() } catch { return }
    const ingress = parseRules(values.ingressRules, '入站放行规则')
    if (!ingress) return
    const egress = parseRules(values.egressRules, '出站放行规则')
    if (!egress) return
    const payload = {
      name: values.name.trim(),
      namespace: values.namespace.trim(),
      cluster: values.cluster.trim(),
      podSelector: values.podSelector.trim() || '全部 Pod',
      policyTypes: (values.policyTypes || ['Ingress']).join(', '),
      ingressRules: JSON.stringify(ingress),
      egressRules: JSON.stringify(egress),
      confirmDenyAll: Boolean(values.confirmDenyAll),
    }
    setSaving(true)
    try {
      if (editing) {
        await updateResource('network', 'policies', editing, payload)
        message.success('NetworkPolicy 规则已更新')
      } else {
        await createResource('network', 'policies', payload)
        message.success('NetworkPolicy 已创建')
      }
      setOpen(false)
      setEditing(null)
    } catch (err) {
      message.error(err.message || '保存 NetworkPolicy 失败')
    } finally {
      setSaving(false)
    }
  }

  const columns = [
    { title: '名称', dataIndex: 'name', render: (v, r) => <div><div style={{ fontWeight: 600 }}>{v}</div><div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.cluster}</div></div> },
    { title: 'Pod 选择器', dataIndex: 'podSelector', render: (v) => <span className="mono" style={{ fontSize: 12 }}>{v}</span> },
    { title: '策略类型', dataIndex: 'policyTypes', render: (v) => <span className="tag-soft">{v}</span> },
    { title: '规则数', dataIndex: 'rules' },
    { title: '创建时长', dataIndex: 'age' },
    {
      title: '操作',
      key: 'op',
      render: (_, r) => (
        <RowActions
          items={['查看 YAML', '编辑规则', '删除']}
          resource={{ module: 'network', resource: 'policies', row: r }}
          onAction={(label) => {
            if (label === '编辑规则') {
              openEdit(r)
              return true
            }
            return false
          }}
        />
      ),
    },
  ]
  return (
    <>
      <DataTablePage
        title="网络策略"
        desc="通过 NetworkPolicy 控制 Pod 的入站和出站流量。规则完整对应 Kubernetes NetworkPolicyIngressRule/EgressRule；选中方向但不写放行规则时必须明确确认默认拒绝。"
        fetchData={fetchPolicies}
        module="network"
        resource="policies"
        columns={columns}
        searchPlaceholder="搜索策略 / 命名空间"
        filters={[{ key: 'cluster', label: '集群' }, { key: 'namespace', label: '命名空间' }]}
        createText="创建网络策略"
        onCreate={openCreate}
      />
      <Modal
        title={editing ? `编辑 NetworkPolicy · ${editing.namespace}/${editing.name}` : '创建 NetworkPolicy'}
        open={open}
        onCancel={() => { setOpen(false); setEditing(null) }}
        onOk={submit}
        confirmLoading={saving}
        okText={editing ? '保存' : '创建'}
        cancelText="取消"
        width={780}
        destroyOnClose
      >
        <Form form={form} layout="vertical" style={{ marginTop: 12, maxHeight: 640, overflow: 'auto', paddingRight: 6 }} disabled={loading}>
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
            <Form.Item label="名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input disabled={Boolean(editing)} /></Form.Item>
            <Form.Item label="Namespace" name="namespace" rules={[{ required: true, message: '请输入 Namespace' }]}><Input disabled={Boolean(editing)} /></Form.Item>
            <Form.Item label="集群" name="cluster" rules={[{ required: true, message: '请输入集群' }]}><Input disabled={Boolean(editing)} /></Form.Item>
            <Form.Item label="策略类型" name="policyTypes" rules={[{ required: true, message: '请选择至少一个方向' }]}>
              <Select mode="multiple" options={[{ label: 'Ingress（入站）', value: 'Ingress' }, { label: 'Egress（出站）', value: 'Egress' }]} />
            </Form.Item>
          </div>
          <Form.Item label="Pod 选择器" name="podSelector" extra="格式：app=web,tier=frontend；留空或填“全部 Pod”表示选择命名空间内全部 Pod。">
            <Input className="mono" />
          </Form.Item>
          <Form.Item label="Ingress 放行规则（JSON 数组，完整 Kubernetes 结构）" name="ingressRules" extra="留空数组 [] 表示该方向默认拒绝；from 支持 podSelector、namespaceSelector、ipBlock，ports 支持数字/命名端口与 endPort。">
            <Input.TextArea rows={6} className="mono" placeholder={POLICY_RULE_EXAMPLE} />
          </Form.Item>
          <Form.Item label="Egress 放行规则（JSON 数组，完整 Kubernetes 结构）" name="egressRules" extra="to 支持 podSelector、namespaceSelector、ipBlock；ports 支持 protocol、port、endPort。">
            <Input.TextArea rows={6} className="mono" placeholder={POLICY_EGRESS_EXAMPLE} />
          </Form.Item>
          <Form.Item name="confirmDenyAll" valuePropName="checked" extra="只有明确知道某方向没有任何放行规则会拒绝该方向全部流量时才勾选。">
            <Checkbox>我确认允许空规则造成默认拒绝</Checkbox>
          </Form.Item>
        </Form>
      </Modal>
    </>
  )
}
