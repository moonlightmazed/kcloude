import { useEffect, useState } from 'react'
import { Collapse, Form, Input, InputNumber, Modal, Select, message } from 'antd'
import { createResource, request, updateResource } from '../api/client'
import { useAppStore } from '../store/useAppStore'

const pretty = (value, fallback = '[]') => {
  if (value === undefined || value === null) return fallback
  return JSON.stringify(value, null, 2)
}

const parseJSON = (text, label, { array = false, allowEmpty = false } = {}) => {
  const raw = String(text ?? '').trim()
  if (!raw) {
    if (allowEmpty) return null
    return array ? [] : {}
  }
  let value
  try {
    value = JSON.parse(raw)
  } catch (err) {
    throw new Error(`${label} 不是合法 JSON: ${err.message}`)
  }
  if (value === null && allowEmpty) return null
  if (array && !Array.isArray(value)) throw new Error(`${label} 必须是 JSON 数组`)
  if (!array && (typeof value !== 'object' || Array.isArray(value))) throw new Error(`${label} 必须是 JSON 对象`)
  return value
}

const optionalBoolean = (value) => {
  if (value === '' || value === undefined || value === null) return null
  if (value === true || value === 'true') return true
  if (value === false || value === 'false') return false
  return Boolean(value)
}

const serviceDefaults = (cluster) => ({
  name: '',
  namespace: 'default',
  cluster: cluster || '',
  type: 'ClusterIP',
  selector: '',
  clusterIP: '',
  portsSpecText: '[\n  {\n    "name": "http",\n    "protocol": "TCP",\n    "port": 80,\n    "targetPort": 80\n  }\n]',
  externalTrafficPolicy: '',
  internalTrafficPolicy: '',
  sessionAffinity: 'None',
  sessionAffinityTimeoutSeconds: null,
  externalIPsText: '[]',
  loadBalancerSourceRangesText: '[]',
  loadBalancerClass: '',
  publishNotReadyAddresses: false,
  allocateLoadBalancerNodePorts: '',
  ipFamiliesText: '[]',
  ipFamilyPolicy: '',
})

const serviceFormValues = (spec = {}, cluster) => ({
  ...serviceDefaults(cluster),
  type: spec.clusterIP === 'None' ? 'Headless' : (spec.type || 'ClusterIP'),
  selector: Object.entries(spec.selector || {}).map(([key, value]) => `${key}=${value}`).join(', '),
  clusterIP: spec.clusterIP || '',
  portsSpecText: pretty(spec.ports || [], '[]'),
  externalTrafficPolicy: spec.externalTrafficPolicy || '',
  internalTrafficPolicy: spec.internalTrafficPolicy || '',
  sessionAffinity: spec.sessionAffinity || 'None',
  sessionAffinityTimeoutSeconds: spec.sessionAffinityConfig?.clientIP?.timeoutSeconds ?? null,
  externalIPsText: pretty(spec.externalIPs || [], '[]'),
  loadBalancerSourceRangesText: pretty(spec.loadBalancerSourceRanges || [], '[]'),
  loadBalancerClass: spec.loadBalancerClass || '',
  publishNotReadyAddresses: Boolean(spec.publishNotReadyAddresses),
  allocateLoadBalancerNodePorts: spec.allocateLoadBalancerNodePorts === undefined
    ? ''
    : String(Boolean(spec.allocateLoadBalancerNodePorts)),
  ipFamiliesText: pretty(spec.ipFamilies || [], '[]'),
  ipFamilyPolicy: spec.ipFamilyPolicy || '',
})

