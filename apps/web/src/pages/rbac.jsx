import { useEffect, useMemo, useState } from 'react'
import { Button, Form, Input, Modal, Select, Space, Switch, Table, message } from 'antd'
import { PlusOutlined, SafetyCertificateOutlined, KeyOutlined, ApiOutlined } from '@ant-design/icons'
import { DataTablePage, PageHead, StatusTag, RowActions, Panel } from '../components/ui.jsx'
import { createResource, listResource, removeResource, request, resourceFetcher, runResourceAction, updateResource } from '../api/client'
import { useAppStore } from '../store/useAppStore'

const fetchRoleTemplates = resourceFetcher('security', 'role-templates')
const fetchGlobalRoles = resourceFetcher('security', 'global-roles')
const fetchGlobalBindings = resourceFetcher('security', 'global-role-bindings')
const fetchClusterBindings = resourceFetcher('security', 'cluster-role-template-bindings')
const fetchProjectBindings = resourceFetcher('security', 'project-role-template-bindings')
const fetchProjects = resourceFetcher('security', 'projects')
const fetchProjectNamespaces = resourceFetcher('security', 'project-namespaces')
const fetchProjectQuotas = resourceFetcher('security', 'project-quotas')

const RULES_PLACEHOLDER = `[\n  {"resources":["deployments","pods"],"verbs":["get","list","create","update","delete"]}\n]`

function RulesPreview({ value }) {
  if (!value) return <span className="muted">无规则</span>
  const text = typeof value === 'string' ? value : JSON.stringify(value)
  const count = Array.isArray(value) ? value.length : 0
  return (
    <span className="mono" style={{ fontSize: 12 }} title={text}>
      {count > 0 ? `${count} 条规则` : text.length > 60 ? `${text.slice(0, 60)}...` : text}
    </span>
  )
}

export function RoleTemplates() {
  const columns = [
    { title: '角色模板', dataIndex: 'name', render: (v, r) => <div><div style={{ fontWeight: 600 }}>{v}</div><div className="muted" style={{ fontSize: 12 }}>{r.displayName || '-'}</div></div> },
    { title: '作用域', dataIndex: 'context', render: (v) => <span className="tag-soft">{v === 'cluster' ? '集群' : v === 'project' ? '项目' : v}</span> },
    { title: '规则', dataIndex: 'rules', render: (v) => <RulesPreview value={v} /> },
    { title: '内置', dataIndex: 'builtin', render: (v) => (v ? <span className="tag-soft">内置</span> : <span className="muted">自定义</span>) },
    { title: '说明', dataIndex: 'description' },
    {
      title: '操作', key: 'op', fixed: 'right',
      render: (_, r) => <RowActions items={r.builtin ? [] : ['删除']} resource={{ module: 'security', resource: 'role-templates', row: r }} />,
    },
  ]
  return (
    <DataTablePage
      title="角色模板"
      desc="Rancher 风格 RoleTemplate。cluster 用于集群成员绑定，project 用于项目成员绑定；规则由 resources/verbs 组成。"
      fetchData={fetchRoleTemplates}
      module="security"
      resource="role-templates"
      columns={columns}
      searchPlaceholder="搜索角色模板 / 说明"
      createText="新增角色模板"
      createFields={[
        { name: 'name', label: '模板名称', required: true, placeholder: '例如 custom-workload-viewer' },
        { name: 'displayName', label: '显示名称' },
        { name: 'context', label: '作用域', type: 'select', options: ['cluster', 'project'], initialValue: 'project', required: true },
        { name: 'description', label: '说明' },
        { name: 'rules', label: '规则 JSON', type: 'textarea', placeholder: RULES_PLACEHOLDER, required: true, initialValue: '[]' },
      ]}
    />
  )
}

