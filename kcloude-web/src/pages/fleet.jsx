import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  Alert,
  Button,
  Descriptions,
  Form,
  Input,
  Modal,
  Select,
  Space,
  Switch,
  Table,
  Tabs,
  Tag,
  message,
} from 'antd'
import {
  CloudServerOutlined,
  DeleteOutlined,
  EditOutlined,
  PlusOutlined,
  ReloadOutlined,
  SyncOutlined,
  WarningOutlined,
} from '@ant-design/icons'
import { PageHead, Panel, StatusTag } from '../components/ui.jsx'
import { fetchAll, request, runResourceAction } from '../api/client'

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms))

const listFrom = (payload) => (Array.isArray(payload?.data) ? payload.data : [])

const conditionText = (row) => {
  const conditions = Array.isArray(row?.conditions) ? row.conditions : []
  const failed = conditions.find((item) => item.status && item.status !== 'True' && (item.message || item.reason))
  if (failed) return [failed.type, failed.message || failed.reason].filter(Boolean).join(': ')
  if (row?.ready && conditions.some((item) => item.type === 'Ready' && item.status === 'True')) return 'Ready'
  const stalled = conditions.find((item) => item.type === 'Stalled' && item.status === 'True')
  if (stalled) return [stalled.type, stalled.message || stalled.reason].filter(Boolean).join(': ')
  return row?.message || '-'
}

const splitPaths = (raw) => String(raw || '')
  .split(/[\n,，]+/)
  .map((item) => item.trim())
  .filter(Boolean)