const servicePayload = (values, editing) => {
  const ports = parseJSON(values.portsSpecText, 'portSpecs', { array: true })
  if (!ports.length) throw new Error('portSpecs 至少需要一个端口')
  const externalIPs = parseJSON(values.externalIPsText, 'externalIPs', { array: true })
  const sourceRanges = parseJSON(values.loadBalancerSourceRangesText, 'loadBalancerSourceRanges', { array: true })
  const ipFamilies = parseJSON(values.ipFamiliesText, 'ipFamilies', { array: true })
  const payload = {
    name: values.name.trim(),
    namespace: values.namespace.trim(),
    cluster: values.cluster.trim(),
    type: values.type,
    selector: values.selector.trim(),
    portSpecs: ports,
    sessionAffinity: values.sessionAffinity || 'None',
    publishNotReadyAddresses: Boolean(values.publishNotReadyAddresses),
  }
  if (!editing) payload.clusterIP = String(values.clusterIP || '').trim()
  if (values.externalTrafficPolicy) payload.externalTrafficPolicy = values.externalTrafficPolicy
  if (editing || values.internalTrafficPolicy) payload.internalTrafficPolicy = values.internalTrafficPolicy || ''
  if (editing || values.sessionAffinityTimeoutSeconds !== undefined && values.sessionAffinityTimeoutSeconds !== null) {
    payload.sessionAffinityTimeoutSeconds = values.sessionAffinityTimeoutSeconds === undefined || values.sessionAffinityTimeoutSeconds === null
      ? null
      : Number(values.sessionAffinityTimeoutSeconds)
  }
  if (editing || externalIPs.length) payload.externalIPs = externalIPs
  if (editing || sourceRanges.length) payload.loadBalancerSourceRanges = sourceRanges
  if (editing || String(values.loadBalancerClass || '').trim()) payload.loadBalancerClass = String(values.loadBalancerClass || '').trim()
  if (editing || optionalBoolean(values.allocateLoadBalancerNodePorts) !== null) {
    payload.allocateLoadBalancerNodePorts = optionalBoolean(values.allocateLoadBalancerNodePorts)
  }
  if (editing || ipFamilies.length) payload.ipFamilies = ipFamilies
  if (values.ipFamilyPolicy) payload.ipFamilyPolicy = values.ipFamilyPolicy
  return payload
}