export function GlobalRoles() {
  const columns = [
    { title: '全局角色', dataIndex: 'name', render: (v, r) => <div><div style={{ fontWeight: 600 }}>{v}</div><div className="muted" style={{ fontSize: 12 }}>{r.displayName || '-'}</div></div> },
    { title: '规则', dataIndex: 'rules', render: (v) => <RulesPreview value={v} /> },
    { title: '内置', dataIndex: 'builtin', render: (v) => (v ? <span className="tag-soft">内置</span> : <span className="muted">自定义</span>) },
    { title: '新增用户默认', dataIndex: 'newUserDefault', render: (v) => (v ? '是' : '否') },
    { title: '说明', dataIndex: 'description' },
    {
      title: '操作', key: 'op', fixed: 'right',
      render: (_, r) => <RowActions items={r.builtin ? [] : ['删除']} resource={{ module: 'security', resource: 'global-roles', row: r }} />,
    },
  ]
  return (
    <DataTablePage
      title="全局角色"
      desc="GlobalRole 作用于平台级资源；内置角色由 Rancher v2.11 语义初始化。"
      fetchData={fetchGlobalRoles}
      module="security"
      resource="global-roles"
      columns={columns}
      searchPlaceholder="搜索全局角色"
      createText="新增全局角色"
      createFields={[
        { name: 'name', label: '角色名称', required: true },
        { name: 'displayName', label: '显示名称' },
        { name: 'description', label: '说明' },
        { name: 'rules', label: '规则 JSON', type: 'textarea', initialValue: '[]', placeholder: RULES_PLACEHOLDER },
      ]}
    />
  )
}

export function GlobalRoleBindings() {
  const columns = [
    { title: '全局角色', dataIndex: 'globalRoleName' },
    { title: '用户', dataIndex: 'userName', render: (v) => v || <span className="muted">-</span> },
    { title: '用户组 Principal', dataIndex: 'groupPrincipalName', render: (v) => v || <span className="muted">-</span> },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v || 'Active'} /> },
    { title: '操作', key: 'op', render: (_, r) => <RowActions items={['删除']} resource={{ module: 'security', resource: 'global-role-bindings', row: r }} /> },
  ]
  return (
    <DataTablePage
      title="全局角色绑定"
      desc="GlobalRoleBinding 将用户或外部 Provider 的用户组绑定到全局角色。"
      fetchData={fetchGlobalBindings}
      module="security"
      resource="global-role-bindings"
      columns={columns}
      searchPlaceholder="搜索用户 / 用户组 / 角色"
      createText="绑定全局角色"
      createFields={[
        { name: 'globalRoleName', label: '全局角色', required: true, placeholder: '例如 admin、user、users-manage' },
        { name: 'userName', label: '用户名（与用户组二选一）' },
        { name: 'groupPrincipalName', label: '用户组 Principal（如 github:ops）' },
      ]}
    />
  )
}

export function ClusterRoleTemplateBindings() {
  const columns = [
    { title: '集群', dataIndex: 'clusterName' },
    { title: '角色模板', dataIndex: 'roleTemplateName' },
    { title: '用户', dataIndex: 'userName', render: (v) => v || <span className="muted">-</span> },
    { title: '用户组 Principal', dataIndex: 'groupPrincipalName', render: (v) => v || <span className="muted">-</span> },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v || 'Active'} /> },
    { title: '操作', key: 'op', render: (_, r) => <RowActions items={['删除']} resource={{ module: 'security', resource: 'cluster-role-template-bindings', row: r }} /> },
  ]
  return (
    <DataTablePage
      title="集群成员"
      desc="ClusterRoleTemplateBinding 管理集群范围内的 Owner、Member、节点管理等角色。"
      fetchData={fetchClusterBindings}
      module="security"
      resource="cluster-role-template-bindings"
      columns={columns}
      searchPlaceholder="搜索集群 / 角色 / 用户"
      createText="添加集群成员"
      createFields={[
        { name: 'clusterName', label: '集群名称', required: true, initialValue: useAppStore.getState().clusterId || '' },
        { name: 'roleTemplateName', label: '角色模板', type: 'select', options: ['cluster-owner', 'cluster-member', 'cluster-admin', 'nodes-manage', 'nodes-view', 'projects-create', 'projects-view', 'clusterroletemplatebindings-manage', 'storage-manage'], initialValue: 'cluster-member', required: true },
        { name: 'userName', label: '用户名（与用户组二选一）' },
        { name: 'groupPrincipalName', label: '用户组 Principal' },
      ]}
    />
  )
}

