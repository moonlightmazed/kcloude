import { useEffect, useState } from 'react'
import { Alert, Button, Form, Input, InputNumber, message, Modal, Select, Space, Tabs, Tag, Tooltip } from 'antd'
import { useNavigate } from 'react-router-dom'
import { PlusOutlined, CloudDownloadOutlined, SafetyCertificateOutlined, DatabaseOutlined, ArrowUpOutlined, ApiOutlined, KeyOutlined } from '@ant-design/icons'
import { DataTablePage, PageHead, Panel, StatusTag, UsageBar, RowActions, ServerTable } from '../components/ui.jsx'
import { resourceFetcher, createResource, postJson, listResource, runResourceAction } from '../api/client'
import { useAppStore } from '../store/useAppStore'
import { AgentManifestModal, ClusterDetailDrawer } from './cluster_detail.jsx'

const nowStr = () => new Date().toLocaleString('sv-SE')

function CreateRecordModal({ open, title, fields, onCancel, onSubmit, submitting }) {
  const [form] = Form.useForm()
  const submit = async () => {
    let values
    try {
      values = await form.validateFields()
    } catch {
      return
    }
    await onSubmit(values)
    form.resetFields()
  }
  return (
    <Modal title={title} open={open} onCancel={onCancel} onOk={submit} confirmLoading={submitting} okText="创建" cancelText="取消" destroyOnClose>
      <Form form={form} layout="vertical" style={{ marginTop: 12, maxHeight: 480, overflow: 'auto', paddingRight: 6 }}>
        {fields.map((f) => (
          <Form.Item key={f.name} label={f.label} name={f.name} initialValue={f.initialValue} rules={f.required ? [{ required: true, message: `请输入${f.label}` }] : undefined}>
            {f.type === 'select' ? (
              <Select options={(f.options || []).map((o) => ({ label: String(o), value: o }))} />
            ) : f.type === 'number' ? (
              <InputNumber style={{ width: '100%' }} />
            ) : f.type === 'textarea' ? (
              <Input.TextArea rows={4} placeholder={f.placeholder} />
            ) : (
              <Input placeholder={f.placeholder} />
            )}
          </Form.Item>
        ))}
      </Form>
    </Modal>
  )
}

const fetchClusters = resourceFetcher('cluster', 'clusters')
const fetchNodes = resourceFetcher('cluster', 'nodes')

