import { useState } from 'react'
import { Button, message, Tabs, Modal, Form, Input, InputNumber, Select } from 'antd'
import { PlusOutlined, LockOutlined } from '@ant-design/icons'
import { PageHead, StatusTag, RowActions, ServerTable } from '../components/ui.jsx'
import { createResource } from '../api/client'

const nowStr = () => new Date().toLocaleString('sv-SE')

export function Configs() {
  const [tab, setTab] = useState('cm')
  const [open, setOpen] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [form] = Form.useForm()

  const submit = async () => {
    let v
    try {
      v = await form.validateFields()
    } catch {
      return
    }
    setSubmitting(true)
    try {
      if (tab === 'cm') {
        await createResource('config', 'configmaps', {
          name: v.name, namespace: v.namespace, cluster: v.cluster, keys: v.keys ?? 0, usedBy: v.usedBy || '-', updated: nowStr(),
        })
      } else {
        await createResource('config', 'secrets', {
          name: v.name, namespace: v.namespace, cluster: v.cluster, type: v.type || 'Opaque', keys: v.keys ?? 0, expires: v.expires || '-', updated: nowStr(),
        })
      }
      window.dispatchEvent(new CustomEvent('kcloudde:data-changed'))
      message.success(tab === 'cm' ? 'ConfigMap 已创建' : 'Secret 已创建')
      setOpen(false)
      form.resetFields()
    } catch (err) {
      message.error(err.message || '创建失败')
    } finally {
      setSubmitting(false)
    }
  }

  const cmCols = [
    { title: '名称', dataIndex: 'name', render: (v, r) => <div><div style={{ fontWeight: 600 }}>{v}</div><div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.cluster}</div></div> },
    { title: '键数量', dataIndex: 'keys' },
    { title: '被引用', dataIndex: 'usedBy', render: (v) => <span className="tag-soft">{v}</span> },
    { title: '更新时间', dataIndex: 'updated', render: (v) => <span className="muted">{v}</span> },
    { title: '操作', key: 'op', render: (_, r) => <RowActions items={['查看 YAML', '编辑', '版本对比', '删除']} resource={{ module: 'config', resource: 'configmaps', row: r }} /> },
  ]
  const secCols = [
    { title: '名称', dataIndex: 'name', render: (v, r) => <div><div style={{ fontWeight: 600 }}><LockOutlined style={{ color: '#8a96a3', marginRight: 6 }} />{v}</div><div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.cluster}</div></div> },
    { title: '类型', dataIndex: 'type', render: (v) => <span className="tag-soft">{v}</span> },
    { title: '键数量', dataIndex: 'keys' },
    { title: '到期时间', dataIndex: 'expires', render: (v) => <span style={{ color: v !== '-' && v < '2027-02-01' ? '#c5821e' : undefined }}>{v}</span> },
    { title: '更新时间', dataIndex: 'updated', render: (v) => <span className="muted">{v}</span> },
    { title: '操作', key: 'op', render: (_, r) => <RowActions items={['查看 YAML', '编辑（值需重新录入）', '删除']} resource={{ module: 'config', resource: 'secrets', row: r }} /> },
  ]
  return (
    <>
      <PageHead
        title="配置与密钥"
        desc="管理 ConfigMap 与 Secret，Secret 值加密存储并支持对接外部 KMS，所有访问写入审计日志。"
        extra={<Button type="primary" icon={<PlusOutlined />} onClick={() => setOpen(true)}>创建</Button>}
      />
      <div className="panel table-panel" style={{ padding: '6px 12px 10px' }}>
        <Tabs
          activeKey={tab}
          onChange={setTab}
          items={[
            { key: 'cm', label: 'ConfigMap', children: <ServerTable module="config" resource="configmaps" columns={cmCols} pagination={false} /> },
            { key: 'sec', label: 'Secret', children: <ServerTable module="config" resource="secrets" columns={secCols} pagination={false} /> },
          ]}
        />
      </div>
      <Modal
        title={tab === 'cm' ? '创建 ConfigMap' : '创建 Secret'}
        open={open}
        onCancel={() => setOpen(false)}
        onOk={submit}
        confirmLoading={submitting}
        okText="创建"
        cancelText="取消"
        destroyOnClose
      >
        <Form form={form} layout="vertical" style={{ marginTop: 12 }} initialValues={{ namespace: 'default', cluster: 'prod-sh', keys: 1, type: 'Opaque', expires: '-' }}>
          <Form.Item label="名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input /></Form.Item>
          <Form.Item label="命名空间" name="namespace" rules={[{ required: true, message: '请输入命名空间' }]}><Input /></Form.Item>
          <Form.Item label="集群" name="cluster" rules={[{ required: true, message: '请输入集群' }]}><Input /></Form.Item>
          {tab === 'sec' ? (
            <>
              <Form.Item label="类型" name="type"><Select options={['Opaque', 'kubernetes.io/tls', 'kubernetes.io/dockerconfigjson'].map((x) => ({ label: x, value: x }))} /></Form.Item>
              <Form.Item label="到期时间" name="expires"><Input placeholder="例如 2027-12-31 或 -" /></Form.Item>
            </>
          ) : (
            <Form.Item label="被引用" name="usedBy"><Input placeholder="例如 gateway-api" /></Form.Item>
          )}
          <Form.Item label="键数量" name="keys"><InputNumber style={{ width: '100%' }} min={0} /></Form.Item>
        </Form>
      </Modal>
    </>
  )
}