export function ProjectRoleTemplateBindings() {
  const columns = [
    { title: 'Project ID', dataIndex: 'projectId' },
    { title: '集群', dataIndex: 'clusterName' },
    { title: '项目角色', dataIndex: 'roleTemplateName' },
    { title: '用户', dataIndex: 'userName', render: (v) => v || <span className="muted">-</span> },
    { title: '用户组 Principal', dataIndex: 'groupPrincipalName', render: (v) => v || <span className="muted">-</span> },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v || 'Active'} /> },
    { title: '操作', key: 'op', render: (_, r) => <RowActions items={['删除']} resource={{ module: 'security', resource: 'project-role-template-bindings', row: r }} /> },
  ]
  return (
    <DataTablePage
      title="项目成员"
      desc="ProjectRoleTemplateBinding 将用户或用户组绑定到 Project；Project 对应 Kcloude 租户物化后的项目。"
      fetchData={fetchProjectBindings}
      module="security"
      resource="project-role-template-bindings"
      columns={columns}
      searchPlaceholder="搜索 Project / 角色 / 用户"
      createText="添加项目成员"
      createFields={[
        { name: 'projectId', label: 'Project ID', type: 'number', required: true },
        { name: 'roleTemplateName', label: '项目角色', type: 'select', options: ['project-owner', 'project-member', 'read-only', 'workloads-manage'], initialValue: 'project-member', required: true },
        { name: 'userName', label: '用户名（与用户组二选一）' },
        { name: 'groupPrincipalName', label: '用户组 Principal' },
      ]}
    />
  )
}

export function Projects() {
  const columns = [
    { title: 'Project', dataIndex: 'name', render: (v, r) => <div><div style={{ fontWeight: 600 }}>{r.displayName || v}</div><div className="muted mono" style={{ fontSize: 12 }}>{v}</div></div> },
    { title: '集群', dataIndex: 'cluster' },
    { title: '来源租户', dataIndex: 'sourceTenant', render: (v) => v || <span className="muted">直接创建</span> },
    { title: '负责人', dataIndex: 'owner' },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    {
      title: '条件',
      dataIndex: 'conditions',
      render: (v) => {
        const conditions = Array.isArray(v) ? v : []
        if (!conditions.length) return <span className="muted">-</span>
        return (
          <Space size={[4, 4]} wrap>
            {conditions.map((item) => (
              <span key={item.type} className="tag-soft" title={item.message || item.reason || ''}>
                {item.type}: {item.status}
              </span>
            ))}
          </Space>
        )
      },
    },
    { title: '操作', key: 'op', render: (_, r) => <RowActions items={['删除']} resource={{ module: 'security', resource: 'projects', row: r }} /> },
  ]
  return (
    <DataTablePage
      title="项目"
      desc="租户绑定多个集群时，会在每个集群物化同名 Project；Namespace 归属、配额和成员按 Project 生效。"
      fetchData={fetchProjects}
      module="security"
      resource="projects"
      columns={columns}
      searchPlaceholder="搜索 Project / 集群 / 租户"
      createText="创建 Project"
      createFields={[
        { name: 'cluster', label: '集群', required: true, initialValue: useAppStore.getState().clusterId || '' },
        { name: 'name', label: 'Project 编码', required: true, placeholder: '例如 team-a' },
        { name: 'displayName', label: '显示名称' },
        { name: 'description', label: '说明' },
        { name: 'status', label: '状态', type: 'select', options: ['Active', 'Suspended'], initialValue: 'Active' },
      ]}
    />
  )
}

