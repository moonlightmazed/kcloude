import { Button, message, Modal } from 'antd'
import { PlusOutlined } from '@ant-design/icons'
import { DataTablePage, RowActions, showActionOutput } from '../components/ui.jsx'
import { request, resourceFetcher } from '../api/client'
import { useAppStore } from '../store/useAppStore'

const fetchServices = resourceFetcher('network', 'services')
const fetchIngresses = resourceFetcher('network', 'ingresses')
const fetchPolicies = resourceFetcher('network', 'policies')

export function Services() {
  const columns = [
    { title: '名称', dataIndex: 'name', render: (v, r) => <div><div style={{ fontWeight: 600 }}>{v}</div><div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.cluster}</div></div> },
    { title: '类型', dataIndex: 'type', render: (v) => <span className="tag-soft">{v}</span> },
    { title: 'ClusterIP', dataIndex: 'clusterIP', render: (v) => <span className="mono">{v}</span> },
    { title: '端口', dataIndex: 'ports', render: (v) => <span className="mono">{v}</span> },
    { title: '选择器', dataIndex: 'selector', render: (v) => <span className="mono" style={{ fontSize: 12 }}>{v}</span> },
    { title: '端点', dataIndex: 'endpoints', render: (v) => <span style={{ color: String(v).startsWith('0') ? '#d9534f' : undefined }}>{v}</span> },
    { title: '操作', key: 'op', fixed: 'right', render: (_, r) => <RowActions items={['查看 YAML', '编辑', '删除']} resource={{ module: 'network', resource: 'services', row: r }} /> },
  ]
  return (
    <DataTablePage
      title="Service 管理"
      desc="管理 ClusterIP、NodePort、LoadBalancer 与 Headless Service，查看端口和后端端点。"
      fetchData={fetchServices}
      module="network"
      resource="services"
      columns={columns}
      searchPlaceholder="搜索 Service / IP"
      filters={[{ key: 'type', label: '类型' }, { key: 'cluster', label: '集群' }, { key: 'namespace', label: '命名空间' }]}
      createText="创建 Service"
      createFields={[
        { name: 'name', label: '名称', required: true },
        { name: 'namespace', label: '命名空间', required: true, initialValue: 'default' },
        { name: 'cluster', label: '集群', required: true, initialValue: useAppStore.getState().clusterId || '' },
        { name: 'type', label: '类型', type: 'select', options: ['ClusterIP', 'NodePort', 'LoadBalancer', 'Headless'], initialValue: 'ClusterIP' },
        { name: 'clusterIP', label: 'ClusterIP', placeholder: '如 10.96.0.10' },
        { name: 'ports', label: '端口', placeholder: '如 80/TCP' },
        { name: 'selector', label: '选择器', placeholder: '如 app=my-app' },
        { name: 'endpoints', label: '端点', placeholder: '如 1/1' },
      ]}
    />
  )
}

export function Ingresses() {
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
    { title: '操作', key: 'op', fixed: 'right', render: (_, r) => <div style={{ display: 'flex' }}><Button type="link" size="small" onClick={() => showActionOutput('network', 'ingresses', r, 'tls', 'TLS 证书')}>TLS 证书</Button><RowActions items={['查看 YAML', '编辑路由', '删除']} resource={{ module: 'network', resource: 'ingresses', row: r }} /></div> },
  ]
  return (
    <DataTablePage
      title="Ingress 管理"
      desc="配置域名路由、路径转发与 TLS 证书，统一管理 Ingress Controller。"
      fetchData={fetchIngresses}
      module="network"
      resource="ingresses"
      columns={columns}
      searchPlaceholder="搜索名称 / 域名"
      filters={[{ key: 'cluster', label: '集群' }, { key: 'class', label: 'Class' }]}
      extra={<Button icon={<PlusOutlined />} onClick={showControllers}>网关与控制器</Button>}
      createText="创建 Ingress"
      createFields={[
        { name: 'name', label: '名称', required: true },
        { name: 'namespace', label: '命名空间', required: true, initialValue: 'default' },
        { name: 'cluster', label: '集群', required: true, initialValue: useAppStore.getState().clusterId || '' },
        { name: 'hosts', label: '域名', required: true, placeholder: 'app.example.com' },
        { name: 'class', label: 'IngressClass', placeholder: '输入 IngressClass' },
        { name: 'tls', label: 'TLS', initialValue: '未启用' },
        { name: 'backend', label: '后端', placeholder: 'service:80' },
        { name: 'addresses', label: '入口地址', initialValue: '-' },
        { name: 'age', label: '创建时长', initialValue: '0 天' },
      ]}
    />
  )
}

export function NetworkPolicies() {
  const columns = [
    { title: '名称', dataIndex: 'name', render: (v, r) => <div><div style={{ fontWeight: 600 }}>{v}</div><div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.cluster}</div></div> },
    { title: 'Pod 选择器', dataIndex: 'podSelector', render: (v) => <span className="mono" style={{ fontSize: 12 }}>{v}</span> },
    { title: '策略类型', dataIndex: 'policyTypes', render: (v) => <span className="tag-soft">{v}</span> },
    { title: '规则数', dataIndex: 'rules' },
    { title: '创建时长', dataIndex: 'age' },
    { title: '操作', key: 'op', render: (_, r) => <RowActions items={['查看 YAML', '编辑规则', '删除']} resource={{ module: 'network', resource: 'policies', row: r }} /> },
  ]
  return (
    <DataTablePage
      title="网络策略"
      desc="通过 NetworkPolicy 控制 Pod 之间的入站和出站流量，实现命名空间内外的网络隔离。"
      fetchData={fetchPolicies}
      module="network"
      resource="policies"
      columns={columns}
      searchPlaceholder="搜索策略 / 命名空间"
      filters={[{ key: 'cluster', label: '集群' }, { key: 'namespace', label: '命名空间' }]}
      createText="创建网络策略"
      createFields={[
        { name: 'name', label: '名称', required: true },
        { name: 'namespace', label: '命名空间', required: true, initialValue: 'default' },
        { name: 'cluster', label: '集群', required: true, initialValue: useAppStore.getState().clusterId || '' },
        { name: 'podSelector', label: 'Pod 选择器', initialValue: '全部 Pod' },
        { name: 'policyTypes', label: '策略类型', type: 'select', options: ['Ingress', 'Egress', 'Ingress, Egress'], initialValue: 'Ingress' },
        { name: 'rules', label: '规则数', initialValue: '0 条规则' },
        { name: 'age', label: '创建时长', initialValue: '0 天' },
      ]}
    />
  )
}