export function ServiceConfigModal({ open, row, onClose }) {
  const cluster = useAppStore((s) => s.clusterId)
  const [form] = Form.useForm()
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    if (!open) return undefined
    let alive = true
    form.resetFields()
    const selectedCluster = row?.cluster || cluster || useAppStore.getState().clusterId || ''
    if (!row) {
      form.setFieldsValue(serviceDefaults(selectedCluster))
      return undefined
    }
    setLoading(true)
    request(`/k8s/resources/core/v1/services/${encodeURIComponent(row.name)}`, {
      params: { cluster: selectedCluster, namespace: row.namespace },
    })
      .then((res) => {
        if (alive) form.setFieldsValue(serviceFormValues(res.data?.spec || {}, selectedCluster))
      })
      .catch((err) => {
        if (!alive) return
        message.error(err.message || '读取 Service 配置失败')
        onClose?.()
      })
      .finally(() => { if (alive) setLoading(false) })
    return () => { alive = false }
  }, [open, row, cluster, form])

  const submit = async () => {
    let values
    try { values = await form.validateFields() } catch { return }
    let payload
    try { payload = servicePayload(values, Boolean(row)) } catch (err) {
      message.error(err.message || 'Service 配置无效')
      return
    }
    setSaving(true)
    try {
      if (row) {
        await updateResource('network', 'services', row, payload)
        message.success('Service 配置已更新')
      } else {
        const created = await createResource('network', 'services', payload)
        message.success(`Service 已创建：${created?.clusterIP || '集群分配中'}`)
      }
      onClose?.()
    } catch (err) {
      message.error(err.message || '保存 Service 失败')
    } finally {
      setSaving(false)
    }
  }

  return (
    <Modal
      title={row ? `编辑 Service · ${row.namespace}/${row.name}` : '创建 Service'}
      open={open}
      onCancel={onClose}
      onOk={submit}
      confirmLoading={saving}
      okText={row ? '保存' : '创建'}
      cancelText="取消"
      width={820}
      destroyOnClose
    >
      <Form form={form} layout="vertical" style={{ marginTop: 12, maxHeight: 650, overflow: 'auto', paddingRight: 6 }} disabled={loading}>
        <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
          <Form.Item label="名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input disabled={Boolean(row)} /></Form.Item>
          <Form.Item label="Namespace" name="namespace" rules={[{ required: true, message: '请输入 Namespace' }]}><Input disabled={Boolean(row)} /></Form.Item>
          <Form.Item label="集群" name="cluster" rules={[{ required: true, message: '请输入集群' }]}><Input disabled={Boolean(row)} /></Form.Item>
          <Form.Item label="类型" name="type">
            <Select options={['ClusterIP', 'NodePort', 'LoadBalancer', 'Headless'].map((value) => ({ value, label: value }))} />
          </Form.Item>
          <Form.Item label="选择器" name="selector" extra="例如 app=web,tier=frontend"><Input className="mono" /></Form.Item>
          <Form.Item label="ClusterIP（仅创建时设置）" name="clusterIP"><Input className="mono" disabled={Boolean(row) || form.getFieldValue('type') === 'Headless'} placeholder="通常留空由 Kubernetes 分配" /></Form.Item>
        </div>
        <Form.Item label="端口 portSpecs（完整 Kubernetes ServicePort JSON 数组）" name="portsSpecText" rules={[{ required: true, message: '请输入端口配置' }]}
          extra="每项可包含 name、protocol、port、targetPort、nodePort、appProtocol；NodePort 范围 30000-32767。"
        >
          <Input.TextArea rows={9} className="mono" />
        </Form.Item>
        <Collapse size="small" items={[{
          key: 'service-options',
          label: '流量策略、会话亲和、IP 与 LoadBalancer 选项',
          children: (
            <>
              <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
                <Form.Item label="External Traffic Policy" name="externalTrafficPolicy">
                  <Select allowClear options={['Cluster', 'Local'].map((value) => ({ value, label: value }))} />
                </Form.Item>
                <Form.Item label="Internal Traffic Policy" name="internalTrafficPolicy">
                  <Select allowClear options={['Cluster', 'Local'].map((value) => ({ value, label: value }))} />
                </Form.Item>
                <Form.Item label="Session Affinity" name="sessionAffinity">
                  <Select options={['None', 'ClientIP'].map((value) => ({ value, label: value }))} />
                </Form.Item>
                <Form.Item label="ClientIP 会话超时秒数" name="sessionAffinityTimeoutSeconds"><InputNumber min={1} max={86400} style={{ width: '100%' }} /></Form.Item>
                <Form.Item label="External IPs（JSON 字符串数组）" name="externalIPsText"><Input className="mono" /></Form.Item>
                <Form.Item label="LoadBalancer Source Ranges（JSON 字符串数组）" name="loadBalancerSourceRangesText"><Input className="mono" /></Form.Item>
                <Form.Item label="LoadBalancer Class" name="loadBalancerClass"><Input className="mono" placeholder="例如 example.com/lb" /></Form.Item>
                <Form.Item label="IP Family Policy" name="ipFamilyPolicy">
                  <Select allowClear options={['SingleStack', 'PreferDualStack', 'RequireDualStack'].map((value) => ({ value, label: value }))} />
                </Form.Item>
                <Form.Item label="IP Families（JSON 字符串数组）" name="ipFamiliesText"><Input className="mono" placeholder='["IPv4"]' /></Form.Item>
                <Form.Item label="Publish Not Ready Addresses" name="publishNotReadyAddresses">
                  <Select options={[{ label: '否', value: false }, { label: '是', value: true }]} />
                </Form.Item>
                <Form.Item label="Allocate LoadBalancer NodePorts" name="allocateLoadBalancerNodePorts">
                  <Select options={[{ label: '未设置（Kubernetes 默认）', value: '' }, { label: '是', value: 'true' }, { label: '否', value: 'false' }]} />
                </Form.Item>
              </div>
            </>
          ),
        }]} />
      </Form>
    </Modal>
  )
}

const ingressDefaults = (cluster) => ({
  name: '',
  namespace: 'default',
  cluster: cluster || '',
  class: '',
  rulesText: '[]',
  tlsSpecText: '[]',
  defaultBackendText: '',
})

const ingressFormValues = (spec = {}, cluster) => ({
  ...ingressDefaults(cluster),
  class: spec.ingressClassName || '',
  rulesText: pretty(spec.rules || [], '[]'),
  tlsSpecText: pretty(spec.tls || [], '[]'),
  defaultBackendText: spec.defaultBackend ? pretty(spec.defaultBackend, '{}') : '',
})

