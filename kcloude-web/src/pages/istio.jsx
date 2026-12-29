import { useState } from 'react'
import { Button, Form, Input, Modal, message } from 'antd'
import { PlusOutlined } from '@ant-design/icons'
import { DataTablePage, RowActions } from '../components/ui.jsx'
import { createResource, getCluster, request, resourceFetcher, updateLiveResource } from '../api/client'
import { useAppStore } from '../store/useAppStore.js'

const fetchVirtualServices = resourceFetcher('network', 'istio-virtual-services')
const fetchDestinationRules = resourceFetcher('network', 'istio-destination-rules')

const VS_SPEC_TEMPLATE = JSON.stringify({
  hosts: ['demo.default.svc.cluster.local'],
  gateways: ['mesh'],
  http: [{ route: [{ destination: { host: 'demo.default.svc.cluster.local', port: { number: 80 } } }] }],
}, null, 2)

const DR_SPEC_TEMPLATE = JSON.stringify({
  host: 'demo.default.svc.cluster.local',
  subsets: [{ name: 'v1', labels: { version: 'v1' } }],
}, null, 2)

function useIstioResource({ resource, kind, defaultSpec, fields }) {
  const clusterId = useAppStore((state) => state.clusterId)
  const [open, setOpen] = useState(false)
  const [editing, setEditing] = useState(null)
  const [submitting, setSubmitting] = useState(false)
  const [form] = Form.useForm()

  const openCreate = () => {
    setEditing(null)
    form.resetFields()
    form.setFieldsValue({ name: '', namespace: 'default', cluster: clusterId || getCluster(), specJson: defaultSpec })
    setOpen(true)
  }

  const openEdit = (row) => {
    setEditing(row)
    form.resetFields()
    form.setFieldsValue({
      name: row.name, namespace: row.namespace, cluster: row.cluster || clusterId || getCluster(),
      specJson: JSON.stringify(row.object?.spec || {}, null, 2),
    })
    setOpen(true)
  }

  const submit = async () => {
    const values = await form.validateFields().catch(() => null)
    if (!values) return
    let spec
    try {
      spec = JSON.parse(values.specJson || '{}')
    } catch (err) {
      message.error('spec 必须是合法 JSON')
      return
    }
    const object = {
      apiVersion: 'networking.istio.io/v1beta1',
      kind,
      metadata: { name: values.name.trim(), namespace: values.namespace.trim() },
      spec,
    }
    setSubmitting(true)
    try {
      if (editing) {
        await updateLiveResource('network', resource, editing, { object })
        message.success(`${kind} 已更新`)
      } else {
        await createResource('network', resource, { cluster: values.cluster.trim(), name: values.name.trim(), namespace: values.namespace.trim(), object })
        message.success(`${kind} 已创建`)
      }
      setOpen(false)
    } catch (err) {
      message.error(err.message || '保存失败')
    } finally {
      setSubmitting(false)
    }
  }

  const remove = (row) => {
    Modal.confirm({
      title: `删除 ${kind} ${row.name}？`,
      content: '删除后不可恢复。',
      okText: '确认删除', okButtonProps: { danger: true }, cancelText: '取消',
      onOk: async () => {
        try {
          await request(`/network/${resource}/${encodeURIComponent(row.name)}`, {
            method: 'DELETE', params: { cluster: row.cluster || clusterId, namespace: row.namespace },
          })
          window.dispatchEvent(new Event('kcloudde:data-changed'))
          message.success('删除成功')
        } catch (err) {
          message.error(err.message || '删除失败')
        }
      },
    })
  }

  const columns = [
    {
      title: '名称', dataIndex: 'name',
      render: (value, row) => <div><div style={{ fontWeight: 600 }}>{value}</div><div className="muted" style={{ fontSize: 12 }}>{row.namespace} · {row.cluster}</div></div>,
    },
    ...fields,
    {
      title: '操作', key: 'op', fixed: 'right',
      render: (_, row) => (
        <RowActions
          items={['编辑配置', '删除']}
          resource={{ module: 'network', resource, row }}
          onAction={(label) => {
            if (label === '编辑配置') { openEdit(row); return true }
            if (label === '删除') { remove(row); return true }
            return false
          }}
        />
      ),
    },
  ]

  return {
    open, editing, submitting, form, setOpen, submit, columns, openCreate,
    modal: (
      <Modal title={editing ? `编辑 ${kind}` : `创建 ${kind}`} open={open} onCancel={() => setOpen(false)} onOk={submit} confirmLoading={submitting} okText={editing ? '保存' : '创建'} cancelText="取消" width={760} destroyOnClose>
        <Form form={form} layout="vertical" style={{ marginTop: 8 }}>
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr 1fr', gap: 12 }}>
            <Form.Item label="名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input disabled={Boolean(editing)} /></Form.Item>
            <Form.Item label="命名空间" name="namespace" rules={[{ required: true, message: '请输入命名空间' }]}><Input disabled={Boolean(editing)} /></Form.Item>
            <Form.Item label="集群" name="cluster" rules={[{ required: true, message: '请输入集群' }]}><Input disabled={Boolean(editing)} /></Form.Item>
          </div>
          <Form.Item label="spec（JSON）" name="specJson" rules={[{ required: true, message: '请输入 spec' }]}>
            <Input.TextArea rows={14} className="mono" />
          </Form.Item>
        </Form>
      </Modal>
    ),
  }
}

export function IstioVirtualServices() {
  const { openCreate, columns, modal } = useIstioResource({
    resource: 'istio-virtual-services', kind: 'VirtualService', defaultSpec: VS_SPEC_TEMPLATE,
    fields: [
      { title: 'Hosts', dataIndex: 'hosts', render: (value) => <span className="mono">{value || '-'}</span> },
      { title: 'Gateways', dataIndex: 'gateways', render: (value) => <span className="mono">{value || '-'}</span> },
      { title: '路由', key: 'routes', render: (_, row) => <span>HTTP {row.httpRoutes} · TCP {row.tcpRoutes} · TLS {row.tlsRoutes}</span> },
    ],
  })
  return (
    <>
      <DataTablePage
        title="Istio VirtualService"
        desc="管理 networking.istio.io/v1beta1 VirtualService；需要安装 Istio 且 Feature istio-virtual-service-ui 开启。"
        fetchData={fetchVirtualServices}
        columns={columns}
        searchPlaceholder="搜索 VirtualService"
        filters={[{ key: 'namespace', label: '命名空间' }, { key: 'cluster', label: '集群' }]}
        extra={<Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>创建 VirtualService</Button>}
      />
      {modal}
    </>
  )
}

export function IstioDestinationRules() {
  const { openCreate, columns, modal } = useIstioResource({
    resource: 'istio-destination-rules', kind: 'DestinationRule', defaultSpec: DR_SPEC_TEMPLATE,
    fields: [
      { title: 'Host', dataIndex: 'host', render: (value) => <span className="mono">{value || '-'}</span> },
      { title: '流量策略', dataIndex: 'trafficPolicy' },
      { title: 'Subsets', dataIndex: 'subsets' },
    ],
  })
  return (
    <>
      <DataTablePage
        title="Istio DestinationRule"
        desc="管理 networking.istio.io/v1beta1 DestinationRule；需要安装 Istio 且 Feature istio-virtual-service-ui 开启。"
        fetchData={fetchDestinationRules}
        columns={columns}
        searchPlaceholder="搜索 DestinationRule"
        filters={[{ key: 'namespace', label: '命名空间' }, { key: 'cluster', label: '集群' }]}
        extra={<Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>创建 DestinationRule</Button>}
      />
      {modal}
    </>
  )
}
