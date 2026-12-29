import { useEffect, useState } from 'react'
import { Alert, Button, Form, Input, Modal, message } from 'antd'
import { PlusOutlined } from '@ant-design/icons'
import { DataTablePage, RowActions } from '../components/ui.jsx'
import { createResource, getCluster, request, resourceFetcher, updateLiveResource } from '../api/client'
import { useAppStore } from '../store/useAppStore.js'

const fetchTemplates = resourceFetcher('config', 'gatekeeper-templates')

const TEMPLATE_SPEC_TEMPLATE = JSON.stringify({
  crd: {
    spec: {
      names: { kind: 'K8sRequiredLabels' },
      validation: {
        openAPIV3Schema: {
          type: 'object',
          properties: {
            labels: { type: 'array', items: { type: 'string' } },
          },
        },
      },
    },
  },
  targets: [{
    target: 'admission.k8s.gatekeeper.sh',
    rego: 'package k8srequiredlabels\n\nviolation[{"msg": msg, "details": {"missing_labels": missing}}] {\n  provided := {label | input.review.object.metadata.labels[label]}\n  required := {label | label := input.parameters.labels[_]}\n  missing := required - provided\n  count(missing) > 0\n  msg := sprintf("must have labels: %v", [missing])\n}',
  }],
}, null, 2)

const CONSTRAINT_SPEC_TEMPLATE = JSON.stringify({
  match: { kinds: [{ apiVersion: 'v1', kinds: ['Pod'] }] },
  parameters: { labels: ['owner'] },
}, null, 2)