export function ProjectNamespaces() {
  const [projects, setProjects] = useState([])
  const [moveRow, setMoveRow] = useState(null)
  const [targetProjectId, setTargetProjectId] = useState(0)
  const [moving, setMoving] = useState(false)
  const [psaRow, setPsaRow] = useState(null)
  const [psaForm] = Form.useForm()
  const [psaSaving, setPsaSaving] = useState(false)

  const openPSA = (row) => {
    setPsaRow(row)
    psaForm.setFieldsValue({ enforce: 'restricted', enforceVersion: 'latest', audit: 'restricted', auditVersion: 'latest', warn: 'restricted', warnVersion: 'latest' })
  }
  const submitPSA = async () => {
    if (!psaRow) return
    let values
    try { values = await psaForm.validateFields() } catch { return }
    setPsaSaving(true)
    try {
      await runResourceAction('security', 'project-namespaces', psaRow, 'psa', values)
      message.success('PSA 标签已写入命名空间')
      setPsaRow(null)
    } catch (err) {
      message.error(err.message || '写入 PSA 标签失败')
    } finally {
      setPsaSaving(false)
    }
  }

  const openMove = async (row) => {
    setMoveRow(row)
    setTargetProjectId(Number(row.projectId) || 0)
    try {
      const res = await fetchProjects({ page: 1, pageSize: 100 })
      setProjects((res.data || []).filter((item) => item.cluster === row.cluster))
    } catch (err) {
      message.error(err.message || '加载 Project 列表失败')
    }
  }

  const submitMove = async () => {
    if (!moveRow) return
    setMoving(true)
    try {
      const data = await runResourceAction('security', 'project-namespaces', moveRow, 'move', {
        projectId: Number(targetProjectId),
      })
      message.success(data?.message || '命名空间归属已更新')
      setMoveRow(null)
    } catch (err) {
      message.error(err.message || '移动命名空间失败')
    } finally {
      setMoving(false)
    }
  }

  const columns = [
    { title: '命名空间', dataIndex: 'namespace', render: (v) => <span className="mono">{v}</span> },
    { title: '集群', dataIndex: 'cluster' },
    { title: 'Project ID', dataIndex: 'projectId' },
    { title: 'Project 编码', dataIndex: 'projectCode' },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    {
      title: '操作',
      key: 'op',
      render: (_, r) => (
        <div style={{ display: 'flex' }}>
          <Button type="link" size="small" onClick={() => openMove(r)}>移动</Button>
          <Button type="link" size="small" onClick={() => openPSA(r)}>PSA 标签</Button>
          <RowActions items={['删除']} resource={{ module: 'security', resource: 'project-namespaces', row: r }} />
        </div>
      ),
    },
  ]
  return (
    <>
      <DataTablePage
        title="项目命名空间"
        desc="把真实 Kubernetes Namespace 绑定到 Project；创建时会在集群内创建或标记 Namespace，删除绑定时只移除 Project 标签，不删除业务 Namespace。"
        fetchData={fetchProjectNamespaces}
        module="security"
        resource="project-namespaces"
        columns={columns}
        searchPlaceholder="搜索命名空间 / Project / 集群"
        createText="绑定命名空间"
        createFields={[
          { name: 'cluster', label: '集群', required: true, initialValue: useAppStore.getState().clusterId || '' },
          { name: 'projectId', label: 'Project ID', type: 'number', required: true },
          { name: 'namespace', label: '命名空间', required: true, placeholder: '例如 team-a-dev' },
        ]}
      />
      <Modal
        title="移动命名空间"
        open={Boolean(moveRow)}
        onCancel={() => setMoveRow(null)}
        onOk={submitMove}
        confirmLoading={moving}
        okText="确认移动"
        cancelText="取消"
      >
        <Form layout="vertical">
          <Form.Item label="命名空间">
            <span className="mono">{moveRow?.namespace}</span>
          </Form.Item>
          <Form.Item label="目标 Project">
            <Select
              value={targetProjectId}
              onChange={setTargetProjectId}
              options={[
                { label: '解除 Project 归属', value: 0 },
                ...projects.map((item) => ({
                  label: `${item.displayName || item.code || item.name}${Number(item._id) === Number(moveRow?.projectId) ? '（当前）' : ''}`,
                  value: Number(item._id),
                })),
              ]}
            />
          </Form.Item>
          <div className="muted" style={{ fontSize: 12 }}>
            目标 Project 已设置 ResourceQuota 时，按 Rancher 语义不允许移入；请先清理目标 Project 的总配额。
          </div>
        </Form>
      </Modal>
      <Modal title="设置命名空间 PSA 标签" open={Boolean(psaRow)} onCancel={() => setPsaRow(null)} onOk={submitPSA} confirmLoading={psaSaving} okText="写入标签" cancelText="取消" destroyOnClose>
        <Form form={psaForm} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="命名空间"><span className="mono">{psaRow?.cluster}/{psaRow?.namespace}</span></Form.Item>
          <Form.Item label="Enforce" name="enforce" rules={[{ required: true, message: '请选择级别' }]}><Select options={['privileged', 'baseline', 'restricted'].map((x) => ({ label: x, value: x }))} /></Form.Item>
          <Form.Item label="Enforce 版本" name="enforceVersion"><Input placeholder="latest 或 v1.30" /></Form.Item>
          <Form.Item label="Audit" name="audit"><Select allowClear options={['privileged', 'baseline', 'restricted'].map((x) => ({ label: x, value: x }))} /></Form.Item>
          <Form.Item label="Warn" name="warn"><Select allowClear options={['privileged', 'baseline', 'restricted'].map((x) => ({ label: x, value: x }))} /></Form.Item>
        </Form>
      </Modal>
    </>
  )
}

