import { useState } from 'react'
import { Alert, Button, message, Tabs, Modal, Form, Input, InputNumber, Select, Tag } from 'antd'
import { PlusOutlined, LockOutlined } from '@ant-design/icons'
import { PageHead, StatusTag, RowActions, ServerTable, showActionOutput } from '../components/ui.jsx'
import { createResource, runResourceAction, updateResource } from '../api/client'
import { useAppStore } from '../store/useAppStore'

const nowStr = () => new Date().toLocaleString('sv-SE')

export function Configs() {
  const [tab, setTab] = useState('cm')
  const [open, setOpen] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [configData, setConfigData] = useState('{}')
  const [binaryData, setBinaryData] = useState('{}')
  const [form] = Form.useForm()
  // 编辑内容：先从集群读取真实的键值，再以 JSON 形式提交修改。
  const [editing, setEditing] = useState(null)
  const [editorText, setEditorText] = useState('{}')
  const [editorBinaryData, setEditorBinaryData] = useState('{}')
  const [editorImmutable, setEditorImmutable] = useState(false)
  const [loadingContent, setLoadingContent] = useState(false)
  const [savingContent, setSavingContent] = useState(false)

  const openEditor = async (row) => {
    setEditing(row)
    setEditorText('{}')
    setEditorBinaryData('{}')
    setEditorImmutable(false)
    setLoadingContent(true)
    try {
      const res = await runResourceAction('config', tab === 'cm' ? 'configmaps' : 'secrets', row, tab === 'cm' ? 'data' : 'values')
      setEditorText(JSON.stringify(res?.values || {}, null, 2))
      setEditorImmutable(Boolean(res?.immutable))
      if (tab === 'cm') {
        setEditorBinaryData(JSON.stringify(res?.binaryValues || {}, null, 2))
      }
    } catch (err) {
      message.error(err.message || '读取内容失败')
      setEditing(null)
    } finally {
      setLoadingContent(false)
    }
  }

  const saveContent = async () => {
    let data
    try {
      data = JSON.parse(editorText || '{}')
    } catch {
      message.error('内容必须是合法的 JSON 对象')
      return
    }
    if (!data || typeof data !== 'object' || Array.isArray(data)) {
      message.error('内容必须是 JSON 对象，例如 {"key": "value"}')
      return
    }
    if (editorImmutable) {
      message.warning(`${tab === 'cm' ? 'ConfigMap' : 'Secret'} 已设为 immutable，内容不能再修改`)
      return
    }
    let parsedBinaryData
    if (tab === 'cm') {
      try {
        parsedBinaryData = JSON.parse(editorBinaryData || '{}')
      } catch {
        message.error('binaryData 必须是合法的 JSON 对象（键为名称，值为 Base64）')
        return
      }
      if (!parsedBinaryData || typeof parsedBinaryData !== 'object' || Array.isArray(parsedBinaryData)) {
        message.error('binaryData 必须是 JSON 对象')
        return
      }
    }
    setSavingContent(true)
    try {
      const payload = tab === 'cm'
        ? { data, binaryData: parsedBinaryData, immutable: Boolean(editorImmutable) }
        : { data, immutable: Boolean(editorImmutable) }
      await updateResource('config', tab === 'cm' ? 'configmaps' : 'secrets', editing, payload)
      message.success(tab === 'cm' ? 'ConfigMap 内容已更新（修改前的版本可用于版本对比）' : 'Secret 内容已更新')
      setEditing(null)
    } catch (err) {
      message.error(err.message || '保存失败')
    } finally {
      setSavingContent(false)
    }
  }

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
        let data = {}
        try { data = JSON.parse(configData || '{}') } catch { message.error('配置内容必须是合法 JSON 对象'); return }
        let parsedBinaryData = {}
        try { parsedBinaryData = JSON.parse(binaryData || '{}') } catch { message.error('binaryData 必须是合法 JSON 对象'); return }
        await createResource('config', 'configmaps', {
          name: v.name, namespace: v.namespace, cluster: v.cluster, data, binaryData: parsedBinaryData,
          immutable: Boolean(v.immutable), usedBy: v.usedBy || '-', updated: nowStr(),
        })
      } else {
        let data = {}
        try { data = JSON.parse(configData || '{}') } catch { message.error('密钥内容必须是合法 JSON 对象'); return }
        await createResource('config', 'secrets', {
          name: v.name, namespace: v.namespace, cluster: v.cluster, type: v.type || 'Opaque', data,
          immutable: Boolean(v.immutable), expires: v.expires || '-', updated: nowStr(),
        })
      }
      message.success(tab === 'cm' ? 'ConfigMap 已创建' : 'Secret 已创建')
      setOpen(false)
      form.resetFields()
      setConfigData('{}')
      setBinaryData('{}')
    } catch (err) {
      message.error(err.message || '创建失败')
    } finally {
      setSubmitting(false)
    }
  }

  const cmCols = [
    { title: '名称', dataIndex: 'name', render: (v, r) => <div><div style={{ fontWeight: 600 }}>{v}</div><div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.cluster}</div></div> },
    { title: '键数量', dataIndex: 'keys' },
    {
      title: '属性', key: 'props',
      render: (_, r) => (
        <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
          {r.immutable && <Tag color="orange" bordered={false}>不可变</Tag>}
          {Number(r.binaryKeyCount || 0) > 0 && <Tag bordered={false}>binaryData × {r.binaryKeyCount}</Tag>}
          {!r.immutable && !Number(r.binaryKeyCount || 0) && <span className="muted">-</span>}
        </div>
      ),
    },
    { title: '引用（手工登记）', dataIndex: 'usedBy', render: (v) => <span className="tag-soft">{v}</span> },
    { title: '更新时间', dataIndex: 'updated', render: (v) => <span className="muted">{v}</span> },
    {
      title: '操作',
      key: 'op',
      render: (_, r) => (
        <RowActions
          items={['查看 YAML', '查看内容', '编辑内容', '版本对比', '删除']}
          resource={{ module: 'config', resource: 'configmaps', row: r }}
          onAction={(label) => { if (label === '编辑内容') { openEditor(r); return true } return false }}
        />
      ),
    },
  ]
  const secCols = [
    { title: '名称', dataIndex: 'name', render: (v, r) => <div><div style={{ fontWeight: 600 }}><LockOutlined style={{ color: '#8a96a3', marginRight: 6 }} />{v}</div><div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.cluster}</div></div> },
    { title: '类型', dataIndex: 'type', render: (v) => <span className="tag-soft">{v}</span> },
    { title: '键数量', dataIndex: 'keys' },
    {
      title: '属性', dataIndex: 'immutable',
      render: (v) => v ? <Tag color="orange" bordered={false}>不可变</Tag> : <span className="muted">-</span>,
    },
    // 到期时间与“今天”比较，而不是写死某个日期。
    { title: '到期时间', dataIndex: 'expires', render: (v) => <span style={{ color: v && v !== '-' && v < new Date().toLocaleDateString('sv-SE') ? '#c5821e' : undefined }}>{v}</span> },
    { title: '更新时间', dataIndex: 'updated', render: (v) => <span className="muted">{v}</span> },
    {
      title: '操作',
      key: 'op',
      render: (_, r) => (
        <RowActions
          items={['查看 YAML', '查看值', '查看引用', '编辑内容', '删除']}
          resource={{ module: 'config', resource: 'secrets', row: r }}
          onAction={async (label) => {
            if (label === '编辑内容') {
              openEditor(r)
              return true
            }
            if (label === '查看引用') {
              await showActionOutput('config', 'secrets', r, 'references', 'Secret 引用')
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
      <PageHead
        title="配置与密钥"
        desc="管理 ConfigMap 与 Secret 的内容。ConfigMap 支持文本 data、Base64 binaryData 与 immutable；Secret 的值不会在列表中回显，查看明文与修改需要业务模块的写权限，相关访问会写入审计日志。"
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
        <Form form={form} layout="vertical" style={{ marginTop: 12 }} initialValues={{ namespace: 'default', keys: 1, type: 'Opaque', expires: '-', immutable: false }}>
          <Form.Item label="名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input /></Form.Item>
          <Form.Item label="命名空间" name="namespace" rules={[{ required: true, message: '请输入命名空间' }]}><Input /></Form.Item>
          <Form.Item label="集群" name="cluster" rules={[{ required: true, message: '请输入集群' }]}><Input /></Form.Item>
          {tab === 'sec' ? (
            <>
              <Form.Item label="类型" name="type"><Select options={['Opaque', 'kubernetes.io/tls', 'kubernetes.io/dockerconfigjson'].map((x) => ({ label: x, value: x }))} /></Form.Item>
              <Form.Item label="到期时间" name="expires"><Input placeholder="例如 2027-12-31 或 -" /></Form.Item>
              <Form.Item label="不可变（immutable）" name="immutable" extra="创建后不可修改 Secret 数据，也不能改回可变。">
                <Select options={[{ label: '否', value: false }, { label: '是', value: true }]} />
              </Form.Item>
            </>
          ) : (
            <>
              <Form.Item label="引用（手工登记）" name="usedBy"><Input placeholder="例如 gateway-api（仅作备注）" /></Form.Item>
              <Form.Item label="不可变（immutable）" name="immutable" extra="创建后不可修改 data/binaryData，也不能改回可变；Kubernetes 会永久拒绝内容更新。">
                <Select options={[{ label: '否', value: false }, { label: '是', value: true }]} />
              </Form.Item>
            </>
          )}
          <Form.Item label={tab === 'cm' ? '配置内容（JSON 键值）' : '密钥内容（JSON 键值，将写入 Secret）'}>
            <Input.TextArea rows={6} className="mono" value={configData} onChange={(e) => setConfigData(e.target.value)} placeholder='{"key":"value"}' />
          </Form.Item>
          {tab === 'cm' && (
            <Form.Item label="二进制数据 binaryData（JSON，值必须是 Base64）" extra="示例：&#123;&quot;blob.bin&quot;:&quot;AAECAw==&quot;&#125;">
              <Input.TextArea rows={5} className="mono" value={binaryData} onChange={(e) => setBinaryData(e.target.value)} placeholder='{"blob.bin":"AAECAw=="}' />
            </Form.Item>
          )}
        </Form>
      </Modal>
      <Modal
        title={`${tab === 'cm' ? '编辑 ConfigMap' : '编辑 Secret'} 内容 · ${editing?.namespace || ''}/${editing?.name || ''}`}
        open={Boolean(editing)}
        onCancel={() => setEditing(null)}
        onOk={saveContent}
        confirmLoading={savingContent}
        okButtonProps={{ disabled: editorImmutable || loadingContent }}
        okText="保存"
        cancelText="取消"
        destroyOnClose
        width={640}
      >
        <div className="muted" style={{ margin: '12px 0 6px', fontSize: 12 }}>
          {loadingContent
            ? '正在从集群读取当前内容…'
            : tab === 'cm'
              ? '以 JSON 对象形式编辑 data；binaryData 的值使用 Base64。保存后将整体替换 data/binaryData 对应对象的内容。'
              : '以 JSON 对象形式编辑全部键值，保存后将整体替换该对象的内容。'}
        </div>
        {editorImmutable && (
          <Alert type="warning" showIcon message={`该 ${tab === 'cm' ? 'ConfigMap' : 'Secret'} 已设为 immutable，内容只读，不能再次保存修改。`} style={{ marginBottom: 10 }} />
        )}
        <Input.TextArea rows={12} className="mono" style={{ fontSize: 12 }} value={editorText} onChange={(e) => setEditorText(e.target.value)} disabled={loadingContent || editorImmutable} />
        {tab === 'cm' && (
          <>
            <div className="muted" style={{ margin: '10px 0 6px', fontSize: 12 }}>binaryData（JSON，值为 Base64）</div>
            <Input.TextArea rows={5} className="mono" style={{ fontSize: 12 }} value={editorBinaryData} onChange={(e) => setEditorBinaryData(e.target.value)} disabled={loadingContent || editorImmutable} />
            <div style={{ marginTop: 10 }}>
              <span className="muted" style={{ marginRight: 8 }}>immutable</span>
              <Select
                value={editorImmutable}
                onChange={setEditorImmutable}
                disabled={loadingContent || editorImmutable}
                options={[{ label: '否', value: false }, { label: '是', value: true }]}
                style={{ width: 120 }}
              />
            </div>
          </>
        )}
        {tab === 'sec' && (
          <div style={{ marginTop: 10 }}>
            <span className="muted" style={{ marginRight: 8 }}>immutable</span>
            <Select
              value={editorImmutable}
              onChange={setEditorImmutable}
              disabled={loadingContent || editorImmutable}
              options={[{ label: '否', value: false }, { label: '是', value: true }]}
              style={{ width: 120 }}
            />
          </div>
        )}
      </Modal>
    </>
  )
}

// 自动扩缩容统一指标：CPU占用率、内存占用率、IO读取占用（单位均为 %）。
// IO 读取占用目前没有指标来源，评估时会被跳过；在选项里明确标注，避免误以为它会参与扩缩容。
const METRIC_OPTIONS = [
  { label: 'CPU占用率', value: 'CPU占用率' },
  { label: '内存占用率', value: '内存占用率' },
  { label: 'IO读取占用（暂无采集，评估时跳过）', value: 'IO读取占用' },
]
const metricUnit = () => '%'
const summarizeMetrics = (metrics = []) =>
  metrics
    .map((m) => `${m.type} ${m.current}${metricUnit(m.type)}/${m.threshold}${metricUnit(m.type)}→${m.target}副本`)
    .join('；')

function defaultMetric() {
  // current 是评估时由 metrics-server 回填的展示值，不是用户输入；初始为 0。
  return { type: 'CPU占用率', current: 0, threshold: 70, target: 5, enabled: true }
}

export function Autoscaling() {
  const [open, setOpen] = useState(false)
  const [editing, setEditing] = useState(null)
  const [submitting, setSubmitting] = useState(false)
  const [evaluatingId, setEvaluatingId] = useState(null)
  const [stats, setStats] = useState({ count: 0, scaling: 0, clusters: 0 })
  const [form] = Form.useForm()

  const computeStats = (rows) => {
    setStats({
      count: rows.length,
      scaling: rows.filter((r) => r.status === 'Scaling').length,
      clusters: new Set(rows.map((r) => r.cluster).filter(Boolean)).size,
    })
  }

  const openCreate = () => {
    setEditing(null)
    form.setFieldsValue({
      name: '', namespace: 'default', cluster: useAppStore.getState().clusterId || '', target: 'Deployment/',
      min: 2, max: 10, current: 2, metrics: [defaultMetric()],
    })
    setOpen(true)
  }

  const openEdit = (row) => {
    setEditing(row)
    const metrics = Array.isArray(row.metrics) && row.metrics.length
      ? row.metrics.map((m) => ({
          type: m.type || 'CPU占用率',
          current: Number(m.current) || 0,
          threshold: Number(m.threshold) || 0,
          target: Number(m.target) || 1,
          enabled: m.enabled !== false,
        }))
      : [defaultMetric()]
    form.setFieldsValue({
      name: row.name || '',
      namespace: row.namespace || 'default',
      cluster: row.cluster || useAppStore.getState().clusterId || '',
      target: row.target || '',
      min: Number(row.min) || 1,
      max: Number(row.max) || 10,
      current: Number(row.current) || 1,
      metrics,
    })
    setOpen(true)
  }

  const normalizeMetrics = (metrics) =>
    (metrics || []).map((m) => ({
      type: m.type || 'CPU占用率',
      current: Number(m.current) || 0,
      threshold: Number(m.threshold) || 0,
      target: Number(m.target) || 1,
      enabled: m.enabled !== false,
    }))

  const evaluateHpa = async (row, { silent = false } = {}) => {
    try {
      const res = await runResourceAction('config', 'hpas', row, 'evaluate')
      if (!silent) {
        if (res.scaled) {
          message.success(`评估完成：已从 ${res.from} 副本扩缩至 ${res.to} 副本`)
        } else if (res.skipped?.length) {
          message.warning(`评估完成：${res.reason || '部分指标暂无采集数据'}`)
        } else {
          message.success(`评估完成：${res.reason || '所有指标未超过阈值'}`)
        }
      }
      return res
    } catch (err) {
      if (!silent) message.error(err.message || '评估失败')
      return null
    }
  }

  const handleEvaluate = async (row) => {
    setEvaluatingId(row._id)
    await evaluateHpa(row)
    setEvaluatingId(null)
  }

  const submit = async () => {
    let v
    try {
      v = await form.validateFields()
    } catch {
      return
    }
    setSubmitting(true)
    try {
      const metrics = normalizeMetrics(v.metrics)
      const payload = {
        name: v.name,
        namespace: v.namespace,
        cluster: v.cluster,
        target: v.target,
        min: Number(v.min) || 1,
        max: Number(v.max) || 1,
        current: Number(v.current) || 0,
        metrics,
        metric: summarizeMetrics(metrics),
      }
      if (editing) {
        const updated = await updateResource('config', 'hpas', editing, payload)
        message.success('HPA 策略已更新')
        await evaluateHpa(updated, { silent: false })
      } else {
        const created = await createResource('config', 'hpas', { ...payload, status: 'Stable' })
        message.success('HPA 已创建')
        await evaluateHpa(created, { silent: false })
      }
      setOpen(false)
      form.resetFields()
      setEditing(null)
    } catch (err) {
      message.error(err.message || (editing ? '更新失败' : '创建失败'))
    } finally {
      setSubmitting(false)
    }
  }

  const columns = [
    { title: 'HPA 名称', dataIndex: 'name', render: (v, r) => <div><div style={{ fontWeight: 600 }}>{v}</div><div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.cluster}</div></div> },
    { title: '目标负载', dataIndex: 'target', render: (v) => <span className="mono">{v}</span> },
    { title: '副本范围', key: 'range', render: (_, r) => <span>{r.min} ~ {r.max}</span> },
    { title: '当前副本', dataIndex: 'current', render: (v) => <b style={{ fontSize: 15 }}>{v}</b> },
    {
      title: '指标策略',
      dataIndex: 'metrics',
      render: (v, r) => {
        const metrics = Array.isArray(v) ? v : []
        if (!metrics.length) return <span>{r.metric || '-'}</span>
        return (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
            {metrics.map((m, idx) => {
              const exceeded = Number(m.current) > Number(m.threshold)
              return (
                <span
                  key={idx}
                  className="tag-soft mono"
                  style={{
                    fontSize: 12,
                    whiteSpace: 'nowrap',
                    color: exceeded ? '#d9534f' : undefined,
                    borderColor: exceeded ? '#f3c2c2' : undefined,
                    background: exceeded ? '#fdf1f1' : undefined,
                  }}
                >
                  {m.type} {m.current}{metricUnit(m.type)} / 阈值 {m.threshold}{metricUnit(m.type)} → {m.target} 副本
                </span>
              )
            })}
          </div>
        )
      },
    },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    {
      title: '最近扩缩',
      dataIndex: 'lastScaleReason',
      width: 230,
      render: (v, r) => (v ? (
        <div>
          <div style={{ fontSize: 12 }}>{v}</div>
          <div className="muted" style={{ fontSize: 12 }}>{r.lastScaleAt || r.evaluatedAt || '-'}</div>
        </div>
      ) : <span className="muted">-</span>),
    },
    {
      title: '操作',
      key: 'op',
      fixed: 'right',
      render: (_, r) => (
        <div style={{ display: 'flex' }}>
          <Button type="link" size="small" loading={evaluatingId === r._id} onClick={() => handleEvaluate(r)}>立即评估</Button>
          <RowActions
            items={['查看 YAML', '编辑策略', '删除']}
            resource={{ module: 'config', resource: 'hpas', row: r }}
            onAction={(label) => {
              if (label === '编辑策略') {
                openEdit(r)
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
      <PageHead
        title="弹性伸缩"
        desc="按 CPU / 内存使用率自动扩容：指标超过阈值时把目标 Deployment 调整到规则指定的副本数（只扩不缩，需安装 metrics-server）。"
        extra={<Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>创建 HPA</Button>}
      />
      <div className="grid stat-grid" style={{ gridTemplateColumns: 'repeat(3, minmax(0, 1fr))', marginBottom: 14 }}>
        <section className="panel mini-card"><div className="label">HPA 策略</div><div className="value">{stats.count}</div><div className="foot">来自 HPA 配置表</div></section>
        <section className="panel mini-card"><div className="label">正在扩容</div><div className="value">{stats.scaling}</div><div className="foot">状态为 Scaling 的策略</div></section>
        <section className="panel mini-card"><div className="label">覆盖集群</div><div className="value">{stats.clusters}</div><div className="foot">配置了 HPA 的集群数</div></section>
      </div>
      <div className="panel table-panel">
        <ServerTable module="config" resource="hpas" columns={columns} pagination={false} onData={computeStats} />
      </div>
      <Modal
        title={editing ? '编辑扩缩容策略' : '创建 HPA'}
        open={open}
        onCancel={() => { setOpen(false); setEditing(null) }}
        onOk={submit}
        confirmLoading={submitting}
        okText={editing ? '保存' : '创建'}
        cancelText="取消"
        width={720}
        forceRender
      >
        <Form form={form} layout="vertical" style={{ marginTop: 12, maxHeight: 560, overflow: 'auto', paddingRight: 6 }}>
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr', marginBottom: 0 }}>
            <Form.Item label="HPA 名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input /></Form.Item>
            <Form.Item label="目标负载" name="target" rules={[{ required: true, message: '请输入目标负载' }]}><Input placeholder="Deployment/app" /></Form.Item>
            <Form.Item label="命名空间" name="namespace" rules={[{ required: true, message: '请输入命名空间' }]}><Input /></Form.Item>
            <Form.Item label="集群" name="cluster" rules={[{ required: true, message: '请输入集群' }]}><Input /></Form.Item>
          </div>
          <div className="grid" style={{ gridTemplateColumns: 'repeat(3, 1fr)', gap: 12 }}>
            <Form.Item label="最小副本" name="min"><InputNumber style={{ width: '100%' }} min={1} /></Form.Item>
            <Form.Item label="最大副本" name="max"><InputNumber style={{ width: '100%' }} min={1} /></Form.Item>
            <Form.Item label="当前副本" name="current"><InputNumber style={{ width: '100%' }} min={0} /></Form.Item>
          </div>
          <Form.List name="metrics">
            {(fields, { add, remove }) => (
              <div>
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 8 }}>
                  <b>扩缩容指标规则</b>
                  <Button size="small" icon={<PlusOutlined />} onClick={() => add(defaultMetric())}>添加指标</Button>
                </div>
                <div style={{ display: 'flex', gap: 8, fontSize: 12, color: '#5b6875', marginBottom: 4 }}>
                  <span style={{ width: 120 }}>指标</span>
                  <span style={{ width: 95 }}>当前值(%)（评估回填）</span>
                  <span style={{ width: 95 }}>阈值(%)</span>
                  <span style={{ width: 105 }}>目标副本</span>
                </div>
                {fields.map((field) => (
                  <div key={field.key} className="hpa-metric-row" style={{ display: 'flex', gap: 8, alignItems: 'flex-start', marginBottom: 8 }}>
                    <Form.Item name={[field.name, 'type']} rules={[{ required: true, message: '选择指标' }]} style={{ marginBottom: 0, width: 120 }}>
                      <Select options={METRIC_OPTIONS} />
                    </Form.Item>
                    <Form.Item name={[field.name, 'current']} style={{ marginBottom: 0, width: 95 }}>
                      <InputNumber style={{ width: '100%' }} min={0} placeholder="评估后回填" disabled />
                    </Form.Item>
                    <Form.Item name={[field.name, 'threshold']} rules={[{ required: true, message: '阈值' }]} style={{ marginBottom: 0, width: 95 }}>
                      <InputNumber style={{ width: '100%' }} min={0} placeholder="阈值" />
                    </Form.Item>
                    <Form.Item name={[field.name, 'target']} rules={[{ required: true, message: '目标副本' }]} style={{ marginBottom: 0, width: 105 }}>
                      <InputNumber style={{ width: '100%' }} min={1} placeholder="目标副本" />
                    </Form.Item>
                    <Button type="text" danger disabled={fields.length <= 1} onClick={() => remove(field.name)}>删除</Button>
                  </div>
                ))}
                <div className="muted" style={{ fontSize: 12, marginTop: 4 }}>
                  指标当前值来自 metrics-server 的实时采集，每 30 秒自动评估；超过阈值时调整到该规则指定的目标副本数（只扩不缩），多条规则命中取最大目标并受最小/最大副本限制。没有采集数据的指标会被跳过。
                </div>
              </div>
            )}
          </Form.List>
        </Form>
      </Modal>
    </>
  )
}
