import { useCallback, useEffect, useRef, useState } from 'react'
import { Button, message, Tabs, Modal, Badge, InputNumber, Input, Form, Select } from 'antd'
import { RocketOutlined, CloudUploadOutlined, PlayCircleOutlined } from '@ant-design/icons'
import {
  DataTablePage,
  PageHead,
  Panel,
  StatusTag,
  RowActions,
  ServerTable,
  doAction,
  showActionOutput,
  SystemNamespaceTag,
  SystemReadOnlyAction,
  SystemFilterSwitch,
  useShowSystem,
  isSystemNamespace,
} from '../components/ui.jsx'
import { createResource, fetchAll, listResource, request, resourceFetcher, runResourceAction, updateResource } from '../api/client'
import {
  WorkloadAdvancedFields,
  WorkloadConfigModal,
  WorkloadControllerFields,
  workloadAdvancedDefaults,
  workloadAdvancedPayload,
  workloadControllerPayload,
} from '../components/workload_spec.jsx'
import { useAppStore } from '../store/useAppStore'

const fetchDeployments = resourceFetcher('workload', 'deployments')
const fetchPods = resourceFetcher('workload', 'pods')

/** 从“就绪/期望”副本文本中取出期望副本数，作为扩缩容弹窗的初始值。 */
const desiredOf = (replicas) => {
  const parts = String(replicas ?? '').split('/')
  const n = Number((parts[1] ?? parts[0] ?? '').trim())
  return Number.isFinite(n) && n >= 0 ? n : 1
}
const nowStr = () => new Date().toLocaleString('sv-SE')

async function showLogs(module, resource, row, action, title) {
  try {
    const res = await runResourceAction(module, resource, row, action)
    const lines = res.lines || res.output || [JSON.stringify(res, null, 2)]
    Modal.info({
      title: `${title} · ${res.name || res.pod || row?.name || ''}`,
      width: 720,
      okText: '关闭',
      content: (
        <pre className="mono" style={{ margin: 0, whiteSpace: 'pre-wrap', fontSize: 12, maxHeight: 400, overflow: 'auto' }}>
          {lines.join('\n')}
        </pre>
      ),
    })
  } catch (err) {
    message.error(err.message || `${title}获取失败`)
  }
}

const deployYamlHint = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: <名称>
  namespace: default
spec:
  replicas: 1
  template:
    spec:
      containers:
        - name: app
          image: <镜像地址>