export function ProjectQuotas() {
  const columns = [
    { title: '配额名称', dataIndex: 'name' },
    { title: '集群', dataIndex: 'cluster' },
    { title: 'Project ID', dataIndex: 'projectId' },
    { title: '作用域', dataIndex: 'scope', render: (v) => <span className="tag-soft">{v === 'namespace' ? '命名空间' : '项目'}</span> },
    { title: '命名空间', dataIndex: 'namespace', render: (v) => v || <span className="muted">-</span> },
    { title: 'Hard', dataIndex: 'hard', render: (v) => <span className="mono" style={{ fontSize: 12 }}>{typeof v === 'string' ? v : JSON.stringify(v || {})}</span> },
    { title: 'Namespace 默认', dataIndex: 'namespaceDefaultHard', render: (v) => (v && Object.keys(v).length ? <span className="mono" style={{ fontSize: 12 }}>{JSON.stringify(v)}</span> : <span className="muted">-</span>) },
    { title: '容器默认 LimitRange', dataIndex: 'containerDefault', render: (v) => (v && Object.keys(v).length ? <span className="mono" style={{ fontSize: 12 }}>{JSON.stringify(v)}</span> : <span className="muted">-</span>) },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '操作', key: 'op', render: (_, r) => <RowActions items={['删除']} resource={{ module: 'security', resource: 'project-quotas', row: r }} /> },
  ]
  return (
    <DataTablePage
      title="项目配额"
      desc="Project 作用域保存总配额，并可为每个 Namespace 下发默认 ResourceQuota 与容器默认 LimitRange；显式 Namespace 配额优先。"
      fetchData={fetchProjectQuotas}
      module="security"
      resource="project-quotas"
      columns={columns}
      searchPlaceholder="搜索配额 / Project / 命名空间"
      createText="创建配额"
      createFields={[
        { name: 'cluster', label: '集群', required: true, initialValue: useAppStore.getState().clusterId || '' },
        { name: 'projectId', label: 'Project ID', type: 'number', required: true },
        { name: 'scope', label: '作用域', type: 'select', options: ['namespace', 'project'], initialValue: 'namespace', required: true },
        { name: 'namespace', label: '命名空间（namespace 作用域必填）' },
        { name: 'hard', label: 'Hard JSON', type: 'textarea', required: true, initialValue: '{"cpu":"4","memory":"8Gi","pods":"20"}' },
        { name: 'namespaceDefaultHard', label: 'Namespace 默认配额 JSON（仅 project 作用域）', type: 'textarea', placeholder: '{"cpu":"1","memory":"2Gi","pods":"10"}' },
        { name: 'containerDefault', label: '容器默认 LimitRange JSON（仅 project 作用域）', type: 'textarea', placeholder: '{"requestsCpu":"100m","limitsCpu":"500m","requestsMemory":"128Mi","limitsMemory":"512Mi"}' },
      ]}
    />
  )
}