export function Clusters() {
  const navigate = useNavigate()
  const [importOpen, setImportOpen] = useState(false)
  const [importMode, setImportMode] = useState('agent')
  const [submitting, setSubmitting] = useState(false)
  const [detailOpen, setDetailOpen] = useState(false)
  const [detailCluster, setDetailCluster] = useState(null)
  const [bootstrapOpen, setBootstrapOpen] = useState(false)
  const [bootstrapData, setBootstrapData] = useState(null)

  const [kubeconfigText, setKubeconfigText] = useState('')
  const [contexts, setContexts] = useState([])
  const [parsing, setParsing] = useState(false)
  const [importForm] = Form.useForm()
  const [agentForm] = Form.useForm()

  // 解析粘贴的 kubeconfig，列出可选上下文（多集群 kubeconfig 可以选择接入哪一个）。
  const parseContexts = async () => {
    if (!kubeconfigText.trim()) {
      message.warning('请先粘贴 kubeconfig 内容')
      return
    }
    setParsing(true)
    try {
      const res = await postJson('/cluster/kubeconfig-contexts', { kubeconfig: kubeconfigText })
      setContexts(res.contexts || [])
      if (!res.contexts?.length) {
        message.warning('kubeconfig 中没有可用的上下文')
      } else {
        importForm.setFieldsValue({ context: res.current || res.contexts[0].name })
        message.success(`解析到 ${res.contexts.length} 个上下文`)
      }
    } catch (err) {
      message.error(err.message || '解析 kubeconfig 失败')
    } finally {
      setParsing(false)
    }
  }

  const submitAgentImport = async (values) => {
    setSubmitting(true)
    try {
      const res = await postJson('/cluster/import', {
        name: values.name,
        env: values.env,
        provider: values.provider,
        region: values.region,
        description: values.description || '',
        ttl: values.ttl || '1h',
      })
      setBootstrapData(res)
      setBootstrapOpen(true)
      setImportOpen(false)
      agentForm.resetFields()
      message.success('注册 Token 与 Agent manifest 已生成')
    } catch (err) {
      message.error(err.message || '创建 Agent 导入失败')
    } finally {
      setSubmitting(false)
    }
  }

  const submitImport = async (values) => {
    setSubmitting(true)
    const payload = {
      name: values.name,
      context: values.context,
      env: values.env,
      provider: values.provider,
      region: values.region,
      kubeconfig: values.kubeconfig || '',
    }
    const doImport = async (body) => {
        const res = await postJson('/cluster/import-kubeconfig', body)
        message.success(`集群已接入，同步 ${res.importedNodes ?? 0} 个节点`)
        setImportOpen(false)
        importForm.resetFields()
        setKubeconfigText('')
        setContexts([])
      }
    try {
      await doImport(payload)
    } catch (err) {
      const msg = err.message || '接入失败'
      // 同名集群的 API Server 不同时需要用户确认，避免误把另一个集群覆盖到已有记录上。
      if (msg.includes('覆盖已有集群')) {
        Modal.confirm({
          title: '覆盖已有集群',
          content: `${msg}。覆盖后原集群的凭据与同步数据都会被替换，是否继续？`,
          okText: '确认覆盖',
          okButtonProps: { danger: true },
          cancelText: '取消',
          onOk: () => doImport({ ...payload, overwrite: true }).catch((e) => message.error(e.message || '接入失败')),
        })
      } else {
        message.error(msg)
      }
    } finally {
      setSubmitting(false)
    }
  }

  const columns = [
    {
      title: '集群',
      dataIndex: 'name',
      sorter: true,
      render: (v, r) => (
        <div>
          <div style={{ fontWeight: 600 }}>{v}</div>
          <div className="muted mono" style={{ fontSize: 12 }}>{r.clusterId || r.id}</div>
        </div>
      ),
    },
    { title: '导入方式', dataIndex: 'importMode', width: 120, render: (v) => <span className="tag-soft">{v === 'agent' ? 'Agent' : 'kubeconfig'}</span> },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    {
      title: 'Agent',
      dataIndex: 'agentStatus',
      render: (v, r) => v ? (
        <div>
          <StatusTag value={v} />
          <div className="muted" style={{ fontSize: 11.5 }}>{r.agentVersion || '-'} · {r.agentLastHeartbeatAt || '暂无心跳'}</div>
        </div>
      ) : <span className="muted">兼容直连</span>,
    },
    {
      title: '条件',
      dataIndex: 'conditions',
      render: (list) => {
        const items = Array.isArray(list) ? list : []
        if (!items.length) return <span className="muted">-</span>
        return (
          <Space size={[4, 4]} wrap>
            {items.map((item) => (
              <Tooltip key={item.type} title={`${item.reason || ''} ${item.message || ''}`}>
                <Tag bordered={false} color={item.status === 'True' ? 'success' : item.status === 'False' ? 'warning' : 'default'} style={{ marginInlineEnd: 0 }}>
                  {item.type}:{item.status}
                </Tag>
              </Tooltip>
            ))}
          </Space>
        )
      },
    },
    { title: 'Kubernetes', dataIndex: 'kubernetesVersion', render: (v, r) => <span className="mono">{v || r.version || '-'}</span> },
    { title: '环境', dataIndex: 'env', render: (v) => <span className="tag-soft">{v}</span> },
    { title: '节点', dataIndex: 'nodes', sorter: true, render: (v, r) => <span>{r.readyNodes} / {v}</span> },
    { title: 'CPU 使用率', dataIndex: 'cpu', sorter: true, render: (v) => <UsageBar percent={v} /> },
    { title: '内存使用率', dataIndex: 'mem', sorter: true, render: (v) => <UsageBar percent={v} /> },
    {
      title: '最近同步',
      dataIndex: 'lastSyncAt',
      render: (v, r) => (
        <Tooltip title={r.syncStatus === 'Failed' ? `同步失败：${r.syncError || '未知原因'}` : '平台默认每 5 分钟自动同步一次集群资源'}>
          <span className="muted">
            {v || r.updatedAt || '-'}
            {r.syncStatus === 'Running' && <Tag color="processing" bordered={false} style={{ marginLeft: 6 }}>同步中</Tag>}
            {r.syncStatus === 'Failed' && <Tag color="error" bordered={false} style={{ marginLeft: 6 }}>失败</Tag>}
          </span>
        </Tooltip>
      ),
    },
    {
      title: '操作',
      key: 'op',
      fixed: 'right',
      render: (_, r) => (
        <RowActions
          items={['集群详情', '集群自检', '立即同步', '节点管理', '查看 YAML', '删除']}
          resource={{ module: 'cluster', resource: 'clusters', row: r }}
          actionMap={{ '集群自检': 'selfcheck', '立即同步': 'sync' }}
          onAction={(label, row) => {
            if (label === '集群详情') {
              setDetailCluster(row)
              setDetailOpen(true)
              return true
            }
            if (label === '节点管理') {
              navigate('/nodes')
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
      title="集群管理"
      desc="以 Agent 注册为主流程纳管已有集群；兼容 kubeconfig 直连。集中查看 Agent 心跳、集群条件、成员、kubeconfig 与受控升级。"
      fetchData={fetchClusters}
      module="cluster"
      resource="clusters"
      columns={columns}
      searchPlaceholder="搜索集群名 / clusterId / 来源 / 环境"
      filters={[{ key: 'status', label: '状态' }, { key: 'env', label: '环境' }]}
      extra={<Button type="primary" icon={<CloudDownloadOutlined />} onClick={() => { setImportMode('agent'); setImportOpen(true) }}>接入已有集群</Button>}
    />
      <Modal
        title="接入已有集群"
        open={importOpen}
        onCancel={() => setImportOpen(false)}
        onOk={() => importMode === 'agent' ? agentForm.submit() : importForm.submit()}
        confirmLoading={submitting}
        okText={importMode === 'agent' ? '生成注册 manifest' : '接入集群'}
        cancelText="取消"
        destroyOnClose
        width={720}
      >
        <Tabs
          activeKey={importMode}
          onChange={setImportMode}
          items={[
            {
              key: 'agent',
              label: <span><ApiOutlined /> Agent 注册（推荐）</span>,
              children: (
                <>
                  <Alert
                    type="info"
                    showIcon
                    message="Rancher 等价导入流程"
                    description="平台创建 Pending 集群和一次性注册 Token，生成部署 manifest。Agent 在目标集群注册后交换为长期凭据，并通过出站 WebSocket + yamux 隧道回连，不需要开放集群入站端口。"
                    style={{ marginBottom: 14 }}
                  />
                  <Form
                    form={agentForm}
                    layout="vertical"
                    onFinish={submitAgentImport}
                    initialValues={{ env: '开发', provider: 'Kcloude Agent', region: '本地', ttl: '1h' }}
                  >
                    <Form.Item label="集群名称" name="name" rules={[{ required: true, message: '请输入集群名称' }]}>
                      <Input placeholder="例如 orbstack-prod" />
                    </Form.Item>
                    <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr', gap: 12 }}>
                      <Form.Item label="环境" name="env"><Select options={['生产', '预发', '开发', '测试'].map((x) => ({ label: x, value: x }))} /></Form.Item>
                      <Form.Item label="注册 Token 有效期" name="ttl">
                        <Select options={[{ label: '1 小时（默认）', value: '1h' }, { label: '6 小时', value: '6h' }, { label: '1 天', value: '24h' }, { label: '7 天', value: '168h' }]} />
                      </Form.Item>
                    </div>
                    <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr', gap: 12 }}>
                      <Form.Item label="来源" name="provider"><Input /></Form.Item>
                      <Form.Item label="地域" name="region"><Input /></Form.Item>
                    </div>
                    <Form.Item label="描述" name="description"><Input.TextArea rows={2} placeholder="可选：集群用途、归属团队等" /></Form.Item>
                  </Form>
                </>
              ),
            },
            {
              key: 'kubeconfig',
              label: <span><KeyOutlined /> kubeconfig（兼容）</span>,
              children: (
                <Form
                  form={importForm}
                  layout="vertical"
                  style={{ maxHeight: 520, overflow: 'auto', paddingRight: 6 }}
                  onFinish={submitImport}
                  initialValues={{ env: '开发', provider: '本地 kubeconfig', region: '本地' }}
                >
                  <Alert type="warning" showIcon message="兼容入口" description="适用于无法部署 Agent 的集群。平台会加密保存 kubeconfig；成员、kubeconfig 代理与 kubectl shell 等 Agent 能力不可用。" style={{ marginBottom: 12 }} />
                  <Form.Item
                    label="kubeconfig"
                    name="kubeconfig"
                    rules={[{ required: true, message: '请粘贴 kubeconfig 内容' }]}
                    extra="凭据会以 AES-256-GCM 加密保存在平台数据库中，不会以明文返回给浏览器。"
                  >
                    <Input.TextArea rows={8} className="mono" style={{ fontSize: 12 }} placeholder="粘贴 kubeconfig 文件内容（支持包含多个上下文的文件）" onChange={(e) => setKubeconfigText(e.target.value)} />
                  </Form.Item>
                  <Form.Item
                    label="使用的上下文"
                    name="context"
                    extra="留空使用 kubeconfig 的 current-context；多集群 kubeconfig 建议先解析再选择。"
                  >
                    <Select
                      allowClear
                      loading={parsing}
                      placeholder="留空使用 current-context"
                      options={contexts.map((c) => ({ label: c.server ? `${c.name}（${c.server}）` : c.name, value: c.name }))}
                      dropdownRender={(menu) => (
                        <>
                          {menu}
                          <Button type="link" size="small" loading={parsing} onClick={parseContexts} style={{ padding: '4px 12px' }}>解析可用上下文</Button>
                        </>
                      )}
                    />
                  </Form.Item>
                  <Form.Item label="集群名称" name="name" extra="留空时使用所选上下文的名称。">
                    <Input placeholder="留空使用上下文名称" />
                  </Form.Item>
                  <Form.Item label="环境" name="env"><Select options={['生产', '预发', '开发', '测试'].map((x) => ({ label: x, value: x }))} /></Form.Item>
                  <Form.Item label="来源" name="provider"><Input /></Form.Item>
                  <Form.Item label="地域" name="region"><Input /></Form.Item>
                </Form>
              ),
            },
          ]}
        />
      </Modal>
      <AgentManifestModal
        open={bootstrapOpen}
        data={bootstrapData}
        title="部署集群 Agent"
        onClose={() => setBootstrapOpen(false)}
        onRefresh={() => window.dispatchEvent(new Event('kcloudde:data-changed'))}
      />
      <ClusterDetailDrawer
        open={detailOpen}
        cluster={detailCluster}
        onClose={() => setDetailOpen(false)}
        onRefresh={() => window.dispatchEvent(new Event('kcloudde:data-changed'))}
      />
    </>
  )
}

export function Nodes() {
  const [metadataNode, setMetadataNode] = useState(null)
  const [drainNode, setDrainNode] = useState(null)
  const [savingNodeAction, setSavingNodeAction] = useState('')
  const [metadataForm] = Form.useForm()
  const [drainForm] = Form.useForm()

  const openNodeMetadata = (row) => {
    const taints = row.taints && row.taints !== '无'
      ? String(row.taints).split(',').map((item) => {
        const [key, effect] = item.trim().split(':')
        return key ? { key: key.trim(), value: '', effect: effect || 'NoSchedule' } : null
      }).filter(Boolean)
      : []
    metadataForm.setFieldsValue({
      labels: JSON.stringify(row.labels || {}, null, 2),
      annotations: JSON.stringify(row.annotations || {}, null, 2),
      taints: JSON.stringify(taints, null, 2),
    })
    setMetadataNode(row)
  }

  const submitNodeMetadata = async () => {
    let values
    try { values = await metadataForm.validateFields() } catch { return }
    let labels
    let annotations
    let taints
    try {
      labels = JSON.parse(values.labels || '{}')
      annotations = JSON.parse(values.annotations || '{}')
      taints = JSON.parse(values.taints || '[]')
      if (!labels || Array.isArray(labels) || typeof labels !== 'object') throw new Error('labels 必须是对象')
      if (!annotations || Array.isArray(annotations) || typeof annotations !== 'object') throw new Error('annotations 必须是对象')
      if (!Array.isArray(taints)) throw new Error('taints 必须是数组')
    } catch (err) {
      message.error(err.message || 'JSON 格式错误')
      return
    }
    setSavingNodeAction('metadata')
    try {
      await runResourceAction('cluster', 'nodes', metadataNode, 'metadata', { labels, annotations, taints })
      message.success('节点标签、注解与污点已写入 Kubernetes')
      setMetadataNode(null)
    } catch (err) {
      message.error(err.message || '更新节点元数据失败')
    } finally {
      setSavingNodeAction('')
    }
  }

  const submitNodeDrain = async () => {
    let values
    try { values = await drainForm.validateFields() } catch { return }
    setSavingNodeAction('drain')
    try {
      const result = await runResourceAction('cluster', 'nodes', drainNode, 'drain', {
        ...values,
        ignoreDaemonSets: values.ignoreDaemonSets !== false,
        deleteEmptyDirData: values.deleteEmptyDirData === true,
        force: values.force === true,
        timeoutSeconds: Number(values.timeoutSeconds || 45),
      })
      message.success(`节点已隔离，驱逐 ${result?.drained ?? 0} 个 Pod，失败 ${result?.failed ?? 0} 个`)
      if (Array.isArray(result?.lines) && result.lines.length) {
        Modal.info({
          title: `节点驱逐结果 · ${drainNode.name}`,
          width: 780,
          okText: '关闭',
          content: <pre className="mono" style={{ margin: 0, whiteSpace: 'pre-wrap', fontSize: 12, maxHeight: 440, overflow: 'auto' }}>{result.lines.join('\n')}</pre>,
        })
      }
      setDrainNode(null)
    } catch (err) {
      message.error(err.message || '节点驱逐失败')
    } finally {
      setSavingNodeAction('')
    }
  }

  const columns = [
    {
      title: '节点',
      dataIndex: 'name',
      sorter: true,
      render: (v, r) => (
        <div>
          <div style={{ fontWeight: 600 }}>{v}</div>
          <div className="muted mono" style={{ fontSize: 12 }}>{r.ip}</div>
        </div>
      ),
    },
    { title: '集群', dataIndex: 'cluster' },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '角色', dataIndex: 'roles', render: (v) => <span className="tag-soft">{v}</span> },
    { title: '操作系统', dataIndex: 'os' },
    { title: 'kubelet', dataIndex: 'kubelet', render: (v) => <span className="mono">{v}</span> },
    { title: 'CPU', dataIndex: 'cpu', sorter: true, render: (v) => <UsageBar percent={v} /> },
    { title: '内存', dataIndex: 'mem', sorter: true, render: (v) => <UsageBar percent={v} /> },
    { title: 'Pod', dataIndex: 'pods', sorter: true, render: (v, r) => <span>{v} / {r.podsMax}</span> },
    { title: '运行时长', dataIndex: 'uptime' },
    { title: '污点', dataIndex: 'taints', render: (v) => (v === '无' ? <span className="muted">无</span> : <span className="tag-soft" style={{ background: '#fdf5e6', borderColor: '#f5e2bd', color: '#946200' }}>{v}</span>) },
    { title: '操作', key: 'op', fixed: 'right', render: (_, r) => (
      <RowActions
        // 是否可调度取决于 spec.unschedulable，而不是节点是否 Ready：NotReady 的节点同样可能需要恢复调度。
        items={[r.schedulable === false ? '恢复调度 (uncordon)' : '隔离调度 (cordon)', '驱逐节点 (drain)', '编辑标签/污点', '查看 YAML']}
        resource={{ module: 'cluster', resource: 'nodes', row: r }}
        actionMap={{ '隔离调度 (cordon)': 'cordon', '恢复调度 (uncordon)': 'uncordon' }}
        onAction={(label, row) => {
          if (label === '驱逐节点 (drain)') {
            drainForm.setFieldsValue({ ignoreDaemonSets: true, deleteEmptyDirData: false, force: false, timeoutSeconds: 45 })
            setDrainNode(row)
            return true
          }
          if (label === '编辑标签/污点') {
            openNodeMetadata(row)
            return true
          }
          return false
        }}
      />
    ) },
  ]
  return (
    <>
    <DataTablePage
      title="节点管理"
        desc="查看节点健康、标签、污点与资源使用，执行隔离、恢复调度和驱逐。"
      fetchData={fetchNodes}
      module="cluster"
      resource="nodes"
      columns={columns}
      searchPlaceholder="搜索节点名 / IP / 集群"
      filters={[{ key: 'cluster', label: '集群' }, { key: 'status', label: '状态' }, { key: 'roles', label: '角色' }]}
    />
    <Modal
      title={`编辑节点标签/注解/污点 · ${metadataNode?.name || ''}`}
      open={Boolean(metadataNode)}
      onCancel={() => setMetadataNode(null)}
      onOk={submitNodeMetadata}
      confirmLoading={savingNodeAction === 'metadata'}
      okText="写入 Kubernetes"
      cancelText="取消"
      destroyOnClose
      width={680}
    >
      <Alert type="info" showIcon message="字段按 JSON 提交；值设为 null 可删除对应标签或注解，taints 数组会替换节点的完整污点列表。" style={{ marginBottom: 12 }} />
      <Form form={metadataForm} layout="vertical">
        <Form.Item label="Labels JSON" name="labels"><Input.TextArea rows={5} className="mono" style={{ fontSize: 12 }} /></Form.Item>
        <Form.Item label="Annotations JSON" name="annotations"><Input.TextArea rows={5} className="mono" style={{ fontSize: 12 }} /></Form.Item>
        <Form.Item label="Taints JSON" name="taints" extra='例如 [{"key":"dedicated","value":"gpu","effect":"NoSchedule"}]'><Input.TextArea rows={5} className="mono" style={{ fontSize: 12 }} /></Form.Item>
      </Form>
    </Modal>
    <Modal
      title={`驱逐节点 · ${drainNode?.name || ''}`}
      open={Boolean(drainNode)}
      onCancel={() => setDrainNode(null)}
      onOk={submitNodeDrain}
      confirmLoading={savingNodeAction === 'drain'}
      okText="隔离并驱逐"
      okButtonProps={{ danger: true }}
      cancelText="取消"
      destroyOnClose
      width={600}
    >
      <Alert type="warning" showIcon message="节点会先被 cordon，再驱逐其上的非 DaemonSet/静态 Pod。受 PodDisruptionBudget 保护的 Pod 会按退避重试并在结果中明确报告。" style={{ marginBottom: 12 }} />
      <Form form={drainForm} layout="vertical">
        <Form.Item label="忽略 DaemonSet Pod" name="ignoreDaemonSets"><Select options={[{ label: '是（默认）', value: true }, { label: '否', value: false }]} /></Form.Item>
        <Form.Item label="允许删除 emptyDir 数据" name="deleteEmptyDirData"><Select options={[{ label: '否（默认）', value: false }, { label: '是', value: true }]} /></Form.Item>
        <Form.Item label="强制驱逐未由控制器管理的 Pod" name="force"><Select options={[{ label: '否（默认）', value: false }, { label: '是', value: true }]} /></Form.Item>
        <Form.Item label="超时（秒，1–3600）" name="timeoutSeconds" rules={[{ required: true, message: '请输入超时时间' }]}><InputNumber min={1} max={3600} style={{ width: '100%' }} /></Form.Item>
      </Form>
    </Modal>
    </>
  )
}

export function ClusterOps() {
  const clusterId = useAppStore((s) => s.clusterId)
  const [opsStats, setOpsStats] = useState({ upgrade: null, etcd: null, cert: null, backupCount: 0, backupOk: 0, backupFail: 0 })

  const computeStats = (rows) => {
    const latest = (keyword) => rows
      .filter((r) => String(r.type || '').includes(keyword))
      .sort((a, b) => String(b.startedAt || '').localeCompare(String(a.startedAt || '')))[0] || null
    const backups = rows.filter((r) => /备份|恢复/.test(String(r.type || '')))
    setOpsStats({
      upgrade: latest('版本升级'),
      etcd: latest('etcd'),
      cert: latest('证书'),
      backupCount: backups.length,
      backupOk: backups.filter((r) => r.status === '成功').length,
      backupFail: backups.filter((r) => r.status === '失败').length,
    })
  }

  const [recordOpen, setRecordOpen] = useState(false)
  const [recordForm] = Form.useForm()
  const [savingRecord, setSavingRecord] = useState(false)
  const [clusterOptions, setClusterOptions] = useState([])

  const OPS_TYPES = ['版本升级', 'etcd 备份', '证书轮换', '集群备份', '节点维护', '其他']

  useEffect(() => {
    listResource('cluster', 'clusters', { page: 1, pageSize: 100 })
      .then((r) => setClusterOptions(r.data || []))
      .catch(() => {})
  }, [])

  // 本页面只登记已经在集群中完成的运维操作，平台本身不会执行这些任务。
  const submitRecord = async (v) => {
    setSavingRecord(true)
    try {
      await createResource('cluster', 'ops', {
        type: v.type,
        target: v.target || clusterId,
        from: v.from || '-',
        to: v.to || '-',
        notes: v.notes || '',
        status: v.status || '成功',
        operator: useAppStore.getState().user?.username || '-',
        startedAt: v.startedAt || nowStr(),
        duration: v.duration || '-',
      })
      message.success('运维记录已登记')
      setRecordOpen(false)
      recordForm.resetFields()
    } catch (err) {
      message.error(err.message || '登记运维记录失败')
    } finally {
      setSavingRecord(false)
    }
  }

  const items = [
    { icon: <ArrowUpOutlined />, label: '最近版本升级', value: opsStats.upgrade?.to || '-', foot: opsStats.upgrade ? `${opsStats.upgrade.target} · ${opsStats.upgrade.startedAt} · ${opsStats.upgrade.status}` : '暂无版本升级记录' },
    { icon: <DatabaseOutlined />, label: '最近 etcd 备份', value: opsStats.etcd?.to || '-', foot: opsStats.etcd ? `${opsStats.etcd.startedAt} · ${opsStats.etcd.status}` : '暂无 etcd 备份记录' },
    { icon: <SafetyCertificateOutlined />, label: '最近证书轮换', value: opsStats.cert?.to || '-', foot: opsStats.cert ? `${opsStats.cert.target} · ${opsStats.cert.startedAt}` : '暂无证书轮换记录' },
    { icon: <CloudDownloadOutlined />, label: '备份恢复', value: `${opsStats.backupCount} 次`, foot: `成功 ${opsStats.backupOk} · 失败 ${opsStats.backupFail}` },
  ]
  const columns = [
    { title: '任务编号', dataIndex: 'id', render: (v) => <span className="mono">{v}</span> },
    { title: '类型', dataIndex: 'type', render: (v) => <span className="tag-soft">{v}</span> },
    { title: '目标集群', dataIndex: 'target' },
    { title: '变更前', dataIndex: 'from' },
    { title: '变更后', dataIndex: 'to' },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '操作人', dataIndex: 'operator' },
    { title: '开始时间', dataIndex: 'startedAt', render: (v) => <span className="muted">{v}</span> },
    { title: '耗时', dataIndex: 'duration' },
    { title: '操作', key: 'op', fixed: 'right', render: (_, r) => <RowActions items={['查看详情', '查看记录', '删除']} resource={{ module: 'cluster', resource: 'ops', row: r }} /> },
  ]
  return (
    <>
      <PageHead
        title="集群运维"
        desc="登记在集群中已完成的运维操作（版本升级、etcd 备份、证书轮换等），仅作记录留痕；需要平台执行备份与巡检请使用「运维与容灾」模块。"
        extra={<Button icon={<DatabaseOutlined />} onClick={() => { recordForm.resetFields(); setRecordOpen(true) }}>登记运维记录</Button>}
      />
      <div className="grid stat-grid" style={{ gridTemplateColumns: 'repeat(4, minmax(0, 1fr))', marginBottom: 14 }}>
        {items.map((i) => (
          <section className="panel mini-card" key={i.label}>
            <div className="label">{i.icon} {i.label}</div>
            <div className="value">{i.value}</div>
            <div className="foot">{i.foot}</div>
          </section>
        ))}
      </div>
      <Panel title="运维记录" bodyStyle={{ padding: '0 8px 8px' }}>
        <ServerTable module="cluster" resource="ops" columns={columns} rowKey={(r) => r._id ?? r.id} pageSize={10} onData={computeStats} />
      </Panel>
      <Modal title="登记运维记录" open={recordOpen} onCancel={() => setRecordOpen(false)} onOk={() => recordForm.submit()} confirmLoading={savingRecord} okText="登记" cancelText="取消" destroyOnClose>
        <Form form={recordForm} layout="vertical" style={{ marginTop: 12 }} initialValues={{ type: '版本升级', target: clusterId, status: '成功', startedAt: nowStr() }}>
          <Form.Item label="类型" name="type" rules={[{ required: true }]}><Select options={OPS_TYPES.map((x) => ({ label: x, value: x }))} /></Form.Item>
          <Form.Item label="目标集群" name="target" rules={[{ required: true, message: '请选择目标集群' }]}><Select options={clusterOptions.map((c) => ({ label: c.name, value: c.name }))} /></Form.Item>
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr', columnGap: 12 }}>
            <Form.Item label="变更前（如版本号）" name="from"><Input placeholder="v1.27.4" /></Form.Item>
            <Form.Item label="变更后" name="to"><Input placeholder="v1.28.2" /></Form.Item>
            <Form.Item label="开始时间" name="startedAt"><Input /></Form.Item>
            <Form.Item label="耗时" name="duration"><Input placeholder="例如 12 分钟" /></Form.Item>
          </div>
          <Form.Item label="执行结果" name="status"><Select options={['成功', '失败', '部分成功'].map((x) => ({ label: x, value: x }))} /></Form.Item>
          <Form.Item label="备注" name="notes"><Input.TextArea rows={3} placeholder="操作步骤、回滚方案或变更单号" /></Form.Item>
        </Form>
      </Modal>
    </>
  )
}