`

export function Deployments() {
  const [showSystem, setShowSystem] = useShowSystem()
  const [createOpen, setCreateOpen] = useState(false)
  const [createForm] = Form.useForm()
  const [creating, setCreating] = useState(false)
  const [namespaces, setNamespaces] = useState([])
  const [yamlOpen, setYamlOpen] = useState(false)
  const [yamlText, setYamlText] = useState('')
  const [yamlSubmitting, setYamlSubmitting] = useState(false)
  const [yamlCluster, setYamlCluster] = useState('')

  const openCreate = async () => {
    const cluster = useAppStore.getState().clusterId || ''
    createForm.setFieldsValue({
      ...workloadAdvancedDefaults('app'),
      name: '',
      namespace: 'default',
      cluster,
      image: 'nginx:1.25',
      replicas: 1,
    })
    setCreateOpen(true)
    try {
      const res = await request('/workload/namespaces', { params: { cluster } })
      const list = Array.isArray(res.data) ? res.data : []
      setNamespaces(list)
      if (list.length) {
        const selected = createForm.getFieldValue('namespace')
        if (!list.includes(selected)) {
          createForm.setFieldsValue({ namespace: list.includes('default') ? 'default' : list[0] })
        }
      }
    } catch (err) {
      message.error(err.message || '读取集群命名空间失败')
    }
  }

  const submitCreate = async () => {
    let v
    try {
      v = await createForm.validateFields()
    } catch {
      return
    }
    let advanced
    try {
      advanced = {
        ...workloadAdvancedPayload(v),
        ...workloadControllerPayload(v, 'deployments'),
      }
    } catch (err) {
      message.error(err.message || '高级容器配置格式无效')
      return
    }
    setCreating(true)
    try {
      const created = await createResource('workload', 'deployments', {
        name: v.name.trim(),
        namespace: v.namespace,
        cluster: v.cluster.trim(),
        image: v.image.trim(),
        replicas: Number(v.replicas) || 0,
        ...advanced,
      })
      message.success(`Deployment 已部署到集群，当前状态：${created?.status || 'Updating'}`)
      setCreateOpen(false)
      createForm.resetFields()
    } catch (err) {
      message.error(err.message || '创建 Deployment 失败')
    } finally {
      setCreating(false)
    }
  }

  const fetchDeploymentsFiltered = useCallback(async (params) => {
    if (showSystem) return fetchDeployments(params)
    const all = await fetchAll('workload', 'deployments', {
      keyword: params.keyword,
      sortField: params.sortField,
      sortOrder: params.sortOrder,
      filters: params.filters,
    })
    const rows = all.filter((r) => !isSystemNamespace(r.namespace))
    const start = (params.page - 1) * params.pageSize
    return { data: rows.slice(start, start + params.pageSize), total: rows.length }
  }, [showSystem])
  const submitYaml = async () => {
    if (!yamlText.trim()) {
      message.warning('请输入 YAML')
      return
    }
    setYamlSubmitting(true)
    try {
      // 集群级接口必须显式带 cluster 参数，否则集群受限账号会被网关拒绝。
      const cluster = yamlCluster || useAppStore.getState().clusterId || ''
      const res = await request('/workload/yaml', { method: 'POST', body: { yaml: yamlText, cluster }, params: cluster ? { cluster } : undefined })
      if (res?.applied) {
        message.success(`已应用 ${res.applied} 个资源：${(res.resources || []).slice(0, 3).join('、')}${res.applied > 3 ? ' 等' : ''}`)
      }
      window.dispatchEvent(new Event('kcloudde:data-changed'))
      setYamlOpen(false)
      setYamlText('')
    } catch (err) {
      message.error(err.message || 'YAML 导入失败')
    } finally {
      setYamlSubmitting(false)
    }
  }
  const [scaleRow, setScaleRow] = useState(null)
  const [scaleVal, setScaleVal] = useState(1)
  const [scaleMetrics, setScaleMetrics] = useState({ cpu: 0, mem: 0, io: 0 })
  const [imageRow, setImageRow] = useState(null)
  const [imageTarget, setImageTarget] = useState('deployments')
  const [imageVal, setImageVal] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const [configRow, setConfigRow] = useState(null)

  const submitScale = async () => {
    setSubmitting(true)
    const ok = await doAction(
      'workload',
      'deployments',
      scaleRow,
      'scale',
      {
        replicas: scaleVal,
        metrics: {
          cpu: Number(scaleMetrics.cpu) || 0,
          mem: Number(scaleMetrics.mem) || 0,
          io: Number(scaleMetrics.io) || 0,
        },
      },
      '扩缩容成功',
    )
    setSubmitting(false)
    if (ok) setScaleRow(null)
  }

  const submitImage = async () => {
    if (!imageVal.trim()) {
      message.warning('请输入镜像地址')
      return
    }
    setSubmitting(true)
    let ok = false
    try {
      if (imageTarget === 'deployments') {
        await runResourceAction('workload', 'deployments', imageRow, 'image', { image: imageVal.trim() })
      } else {
        // 只提交镜像字段：整行回传会把“就绪/期望”副本数等展示值一并写回，后端可能把它当成扩缩容指令。
        await updateResource('workload', imageTarget, imageRow, { image: imageVal.trim() })
      }
      message.success('镜像已更新')
      ok = true
    } catch (err) {
      message.error(err.message || '镜像更新失败')
    }
    setSubmitting(false)
    if (ok) setImageRow(null)
  }

  const columns = [
    {
      title: '名称',
      dataIndex: 'name',
      render: (v, r) => (
        <div>
          <div style={{ display: 'flex', alignItems: 'center' }}>
            <span style={{ fontWeight: 600 }}>{v}</span>
            <SystemNamespaceTag namespace={r.namespace} />
          </div>
          <div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.cluster}</div>
        </div>
      ),
    },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    {
      title: '副本',
      dataIndex: 'replicas',
      render: (v) => {
        const [a, b] = String(v).split('/').map(Number)
        return <Badge status={a === b ? 'success' : 'warning'} text={<span style={{ fontSize: 13 }}>{v}</span>} />
      },
    },
    { title: '镜像', dataIndex: 'image', render: (v) => <span className="mono">{v}</span> },
    { title: 'CPU 请求 / 限制', dataIndex: 'cpu' },
    { title: '内存请求 / 限制', dataIndex: 'mem' },
    {
      title: '自动扩缩容指标',
      key: 'scaleMetrics',
      render: (_, r) => {
        const m = r.metrics
        if (!m || typeof m !== 'object') return <span className="muted">未设置</span>
        return (
          <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
            <span className="tag-soft mono" style={{ fontSize: 12 }}>CPU占用率 {m.cpu ?? 0}%</span>
            <span className="tag-soft mono" style={{ fontSize: 12 }}>内存占用率 {m.mem ?? 0}%</span>
            <span className="tag-soft mono" style={{ fontSize: 12 }}>IO读取占用 {m.io ?? 0}%</span>
          </div>
        )
      },
    },
    { title: '更新时间', dataIndex: 'updated', render: (v) => <span className="muted">{v}</span> },
    {
      title: '操作',
      key: 'op',
      fixed: 'right',
      render: (_, r) => {
        if (isSystemNamespace(r.namespace)) {
          return <SystemReadOnlyAction />
        }
        return (
          <div style={{ display: 'flex' }}>
            <Button
              type="link"
              size="small"
              onClick={() => {
                setScaleRow(r)
                setScaleVal(desiredOf(r.replicas))
                const m = r.metrics && typeof r.metrics === 'object' ? r.metrics : {}
                setScaleMetrics({
                  cpu: Number(m.cpu) || 0,
                  mem: Number(m.mem) || 0,
                  io: Number(m.io) || 0,
                })
              }}
            >
              扩缩容
            </Button>
            <RowActions
              items={['查看 YAML', '编辑配置', '编辑镜像', '查看日志', '重启', '回滚版本', '删除']}
              resource={{ module: 'workload', resource: 'deployments', row: r }}
              actionMap={{ 重启: 'restart', 回滚版本: 'rollback' }}
              onAction={(label) => {
                if (label === '编辑配置') {
                  setConfigRow(r)
                  return true
                }
                if (label === '编辑镜像') {
                  setImageRow(r)
                  setImageTarget('deployments')
                  setImageVal(r.image || '')
                  return true
                }
                if (label === '查看日志') {
                  showLogs('workload', 'deployments', r, 'logs', '负载日志')
                  return true
                }
                return false
              }}
            />
          </div>
        )
      },
    },
  ]
  return (
    <>
      <DataTablePage
        title="无状态负载"
        desc="管理 Deployment，支持创建、扩缩容、滚动更新、版本回滚与 YAML 在线编辑。"
        fetchData={fetchDeploymentsFiltered}
        module="workload"
        resource="deployments"
        columns={columns}
        searchPlaceholder="搜索负载 / 命名空间 / 镜像"
        filters={[{ key: 'cluster', label: '集群' }, { key: 'status', label: '状态' }, { key: 'namespace', label: '命名空间' }]}
        extra={
          <>
            <SystemFilterSwitch checked={showSystem} onChange={setShowSystem} />
            <Button icon={<CloudUploadOutlined />} onClick={() => { setYamlCluster(useAppStore.getState().clusterId || ''); setYamlOpen(true) }}>YAML 导入</Button>
          </>
        }
        createText="创建 Deployment"
        onCreate={openCreate}
      />
      <Modal
        title={`扩缩容 · ${scaleRow?.name || ''}`}
        open={Boolean(scaleRow)}
        onCancel={() => setScaleRow(null)}
        onOk={submitScale}
        confirmLoading={submitting}
        okText="确认"
        cancelText="取消"
        width={500}
        destroyOnClose
      >
        <div style={{ margin: '12px 0 4px' }}>目标副本数</div>
        <InputNumber min={0} max={1000} value={scaleVal} onChange={(v) => setScaleVal(v ?? 0)} style={{ width: '100%' }} />
        <div style={{ margin: '16px 0 8px', fontWeight: 600 }}>自动扩缩容指标</div>
        <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
          {[
            { key: 'cpu', label: 'CPU占用率' },
            { key: 'mem', label: '内存占用率' },
            { key: 'io', label: 'IO读取占用' },
          ].map(({ key, label }) => (
            <div key={key} style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
              <span style={{ width: 110, color: '#5b6875' }}>{label}</span>
              <InputNumber
                min={0}
                max={100}
                value={scaleMetrics[key]}
                onChange={(v) => setScaleMetrics((s) => ({ ...s, [key]: v ?? 0 }))}
                style={{ flex: 1 }}
                addonAfter="%"
              />
            </div>
          ))}
        </div>
      </Modal>
      <Modal
        title={`编辑镜像 · ${imageRow?.name || ''}`}
        open={Boolean(imageRow)}
        onCancel={() => setImageRow(null)}
        onOk={submitImage}
        confirmLoading={submitting}
        okText="更新"
        cancelText="取消"
        destroyOnClose
      >
        <div style={{ margin: '12px 0 4px' }}>镜像地址</div>
        <Input value={imageVal} onChange={(e) => setImageVal(e.target.value)} placeholder="registry.local/app:v1.0.0" />
      </Modal>
      <Modal
        title="创建 Deployment"
        open={createOpen}
        onCancel={() => setCreateOpen(false)}
        onOk={submitCreate}
        confirmLoading={creating}
        okText="部署"
        cancelText="取消"
        width={780}
        forceRender
      >
        <Form form={createForm} layout="vertical" style={{ marginTop: 12, maxHeight: 620, overflow: 'auto', paddingRight: 6 }}>
          <Form.Item label="名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input placeholder="例如 web" /></Form.Item>
          <Form.Item label="命名空间" name="namespace" rules={[{ required: true, message: '请选择命名空间' }]}>
            <Select showSearch options={namespaces.map((n) => ({ label: n, value: n }))} placeholder="选择集群中已存在的命名空间" />
          </Form.Item>
          <Form.Item label="集群" name="cluster" rules={[{ required: true, message: '请输入集群' }]}><Input /></Form.Item>
          <Form.Item label="镜像" name="image" rules={[{ required: true, message: '请输入镜像' }]}><Input placeholder="nginx:1.25" /></Form.Item>
          <Form.Item label="副本数" name="replicas" rules={[{ required: true, message: '请输入副本数' }]}><InputNumber min={0} max={100} style={{ width: '100%' }} /></Form.Item>
          <WorkloadAdvancedFields containerName="app" />
          <WorkloadControllerFields kind="deployments" />
        </Form>
      </Modal>
      <Modal
        title="通过 YAML 导入资源"
        open={yamlOpen}
        onCancel={() => setYamlOpen(false)}
        onOk={submitYaml}
        confirmLoading={yamlSubmitting}
        okText="导入"
        cancelText="取消"
        width={640}
      >
        <Form layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="集群" name="yamlCluster" rules={[{ required: true, message: '请输入集群' }]}><Input value={yamlCluster} onChange={(e) => setYamlCluster(e.target.value)} /></Form.Item>
        </Form>
        <Input.TextArea rows={12} className="mono" value={yamlText} placeholder={deployYamlHint} onChange={(e) => setYamlText(e.target.value)} style={{ marginTop: 12 }} />
      </Modal>
      <WorkloadConfigModal row={configRow} resource="deployments" onClose={() => setConfigRow(null)} />
    </>
  )
}

export function Pods() {
  const [terminalPod, setTerminalPod] = useState(null)
  const [showSystem, setShowSystem] = useShowSystem()
  const fetchPodsFiltered = useCallback(async (params) => {
    if (showSystem) return fetchPods(params)
    const all = await fetchAll('workload', 'pods', {
      keyword: params.keyword,
      sortField: params.sortField,
      sortOrder: params.sortOrder,
      filters: params.filters,
    })
    const rows = all.filter((r) => !isSystemNamespace(r.namespace))
    const start = (params.page - 1) * params.pageSize
    return { data: rows.slice(start, start + params.pageSize), total: rows.length }
  }, [showSystem])
  const columns = [
    {
      title: 'Pod',
      dataIndex: 'name',
      sorter: true,
      render: (v, r) => (
        <div>
          <div style={{ display: 'flex', alignItems: 'center' }}>
            <span className="mono" style={{ fontWeight: 600 }}>{v}</span>
            <SystemNamespaceTag namespace={r.namespace} />
          </div>
          <div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.node}</div>
        </div>
      ),
    },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '重启次数', dataIndex: 'restarts', sorter: true, render: (v) => <span style={{ color: v > 3 ? '#d9534f' : undefined, fontWeight: v > 3 ? 600 : 400 }}>{v}</span> },
    { title: 'IP', dataIndex: 'ip', render: (v) => <span className="mono">{v}</span> },
    { title: 'CPU', dataIndex: 'cpu' },
    { title: '内存', dataIndex: 'mem' },
    { title: '运行时长', dataIndex: 'age' },
    { title: '镜像', dataIndex: 'image', render: (v) => <span className="mono" style={{ fontSize: 12 }}>{v}</span> },
    {
      title: '操作',
      key: 'op',
      fixed: 'right',
      render: (_, r) => {
        if (isSystemNamespace(r.namespace)) {
          return <SystemReadOnlyAction />
        }
        return (
          <div style={{ display: 'flex' }}>
            <Button type="link" size="small" onClick={() => setTerminalPod(r)}>交互终端</Button>
            <Button type="link" size="small" onClick={() => showLogs('workload', 'pods', r, 'terminal', '容器信息（执行只读命令 id; hostname）')}>容器信息</Button>
            <Button type="link" size="small" onClick={() => showLogs('workload', 'pods', r, 'logs', 'Pod 日志（最近 200 行）')}>日志</Button>
            <RowActions
              items={['查看 YAML', '查看事件', '重启 Pod', '删除']}
              resource={{ module: 'workload', resource: 'pods', row: r }}
              actionMap={{ '重启 Pod': 'restart' }}
              onAction={async (label) => {
                if (label === '查看事件') {
                  await showActionOutput('workload', 'pods', r, 'events', 'Pod 事件')
                  return true
                }
                return false
              }}
            />
          </div>
        )
      },
    },
  ]
  return (
    <>
      <DataTablePage
        title="Pod 管理"
        desc="查看全部 Pod 的运行状态、重启次数与资源使用，支持终端、日志、事件排查。"
        fetchData={fetchPodsFiltered}
        module="workload"
        resource="pods"
        columns={columns}
        searchPlaceholder="搜索 Pod / 节点 / IP"
        filters={[{ key: 'status', label: '状态' }, { key: 'namespace', label: '命名空间' }, { key: 'node', label: '节点' }]}
        extra={<SystemFilterSwitch checked={showSystem} onChange={setShowSystem} />}
      />
      <PodTerminalModal pod={terminalPod} onClose={() => setTerminalPod(null)} />
    </>
  )
}

export function StatefulAndDaemon() {
  const [showSystem, setShowSystem] = useShowSystem()
  const [createOpen, setCreateOpen] = useState(false)
  const [createKind, setCreateKind] = useState('statefulsets')
  const [createForm] = Form.useForm()
  const [submittingCreate, setSubmittingCreate] = useState(false)
  const submitCreateWorkload = async () => {
    let v
    try {
      v = await createForm.validateFields()
    } catch {
      return
    }
    let advanced
    try {
      advanced = {
        ...workloadAdvancedPayload(v),
        ...workloadControllerPayload(v, createKind),
      }
    } catch (err) {
      message.error(err.message || '高级容器配置格式无效')
      return
    }
    setSubmittingCreate(true)
    try {
      if (createKind === 'statefulsets') {
        const n = v.replicas ?? 1
        await createResource('workload', 'statefulsets', {
          name: v.name, namespace: v.namespace, cluster: v.cluster, image: v.image, status: 'Running',
          replicas: `${n}/${n}`, storage: v.storage || '10 Gi × 1', updated: nowStr(),
          ...advanced,
        })
      } else {
        await createResource('workload', 'daemonsets', {
          name: v.name, namespace: v.namespace, cluster: v.cluster, image: v.image, status: 'Running',
          desired: v.desired ?? 1, ready: v.desired ?? 1,
          ...advanced,
        })
      }
      message.success('负载已创建')
      setCreateOpen(false)
      createForm.resetFields()
    } catch (err) {
      message.error(err.message || '创建失败')
    } finally {
      setSubmittingCreate(false)
    }
  }
  const [scaleRow, setScaleRow] = useState(null)
  const [scaleVal, setScaleVal] = useState(1)
  const [submitting, setSubmitting] = useState(false)
  const [statefulScaleRow, setStatefulScaleRow] = useState(null)
  const [statefulScaleVal, setStatefulScaleVal] = useState(1)
  // 编辑镜像的状态必须声明在本组件内：之前借用的是 Deployments 组件里的 setter，点击后只会抛 ReferenceError。
  const [imageRow, setImageRow] = useState(null)
  const [imageTarget, setImageTarget] = useState('statefulsets')
  const [imageVal, setImageVal] = useState('')
  const [configRow, setConfigRow] = useState(null)
  const [configResource, setConfigResource] = useState('statefulsets')

  const submitScale = async () => {
    setSubmitting(true)
    const ok = await doAction('workload', 'statefulsets', statefulScaleRow, 'scale', { replicas: statefulScaleVal }, '扩缩容成功')
    setSubmitting(false)
    if (ok) setStatefulScaleRow(null)
  }

  const submitImage = async () => {
    if (!imageVal.trim()) {
      message.warning('请输入镜像地址')
      return
    }
    setSubmitting(true)
    let ok = false
    try {
      // 只提交镜像字段：后端 BeforeUpdate 会据此更新 Pod 模板，并保持集群中的期望副本数不变。
      await updateResource('workload', imageTarget, imageRow, { image: imageVal.trim() })
      message.success('镜像已更新')
      ok = true
    } catch (err) {
      message.error(err.message || '镜像更新失败')
    }
    setSubmitting(false)
    if (ok) setImageRow(null)
  }

  const stsCols = [
    { title: '名称', dataIndex: 'name', render: (v, r) => <div><div style={{ display: 'flex', alignItems: 'center' }}><span style={{ fontWeight: 600 }}>{v}</span><SystemNamespaceTag namespace={r.namespace} /></div><div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.cluster}</div></div> },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '副本', dataIndex: 'replicas' },
    { title: '存储', dataIndex: 'storage' },
    { title: '镜像', dataIndex: 'image', render: (v) => <span className="mono">{v}</span> },
    { title: '更新时间', dataIndex: 'updated', render: (v) => <span className="muted">{v}</span> },
    {
      title: '操作',
      key: 'op',
      render: (_, r) => (isSystemNamespace(r.namespace)
        ? <SystemReadOnlyAction />
        : (
          <RowActions
            items={['查看 YAML', '编辑配置', '扩缩容', '编辑镜像', '重启', '删除']}
            resource={{ module: 'workload', resource: 'statefulsets', row: r }}
            actionMap={{ 重启: 'restart' }}
            onAction={(label) => {
              if (label === '编辑配置') {
                setConfigRow(r)
                setConfigResource('statefulsets')
                return true
              }
              if (label === '扩缩容') {
                setStatefulScaleRow(r)
                setStatefulScaleVal(desiredOf(r.replicas))
                return true
              }
              if (label === '编辑镜像') {
                setImageRow(r)
                setImageTarget('statefulsets')
                setImageVal(r.image || '')
                return true
              }
              return false
            }}
          />
        )),
    },
  ]
  const dsCols = [
    { title: '名称', dataIndex: 'name', render: (v, r) => <div><div style={{ display: 'flex', alignItems: 'center' }}><span style={{ fontWeight: 600 }}>{v}</span><SystemNamespaceTag namespace={r.namespace} /></div><div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.cluster}</div></div> },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '期望 / 就绪', dataIndex: 'desired', render: (v, r) => <span>{r.ready} / {v}</span> },
    { title: '镜像', dataIndex: 'image', render: (v) => <span className="mono">{v}</span> },
    { title: '操作', key: 'op', render: (_, r) => (isSystemNamespace(r.namespace)
      ? <SystemReadOnlyAction />
      : <RowActions items={['查看 YAML', '编辑配置', '滚动重启', '编辑镜像', '删除']} resource={{ module: 'workload', resource: 'daemonsets', row: r }} actionMap={{ 滚动重启: 'restart' }} onAction={(label) => { if (label === '编辑配置') { setConfigRow(r); setConfigResource('daemonsets'); return true } if (label === '编辑镜像') { setImageRow(r); setImageTarget('daemonsets'); setImageVal(r.image || ''); return true } return false }} />) },
  ]
  const filterRow = (r) => showSystem || !isSystemNamespace(r.namespace)
  const tabs = [
    {
      key: 'sts',
      label: 'StatefulSet',
      children: <ServerTable module="workload" resource="statefulsets" columns={stsCols} pagination={false} filterRow={filterRow} />,
    },
    {
      key: 'ds',
      label: 'DaemonSet',
      children: <ServerTable module="workload" resource="daemonsets" columns={dsCols} pagination={false} filterRow={filterRow} />,
    },
  ]
  return (
    <>
      <PageHead
        title="有状态与守护负载"
        desc="管理需要稳定存储和网络标识的 StatefulSet，以及每个节点运行一份的 DaemonSet。"
        extra={
          <>
            <SystemFilterSwitch checked={showSystem} onChange={setShowSystem} />
            <Button type="primary" onClick={() => setCreateOpen(true)}>创建负载</Button>
          </>
        }
      />
      <div className="panel table-panel" style={{ padding: '6px 12px 10px' }}>
        <Tabs items={tabs} />
      </div>
      <Modal
        title={`扩缩容 · ${statefulScaleRow?.name || ''}`}
        open={Boolean(statefulScaleRow)}
        onCancel={() => setStatefulScaleRow(null)}
        onOk={submitScale}
        confirmLoading={submitting}
        okText="确认"
        cancelText="取消"
        destroyOnClose
      >
        <div style={{ margin: '12px 0 4px' }}>目标副本数</div>
        <InputNumber min={0} max={1000} value={statefulScaleVal} onChange={(v) => setStatefulScaleVal(v ?? 0)} style={{ width: '100%' }} />
      </Modal>
      <Modal
        title={`编辑镜像 · ${imageRow?.name || ''}`}
        open={Boolean(imageRow)}
        onCancel={() => setImageRow(null)}
        onOk={submitImage}
        confirmLoading={submitting}
        okText="更新"
        cancelText="取消"
        destroyOnClose
      >
        <div style={{ margin: '12px 0 4px' }}>镜像地址</div>
        <Input value={imageVal} onChange={(e) => setImageVal(e.target.value)} placeholder="registry.local/app:v1.0.0" />
      </Modal>
      <Modal
        title="创建 StatefulSet / DaemonSet"
        open={createOpen}
        onCancel={() => setCreateOpen(false)}
        onOk={submitCreateWorkload}
        confirmLoading={submittingCreate}
        okText="创建"
        cancelText="取消"
        width={780}
        destroyOnClose
      >
        <Form form={createForm} layout="vertical" style={{ marginTop: 12, maxHeight: 620, overflow: 'auto', paddingRight: 6 }} initialValues={{ ...workloadAdvancedDefaults('app'), kind: 'statefulsets', namespace: 'default', replicas: 1, desired: 1, storage: '10 Gi × 1' }}>
          <Form.Item label="类型" name="kind">
            <Select
              options={[{ label: 'StatefulSet', value: 'statefulsets' }, { label: 'DaemonSet', value: 'daemonsets' }]}
              onChange={(v) => setCreateKind(v)}
            />
          </Form.Item>
          <Form.Item label="名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input /></Form.Item>
          <Form.Item label="命名空间" name="namespace" rules={[{ required: true, message: '请输入命名空间' }]}><Input /></Form.Item>
          <Form.Item label="集群" name="cluster" rules={[{ required: true, message: '请输入集群' }]}><Input /></Form.Item>
          <Form.Item label="镜像" name="image" rules={[{ required: true, message: '请输入镜像' }]}><Input placeholder="registry.local/app:v1.0.0" /></Form.Item>
          <Form.Item label="副本数（StatefulSet）" name="replicas"><InputNumber style={{ width: '100%' }} min={0} /></Form.Item>
          <Form.Item label="存储（StatefulSet）" name="storage"><Input /></Form.Item>
          <Form.Item label="期望节点数（DaemonSet）" name="desired"><InputNumber style={{ width: '100%' }} min={0} /></Form.Item>
          <WorkloadAdvancedFields containerName="app" />
          <WorkloadControllerFields kind={createKind} />
        </Form>
      </Modal>
      <WorkloadConfigModal row={configRow} resource={configResource} onClose={() => setConfigRow(null)} />
    </>
  )
}

export function Jobs() {
  const [showSystem, setShowSystem] = useShowSystem()
  const [createOpen, setCreateOpen] = useState(false)
  const [createKind, setCreateKind] = useState('jobs')
  const [createForm] = Form.useForm()
  const [submittingCreate, setSubmittingCreate] = useState(false)
  const [configRow, setConfigRow] = useState(null)
  const submitCreateJob = async () => {
    let v
    try {
      v = await createForm.validateFields()
    } catch {
      return
    }
    let advanced
    try {
      advanced = {
        ...workloadAdvancedPayload(v),
        ...workloadControllerPayload(v, createKind),
      }
    } catch (err) {
      message.error(err.message || '高级容器配置格式无效')
      return
    }
    setSubmittingCreate(true)
    try {
      if (createKind === 'jobs') {
        await createResource('workload', 'jobs', {
          name: v.name, namespace: v.namespace, cluster: v.cluster,
          image: v.image || 'busybox:1.36',
          command: v.command,
          ...advanced,
        })
      } else {
        await createResource('workload', 'cronjobs', {
          name: v.name, namespace: v.namespace, cluster: v.cluster,
          image: v.image || 'busybox:1.36',
          command: v.command,
          schedule: v.schedule || '0 * * * *',
          ...advanced,
        })
      }
      message.success('任务已创建')
      setCreateOpen(false)
      createForm.resetFields()
    } catch (err) {
      message.error(err.message || '创建失败')
    } finally {
      setSubmittingCreate(false)
    }
  }
  const jobCols = [
    { title: 'Job', dataIndex: 'name', render: (v, r) => <div><div style={{ display: 'flex', alignItems: 'center' }}><span style={{ fontWeight: 600 }}>{v}</span><SystemNamespaceTag namespace={r.namespace} /></div><div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.cluster}</div></div> },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '完成数', dataIndex: 'completions' },
    { title: '耗时', dataIndex: 'duration' },
    { title: '开始时间', dataIndex: 'startedAt', render: (v) => <span className="muted">{v}</span> },
    { title: '操作', key: 'op', render: (_, r) => (isSystemNamespace(r.namespace)
      ? <SystemReadOnlyAction />
      : <div style={{ display: 'flex' }}><Button type="link" size="small" onClick={() => showLogs('workload', 'jobs', r, 'logs', 'Job 日志')}>日志</Button><RowActions items={['查看 YAML', '重新执行', '删除']} resource={{ module: 'workload', resource: 'jobs', row: r }} actionMap={{ 重新执行: 'rerun' }} /></div>) },
  ]
  const cronCols = [
    { title: 'CronJob', dataIndex: 'name', render: (v, r) => <div><div style={{ display: 'flex', alignItems: 'center' }}><span style={{ fontWeight: 600 }}>{v}</span><SystemNamespaceTag namespace={r.namespace} /></div><div className="muted" style={{ fontSize: 12 }}>{r.namespace} · {r.cluster}</div></div> },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '调度表达式', dataIndex: 'schedule', render: (v) => <span className="mono">{v}</span> },
    { title: '上次执行', dataIndex: 'lastRun', render: (v) => <span className="muted">{v}</span> },
    { title: '操作', key: 'op', render: (_, r) => (isSystemNamespace(r.namespace)
      ? <SystemReadOnlyAction />
      : <div style={{ display: 'flex' }}><Button type="link" size="small" icon={<PlayCircleOutlined />} onClick={() => doAction('workload', 'cronjobs', r, 'trigger', undefined, '已触发执行')}>立即执行</Button><RowActions items={['查看 YAML', '编辑配置', '暂停 / 恢复', '删除']} resource={{ module: 'workload', resource: 'cronjobs', row: r }} actionMap={{ '暂停 / 恢复': 'toggle' }} onAction={(label) => { if (label === '编辑配置') { setConfigRow(r); return true } return false }} /></div>) },
  ]
  return (
    <>
      <PageHead
        title="任务管理"
        desc="管理一次性 Job 与定时 CronJob，查看执行记录与失败重试。"
        extra={
          <>
            <SystemFilterSwitch checked={showSystem} onChange={setShowSystem} />
            <Button type="primary" icon={<RocketOutlined />} onClick={() => setCreateOpen(true)}>创建任务</Button>
          </>
        }
      />
      <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
        <Panel title="Job">
          <ServerTable module="workload" resource="jobs" columns={jobCols} pagination={false} filterRow={(r) => showSystem || !isSystemNamespace(r.namespace)} />
        </Panel>
        <Panel title="CronJob">
          <ServerTable module="workload" resource="cronjobs" columns={cronCols} pagination={false} filterRow={(r) => showSystem || !isSystemNamespace(r.namespace)} />
        </Panel>
      </div>
      <Modal
        title="创建 Job / CronJob"
        open={createOpen}
        onCancel={() => setCreateOpen(false)}
        onOk={submitCreateJob}
        confirmLoading={submittingCreate}
        okText="创建"
        cancelText="取消"
        width={780}
        destroyOnClose
      >
        <Form form={createForm} layout="vertical" style={{ marginTop: 12, maxHeight: 620, overflow: 'auto', paddingRight: 6 }} initialValues={{ ...workloadAdvancedDefaults('job'), kind: 'jobs', namespace: 'default', schedule: '0 * * * *', image: 'busybox:1.36' }}>
          <Form.Item label="类型" name="kind">
            <Select
              options={[{ label: 'Job', value: 'jobs' }, { label: 'CronJob', value: 'cronjobs' }]}
              onChange={(v) => setCreateKind(v)}
            />
          </Form.Item>
          <Form.Item label="名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input /></Form.Item>
          <Form.Item label="命名空间" name="namespace" rules={[{ required: true, message: '请输入命名空间' }]}><Input /></Form.Item>
          <Form.Item label="集群" name="cluster" rules={[{ required: true, message: '请输入集群' }]}><Input /></Form.Item>
          <Form.Item label="镜像" name="image" rules={[{ required: true, message: '请输入镜像' }]}><Input placeholder="busybox:1.36" /></Form.Item>
          <Form.Item
            label="执行命令"
            name="command"
            rules={[{ required: true, message: '请输入要执行的命令' }]}
            extra="以 sh -c 方式在容器内执行；不填命令时容器会立即退出，任务无法产生有意义的结果。"
          >
            <Input.TextArea rows={3} className="mono" style={{ fontSize: 12 }} placeholder="echo hello && date" />
          </Form.Item>
          <Form.Item label="调度表达式（CronJob）" name="schedule"><Input placeholder="0 * * * *" /></Form.Item>
          <WorkloadAdvancedFields containerName="job" omitCommand />
          <WorkloadControllerFields kind={createKind} />
        </Form>
      </Modal>
      <WorkloadConfigModal row={configRow} resource="cronjobs" onClose={() => setConfigRow(null)} />
    </>
  )
}

function PodTerminalModal({ pod, onClose }) {
  const [connected, setConnected] = useState(false)
  const [output, setOutput] = useState('')
  const [command, setCommand] = useState('')
  const [containers, setContainers] = useState([])
  const [container, setContainer] = useState('')
  const socketRef = useRef(null)
  const outputRef = useRef(null)
  const generationRef = useRef(0)

  const closeSocket = useCallback(() => {
    try { socketRef.current?.close() } catch { /* ignore */ }
    socketRef.current = null
  }, [])

  const connectToContainer = useCallback(async (containerName) => {
    if (!pod) return
    const generation = ++generationRef.current
    closeSocket()
    setConnected(false)
    setOutput(`正在为${containerName ? `容器 ${containerName}` : '默认容器'}申请一次性终端 ticket…\n`)
    try {
      const ticket = await runResourceAction(
        'workload',
        'pods',
        pod,
        'terminalTicket',
        containerName ? { container: containerName } : {},
      )
      if (generationRef.current !== generation) return
      const ws = new WebSocket(ticket.wsUrl || `${window.location.protocol === 'https:' ? 'wss' : 'ws'}://${window.location.host}${ticket.wsPath}`)
      socketRef.current = ws
      ws.binaryType = 'arraybuffer'
      ws.onopen = () => {
        if (generationRef.current !== generation) return
        setConnected(true)
        setOutput((text) => `${text}已连接 ${ticket.namespace}/${ticket.pod}:${ticket.container}\n`)
      }
      ws.onmessage = async (event) => {
        if (generationRef.current !== generation) return
        let text = ''
        if (typeof event.data === 'string') text = event.data
        else if (event.data instanceof ArrayBuffer) text = new TextDecoder().decode(new Uint8Array(event.data))
        else if (event.data?.text) text = await event.data.text()
        setOutput((current) => (current + text).slice(-50000))
      }
      ws.onclose = () => {
        if (generationRef.current === generation) setConnected(false)
      }
      ws.onerror = () => {
        if (generationRef.current === generation) setOutput((text) => `${text}\n# WebSocket 连接失败\n`)
      }
    } catch (err) {
      if (generationRef.current === generation) setOutput(`终端初始化失败：${err.message || '未知错误'}\n`)
    }
  }, [pod, closeSocket])

  useEffect(() => {
    if (!pod) {
      generationRef.current += 1
      closeSocket()
      setContainers([])
      setContainer('')
      setConnected(false)
      setOutput('')
      return undefined
    }
    let cancelled = false
    setContainers([])
    setContainer('')
    setConnected(false)
    setOutput('正在读取 Pod 容器列表…\n')
    const cluster = pod.cluster || useAppStore.getState().clusterId || ''
    request(`/k8s/resources/core/v1/pods/${encodeURIComponent(pod.name)}`, {
      params: { cluster, namespace: pod.namespace },
    }).then((res) => {
      if (cancelled) return
      const names = (res.data?.spec?.containers || []).map((item) => item.name).filter(Boolean)
      setContainers(names)
      const chosen = names[0] || ''
      setContainer(chosen)
      connectToContainer(chosen)
    }).catch(() => {
      // 容器列表读取失败时仍允许后端按默认首容器建立终端。
      if (!cancelled) connectToContainer('')
    })
    return () => {
      cancelled = true
      generationRef.current += 1
      closeSocket()
    }
  }, [pod, connectToContainer, closeSocket])

  useEffect(() => {
    if (outputRef.current) outputRef.current.scrollTop = outputRef.current.scrollHeight
  }, [output])

  const sendCommand = () => {
    if (!socketRef.current || socketRef.current.readyState !== WebSocket.OPEN) return
    socketRef.current.send(`${command}\n`)
    setCommand('')
  }

  return (
    <Modal
      title={`Pod 交互终端 · ${pod?.namespace || ''}/${pod?.name || ''}`}
      open={Boolean(pod)}
      onCancel={onClose}
      width={920}
      footer={<Button onClick={onClose}>关闭</Button>}
    >
      <div className="muted" style={{ marginBottom: 8, fontSize: 12 }}>终端通过后端 SPDY exec 和当前用户 Kubernetes impersonation 连接 Pod 的 /bin/sh；命令输入按行发送。</div>
      <div style={{ display: 'flex', alignItems: 'center', gap: 8, marginBottom: 8 }}>
        <span className="muted">容器</span>
        <Select
          value={container || undefined}
          onChange={(value) => {
            setContainer(value)
            connectToContainer(value)
          }}
          options={containers.map((name) => ({ label: name, value: name }))}
          placeholder={containers.length ? '选择容器' : '默认首容器'}
          disabled={containers.length < 2}
          style={{ width: 280 }}
        />
        {containers.length < 2 && <span className="muted" style={{ fontSize: 12 }}>单容器或容器列表不可用时使用默认容器</span>}
      </div>
      <pre ref={outputRef} className="mono" style={{ minHeight: 320, maxHeight: 440, overflow: 'auto', margin: 0, padding: 12, borderRadius: 8, background: '#101820', color: '#d7e6d0', fontSize: 12, whiteSpace: 'pre-wrap' }}>{output || '等待连接…'}</pre>
      <Input value={command} onChange={(e) => setCommand(e.target.value)} onPressEnter={sendCommand} disabled={!connected} placeholder="输入命令后按 Enter，例如 ls -la /" style={{ marginTop: 10 }} />
    </Modal>
  )
}