export function Autoscaling() {
  const [open, setOpen] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [form] = Form.useForm()

  const submit = async () => {
    let v
    try {
      v = await form.validateFields()
    } catch {
      return
    }
    setSubmitting(true)
    try {
      await createResource('config', 'hpas', {
        name: v.name, namespace: v.namespace, cluster: v.cluster, target: v.target,
        min: v.min ?? 1, max: v.max ?? 1, current: v.current ?? 1, metric: v.metric || 'CPU 70%', status: 'Stable',
      })
      window.dispatchEvent(new CustomEvent('kcloudde:data-changed'))
      message.success('HPA 已创建')
      setOpen(false)
      form.resetFields()
    } catch (err) {
      message.error(err.message || '创建失败')
    } finally {
      setSubmitting(false)
    }
  }

  const columns = [
    { title: 'HPA 名称', dataIndex: 'name', render: (v, r) => <div><div style={{ fontWeight: 600 }}>{v}</div><div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.cluster}</div></div> },
    { title: '目标负载', dataIndex: 'target', render: (v) => <span className="mono">{v}</span> },
    { title: '最小副本', dataIndex: 'min' },
    { title: '最大副本', dataIndex: 'max' },
    { title: '当前副本', dataIndex: 'current', render: (v) => <b>{v}</b> },
    { title: '触发指标', dataIndex: 'metric' },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '操作', key: 'op', render: (_, r) => <RowActions items={['查看 YAML', '调整副本范围', '删除']} resource={{ module: 'config', resource: 'hpas', row: r }} /> },
  ]
  return (
    <>
      <PageHead
        title="弹性伸缩"
        desc="通过 HPA 按 CPU、内存或自定义指标自动扩缩容工作负载，并可配置 VPA 与节点自动伸缩。"
        extra={<Button type="primary" icon={<PlusOutlined />} onClick={() => setOpen(true)}>创建 HPA</Button>}
      />
      <div className="grid stat-grid" style={{ gridTemplateColumns: 'repeat(3, minmax(0, 1fr))', marginBottom: 14 }}>
        <section className="panel mini-card"><div className="label">HPA 策略</div><div className="value">3</div><div className="foot">1 个正在扩容</div></section>
        <section className="panel mini-card"><div className="label">节点自动伸缩</div><div className="value">已启用</div><div className="foot">prod-sh 节点池 16 ~ 32 节点</div></section>
        <section className="panel mini-card"><div className="label">PDB 中断预算</div><div className="value">4</div><div className="foot">保障维护期间最小可用副本</div></section>
      </div>
      <div className="panel table-panel">
        <ServerTable module="config" resource="hpas" columns={columns} pagination={false} />
      </div>
      <Modal
        title="创建 HPA"
        open={open}
        onCancel={() => setOpen(false)}
        onOk={submit}
        confirmLoading={submitting}
        okText="创建"
        cancelText="取消"
        destroyOnClose
      >
        <Form form={form} layout="vertical" style={{ marginTop: 12 }} initialValues={{ namespace: 'default', cluster: 'prod-sh', target: 'Deployment/', min: 2, max: 10, current: 2, metric: 'CPU 70%' }}>
          <Form.Item label="HPA 名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input /></Form.Item>
          <Form.Item label="命名空间" name="namespace" rules={[{ required: true, message: '请输入命名空间' }]}><Input /></Form.Item>
          <Form.Item label="集群" name="cluster" rules={[{ required: true, message: '请输入集群' }]}><Input /></Form.Item>
          <Form.Item label="目标负载" name="target" rules={[{ required: true, message: '请输入目标负载' }]}><Input placeholder="Deployment/app" /></Form.Item>
          <Form.Item label="最小副本" name="min"><InputNumber style={{ width: '100%' }} min={1} /></Form.Item>
          <Form.Item label="最大副本" name="max"><InputNumber style={{ width: '100%' }} min={1} /></Form.Item>
          <Form.Item label="当前副本" name="current"><InputNumber style={{ width: '100%' }} min={0} /></Form.Item>
          <Form.Item label="触发指标" name="metric"><Input /></Form.Item>
        </Form>
      </Modal>
    </>
  )
}
