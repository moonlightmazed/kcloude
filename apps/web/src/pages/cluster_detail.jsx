import { useEffect, useMemo, useRef, useState } from 'react'
import { Alert, Button, Descriptions, Drawer, Form, Input, Modal, Select, Space, Table, Tag, message } from 'antd'
import {
  ApiOutlined,
  ArrowUpOutlined,
  CopyOutlined,
  DownloadOutlined,
  KeyOutlined,
  PlusOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  TeamOutlined,
  ConsoleSqlOutlined,
} from '@ant-design/icons'
import { Panel, StatusTag } from '../components/ui.jsx'
import { request, runResourceAction } from '../api/client'

const CLUSTER_ROLES = [
  'cluster-owner', 'cluster-member', 'cluster-admin', 'nodes-manage', 'nodes-view',
  'projects-create', 'projects-view', 'clusterroletemplatebindings-manage', 'storage-manage',
]

const copyText = async (text) => {
  try {
    await navigator.clipboard.writeText(text || '')
    message.success('已复制到剪贴板')
  } catch {
    message.warning('浏览器不允许自动复制，请手动选择文本复制')
  }
}

const downloadText = (filename, text) => {
  const blob = new Blob([text || ''], { type: 'text/plain;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  a.click()
  URL.revokeObjectURL(url)
}

export function AgentManifestModal({ open, data, title = '部署集群 Agent', onClose, onRefresh }) {
  const manifest = data?.manifest || ''
  const manifestUrl = data?.manifestUrl || ''
  return (
    <Modal
      title={title}
      open={open}
      onCancel={onClose}
      width={880}
      footer={[
        <Button key="refresh" icon={<ReloadOutlined />} onClick={() => onRefresh?.()}>刷新集群状态</Button>,
        <Button key="copy" icon={<CopyOutlined />} onClick={() => copyText(manifest)}>复制 manifest</Button>,
        <Button
          key="download"
          type="primary"
          icon={<DownloadOutlined />}
          onClick={() => manifestUrl ? window.open(manifestUrl, '_blank', 'noopener,noreferrer') : downloadText('kcloude-agent.yaml', manifest)}
        >
          下载 manifest
        </Button>,
      ]}
    >
      <Alert
        type="warning"
        showIcon
        message="注册 Token 只显示一次"
        description="请立刻在目标集群执行下面的 manifest。Token 只能使用一次，默认 1 小时内有效；Agent 注册后会将一次性 Token 换成长期凭据，Secret 中只保留凭据。"
        style={{ marginBottom: 12 }}
      />
      <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr', gap: 12, marginBottom: 12 }}>
        <div>
          <div className="muted" style={{ fontSize: 12, marginBottom: 4 }}>clusterId</div>
          <div className="mono" style={{ wordBreak: 'break-all' }}>{data?.clusterId || '-'}</div>
        </div>
        <div>
          <div className="muted" style={{ fontSize: 12, marginBottom: 4 }}>Token 到期时间</div>
          <div className="mono">{data?.registrationExpiresAt || '-'}</div>
        </div>
      </div>
      <div className="muted" style={{ fontSize: 12, marginBottom: 6 }}>执行命令</div>
      <div className="mono" style={{ padding: 10, borderRadius: 8, background: '#f6f8fa', marginBottom: 12, wordBreak: 'break-all' }}>
        kubectl apply -f {manifestUrl || 'kcloude-agent.yaml'}
      </div>
      <pre className="mono" style={{ margin: 0, whiteSpace: 'pre-wrap', fontSize: 12, maxHeight: 360, overflow: 'auto', padding: 12, borderRadius: 8, background: '#f6f8fa' }}>
        {manifest}
      </pre>
    </Modal>
  )
}

function KubeconfigResultModal({ open, data, onClose }) {
  if (!data) return null
  return (
    <Modal
      title="用户 kubeconfig 已生成"
      open={open}
      onCancel={onClose}
      width={840}
      footer={[
        <Button key="close" onClick={onClose}>关闭</Button>,
        <Button key="copy-token" icon={<CopyOutlined />} onClick={() => copyText(data.rawToken)}>复制 Token</Button>,
        <Button key="copy-kc" icon={<CopyOutlined />} onClick={() => copyText(data.kubeconfig)}>复制 kubeconfig</Button>,
        <Button key="download" type="primary" icon={<DownloadOutlined />} onClick={() => downloadText(`kcloude-${data.clusterId}.kubeconfig`, data.kubeconfig)}>下载 kubeconfig</Button>,
      ]}
    >
      <Alert
        type="warning"
        showIcon
        message="kubeconfig Token 只显示一次"
        description={`该 Token 绑定当前用户和单个集群，默认 30 天有效，最长 90 天；到期时间 ${data.expiresAt || '-'}。吊销后所有后续请求立即返回 401。`}
        style={{ marginBottom: 12 }}
      />
      <div className="muted" style={{ fontSize: 12 }}>API Server</div>
      <div className="mono" style={{ marginBottom: 12 }}>{data.server}</div>
      <pre className="mono" style={{ margin: 0, whiteSpace: 'pre-wrap', fontSize: 12, maxHeight: 360, overflow: 'auto', padding: 12, borderRadius: 8, background: '#f6f8fa' }}>
        {data.kubeconfig}
      </pre>
    </Modal>
  )
}

function KubectlShellModal({ open, connected, output, input, onInput, onRun, onClose }) {
  const outputRef = useRef(null)
  useEffect(() => {
    if (outputRef.current) outputRef.current.scrollTop = outputRef.current.scrollHeight
  }, [output])
  return (
    <Modal
      title="kubectl Shell"
      open={open}
      onCancel={onClose}
      width={920}
      footer={<Button onClick={onClose}>关闭</Button>}
    >
      <Alert
        type="info"
        showIcon
        message={`通过 Agent 执行 kubectl（${connected ? '连接正常' : '未连接'}）`}
        description="只接受 kubectl 参数形式，例如 get pods -A、logs -f pod -n default。拒绝 sh/bash、管道、重定向、命令替换以及 --as/--kubeconfig 等身份覆盖参数。"
        style={{ marginBottom: 12 }}
      />
      <div
        ref={outputRef}
        style={{ minHeight: 300, maxHeight: 440, overflow: 'auto', background: '#101820', color: '#d7e6d0', borderRadius: 8, padding: 12, fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace', fontSize: 12.5, whiteSpace: 'pre-wrap' }}
      >
        {output.length ? output.join('\n') : '# 输入 kubectl 命令后按 Enter'}
      </div>
      <Input
        value={input}
        onChange={(e) => onInput(e.target.value)}
        onPressEnter={onRun}
        disabled={!connected}
        prefix={<ConsoleSqlOutlined />}
        placeholder="kubectl get pods -A"
        style={{ marginTop: 10 }}
        autoFocus
      />
    </Modal>
  )
}

export function ClusterDetailDrawer({ open, cluster, onClose, onRefresh }) {
  const [detail, setDetail] = useState(cluster || null)
  const [tokens, setTokens] = useState([])
  const [members, setMembers] = useState([])
  const [loading, setLoading] = useState(false)
  const [manifestData, setManifestData] = useState(null)
  const [manifestOpen, setManifestOpen] = useState(false)
  const [kubeconfigData, setKubeconfigData] = useState(null)
  const [kubeconfigOpen, setKubeconfigOpen] = useState(false)
  const [memberOpen, setMemberOpen] = useState(false)
  const [agentUpgradeOpen, setAgentUpgradeOpen] = useState(false)
  const [k8sUpgradeOpen, setK8sUpgradeOpen] = useState(false)
  const [actionLoading, setActionLoading] = useState('')
  const [memberForm] = Form.useForm()
  const [agentForm] = Form.useForm()
  const [k8sForm] = Form.useForm()
  const [shellOpen, setShellOpen] = useState(false)
  const [shellConnected, setShellConnected] = useState(false)
  const [shellOutput, setShellOutput] = useState([])
  const [shellInput, setShellInput] = useState('')
  const socketRef = useRef(null)

  const clusterRow = detail || cluster
  const clusterNumericID = clusterRow?._id

  const closeShellSocket = () => {
    if (socketRef.current) {
      try { socketRef.current.close() } catch { /* ignore */ }
      socketRef.current = null
    }
    setShellConnected(false)
  }

  const loadDetail = async () => {
    if (!clusterNumericID) return
    setLoading(true)
    try {
      const detailRes = await request(`/cluster/clusters/${clusterNumericID}`)
      setDetail(detailRes.data || clusterRow)
      const [tokenRes, memberRes] = await Promise.allSettled([
        request(`/cluster/clusters/${clusterNumericID}/kubeconfigs`),
        request('/security/cluster-role-template-bindings', {
          params: { page: 1, pageSize: 100, cluster: clusterRow.name, clusterName: clusterRow.name },
        }),
      ])
      if (tokenRes.status === 'fulfilled') setTokens(tokenRes.value.data?.tokens || [])
      if (memberRes.status === 'fulfilled') setMembers(memberRes.value.data || [])
    } catch (err) {
      message.error(err.message || '读取集群详情失败')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    if (!open || !clusterRow) return undefined
    setDetail(cluster || null)
    loadDetail()
    const timer = setInterval(() => {
      if (clusterNumericID) {
        request(`/cluster/clusters/${clusterNumericID}`).then((res) => setDetail(res.data || clusterRow)).catch(() => {})
      }
    }, 5000)
    return () => {
      clearInterval(timer)
      closeShellSocket()
    }
  }, [open, clusterNumericID])

  const reload = async () => {
    await loadDetail()
    onRefresh?.()
  }

  const resetRegistration = async () => {
    setActionLoading('reset')
    try {
      const data = await runResourceAction('cluster', 'clusters', clusterRow, 'resetRegistration', { ttl: '1h' })
      setManifestData(data)
      setManifestOpen(true)
      await reload()
    } catch (err) {
      message.error(err.message || '重置注册失败')
    } finally {
      setActionLoading('')
    }
  }

  const upgradeAgent = async () => {
    let values
    try { values = await agentForm.validateFields() } catch { return }
    setActionLoading('agent-upgrade')
    try {
      await runResourceAction('cluster', 'clusters', clusterRow, 'upgradeAgent', values)
      message.success('Agent 镜像已更新，正在滚动升级')
      setAgentUpgradeOpen(false)
      await reload()
    } catch (err) {
      message.error(err.message || 'Agent 升级失败')
    } finally {
      setActionLoading('')
    }
  }

  const upgradeKubernetes = async () => {
    let values
    try { values = await k8sForm.validateFields() } catch { return }
    setActionLoading('k8s-upgrade')
    try {
      const data = await runResourceAction('cluster', 'clusters', clusterRow, 'upgradeKubernetes', values)
      message.success(data?.upgrade?.message || '受控升级已启动')
      setK8sUpgradeOpen(false)
      await reload()
    } catch (err) {
      message.error(err.message || 'Kubernetes 升级失败')
    } finally {
      setActionLoading('')
    }
  }

  const generateKubeconfig = async () => {
    setActionLoading('kubeconfig')
    try {
      const data = await runResourceAction('cluster', 'clusters', clusterRow, 'generateKubeconfig', { ttl: '30d' })
      setKubeconfigData(data)
      setKubeconfigOpen(true)
      await loadDetail()
    } catch (err) {
      message.error(err.message || '生成 kubeconfig 失败')
    } finally {
      setActionLoading('')
    }
  }

  const revokeToken = (token) => {
    Modal.confirm({
      title: '吊销 kubeconfig Token',
      content: `确定吊销「${token.name || token.token}」吗？吊销后 kubectl 请求会立即返回 401。`,
      okText: '确认吊销',
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          await runResourceAction('cluster', 'clusters', clusterRow, 'revokeKubeconfig', { id: token._id })
          message.success('Token 已吊销')
          await loadDetail()
        } catch (err) {
          message.error(err.message || '吊销失败')
          throw err
        }
      },
    })
  }

  const addMember = async () => {
    let values
    try { values = await memberForm.validateFields() } catch { return }
    try {
      await request('/security/cluster-role-template-bindings', {
        method: 'POST',
        params: { cluster: clusterRow.name },
        body: { ...values, clusterName: clusterRow.name },
      })
      message.success('集群成员已添加')
      setMemberOpen(false)
      memberForm.resetFields()
      await loadDetail()
    } catch (err) {
      message.error(err.message || '添加成员失败')
    }
  }

  const removeMember = (member) => {
    Modal.confirm({
      title: '移除集群成员',
      content: `确定移除成员「${member.userName || member.groupPrincipalName || member.name}」吗？`,
      okText: '移除',
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          await request(`/security/cluster-role-template-bindings/${member._id}`, {
            method: 'DELETE',
            params: { cluster: clusterRow.name },
          })
          message.success('成员已移除')
          await loadDetail()
        } catch (err) {
          message.error(err.message || '移除失败')
          throw err
        }
      },
    })
  }

  const openShell = async () => {
    setActionLoading('shell')
    try {
      const ticket = await runResourceAction('cluster', 'clusters', clusterRow, 'shellTicket', {})
      const wsURL = ticket.wsUrl || `${window.location.protocol === 'https:' ? 'wss' : 'ws'}://${window.location.host}${ticket.wsPath}`
      closeShellSocket()
      setShellOutput([`# 已获取 60 秒一次性 shell ticket，连接到 ${ticket.clusterName}`])
      setShellOpen(true)
      const ws = new WebSocket(wsURL)
      socketRef.current = ws
      ws.onopen = () => setShellConnected(true)
      ws.onclose = () => {
        setShellConnected(false)
        setShellOutput((lines) => [...lines, '# WebSocket 连接已关闭'])
      }
      ws.onerror = () => setShellOutput((lines) => [...lines, '# WebSocket 连接失败'])
      ws.onmessage = (event) => {
        try {
          const payload = JSON.parse(event.data)
          const text = payload.output || payload.error || ''
          setShellOutput((lines) => [...lines.slice(-499), text || `exitCode=${payload.exitCode ?? 0}`])
        } catch {
          setShellOutput((lines) => [...lines.slice(-499), String(event.data)])
        }
      }
    } catch (err) {
      message.error(err.message || '获取 shell ticket 失败')
    } finally {
      setActionLoading('')
    }
  }

  const runShellCommand = () => {
    const command = shellInput.trim()
    if (!command || !socketRef.current || socketRef.current.readyState !== WebSocket.OPEN) return
    socketRef.current.send(JSON.stringify({ command }))
    setShellOutput((lines) => [...lines.slice(-499), `$ ${command}`])
    setShellInput('')
  }

  const conditionColumns = useMemo(() => [
    { title: '条件', dataIndex: 'type', width: 150, render: (v) => <span className="tag-soft">{v}</span> },
    { title: '状态', dataIndex: 'status', width: 100, render: (v) => <StatusTag value={v === 'True' ? 'Ready' : v === 'False' ? 'Failed' : 'Pending'} /> },
    { title: '原因', dataIndex: 'reason', width: 190 },
    { title: '说明', dataIndex: 'message' },
    { title: '最近更新', dataIndex: 'lastUpdateTime', width: 180 },
  ], [])

  const memberColumns = [
    { title: '角色', dataIndex: 'roleTemplateName', render: (v) => <span className="tag-soft">{v}</span> },
    { title: '用户', dataIndex: 'userName', render: (v) => v || <span className="muted">-</span> },
    { title: '用户组 Principal', dataIndex: 'groupPrincipalName', render: (v) => v || <span className="muted">-</span> },
    { title: '下游同步', dataIndex: 'status', render: (v) => <StatusTag value={v || 'Active'} /> },
    { title: '操作', key: 'op', width: 100, render: (_, r) => <Button type="link" danger size="small" onClick={() => removeMember(r)}>移除</Button> },
  ]

  const tokenColumns = [
    { title: '名称', dataIndex: 'name' },
    { title: '用户', dataIndex: 'username' },
    { title: 'Token', dataIndex: 'token', render: (v) => <span className="mono">{v}</span> },
    { title: '到期时间', dataIndex: 'expiresAt', render: (v) => <span className="muted">{v || '-'}</span> },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v || 'Active'} /> },
    { title: '操作', key: 'op', width: 100, render: (_, r) => r.status === 'Active' ? <Button type="link" danger size="small" onClick={() => revokeToken(r)}>吊销</Button> : <span className="muted">-</span> },
  ]

  if (!clusterRow) return null
  return (
    <>
      <Drawer
        title={(
          <Space>
            <span>{clusterRow.name}</span>
            <Tag bordered={false} color={clusterRow.importMode === 'agent' ? 'green' : 'blue'}>
              {clusterRow.importMode === 'agent' ? 'Agent 导入' : 'kubeconfig 兼容导入'}
            </Tag>
            <StatusTag value={clusterRow.status} />
          </Space>
        )}
        open={open}
        onClose={() => { closeShellSocket(); onClose?.() }}
        width={980}
        extra={<Button icon={<ReloadOutlined />} loading={loading} onClick={reload}>刷新</Button>}
      >
        <Panel title="集群概况" icon={<ApiOutlined />} style={{ marginBottom: 14 }}>
          <Descriptions column={3} size="small" bordered>
            <Descriptions.Item label="clusterId"><span className="mono">{clusterRow.clusterId || '-'}</span></Descriptions.Item>
            <Descriptions.Item label="导入模式">{clusterRow.importMode || 'kubeconfig'}</Descriptions.Item>
            <Descriptions.Item label="驱动">{clusterRow.driver || 'imported'}</Descriptions.Item>
            <Descriptions.Item label="Agent 状态"><StatusTag value={clusterRow.agentStatus || 'NotApplicable'} /></Descriptions.Item>
            <Descriptions.Item label="Agent 版本">{clusterRow.agentVersion || '-'}</Descriptions.Item>
            <Descriptions.Item label="最近心跳">{clusterRow.agentLastHeartbeatAt || '-'}</Descriptions.Item>
            <Descriptions.Item label="Kubernetes 版本">{clusterRow.kubernetesVersion || clusterRow.version || '-'}</Descriptions.Item>
            <Descriptions.Item label="节点 / 就绪">{clusterRow.readyNodes ?? 0} / {clusterRow.nodes ?? 0}</Descriptions.Item>
            <Descriptions.Item label="最近同步">{clusterRow.lastSyncAt || '-'}</Descriptions.Item>
            <Descriptions.Item label="来源">{clusterRow.provider || '-'}</Descriptions.Item>
            <Descriptions.Item label="环境">{clusterRow.env || '-'}</Descriptions.Item>
            <Descriptions.Item label="地域">{clusterRow.region || '-'}</Descriptions.Item>
          </Descriptions>
          {clusterRow.syncStatus === 'Failed' && (
            <Alert type="error" showIcon message="最近同步失败" description={clusterRow.syncError || '未知错误'} style={{ marginTop: 12 }} />
          )}
        </Panel>

        <Panel title="集群条件" icon={<SafetyCertificateOutlined />} style={{ marginBottom: 14 }}>
          <Table
            rowKey={(r) => `${r.type}-${r.lastUpdateTime}`}
            columns={conditionColumns}
            dataSource={clusterRow.conditions || []}
            pagination={false}
            size="small"
          />
        </Panel>

        <Panel
          title="Agent 与集群升级"
          icon={<ArrowUpOutlined />}
          style={{ marginBottom: 14 }}
          extra={(
            <Space wrap>
              {clusterRow.importMode === 'agent' && (
                <>
                  <Button loading={actionLoading === 'reset'} onClick={() => Modal.confirm({
                    title: '重置注册 Token',
                    content: '当前 Agent 会立即断开且旧长期凭据失效，需要使用新 manifest 重新部署 Agent。确定继续吗？',
                    okText: '重置',
                    okButtonProps: { danger: true },
                    onOk: resetRegistration,
                  })}>重置注册</Button>
                  <Button loading={actionLoading === 'agent-upgrade'} onClick={() => { agentForm.setFieldsValue({ image: 'kcloude-agent:dev' }); setAgentUpgradeOpen(true) }}>升级 Agent</Button>
                  <Button icon={<ConsoleSqlOutlined />} loading={actionLoading === 'shell'} onClick={openShell}>kubectl Shell</Button>
                </>
              )}
              <Button onClick={() => { k8sForm.setFieldsValue({ targetVersion: '', serverConcurrency: 1, workerConcurrency: 1 }); setK8sUpgradeOpen(true) }}>Kubernetes 升级</Button>
            </Space>
          )}
        >
          <Alert
            type="info"
            showIcon
            message="受控 Kubernetes 升级边界"
            description="仅导入的 K3s / RKE2 集群可通过 system-upgrade-controller Plan 执行受控节点升级。OrbStack、通用 kubeadm 集群会返回明确的“不支持”错误，不会伪造成功状态。"
          />
          {clusterRow.kubernetesUpgrade && (
            <Descriptions size="small" column={2} bordered style={{ marginTop: 12 }}>
              <Descriptions.Item label="阶段"><StatusTag value={clusterRow.kubernetesUpgrade.phase} /></Descriptions.Item>
              <Descriptions.Item label="发行版">{clusterRow.kubernetesUpgrade.distribution}</Descriptions.Item>
              <Descriptions.Item label="当前版本">{clusterRow.kubernetesUpgrade.currentVersion}</Descriptions.Item>
              <Descriptions.Item label="目标版本">{clusterRow.kubernetesUpgrade.targetVersion}</Descriptions.Item>
              <Descriptions.Item label="说明" span={2}>{clusterRow.kubernetesUpgrade.message || '-'}</Descriptions.Item>
            </Descriptions>
          )}
        </Panel>

        <Panel
          title="集群成员（CRTB）"
          icon={<TeamOutlined />}
          style={{ marginBottom: 14 }}
          extra={<Button icon={<PlusOutlined />} onClick={() => { memberForm.resetFields(); setMemberOpen(true) }}>添加成员</Button>}
        >
          <Table rowKey={(r) => r._id ?? r.name} columns={memberColumns} dataSource={members} loading={loading} pagination={false} size="small" />
        </Panel>

        <Panel
          title="用户 kubeconfig"
          icon={<KeyOutlined />}
          extra={<Button type="primary" icon={<KeyOutlined />} loading={actionLoading === 'kubeconfig'} onClick={generateKubeconfig}>生成我的 kubeconfig</Button>}
        >
          <Alert
            type="info"
            showIcon
            message="平台代理模式"
            description="kubeconfig 的 server 指向 Kcloude 集群代理，Token 绑定当前用户和单个集群。平台每次请求重新评估用户状态与 RBAC，再通过 Agent 隧道使用 Kubernetes impersonation 下发，具体读写权限由下游 RBAC 决定。"
            style={{ marginBottom: 12 }}
          />
          <Table rowKey={(r) => r._id ?? r.name} columns={tokenColumns} dataSource={tokens} loading={loading} pagination={false} size="small" scroll={{ x: 760 }} />
        </Panel>
      </Drawer>

      <AgentManifestModal open={manifestOpen} data={manifestData} title="新的 Agent 注册 manifest" onClose={() => setManifestOpen(false)} onRefresh={reload} />
      <KubeconfigResultModal open={kubeconfigOpen} data={kubeconfigData} onClose={() => setKubeconfigOpen(false)} />

      <Modal title="添加集群成员" open={memberOpen} onCancel={() => setMemberOpen(false)} onOk={addMember} okText="添加" cancelText="取消" destroyOnClose>
        <Form form={memberForm} layout="vertical" initialValues={{ roleTemplateName: 'cluster-member' }} style={{ marginTop: 12 }}>
          <Form.Item label="角色模板" name="roleTemplateName" rules={[{ required: true }]}>
            <Select options={CLUSTER_ROLES.map((role) => ({ label: role, value: role }))} />
          </Form.Item>
          <Form.Item label="用户名" name="userName"><Input placeholder="与用户组 Principal 二选一" /></Form.Item>
          <Form.Item label="用户组 Principal" name="groupPrincipalName"><Input placeholder="例如 github:ops" /></Form.Item>
        </Form>
      </Modal>

      <Modal title="升级 Agent 镜像" open={agentUpgradeOpen} onCancel={() => setAgentUpgradeOpen(false)} onOk={upgradeAgent} confirmLoading={actionLoading === 'agent-upgrade'} okText="开始升级" cancelText="取消" destroyOnClose>
        <Form form={agentForm} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="Agent 镜像" name="image" rules={[{ required: true, message: '请输入 Agent 镜像' }]}>
            <Input placeholder="例如 registry.example.com/kcloude-agent:v1.0.0" />
          </Form.Item>
          <Alert type="info" showIcon message="平台会通过当前 Agent 隧道更新 kcloude-system/kcloude-agent Deployment，Kubernetes 将执行单副本滚动升级。" />
        </Form>
      </Modal>

      <Modal title="Kubernetes 节点升级（K3s / RKE2）" open={k8sUpgradeOpen} onCancel={() => setK8sUpgradeOpen(false)} onOk={upgradeKubernetes} confirmLoading={actionLoading === 'k8s-upgrade'} okText="创建升级 Plan" cancelText="取消" destroyOnClose>
        <Form form={k8sForm} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="目标版本" name="targetVersion" rules={[{ required: true, message: '请输入目标版本' }]}>
            <Input placeholder="例如 v1.37.0+k3s1 或 v1.37.0+rke2r1" />
          </Form.Item>
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr', gap: 12 }}>
            <Form.Item label="控制面并发" name="serverConcurrency"><Input type="number" min={1} max={100} /></Form.Item>
            <Form.Item label="Worker 并发" name="workerConcurrency"><Input type="number" min={1} max={100} /></Form.Item>
          </div>
          <Alert type="warning" showIcon message="需要集群已安装 system-upgrade-controller；OrbStack 等非 K3s/RKE2 发行版会明确拒绝。" />
        </Form>
      </Modal>

      <KubectlShellModal
        open={shellOpen}
        connected={shellConnected}
        output={shellOutput}
        input={shellInput}
        onInput={setShellInput}
        onRun={runShellCommand}
        onClose={() => { setShellOpen(false); closeShellSocket() }}
      />
    </>
  )
}