export function Fleet() {
  const [settings, setSettings] = useState(null)
  const [installation, setInstallation] = useState(null)
  const [installationError, setInstallationError] = useState('')
  const [importedClusters, setImportedClusters] = useState([])
  const [workspaces, setWorkspaces] = useState([])
  const [workspace, setWorkspace] = useState('')
  const [tab, setTab] = useState('gitrepos')
  const [gitRepos, setGitRepos] = useState([])
  const [bundles, setBundles] = useState([])
  const [bundleDeployments, setBundleDeployments] = useState([])
  const [fleetClusters, setFleetClusters] = useState([])
  const [clusterGroups, setClusterGroups] = useState([])
  const [loading, setLoading] = useState(false)
  const [managementBusy, setManagementBusy] = useState(false)
  const [settingsModalOpen, setSettingsModalOpen] = useState(false)
  const [gitRepoModalOpen, setGitRepoModalOpen] = useState(false)
  const [editingGitRepo, setEditingGitRepo] = useState(null)
  const [workspaceModalOpen, setWorkspaceModalOpen] = useState(false)
  const [clusterModalOpen, setClusterModalOpen] = useState(false)
  const [groupModalOpen, setGroupModalOpen] = useState(false)
  const [resourceModal, setResourceModal] = useState({ open: false, title: '', loading: false, lines: [], data: null })
  const [saving, setSaving] = useState(false)
  const [settingsForm] = Form.useForm()
  const [gitRepoForm] = Form.useForm()
  const [workspaceForm] = Form.useForm()
  const [clusterForm] = Form.useForm()
  const [groupForm] = Form.useForm()

  const loadInstallationStatus = useCallback(async (currentSettings) => {
    if (!currentSettings?._id) return
    setInstallationError('')
    try {
      const res = await runResourceAction('fleet', 'fleet-settings', currentSettings, 'status')
      setInstallation(res?.installation || null)
    } catch (err) {
      setInstallation(null)
      setInstallationError(err.message || '读取 Fleet 安装状态失败')
    }
  }, [])

  const loadManagement = useCallback(async () => {
    try {
      const [settingsRes, clusterRows] = await Promise.all([
        request('/fleet/fleet-settings', { params: { page: 1, pageSize: 10 } }),
        fetchAll('cluster', 'clusters'),
      ])
      const current = listFrom(settingsRes)[0] || null
      setSettings(current)
      setImportedClusters(clusterRows)
      if (current) await loadInstallationStatus(current)
    } catch (err) {
      message.error(err.message || '读取 Fleet 管理设置失败')
    }
  }, [loadInstallationStatus])

  const loadWorkspaces = useCallback(async (preferred) => {
    try {
      const res = await request('/fleet/workspaces')
      const rows = listFrom(res)
      setWorkspaces(rows)
      const names = rows.map((item) => item.name)
      const current = preferred || workspace
      if (current && names.includes(current)) setWorkspace(current)
      else if (names.includes('fleet-default')) setWorkspace('fleet-default')
      else if (names.includes('fleet-local')) setWorkspace('fleet-local')
      else setWorkspace(names[0] || '')
    } catch (err) {
      setWorkspaces([])
      message.error(err.message || '读取 Fleet Workspace 失败')
    }
  }, [workspace])

  const loadWorkspaceData = useCallback(async (targetWorkspace) => {
    if (!targetWorkspace) {
      setGitRepos([])
      setBundles([])
      setBundleDeployments([])
      setFleetClusters([])
      setClusterGroups([])
      return
    }
    setLoading(true)
    const params = { workspace: targetWorkspace }
    const results = await Promise.allSettled([
      request('/fleet/git-repos', { params }),
      request('/fleet/bundles', { params }),
      request('/fleet/bundle-deployments', { params }),
      request('/fleet/clusters', { params }),
      request('/fleet/cluster-groups', { params }),
    ])
    setGitRepos(results[0].status === 'fulfilled' ? listFrom(results[0].value) : [])
    setBundles(results[1].status === 'fulfilled' ? listFrom(results[1].value) : [])
    setBundleDeployments(results[2].status === 'fulfilled' ? listFrom(results[2].value) : [])
    setFleetClusters(results[3].status === 'fulfilled' ? listFrom(results[3].value) : [])
    setClusterGroups(results[4].status === 'fulfilled' ? listFrom(results[4].value) : [])
    const firstError = results.find((item) => item.status === 'rejected')?.reason
    if (firstError && installation?.installed) {
      message.warning(firstError.message || '部分 Fleet 状态读取失败')
    }
    setLoading(false)
  }, [installation?.installed])

  useEffect(() => {
    loadManagement()
    loadWorkspaces()
  }, [])

  useEffect(() => {
    loadWorkspaceData(workspace)
  }, [workspace, loadWorkspaceData])

  const refreshAll = async () => {
    await loadManagement()
    await loadWorkspaces(workspace)
    await loadWorkspaceData(workspace)
  }

  const openSettingsModal = () => {
    settingsForm.resetFields()
    settingsForm.setFieldsValue({
      managementCluster: settings?.managementCluster || importedClusters[0]?.name || '',
      defaultWorkspace: settings?.defaultWorkspace || 'fleet-default',
      description: settings?.description || '',
    })
    setSettingsModalOpen(true)
  }

  const submitSettings = async () => {
    let values
    try { values = await settingsForm.validateFields() } catch { return }
    setSaving(true)
    try {
      const res = await request('/fleet/fleet-settings', {
        method: 'POST',
        body: {
          name: 'default',
          managementCluster: values.managementCluster,
          defaultWorkspace: values.defaultWorkspace || 'fleet-default',
          description: values.description || '',
        },
      })
      setSettings(res.data)
      setSettingsModalOpen(false)
      message.success('Fleet 管理设置已保存')
      await loadInstallationStatus(res.data)
    } catch (err) {
      message.error(err.message || '保存 Fleet 管理设置失败')
    } finally {
      setSaving(false)
    }
  }

  const waitForManagementAction = async (record, action) => {
    setManagementBusy(true)
    try {
      await runResourceAction('fleet', 'fleet-settings', record, action)
      for (let i = 0; i < 240; i += 1) {
        const res = await request(`/fleet/fleet-settings/${record._id}`)
        const current = res.data
        setSettings(current)
        if (current.installStatus !== 'Pending') {
          if (current.installStatus === 'Failed') throw new Error(current.installMessage || 'Fleet 任务失败')
          message.success(current.installMessage || (action === 'install' ? 'Fleet 安装完成' : 'Fleet 卸载完成'))
          await loadInstallationStatus(current)
          if (action === 'install') await loadWorkspaces('fleet-default')
          return
        }
        await sleep(1500)
      }
      throw new Error('Fleet 任务仍在执行，请稍后刷新管理状态')
    } catch (err) {
      message.error(err.message || 'Fleet 管理操作失败')
      await loadManagement()
    } finally {
      setManagementBusy(false)
    }
  }

  const uninstallFleet = () => {
    if (!settings) return
    Modal.confirm({
      title: '卸载 Fleet 组件',
      content: `确定从管理集群 ${settings.managementCluster} 卸载 Fleet chart 与 CRD chart 吗？目标 Namespace 中的业务资源不会由 Kcloude 直接删除。`,
      okText: '提交卸载',
      okButtonProps: { danger: true },
      onOk: () => waitForManagementAction(settings, 'uninstall'),
    })
  }

  const createWorkspace = async () => {
    let values
    try { values = await workspaceForm.validateFields() } catch { return }
    setSaving(true)
    try {
      await request('/fleet/workspaces', { method: 'POST', body: values })
      message.success(`Workspace ${values.name.trim()} 已创建`)
      setWorkspaceModalOpen(false)
      await loadWorkspaces(values.name.trim())
    } catch (err) {
      message.error(err.message || '创建 Workspace 失败')
    } finally {
      setSaving(false)
    }
  }

  const deleteCurrentWorkspace = () => {
    const current = workspaces.find((item) => item.name === workspace)
    if (!current || current.reserved) return
    Modal.confirm({
      title: `删除 Workspace · ${workspace}`,
      content: '删除 Workspace 会级联删除其中的 GitRepo、Bundle、ClusterGroup 和 Cluster 对象。确定继续吗？',
      okText: '删除',
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          await request(`/fleet/workspaces/${encodeURIComponent(workspace)}`, { method: 'DELETE' })
          message.success('Workspace 已删除')
          await loadWorkspaces()
        } catch (err) {
          message.error(err.message || '删除 Workspace 失败')
          throw err
        }
      },
    })
  }

  const openCreateGitRepo = () => {
    setEditingGitRepo(null)
    gitRepoForm.resetFields()
    gitRepoForm.setFieldsValue({
      name: '',
      repo: '',
      branch: 'main',
      revision: '',
      paths: 'apps',
      targetsText: workspace === 'fleet-local' ? '[\n  {"clusterName": "local"}\n]' : '[\n  {"clusterName": ""}\n]',
      pollingInterval: '30s',
      disablePolling: false,
      keepResources: false,
      deleteNamespace: false,
      serviceAccount: '',
      targetNamespace: '',
      clientSecretName: '',
      helmSecretName: '',
      helmSecretNameForPaths: '',
      helmRepoURLRegex: '',
      caBundle: '',
      insecureSkipTLSVerify: false,
      correctDriftEnabled: false,
      correctDriftForce: false,
      correctDriftKeepFailHistory: false,
      imageScanInterval: '',
      imageScanAuthorName: '',
      imageScanAuthorEmail: '',
      imageScanMessageTemplate: '',
      ociReference: '',
      ociAuthSecretName: '',
      ociBasicHTTP: false,
      ociInsecureSkipTLS: false,
      paused: false,
      username: '',
      password: '',
      sshPrivateKey: '',
    })
    setGitRepoModalOpen(true)
  }

  const openEditGitRepo = (row) => {
    setEditingGitRepo(row)
    const spec = row.spec || {}
    gitRepoForm.resetFields()
    gitRepoForm.setFieldsValue({
      name: row.name,
      repo: spec.repo || '',
      branch: spec.branch || '',
      revision: spec.revision || '',
      paths: Array.isArray(spec.paths) ? spec.paths.join('\n') : '',
      targetsText: JSON.stringify(Array.isArray(spec.targets) ? spec.targets : [], null, 2),
      pollingInterval: spec.pollingInterval || '',
      disablePolling: Boolean(spec.disablePolling),
      keepResources: Boolean(spec.keepResources),
      deleteNamespace: Boolean(spec.deleteNamespace),
      serviceAccount: spec.serviceAccount || '',
      targetNamespace: spec.targetNamespace || '',
      clientSecretName: spec.clientSecretName || '',
      helmSecretName: spec.helmSecretName || '',
      helmSecretNameForPaths: spec.helmSecretNameForPaths || '',
      helmRepoURLRegex: spec.helmRepoURLRegex || '',
      caBundle: spec.caBundle || '',
      insecureSkipTLSVerify: Boolean(spec.insecureSkipTLSVerify),
      correctDriftEnabled: Boolean(spec.correctDrift?.enabled),
      correctDriftForce: Boolean(spec.correctDrift?.force),
      correctDriftKeepFailHistory: Boolean(spec.correctDrift?.keepFailHistory),
      imageScanInterval: spec.imageScanInterval || '',
      imageScanAuthorName: spec.imageScanCommit?.authorName || '',
      imageScanAuthorEmail: spec.imageScanCommit?.authorEmail || '',
      imageScanMessageTemplate: spec.imageScanCommit?.messageTemplate || '',
      ociReference: spec.ociRegistry?.reference || '',
      ociAuthSecretName: spec.ociRegistry?.authSecretName || '',
      ociBasicHTTP: Boolean(spec.ociRegistry?.basicHTTP),
      ociInsecureSkipTLS: Boolean(spec.ociRegistry?.insecureSkipTLS),
      paused: Boolean(spec.paused),
      username: '',
      password: '',
      sshPrivateKey: '',
    })
    setGitRepoModalOpen(true)
  }

  const submitGitRepo = async () => {
    let values
    try { values = await gitRepoForm.validateFields() } catch { return }
    let targets
    try {
      targets = JSON.parse(values.targetsText || '[]')
      if (!Array.isArray(targets)) throw new Error('targets must be array')
    } catch {
      message.error('Targets 必须是合法 JSON 数组，例如 [{"clusterName":"local"}]')
      return
    }
    const payload = {
      name: String(values.name || '').trim(),
      workspace,
      repo: values.repo.trim(),
      branch: (values.branch || '').trim(),
      revision: (values.revision || '').trim(),
      paths: splitPaths(values.paths),
      targets,
      pollingInterval: (values.pollingInterval || '').trim(),
      disablePolling: Boolean(values.disablePolling),
      keepResources: Boolean(values.keepResources),
      deleteNamespace: Boolean(values.deleteNamespace),
      insecureSkipTLSVerify: Boolean(values.insecureSkipTLSVerify),
      paused: Boolean(values.paused),
    }
    for (const [key, value] of Object.entries({
      serviceAccount: values.serviceAccount,
      targetNamespace: values.targetNamespace,
      helmSecretName: values.helmSecretName,
      helmSecretNameForPaths: values.helmSecretNameForPaths,
      helmRepoURLRegex: values.helmRepoURLRegex,
      caBundle: values.caBundle,
      imageScanInterval: values.imageScanInterval,
    })) {
      if (String(value || '').trim()) payload[key] = String(value).trim()
    }
    payload.clientSecretName = String(values.clientSecretName || '').trim()
    if (values.correctDriftEnabled || values.correctDriftForce || values.correctDriftKeepFailHistory) {
      payload.correctDrift = {
        enabled: Boolean(values.correctDriftEnabled),
        force: Boolean(values.correctDriftForce),
        keepFailHistory: Boolean(values.correctDriftKeepFailHistory),
      }
    } else if (editingGitRepo) {
      payload.correctDrift = null
    }
    if (String(values.imageScanAuthorName || '').trim() || String(values.imageScanAuthorEmail || '').trim() || String(values.imageScanMessageTemplate || '').trim()) {
      payload.imageScanCommit = {
        authorName: String(values.imageScanAuthorName || '').trim(),
        authorEmail: String(values.imageScanAuthorEmail || '').trim(),
        messageTemplate: String(values.imageScanMessageTemplate || '').trim(),
      }
    } else if (editingGitRepo) {
      payload.imageScanCommit = null
    }
    if (String(values.ociReference || '').trim()) {
      payload.ociRegistry = {
        reference: String(values.ociReference).trim(),
        authSecretName: String(values.ociAuthSecretName || '').trim(),
        basicHTTP: Boolean(values.ociBasicHTTP),
        insecureSkipTLS: Boolean(values.ociInsecureSkipTLS),
      }
    } else if (editingGitRepo) {
      payload.ociRegistry = null
    }
    if (values.username) payload.username = values.username
    if (values.password) payload.password = values.password
    if (values.sshPrivateKey) payload.sshPrivateKey = values.sshPrivateKey
    setSaving(true)
    try {
      if (editingGitRepo) {
        await request(`/fleet/git-repos/${encodeURIComponent(workspace)}/${encodeURIComponent(editingGitRepo.name)}`, {
          method: 'PUT',
          params: { workspace },
          body: payload,
        })
        message.success('GitRepo 已更新')
      } else {
        await request('/fleet/git-repos', { method: 'POST', params: { workspace }, body: payload })
        message.success('GitRepo 已创建')
      }
      setGitRepoModalOpen(false)
      await loadWorkspaceData(workspace)
    } catch (err) {
      message.error(err.message || '保存 GitRepo 失败')
    } finally {
      setSaving(false)
    }
  }

  const gitRepoAction = async (row, action, okText) => {
    try {
      await request(`/fleet/git-repos/${encodeURIComponent(row.namespace)}/${encodeURIComponent(row.name)}/${action}`, {
        method: 'POST',
        params: { workspace },
        body: {},
      })
      message.success(okText)
      await loadWorkspaceData(workspace)
    } catch (err) {
      message.error(err.message || 'GitRepo 操作失败')
    }
  }

  const deleteGitRepo = (row) => {
    Modal.confirm({
      title: `删除 GitRepo · ${row.namespace}/${row.name}`,
      content: '删除 GitRepo 会停止后续同步，并由 Fleet finalizer 清理其 Bundle；keepResources=true 会保留已部署资源，只有 deleteNamespace=true 才会删除目标命名空间。',
      okText: '删除',
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          await request(`/fleet/git-repos/${encodeURIComponent(row.namespace)}/${encodeURIComponent(row.name)}`, {
            method: 'DELETE',
            params: { workspace },
          })
          message.success('GitRepo 已删除')
          await loadWorkspaceData(workspace)
        } catch (err) {
          message.error(err.message || '删除 GitRepo 失败')
          throw err
        }
      },
    })
  }

  const toggleDrift = (row, enabled) => {
    Modal.confirm({
      title: enabled ? '启用自动纠正漂移' : '关闭自动纠正漂移',
      content: `影响范围是整个 GitRepo（父 GitRepo 的所有 BundleDeployment），不只是当前 ${row.namespace}/${row.name}。确定继续吗？`,
      okText: enabled ? '启用' : '关闭',
      onOk: async () => {
        try {
          await request(`/fleet/bundle-deployments/${encodeURIComponent(row.namespace)}/${encodeURIComponent(row.name)}/correct-drift`, {
            method: 'POST',
            params: { workspace },
            body: { enabled },
          })
          message.success(enabled ? '已启用自动纠正漂移（整个 GitRepo）' : '已关闭自动纠正漂移（整个 GitRepo）')
          await loadWorkspaceData(workspace)
        } catch (err) {
          message.error(err.message || '更新漂移策略失败')
          throw err
        }
      },
    })
  }

  const forceSyncDeployment = async (row) => {
    try {
      await request(`/fleet/bundle-deployments/${encodeURIComponent(row.namespace)}/${encodeURIComponent(row.name)}/force-sync`, {
        method: 'POST',
        params: { workspace },
        body: {},
      })
      message.success('已触发 BundleDeployment 强制同步')
      await loadWorkspaceData(workspace)
    } catch (err) {
      message.error(err.message || '强制同步失败')
    }
  }

  const showGitRepoLogs = async (row) => {
    setResourceModal({ open: true, title: `GitRepo 日志 · ${row.namespace}/${row.name}`, loading: true, lines: [], data: null })
    try {
      const res = await request(`/fleet/git-repos/${encodeURIComponent(row.namespace)}/${encodeURIComponent(row.name)}/logs`, { params: { workspace } })
      const data = res.data || {}
      setResourceModal({ open: true, title: `GitRepo 日志 · ${row.namespace}/${row.name}`, loading: false, lines: data.lines || [], data })
    } catch (err) {
      setResourceModal({ open: false, title: '', loading: false, lines: [], data: null })
      message.error(err.message || '读取 GitRepo 日志失败')
    }
  }

  const showGitRepoResources = async (row) => {
    setResourceModal({ open: true, title: `GitRepo 资源 · ${row.namespace}/${row.name}`, loading: true, lines: [], data: null })
    try {
      const res = await request(`/fleet/git-repos/${encodeURIComponent(row.namespace)}/${encodeURIComponent(row.name)}/resources`, { params: { workspace } })
      setResourceModal({ open: true, title: `GitRepo 资源 · ${row.namespace}/${row.name}`, loading: false, lines: [], data: res.data || {} })
    } catch (err) {
      setResourceModal({ open: false, title: '', loading: false, lines: [], data: null })
      message.error(err.message || '读取 GitRepo 资源失败')
    }
  }

  const showDeploymentResources = async (row) => {
    setResourceModal({ open: true, title: `BundleDeployment 资源 · ${row.namespace}/${row.name}`, loading: true, lines: [], data: null })
    try {
      const res = await request(`/fleet/bundle-deployments/${encodeURIComponent(row.namespace)}/${encodeURIComponent(row.name)}/resources`, { params: { workspace } })
      setResourceModal({ open: true, title: `BundleDeployment 资源 · ${row.namespace}/${row.name}`, loading: false, lines: [], data: res.data || {} })
    } catch (err) {
      setResourceModal({ open: false, title: '', loading: false, lines: [], data: null })
      message.error(err.message || '读取 BundleDeployment 资源失败')
    }
  }

  const registerCluster = async () => {
    let values
    try { values = await clusterForm.validateFields() } catch { return }
    const targetWorkspace = values.workspace || workspace
    const body = {
      cluster: values.cluster,
      workspace: targetWorkspace,
      name: values.name || values.cluster,
      hostNetwork: Boolean(values.hostNetwork),
    }
    for (const [key, value] of Object.entries({
      agentNamespace: values.agentNamespace,
      privateRepoURL: values.privateRepoURL,
    })) {
      if (String(value || '').trim()) body[key] = String(value).trim()
    }
    for (const [key, raw] of Object.entries({
      agentEnvVars: values.agentEnvVarsText,
      templateValues: values.templateValuesText,
      agentTolerations: values.agentTolerationsText,
      agentAffinity: values.agentAffinityText,
      agentResources: values.agentResourcesText,
    })) {
      if (!String(raw || '').trim()) continue
      try {
        body[key] = JSON.parse(raw)
      } catch {
        message.error(`${key} 必须是合法 JSON`)
        return
      }
    }
    setSaving(true)
    try {
      await request('/fleet/clusters', {
        method: 'POST',
        params: { workspace: targetWorkspace },
        body,
      })
      message.success('目标集群已注册到 Fleet Workspace')
      setClusterModalOpen(false)
      await loadWorkspaces(targetWorkspace)
      await loadWorkspaceData(targetWorkspace)
    } catch (err) {
      message.error(err.message || '注册 Fleet 目标集群失败')
    } finally {
      setSaving(false)
    }
  }

  const deleteCluster = (row) => {
    Modal.confirm({
      title: `从 Fleet Workspace 移除集群 · ${row.name}`,
      content: `确定从 ${row.namespace} 移除 Fleet Cluster ${row.name} 吗？Kcloude 会删除 Fleet Cluster 对象及它托管的 kubeconfig Secret，不会删除 Kcloude 中已导入的集群。`,
      okText: '移除',
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          await request(`/fleet/clusters/${encodeURIComponent(row.namespace)}/${encodeURIComponent(row.name)}`, {
            method: 'DELETE',
            params: { workspace },
          })
          message.success('Fleet 目标集群已移除')
          await loadWorkspaceData(workspace)
        } catch (err) {
          message.error(err.message || '移除 Fleet 目标集群失败')
          throw err
        }
      },
    })
  }

  const createClusterGroup = async () => {
    let values
    try { values = await groupForm.validateFields() } catch { return }
    let matchLabels
    try {
      matchLabels = JSON.parse(values.matchLabels || '{}')
      if (!matchLabels || typeof matchLabels !== 'object' || Array.isArray(matchLabels)) throw new Error('invalid')
    } catch {
      message.error('标签选择器必须是 JSON 对象，例如 {"env":"prod"}')
      return
    }
    setSaving(true)
    try {
      await request('/fleet/cluster-groups', {
        method: 'POST',
        params: { workspace },
        body: { name: values.name.trim(), workspace, selector: { matchLabels } },
      })
      message.success('ClusterGroup 已创建')
      setGroupModalOpen(false)
      await loadWorkspaceData(workspace)
    } catch (err) {
      message.error(err.message || '创建 ClusterGroup 失败')
    } finally {
      setSaving(false)
    }
  }

  const deleteClusterGroup = (row) => {
    Modal.confirm({
      title: `删除 ClusterGroup · ${row.namespace}/${row.name}`,
      content: '引用了这个 ClusterGroup 的 GitRepo target 将不再匹配该组集群。',
      okText: '删除',
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          await request(`/fleet/cluster-groups/${encodeURIComponent(row.namespace)}/${encodeURIComponent(row.name)}`, {
            method: 'DELETE',
            params: { workspace },
          })
          message.success('ClusterGroup 已删除')
          await loadWorkspaceData(workspace)
        } catch (err) {
          message.error(err.message || '删除 ClusterGroup 失败')
          throw err
        }
      },
    })
  }

  const workspaceOptions = useMemo(() => workspaces.map((item) => ({
    label: `${item.name}${item.reserved ? '（保留）' : ''}`,
    value: item.name,
  })), [workspaces])
  const currentWorkspace = workspaces.find((item) => item.name === workspace)

  const gitRepoColumns = [
    {
      title: 'GitRepo', dataIndex: 'name',
      render: (value, row) => <div><div style={{ fontWeight: 600 }}>{value}</div><div className="muted mono" style={{ fontSize: 12 }}>{row.namespace}</div></div>,
    },
    {
      title: 'Git 仓库', dataIndex: 'spec',
      render: (spec) => <div><div className="mono" style={{ fontSize: 12 }}>{spec?.repo || '-'}</div><div className="muted" style={{ fontSize: 12 }}>branch {spec?.branch || '-'}{spec?.revision ? ` · ${spec.revision}` : ''} · paths {(spec?.paths || []).join(', ') || '/'}</div></div>,
    },
    {
      title: '目标', dataIndex: 'spec',
      render: (spec) => <span className="mono" style={{ fontSize: 12 }}>{JSON.stringify(spec?.targets || [])}</span>,
    },
    {
      title: '同步状态', dataIndex: 'state',
      render: (value, row) => (
        <div>
          <StatusTag value={value || 'Unknown'} />
          <div className="muted mono" style={{ fontSize: 12, marginTop: 4 }}>{row.commit ? String(row.commit).slice(0, 10) : '-'}</div>
        </div>
      ),
    },
    {
      title: '就绪集群', dataIndex: 'readyClusters',
      render: (value, row) => <span className="mono">{value ?? 0}/{row.desiredReadyClusters ?? 0}</span>,
    },
    { title: '条件', dataIndex: 'conditions', render: (_, row) => <span className="muted" style={{ fontSize: 12 }}>{conditionText(row)}</span> },
    {
      title: '漂移纠正', dataIndex: 'spec',
      render: (spec) => <Tag bordered={false} color={spec?.correctDrift?.enabled ? 'green' : 'default'}>{spec?.correctDrift?.enabled ? '自动' : '仅检测'}</Tag>,
    },
    {
      title: '操作', key: 'op', fixed: 'right', width: 300,
      render: (_, row) => (
        <Space size={2} wrap>
          <Button type="link" size="small" icon={<SyncOutlined />} onClick={() => gitRepoAction(row, 'sync', '已触发强制同步')}>同步</Button>
          <Button type="link" size="small" onClick={() => showGitRepoLogs(row)}>日志</Button>
          <Button type="link" size="small" onClick={() => showGitRepoResources(row)}>资源</Button>
          {row.spec?.paused
            ? <Button type="link" size="small" onClick={() => gitRepoAction(row, 'resume', 'GitRepo 已恢复')}>恢复</Button>
            : <Button type="link" size="small" onClick={() => gitRepoAction(row, 'pause', 'GitRepo 已暂停')}>暂停</Button>}
          <Button type="link" size="small" icon={<EditOutlined />} onClick={() => openEditGitRepo(row)}>编辑</Button>
          <Button type="link" size="small" danger icon={<DeleteOutlined />} onClick={() => deleteGitRepo(row)}>删除</Button>
        </Space>
      ),
    },
  ]

  const bundleColumns = [
    { title: 'Bundle', dataIndex: 'name', render: (value, row) => <div><div style={{ fontWeight: 600 }}>{value}</div><div className="muted" style={{ fontSize: 12 }}>{row.namespace}</div></div> },
    { title: '状态', dataIndex: 'state', render: (value) => <StatusTag value={value || 'Unknown'} /> },
    { title: 'Ready', dataIndex: 'summary', render: (summary) => <span className="mono">{summary?.ready ?? 0}/{summary?.desired ?? 0}</span> },
    { title: '条件', dataIndex: 'conditions', render: (_, row) => <span className="muted" style={{ fontSize: 12 }}>{conditionText(row)}</span> },
  ]

  const bundleDeploymentColumns = [
    {
      title: 'BundleDeployment', dataIndex: 'name',
      render: (value, row) => <div><div style={{ fontWeight: 600 }}>{row.bundleName || value}</div><div className="muted mono" style={{ fontSize: 12 }}>{row.cluster || '-'} · {row.namespace}</div></div>,
    },
    {
      title: '状态', dataIndex: 'state',
      render: (value, row) => (
        <div>
          <StatusTag value={row.drift ? 'OutOfSync' : (value || 'Unknown')} />
          <div className="muted" style={{ fontSize: 12, marginTop: 4 }}>ready {String(Boolean(row.ready))}</div>
        </div>
      ),
    },
    {
      title: '漂移资源', dataIndex: 'modifiedStatus',
      render: (items, row) => (row.drift
        ? <div style={{ color: '#c0392b', fontSize: 12 }}>{items.map((item) => `${item.kind}/${item.namespace || '-'}/${item.name}`).join('、')}</div>
        : <span className="muted">{row.nonModified ? 'NonModified' : '-'}</span>),
    },
    {
      title: '非 Ready 资源', dataIndex: 'nonReadyStatus',
      render: (items) => (Array.isArray(items) && items.length ? <span style={{ color: '#c0392b', fontSize: 12 }}>{items.map((item) => `${item.kind}/${item.name}`).join('、')}</span> : <span className="muted">-</span>),
    },
    {
      title: '自动纠正', dataIndex: 'correctDrift',
      render: (value, row) => (
        <Space>
          <Switch
            size="small"
            checked={Boolean(row.spec?.correctDrift?.enabled)}
            onChange={(checked) => toggleDrift(row, checked)}
          />
          {row.drift && <Button type="link" size="small" icon={<WarningOutlined />} onClick={() => toggleDrift(row, true)}>立即纠正</Button>}
          <Button type="link" size="small" icon={<SyncOutlined />} onClick={() => forceSyncDeployment(row)}>强制同步</Button>
          <Button type="link" size="small" onClick={() => showDeploymentResources(row)}>资源</Button>
        </Space>
      ),
    },
  ]

  const clusterColumns = [
    { title: 'Fleet Cluster', dataIndex: 'name', render: (value, row) => <div><div style={{ fontWeight: 600 }}>{value}</div><div className="muted" style={{ fontSize: 12 }}>{row.namespace}</div></div> },
    { title: '状态', dataIndex: 'state', render: (value, row) => <StatusTag value={(value || (row.ready ? 'Ready' : 'Unknown'))} /> },
    {
      title: 'Kcloude 集群', key: 'kcloude',
      render: (_, row) => {
        const clusterName = row.labels?.['kcloude.io/cluster-name'] || row.name
        const imported = importedClusters.find((item) => item.name === clusterName)
        return (
          <div>
            <div className="mono" style={{ fontSize: 12 }}>{clusterName}</div>
            <div className="muted" style={{ fontSize: 12 }}>
              {imported?.fleetWorkspaceName || row.namespace} · {imported?.fleetRegistrationStatus || '-'}
            </div>
          </div>
        )
      },
    },
    { title: 'Agent', dataIndex: 'agent', render: (agent) => <span className="mono" style={{ fontSize: 12 }}>{agent?.lastSeen || agent?.namespace || '-'}</span> },
    { title: 'GitRepo', dataIndex: 'readyGitRepos', render: (value, row) => <span className="mono">{value ?? 0}/{row.desiredReadyGitRepos ?? 0}</span> },
    { title: '条件', dataIndex: 'conditions', render: (_, row) => <span className="muted" style={{ fontSize: 12 }}>{conditionText(row)}</span> },
    {
      title: '操作', key: 'op',
      render: (_, row) => (row.namespace === 'fleet-local'
        ? <span className="muted" style={{ fontSize: 12 }}>Bootstrap 管理</span>
        : <Button type="link" size="small" danger icon={<DeleteOutlined />} onClick={() => deleteCluster(row)}>移除</Button>),
    },
  ]

  const groupColumns = [
    { title: 'ClusterGroup', dataIndex: 'name', render: (value, row) => <div><div style={{ fontWeight: 600 }}>{value}</div><div className="muted" style={{ fontSize: 12 }}>{row.namespace}</div></div> },
    { title: '选择器', dataIndex: 'spec', render: (spec) => <span className="mono" style={{ fontSize: 12 }}>{JSON.stringify(spec?.selector || {})}</span> },
    { title: '集群数', dataIndex: 'clusterCount', render: (value) => <span className="mono">{value ?? 0}</span> },
    { title: '状态', dataIndex: 'state', render: (value) => <StatusTag value={value || 'Unknown'} /> },
    {
      title: '操作', key: 'op',
      render: (_, row) => <Button type="link" size="small" danger icon={<DeleteOutlined />} onClick={() => deleteClusterGroup(row)}>删除</Button>,
    },
  ]

  const uninstallAvailable = Boolean(settings && installation?.installed)

  return (
    <>
      <PageHead
        title="Fleet 多集群 GitOps"
        desc="基于真实 Rancher Fleet CRD、controller 与 agent 的多集群 GitOps；与 Kcloude 自有 GitOps/发布管理分开使用。"
        extra={<Button icon={<ReloadOutlined />} onClick={refreshAll} loading={loading}>刷新</Button>}
      />
      <Alert
        type="info"
        showIcon
        message="Fleet 的资源状态、Bundle、BundleDeployment、同步 commit 和漂移全部读取 Kubernetes 中的 fleet.cattle.io/v1alpha1 对象，Kcloude 不使用 MySQL 伪造 Fleet 状态。"
        style={{ marginBottom: 12 }}
      />

      <Panel title="Fleet 管理集群" icon={<CloudServerOutlined />} style={{ marginBottom: 14 }}>
        {!settings ? (
          <Alert
            type="warning"
            showIcon
            message="尚未配置 Fleet 管理集群"
            description="从已导入的 Kcloude 集群中选择一个作为 Fleet 管理集群，再安装 Rancher v2.11 对齐版本的 Fleet CRD 与 controller。"
            action={<Button type="primary" icon={<PlusOutlined />} onClick={openSettingsModal}>配置管理集群</Button>}
          />
        ) : (
          <>
            <Descriptions size="small" column={4}>
              <Descriptions.Item label="管理集群">{settings.managementCluster}</Descriptions.Item>
              <Descriptions.Item label="默认 Workspace">{settings.defaultWorkspace}</Descriptions.Item>
              <Descriptions.Item label="Fleet Chart">{settings.fleetVersion}</Descriptions.Item>
              <Descriptions.Item label="安装任务">
                <StatusTag value={settings.installStatus || 'NotInstalled'} />
              </Descriptions.Item>
              <Descriptions.Item label="实际状态" span={2}>
                {installation ? <StatusTag value={installation.ready ? 'Ready' : (installation.installed ? 'NotReady' : 'NotInstalled')} /> : <span className="muted">未检查</span>}
                <span className="muted" style={{ marginLeft: 8 }}>{installation?.message || settings.installMessage || '-'}</span>
              </Descriptions.Item>
              <Descriptions.Item label="版本">{installation?.version || '-'}</Descriptions.Item>
              <Descriptions.Item label="本地目标">{installation?.localCluster?.found ? (installation.localCluster.ready ? 'Ready' : 'NotReady') : '-'}</Descriptions.Item>
            </Descriptions>
            {installationError && <Alert type="warning" showIcon message={installationError} style={{ marginTop: 10 }} />}
            {Array.isArray(installation?.deployments) && installation.deployments.length > 0 && (
              <Space wrap style={{ marginTop: 10 }}>
                {installation.deployments.map((item) => <Tag key={item.name} color={item.ready ? 'success' : 'processing'}>{item.name} {item.readyReplicas}/{item.replicas}</Tag>)}
              </Space>
            )}
            <Space style={{ marginTop: 12 }} wrap>
              <Button type="primary" icon={<CloudServerOutlined />} loading={managementBusy || settings.installStatus === 'Pending'} onClick={() => waitForManagementAction(settings, 'install')}>
                {installation?.installed ? '升级/修复 Fleet' : '安装 Fleet'}
              </Button>
              <Button icon={<ReloadOutlined />} onClick={() => loadInstallationStatus(settings)}>检查真实状态</Button>
              <Button danger icon={<DeleteOutlined />} disabled={!uninstallAvailable || managementBusy} onClick={uninstallFleet}>卸载 Fleet</Button>
              <Button type="link" onClick={openSettingsModal}>查看配置说明</Button>
            </Space>
          </>
        )}
      </Panel>

      <Panel
        title="Workspace 与资源"
        icon={<CloudServerOutlined />}
        extra={(
          <Space wrap>
            <Select
              showSearch
              optionFilterProp="label"
              value={workspace || undefined}
              placeholder="选择 Fleet Workspace"
              options={workspaceOptions}
              onChange={setWorkspace}
              style={{ width: 220 }}
            />
            <Button icon={<PlusOutlined />} onClick={() => { workspaceForm.resetFields(); setWorkspaceModalOpen(true) }}>新建 Workspace</Button>
            <Button danger icon={<DeleteOutlined />} disabled={!currentWorkspace || currentWorkspace.reserved} onClick={deleteCurrentWorkspace}>删除当前</Button>
          </Space>
        )}
      >
        {workspace === 'fleet-local' && (
          <Alert type="warning" showIcon message="fleet-local 是 Fleet 保留 Workspace，由 bootstrap 自动注册管理集群本地目标；普通 Workspace 角色不可修改。" style={{ marginBottom: 12 }} />
        )}
        <Tabs
          activeKey={tab}
          onChange={setTab}
          items={[
            {
              key: 'gitrepos',
              label: `GitRepo（${gitRepos.length}）`,
              children: (
                <>
                  <div style={{ display: 'flex', justifyContent: 'flex-end', marginBottom: 10 }}>
                    <Button type="primary" icon={<PlusOutlined />} onClick={openCreateGitRepo}>接入 GitRepo</Button>
                  </div>
                  <Table rowKey={(row) => `${row.namespace}/${row.name}`} columns={gitRepoColumns} dataSource={gitRepos} loading={loading} size="small" scroll={{ x: 'max-content' }} pagination={{ pageSize: 10, hideOnSinglePage: true }} />
                </>
              ),
            },
            {
              key: 'deployments',
              label: `BundleDeployment（${bundleDeployments.length}）`,
              children: (
                <>
                  <div style={{ fontWeight: 600, marginBottom: 8 }}>Bundles</div>
                  <Table rowKey={(row) => `${row.namespace}/${row.name}`} columns={bundleColumns} dataSource={bundles} loading={loading} size="small" pagination={{ pageSize: 8, hideOnSinglePage: true }} style={{ marginBottom: 18 }} />
                  <div style={{ fontWeight: 600, marginBottom: 8 }}>BundleDeployments</div>
                  <Table rowKey={(row) => `${row.namespace}/${row.name}`} columns={bundleDeploymentColumns} dataSource={bundleDeployments} loading={loading} size="small" scroll={{ x: 'max-content' }} pagination={{ pageSize: 10, hideOnSinglePage: true }} />
                </>
              ),
            },
            {
              key: 'targets',
              label: `集群与分组（${fleetClusters.length}/${clusterGroups.length}）`,
              children: (
                <>
                  <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 10 }}>
                    <div style={{ fontWeight: 600 }}>Fleet Clusters</div>
                    <Button type="primary" icon={<PlusOutlined />} disabled={workspace === 'fleet-local'} onClick={() => { clusterForm.resetFields(); setClusterModalOpen(true) }}>注册现有集群</Button>
                  </div>
                  <Table rowKey={(row) => `${row.namespace}/${row.name}`} columns={clusterColumns} dataSource={fleetClusters} loading={loading} size="small" pagination={{ pageSize: 8, hideOnSinglePage: true }} style={{ marginBottom: 18 }} />
                  <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 10 }}>
                    <div style={{ fontWeight: 600 }}>ClusterGroups</div>
                    <Button type="primary" icon={<PlusOutlined />} onClick={() => { groupForm.resetFields(); setGroupModalOpen(true) }}>创建 ClusterGroup</Button>
                  </div>
                  <Table rowKey={(row) => `${row.namespace}/${row.name}`} columns={groupColumns} dataSource={clusterGroups} loading={loading} size="small" pagination={{ pageSize: 8, hideOnSinglePage: true }} />
                </>
              ),
            },
          ]}
        />
      </Panel>

      <Modal title="配置 Fleet 管理集群" open={settingsModalOpen} onCancel={() => setSettingsModalOpen(false)} onOk={settings ? () => setSettingsModalOpen(false) : submitSettings} confirmLoading={saving} okText={settings ? '关闭' : '保存'} cancelText="取消" destroyOnClose>
        {settings ? (
          <Alert type="info" showIcon message="管理集群创建后不可在此修改" description="如确需更换管理集群，请先卸载 Fleet 并迁移/清理原 Fleet CRD，再重新初始化配置。" style={{ marginTop: 12 }} />
        ) : (
          <Form form={settingsForm} layout="vertical" style={{ marginTop: 12 }}>
            <Form.Item label="管理集群（Kcloude 已导入集群）" name="managementCluster" rules={[{ required: true, message: '请选择管理集群' }]}>
              <Select options={importedClusters.map((cluster) => ({ label: cluster.name, value: cluster.name }))} placeholder="选择集群" />
            </Form.Item>
            <Form.Item label="默认 Workspace" name="defaultWorkspace" initialValue="fleet-default" rules={[{ required: true }]}>
              <Input className="mono" placeholder="fleet-default" />
            </Form.Item>
            <Form.Item label="说明" name="description"><Input /></Form.Item>
          </Form>
        )}
      </Modal>

      <Modal title="新建 Fleet Workspace" open={workspaceModalOpen} onCancel={() => setWorkspaceModalOpen(false)} onOk={createWorkspace} confirmLoading={saving} okText="创建" cancelText="取消" destroyOnClose>
        <Form form={workspaceForm} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="Workspace 名称" name="name" rules={[{ required: true, message: '请输入名称' }]}>
            <Input className="mono" placeholder="team-a" />
          </Form.Item>
          <Form.Item label="说明" name="description"><Input /></Form.Item>
        </Form>
      </Modal>

      <Modal title={editingGitRepo ? `编辑 GitRepo · ${workspace}/${editingGitRepo.name}` : `接入 GitRepo · ${workspace}`} open={gitRepoModalOpen} onCancel={() => setGitRepoModalOpen(false)} onOk={submitGitRepo} confirmLoading={saving} okText={editingGitRepo ? '保存' : '创建'} cancelText="取消" width={720} destroyOnClose>
        <Form form={gitRepoForm} layout="vertical" style={{ marginTop: 12 }}>
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
            <Form.Item label="名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input className="mono" disabled={Boolean(editingGitRepo)} placeholder="apps" /></Form.Item>
            <Form.Item label="分支" name="branch"><Input className="mono" placeholder="main" /></Form.Item>
            <Form.Item label="Revision（可选）" name="revision"><Input className="mono" placeholder="tag / commit" /></Form.Item>
            <Form.Item label="Polling Interval" name="pollingInterval"><Input className="mono" placeholder="30s" /></Form.Item>
          </div>
          <Form.Item label="Git 仓库地址" name="repo" rules={[{ required: true, message: '请输入 Git 仓库地址' }]}><Input className="mono" placeholder="https://git.example.com/team/apps.git" /></Form.Item>
          <Form.Item label="Paths" name="paths" extra="每行或逗号分隔一个仓库内路径，例如 apps 或 charts/*。"><Input.TextArea rows={2} className="mono" /></Form.Item>
          <Form.Item label="Targets JSON" name="targetsText" rules={[{ required: true, message: '请输入 targets' }]} extra='支持 clusterName、clusterGroup、clusterSelector、clusterGroupSelector，例如 [{"clusterName":"local"}]。'>
            <Input.TextArea rows={4} className="mono" />
          </Form.Item>
          <Space size={24} wrap>
            <Form.Item label="自动纠正漂移（整个 GitRepo）" name="correctDriftEnabled" valuePropName="checked" style={{ marginBottom: 8 }}><Switch /></Form.Item>
            <Form.Item label="correctDrift.force" name="correctDriftForce" valuePropName="checked" style={{ marginBottom: 8 }}><Switch /></Form.Item>
            <Form.Item label="correctDrift.keepFailHistory" name="correctDriftKeepFailHistory" valuePropName="checked" style={{ marginBottom: 8 }}><Switch /></Form.Item>
            <Form.Item label="暂停同步" name="paused" valuePropName="checked" style={{ marginBottom: 8 }}><Switch /></Form.Item>
            <Form.Item label="disablePolling" name="disablePolling" valuePropName="checked" style={{ marginBottom: 8 }}><Switch /></Form.Item>
            <Form.Item label="keepResources" name="keepResources" valuePropName="checked" style={{ marginBottom: 8 }}><Switch /></Form.Item>
            <Form.Item label="deleteNamespace" name="deleteNamespace" valuePropName="checked" style={{ marginBottom: 8 }}><Switch /></Form.Item>
            <Form.Item label="insecureSkipTLSVerify" name="insecureSkipTLSVerify" valuePropName="checked" style={{ marginBottom: 8 }}><Switch /></Form.Item>
          </Space>
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr 1fr' }}>
            <Form.Item label="serviceAccount" name="serviceAccount"><Input className="mono" /></Form.Item>
            <Form.Item label="targetNamespace" name="targetNamespace"><Input className="mono" /></Form.Item>
            <Form.Item label="helmRepoURLRegex" name="helmRepoURLRegex"><Input className="mono" /></Form.Item>
            <Form.Item label="clientSecretName" name="clientSecretName"><Input className="mono" /></Form.Item>
            <Form.Item label="helmSecretName" name="helmSecretName"><Input className="mono" /></Form.Item>
            <Form.Item label="helmSecretNameForPaths" name="helmSecretNameForPaths"><Input className="mono" /></Form.Item>
            <Form.Item label="imageScanInterval" name="imageScanInterval"><Input className="mono" placeholder="例如 1h" /></Form.Item>
            <Form.Item label="imageScanCommit.authorName" name="imageScanAuthorName"><Input /></Form.Item>
            <Form.Item label="imageScanCommit.authorEmail" name="imageScanAuthorEmail"><Input /></Form.Item>
          </div>
          <Form.Item label="imageScanCommit.messageTemplate" name="imageScanMessageTemplate"><Input /></Form.Item>
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr 1fr' }}>
            <Form.Item label="ociRegistry.reference" name="ociReference"><Input className="mono" placeholder="oci://registry/repo" /></Form.Item>
            <Form.Item label="ociRegistry.authSecretName" name="ociAuthSecretName"><Input className="mono" /></Form.Item>
            <Space size={20}>
              <Form.Item label="ociRegistry.basicHTTP" name="ociBasicHTTP" valuePropName="checked"><Switch /></Form.Item>
              <Form.Item label="ociRegistry.insecureSkipTLS" name="ociInsecureSkipTLS" valuePropName="checked"><Switch /></Form.Item>
            </Space>
          </div>
          <Form.Item label="CA Bundle（PEM 或 base64，可选）" name="caBundle"><Input.TextArea rows={2} className="mono" /></Form.Item>
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
            <Form.Item label="Git 用户名（可选）" name="username"><Input autoComplete="off" /></Form.Item>
            <Form.Item label={editingGitRepo ? '密码（留空保留现有凭据）' : 'Git 密码（可选）'} name="password"><Input.Password autoComplete="new-password" /></Form.Item>
          </div>
          <Form.Item label={editingGitRepo ? 'SSH 私钥（留空保留现有凭据）' : 'SSH 私钥（可选）'} name="sshPrivateKey">
            <Input.TextArea rows={2} className="mono" placeholder="-----BEGIN OPENSSH PRIVATE KEY-----" />
          </Form.Item>
        </Form>
      </Modal>

      <Modal title={`注册现有 Kcloude 集群 · ${workspace}`} open={clusterModalOpen} onCancel={() => setClusterModalOpen(false)} onOk={registerCluster} confirmLoading={saving} okText="注册" cancelText="取消" width={760} destroyOnClose>
        <Alert type="info" showIcon message="Fleet 管理集群自身已由 bootstrap 自动注册到 fleet-local；其他 Workspace 只能绑定其他已导入集群。同一集群重复注册会返回 409。" style={{ margin: '12px 0' }} />
        <Form form={clusterForm} layout="vertical">
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
            <Form.Item label="Kcloude 集群" name="cluster" rules={[{ required: true, message: '请选择集群' }]}>
              <Select options={importedClusters.filter((item) => item.name !== settings?.managementCluster).map((item) => ({ label: item.name, value: item.name }))} />
            </Form.Item>
            <Form.Item label="目标 Workspace" name="workspace" initialValue={workspace} rules={[{ required: true, message: '请选择 Workspace' }]}>
              <Select options={workspaceOptions.filter((item) => item.value !== 'fleet-local')} />
            </Form.Item>
            <Form.Item label="Fleet Cluster 名称（可选，默认同 Kcloude 名称）" name="name"><Input className="mono" /></Form.Item>
            <Form.Item label="agentNamespace" name="agentNamespace"><Input className="mono" placeholder="cattle-fleet-system" /></Form.Item>
            <Form.Item label="privateRepoURL" name="privateRepoURL"><Input className="mono" /></Form.Item>
            <Form.Item label="hostNetwork" name="hostNetwork" valuePropName="checked"><Switch /></Form.Item>
          </div>
          <Form.Item label="agentEnvVars（JSON 数组）" name="agentEnvVarsText"><Input.TextArea rows={2} className="mono" placeholder='[{"name":"HTTP_PROXY","value":"..."}]' /></Form.Item>
          <Form.Item label="templateValues（JSON 对象）" name="templateValuesText"><Input.TextArea rows={2} className="mono" /></Form.Item>
          <Form.Item label="agentTolerations（JSON 数组）" name="agentTolerationsText"><Input.TextArea rows={2} className="mono" /></Form.Item>
          <Form.Item label="agentAffinity（JSON 对象）" name="agentAffinityText"><Input.TextArea rows={2} className="mono" /></Form.Item>
          <Form.Item label="agentResources（JSON 对象）" name="agentResourcesText"><Input.TextArea rows={2} className="mono" /></Form.Item>
        </Form>
      </Modal>

      <Modal
        title={resourceModal.title}
        open={resourceModal.open}
        onCancel={() => setResourceModal({ open: false, title: '', loading: false, lines: [], data: null })}
        footer={<Button onClick={() => setResourceModal({ open: false, title: '', loading: false, lines: [], data: null })}>关闭</Button>}
        width={860}
      >
        {resourceModal.loading ? (
          <div className="muted" style={{ padding: 20 }}>正在读取…</div>
        ) : resourceModal.lines.length > 0 ? (
          <pre className="mono" style={{ margin: 0, padding: 12, borderRadius: 8, background: '#f7f9fb', whiteSpace: 'pre-wrap', maxHeight: 520, overflow: 'auto' }}>
            {resourceModal.lines.join('\n')}
          </pre>
        ) : (
          <pre className="mono" style={{ margin: 0, padding: 12, borderRadius: 8, background: '#f7f9fb', whiteSpace: 'pre-wrap', maxHeight: 520, overflow: 'auto' }}>
            {JSON.stringify(resourceModal.data || {}, null, 2)}
          </pre>
        )}
      </Modal>

      <Modal title={`创建 ClusterGroup · ${workspace}`} open={groupModalOpen} onCancel={() => setGroupModalOpen(false)} onOk={createClusterGroup} confirmLoading={saving} okText="创建" cancelText="取消" destroyOnClose>
        <Form form={groupForm} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input className="mono" placeholder="prod" /></Form.Item>
          <Form.Item label="集群标签选择器（JSON 对象）" name="matchLabels" initialValue='{"env": "prod"}' rules={[{ required: true }]} extra="Fleet 会按 Fleet Cluster 的 labels 匹配集群。">
            <Input.TextArea rows={1} className="mono" />
          </Form.Item>
        </Form>
      </Modal>
    </>
  )
}