const ingressPayload = (values, editing) => {
  const rules = parseJSON(values.rulesText, 'rules', { array: true })
  const tlsSpec = parseJSON(values.tlsSpecText, 'tlsSpec', { array: true })
  const defaultBackend = parseJSON(values.defaultBackendText, 'defaultBackend', { allowEmpty: true })
  if (!rules.length && !defaultBackend) {
    throw new Error('Ingress 至少需要 rules 或 defaultBackend')
  }
  const payload = {
    name: values.name.trim(),
    namespace: values.namespace.trim(),
    cluster: values.cluster.trim(),
    class: String(values.class || '').trim(),
    rules,
    tlsSpec,
  }
  if (defaultBackend || editing) payload.defaultBackend = defaultBackend
  return payload
}

export function IngressConfigModal({ open, row, onClose }) {
  const cluster = useAppStore((s) => s.clusterId)
  const [form] = Form.useForm()
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    if (!open) return undefined
    let alive = true
    form.resetFields()
    const selectedCluster = row?.cluster || cluster || useAppStore.getState().clusterId || ''
    if (!row) {
      form.setFieldsValue(ingressDefaults(selectedCluster))
      return undefined
    }
    setLoading(true)
    request(`/k8s/resources/networking.k8s.io/v1/ingresses/${encodeURIComponent(row.name)}`, {
      params: { cluster: selectedCluster, namespace: row.namespace },
    })
      .then((res) => {
        if (alive) form.setFieldsValue(ingressFormValues(res.data?.spec || {}, selectedCluster))
      })
      .catch((err) => {
        if (!alive) return
        message.error(err.message || '读取 Ingress 配置失败')
        onClose?.()
      })
      .finally(() => { if (alive) setLoading(false) })
    return () => { alive = false }
  }, [open, row, cluster, form])

  const submit = async () => {
    let values
    try { values = await form.validateFields() } catch { return }
    let payload
    try { payload = ingressPayload(values, Boolean(row)) } catch (err) {
      message.error(err.message || 'Ingress 配置无效')
      return
    }
    setSaving(true)
    try {
      if (row) {
        await updateResource('network', 'ingresses', row, payload)
        message.success('Ingress 规则已更新')
      } else {
        await createResource('network', 'ingresses', payload)
        message.success('Ingress 已创建')
      }
      onClose?.()
    } catch (err) {
      message.error(err.message || '保存 Ingress 失败')
    } finally {
      setSaving(false)
    }
  }

  return (
    <Modal
      title={row ? `编辑 Ingress · ${row.namespace}/${row.name}` : '创建 Ingress'}
      open={open}
      onCancel={onClose}
      onOk={submit}
      confirmLoading={saving}
      okText={row ? '保存' : '创建'}
      cancelText="取消"
      width={820}
      destroyOnClose
    >
      <Form form={form} layout="vertical" style={{ marginTop: 12, maxHeight: 650, overflow: 'auto', paddingRight: 6 }} disabled={loading}>
        <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
          <Form.Item label="名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input disabled={Boolean(row)} /></Form.Item>
          <Form.Item label="Namespace" name="namespace" rules={[{ required: true, message: '请输入 Namespace' }]}><Input disabled={Boolean(row)} /></Form.Item>
          <Form.Item label="集群" name="cluster" rules={[{ required: true, message: '请输入集群' }]}><Input disabled={Boolean(row)} /></Form.Item>
          <Form.Item label="IngressClass" name="class"><Input placeholder="留空使用集群默认 IngressClass" /></Form.Item>
        </div>
        <Form.Item label="规则 rules（完整 Kubernetes IngressRule JSON 数组）" name="rulesText"
          extra='示例：[{"host":"app.example.com","http":{"paths":[{"path":"/","pathType":"Prefix","backend":{"service":{"name":"web","port":{"number":80}}}}]}}]'
        >
          <Input.TextArea rows={10} className="mono" />
        </Form.Item>
        <Form.Item label="TLS tlsSpec（Kubernetes IngressTLS JSON 数组）" name="tlsSpecText"
          extra='示例：[{"hosts":["app.example.com"],"secretName":"app-tls"}]'
        >
          <Input.TextArea rows={5} className="mono" />
        </Form.Item>
        <Form.Item label="默认后端 defaultBackend（JSON 对象，可选）" name="defaultBackendText"
          extra='示例：{"service":{"name":"fallback","port":{"number":8080}}}；留空或 null 表示不设置。'
        >
          <Input.TextArea rows={4} className="mono" />
        </Form.Item>
      </Form>
    </Modal>
  )
}