export function GatekeeperTemplates() {
  const clusterId = useAppStore((state) => state.clusterId)
  const [open, setOpen] = useState(false)
  const [editing, setEditing] = useState(null)
  const [submitting, setSubmitting] = useState(false)
  const [form] = Form.useForm()

  const openCreate = () => {
    setEditing(null)
    form.resetFields()
    form.setFieldsValue({ name: '', cluster: clusterId || getCluster(), specJson: TEMPLATE_SPEC_TEMPLATE })
    setOpen(true)
  }
  const openEdit = (row) => {
    setEditing(row)
    form.resetFields()
    form.setFieldsValue({ name: row.name, cluster: row.cluster || clusterId || getCluster(), specJson: JSON.stringify(row.object?.spec || {}, null, 2) })
    setOpen(true)
  }
  const submit = async () => {
    const values = await form.validateFields().catch(() => null)
    if (!values) return
    let spec
    try {
      spec = JSON.parse(values.specJson || '{}')
    } catch {
      message.error('spec 必须是合法 JSON')
      return
    }
    const object = { apiVersion: 'templates.gatekeeper.sh/v1beta1', kind: 'ConstraintTemplate', metadata: { name: values.name.trim() }, spec }
    setSubmitting(true)
    try {
      if (editing) {
        await updateLiveResource('config', 'gatekeeper-templates', editing, { object })
        message.success('ConstraintTemplate 已更新')
      } else {
        await createResource('config', 'gatekeeper-templates', { cluster: values.cluster.trim(), name: values.name.trim(), object })
        message.success('ConstraintTemplate 已创建')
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
      title: `删除 ConstraintTemplate ${row.name}？`,
      content: '关联的 Constraint 可能失效，删除后不可恢复。',
      okText: '确认删除', okButtonProps: { danger: true }, cancelText: '取消',
      onOk: async () => {
        try {
          await request(`/config/gatekeeper-templates/${encodeURIComponent(row.name)}`, { method: 'DELETE', params: { cluster: row.cluster || clusterId } })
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
      render: (value, row) => <div><div style={{ fontWeight: 600 }}>{value}</div><div className="muted" style={{ fontSize: 12 }}>{row.cluster}</div></div>,
    },
    { title: '目标 Kind', dataIndex: 'targetKind', render: (value, row) => <span className="mono">{row.targetGroup ? `${row.targetGroup}/${value}` : value || '-'}</span> },
    { title: '已生成 CRD', dataIndex: 'createdTemplates', render: (value) => <span>{value ? '是' : '否'}</span> },
    { title: '创建时间', dataIndex: 'created' },
    {
      title: '操作', key: 'op', fixed: 'right',
      render: (_, row) => (
        <RowActions
          items={['编辑配置', '删除']}
          resource={{ module: 'config', resource: 'gatekeeper-templates', row }}
          onAction={(label) => {
            if (label === '编辑配置') { openEdit(row); return true }
            if (label === '删除') { remove(row); return true }
            return false
          }}
        />
      ),
    },
  ]
  return (
    <>
      <DataTablePage
        title="Gatekeeper ConstraintTemplate"
        desc="管理 templates.gatekeeper.sh/v1beta1 ConstraintTemplate；需要先在集群工具中安装 OPA Gatekeeper。"
        fetchData={fetchTemplates}
        columns={columns}
        searchPlaceholder="搜索 ConstraintTemplate"
        filters={[{ key: 'cluster', label: '集群' }]}
        extra={<Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>创建 ConstraintTemplate</Button>}
      />
      <Modal title={editing ? '编辑 ConstraintTemplate' : '创建 ConstraintTemplate'} open={open} onCancel={() => setOpen(false)} onOk={submit} confirmLoading={submitting} okText={editing ? '保存' : '创建'} cancelText="取消" width={820} destroyOnClose>
        <Form form={form} layout="vertical" style={{ marginTop: 8 }}>
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 12 }}>
            <Form.Item label="名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input disabled={Boolean(editing)} placeholder="k8srequiredlabels" /></Form.Item>
            <Form.Item label="集群" name="cluster" rules={[{ required: true, message: '请输入集群' }]}><Input disabled={Boolean(editing)} /></Form.Item>
          </div>
          <Form.Item label="spec（JSON）" name="specJson" rules={[{ required: true, message: '请输入 spec' }]}>
            <Input.TextArea rows={18} className="mono" />
          </Form.Item>
        </Form>
      </Modal>
    </>
  )
}

export function GatekeeperConstraints() {
  const clusterId = useAppStore((state) => state.clusterId)
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [templates, setTemplates] = useState([])
  const [open, setOpen] = useState(false)
  const [editing, setEditing] = useState(null)
  const [submitting, setSubmitting] = useState(false)
  const [form] = Form.useForm()

  const load = async (silent = false) => {
    const cluster = clusterId || getCluster()
    if (!cluster) {
      setRows([])
      return
    }
    if (!silent) setLoading(true)
    try {
      const res = await request('/config/gatekeeper-constraints', { params: { cluster } })
      setRows(res.data || [])
      setError('')
    } catch (err) {
      setRows([])
      setError(err.message || '读取 Constraint 失败')
    } finally {
      if (!silent) setLoading(false)
    }
  }
  useEffect(() => { load() }, [clusterId])
  useEffect(() => {
    const onChanged = () => load(true)
    window.addEventListener('kcloudde:data-changed', onChanged)
    return () => window.removeEventListener('kcloudde:data-changed', onChanged)
  }, [clusterId])

  const openCreate = async () => {
    setEditing(null)
    form.resetFields()
    let kinds = []
    try {
      const res = await request('/config/gatekeeper-templates', { params: { cluster: clusterId || getCluster() } })
      const list = res.data || []
      setTemplates(list)
      kinds = [...new Set(list.map((row) => row.targetKind).filter(Boolean))]
    } catch {
      setTemplates([])
    }
    form.setFieldsValue({ cluster: clusterId || getCluster(), kind: kinds[0] || '', name: '', specJson: CONSTRAINT_SPEC_TEMPLATE })
    setOpen(true)
  }
  const openEdit = (row) => {
    setEditing(row)
    form.resetFields()
    form.setFieldsValue({
      cluster: row.cluster || clusterId || getCluster(), kind: row.kind, name: row.name,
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
    } catch {
      message.error('spec 必须是合法 JSON')
      return
    }
    setSubmitting(true)
    try {
      if (editing) {
        await request(`/config/gatekeeper-constraints/${encodeURIComponent(editing.kind)}/${encodeURIComponent(editing.name)}`, {
          method: 'PUT',
          params: { cluster: editing.cluster || values.cluster },
          body: { cluster: editing.cluster || values.cluster, object: { apiVersion: 'constraints.gatekeeper.sh/v1beta1', kind: editing.kind, metadata: { name: editing.name }, spec } },
        })
        message.success('Constraint 已更新')
      } else {
        await request('/config/gatekeeper-constraints', {
          method: 'POST',
          params: { cluster: values.cluster.trim() },
          body: { cluster: values.cluster.trim(), kind: values.kind.trim(), name: values.name.trim(), spec },
        })
        message.success('Constraint 已创建')
      }
      setOpen(false)
      window.dispatchEvent(new Event('kcloudde:data-changed'))
      await load(true)
    } catch (err) {
      message.error(err.message || '保存失败')
    } finally {
      setSubmitting(false)
    }
  }
  const remove = (row) => {
    Modal.confirm({
      title: `删除 Constraint ${row.kind}/${row.name}？`,
      content: '删除后该策略不再约束资源。',
      okText: '确认删除', okButtonProps: { danger: true }, cancelText: '取消',
      onOk: async () => {
        try {
          await request(`/config/gatekeeper-constraints/${encodeURIComponent(row.kind)}/${encodeURIComponent(row.name)}`, {
            method: 'DELETE', params: { cluster: row.cluster || clusterId || getCluster() },
          })
          message.success('删除成功')
          await load(true)
        } catch (err) {
          message.error(err.message || '删除失败')
        }
      },
    })
  }
  const columns = [
    {
      title: '名称', dataIndex: 'name',
      render: (value, row) => <div><div style={{ fontWeight: 600 }}>{value}</div><div className="muted mono" style={{ fontSize: 12 }}>{row.kind}</div></div>,
    },
    { title: '执行动作', dataIndex: 'enforcementAction', render: (value) => <span className="tag-soft">{value || 'deny'}</span> },
    { title: '违规数', dataIndex: 'violations' },
    { title: '创建时间', dataIndex: 'created' },
    {
      title: '操作', key: 'op', fixed: 'right',
      render: (_, row) => (
        <RowActions
          items={['编辑配置', '删除']}
          resource={{ module: 'config', resource: 'gatekeeper-constraints', row }}
          onAction={(label) => {
            if (label === '编辑配置') { openEdit(row); return true }
            if (label === '删除') { remove(row); return true }
            return false
          }}
        />
      ),
    },
  ]
  return (
    <>
      <div className="page-head">
        <div>
          <h2>Gatekeeper Constraint</h2>
          <p>管理 constraints.gatekeeper.sh 下的全部 Constraint；需要先在集群工具中安装 OPA Gatekeeper 并创建对应 ConstraintTemplate。</p>
        </div>
        <div className="toolbar" style={{ marginBottom: 0 }}>
          <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>创建 Constraint</Button>
        </div>
      </div>
      {error && <Alert type="warning" showIcon message={error} style={{ marginBottom: 14 }} />}
      <section className="panel table-panel">
        <DataTablePage
          title="" columns={columns} data={rows} loading={loading}
          searchKeys={['name', 'kind', 'enforcementAction']} searchPlaceholder="搜索 Constraint"
          filters={[{ key: 'kind', label: '类型' }, { key: 'cluster', label: '集群' }]}
        />
      </section>
      <Modal title={editing ? '编辑 Constraint' : '创建 Constraint'} open={open} onCancel={() => setOpen(false)} onOk={submit} confirmLoading={submitting} okText={editing ? '保存' : '创建'} cancelText="取消" width={820} destroyOnClose>
        <Form form={form} layout="vertical" style={{ marginTop: 8 }}>
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr 1fr', gap: 12 }}>
            <Form.Item label="Constraint 类型" name="kind" rules={[{ required: true, message: '请输入或选择类型' }]}>
              <Input disabled={Boolean(editing)} placeholder="K8sRequiredLabels" />
            </Form.Item>
            <Form.Item label="名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input disabled={Boolean(editing)} /></Form.Item>
            <Form.Item label="集群" name="cluster" rules={[{ required: true, message: '请输入集群' }]}><Input disabled={Boolean(editing)} /></Form.Item>
          </div>
          {!editing && templates.length > 0 && (
            <div className="muted" style={{ fontSize: 12, marginBottom: 8 }}>
              可用模板类型：{[...new Set(templates.map((row) => row.targetKind).filter(Boolean))].join('、')}
            </div>
          )}
          <Form.Item label="spec（JSON）" name="specJson" rules={[{ required: true, message: '请输入 spec' }]}>
            <Input.TextArea rows={14} className="mono" />
          </Form.Item>
        </Form>
      </Modal>
    </>
  )
}