export function AuthProviders() {
  const [catalog, setCatalog] = useState([])
  const [providers, setProviders] = useState([])
  const [loading, setLoading] = useState(false)
  const [modalOpen, setModalOpen] = useState(false)
  const [editing, setEditing] = useState(null)
  const [saving, setSaving] = useState(false)
  const [form] = Form.useForm()
  const selectedName = Form.useWatch('name', form)
  const selectedSpec = useMemo(() => catalog.find((item) => item.name === selectedName), [catalog, selectedName])

  const loadProviders = async () => {
    setLoading(true)
    try {
      const [catalogRes, listRes] = await Promise.all([
        request('/auth/providers/catalog'),
        listResource('security', 'auth-configs', { page: 1, pageSize: 100 }),
      ])
      setCatalog(catalogRes.data || [])
      setProviders(listRes.data || [])
    } catch (err) {
      message.error(err.message || '加载认证 Provider 失败')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    loadProviders()
    const onChanged = () => loadProviders()
    window.addEventListener('kcloudde:data-changed', onChanged)
    return () => window.removeEventListener('kcloudde:data-changed', onChanged)
  }, [])

  const openCreate = () => {
    setEditing(null)
    form.resetFields()
    form.setFieldsValue({ name: catalog.find((x) => x.name !== 'local')?.name, enabled: false })
    setModalOpen(true)
  }

  const openEdit = (row) => {
    setEditing(row)
    form.resetFields()
    const spec = catalog.find((item) => item.name === row.name)
    const values = { name: row.name, displayName: row.displayName, enabled: Boolean(row.enabled) }
    for (const field of spec?.fields || []) {
      if (!field.secret) values[field.name] = row[field.name]
    }
    form.setFieldsValue(values)
    setModalOpen(true)
  }

  const submit = async () => {
    let values
    try {
      values = await form.validateFields()
    } catch {
      return
    }
    setSaving(true)
    try {
      const payload = { ...values }
      if (!payload.displayName) payload.displayName = selectedSpec?.displayName || payload.name
      if (editing) {
        await updateResource('security', 'auth-configs', editing, payload)
        message.success('认证 Provider 已更新')
      } else {
        await createResource('security', 'auth-configs', payload)
        message.success('认证 Provider 已创建')
      }
      setModalOpen(false)
    } catch (err) {
      message.error(err.message || '保存认证 Provider 失败')
    } finally {
      setSaving(false)
    }
  }

  const doProviderAction = async (row, action) => {
    try {
      await runResourceAction('security', 'auth-configs', row, action)
      message.success(action === 'test' ? '连接测试成功' : action === 'enable' ? '已启用' : '已停用')
    } catch (err) {
      message.error(err.message || '操作失败')
    }
  }

  const columns = [
    {
      title: 'Provider', dataIndex: 'name',
      render: (v, r) => (
        <div>
          <div style={{ fontWeight: 600 }}>{r.displayName || catalog.find((x) => x.name === v)?.displayName || v}</div>
          <div className="muted mono" style={{ fontSize: 12 }}>{v}</div>
        </div>
      ),
    },
    { title: '模式', dataIndex: 'mode', render: (v) => <span className="tag-soft">{v || '-'}</span> },
    { title: '状态', dataIndex: 'enabled', render: (v, r) => <StatusTag value={v ? (r.mode === 'local' ? 'Active' : 'Enabled') : 'Disabled'} /> },
    {
      title: '操作', key: 'op', fixed: 'right',
      render: (_, r) => (
        <Space size={4}>
          <Button size="small" onClick={() => doProviderAction(r, 'test')}>测试</Button>
          {r.mode !== 'local' && (r.enabled
            ? <Button size="small" onClick={() => doProviderAction(r, 'disable')}>停用</Button>
            : <Button size="small" type="primary" onClick={() => doProviderAction(r, 'enable')}>启用</Button>)}
          <Button size="small" disabled={r.mode === 'local'} onClick={() => openEdit(r)}>编辑</Button>
          {r.mode !== 'local' && <Button size="small" danger onClick={() => removeResource('security', 'auth-configs', r).then(() => message.success('已删除')).catch((e) => message.error(e.message || '删除失败'))}>删除</Button>}
        </Space>
      ),
    },
  ]

  return (
    <>
      <PageHead
        title="认证 Provider"
        desc="接入 Rancher v2.11.0 支持的本地、OAuth2、OIDC、LDAP/AD 与 SAML 身份源。配置密钥加密保存，测试与启用会执行真实连接校验。"
        extra={
          <>
            <Button onClick={loadProviders} loading={loading}>刷新</Button>
            <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>添加 Provider</Button>
          </>
        }
      />
      <Panel>
        <Table rowKey="name" loading={loading} dataSource={providers} columns={columns} pagination={false} scroll={{ x: 'max-content' }} />
      </Panel>
      <Modal title={editing ? `编辑认证 Provider · ${editing.name}` : '添加认证 Provider'} open={modalOpen} onCancel={() => setModalOpen(false)} onOk={submit} confirmLoading={saving} okText="保存" cancelText="取消" width={720} destroyOnClose>
        <Form form={form} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="Provider" name="name" rules={[{ required: true, message: '请选择 Provider' }]}>
            <Select
              disabled={Boolean(editing)}
              showSearch
              options={catalog.filter((x) => x.name !== 'local').map((x) => ({ label: `${x.displayName} (${x.name})`, value: x.name }))}
            />
          </Form.Item>
          <Form.Item label="显示名称" name="displayName"><Input placeholder={selectedSpec?.displayName} /></Form.Item>
          <Form.Item label="启用" name="enabled" valuePropName="checked" extra="启用前会执行连接测试；SAML 当前只做 Metadata/证书校验。">
            <Switch disabled={selectedSpec?.mode === 'local'} />
          </Form.Item>
          {selectedSpec?.fields?.map((field) => (
            <Form.Item
              key={field.name}
              label={field.label}
              name={field.name}
              valuePropName={field.type === 'switch' ? 'checked' : 'value'}
              extra={field.secret && editing ? '留空表示保留已保存的密钥' : undefined}
              rules={field.required && !field.secret ? [{ required: true, message: `请输入 ${field.label}` }] : undefined}
            >
              {field.type === 'switch' ? (
                <Switch />
              ) : field.type === 'textarea' ? (
                <Input.TextArea rows={4} placeholder={field.placeholder} />
              ) : (
                <Input type={field.type === 'password' ? 'password' : 'text'} placeholder={field.placeholder} autoComplete="off" />
              )}
            </Form.Item>
          ))}
          {selectedSpec?.description && <div className="muted" style={{ fontSize: 12 }}>{selectedSpec.description}</div>}
        </Form>
      </Modal>
    </>
  )
}

