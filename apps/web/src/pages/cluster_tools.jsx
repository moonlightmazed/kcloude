import { useEffect, useMemo, useState } from 'react'
import { Alert, Button, Form, Input, InputNumber, Modal, Select, Space, Switch, Table, Tag, message } from 'antd'
import { AppstoreOutlined, CloudDownloadOutlined, ReloadOutlined, RocketOutlined } from '@ant-design/icons'
import { PageHead, StatusTag } from '../components/ui.jsx'
import {
  configureClusterTool,
  fetchClusterToolSchema,
  fetchClusterTools,
  installClusterTool,
  launchClusterTool,
  removeClusterToolCrds,
  uninstallClusterTool,
  upgradeClusterTool,
} from '../api/cluster_tools.js'
import { useAppStore } from '../store/useAppStore.js'

const TOOL_LABELS = {
  monitoring: 'Monitoring',
  logging: 'Logging',
  'alerting-drivers': 'Alerting Drivers',
  istio: 'Istio',
  gatekeeper: 'OPA Gatekeeper',
  neuvector: 'NeuVector',
  longhorn: 'Longhorn',
}

const STATUS_LABELS = {
  'not-installed': '未安装',
  installing: '安装中',
  upgrading: '升级中',
  configuring: '配置更新中',
  uninstalling: '卸载中',
  'removing-crds': '删除 CRD 中',
  pending: '等待就绪',
  ready: '已就绪',
  degraded: '降级',
  failed: '失败',
}

function statusLabel(value) {
  return STATUS_LABELS[value] || value || '-'
}

function defaultFormValues(schema, row) {
  const values = {}
  const overrides = row?.userOverrides || {}
  ;(schema.fields || []).forEach((field) => {
    if (Object.prototype.hasOwnProperty.call(overrides, field.key)) {
      values[field.key] = overrides[field.key]
    } else if (field.default !== undefined) {
      values[field.key] = field.default
    }
  })
  return values
}

function collectOverrides(schema, formValues) {
  const values = {}
  ;(schema.fields || []).forEach((field) => {
    const value = formValues[field.key]
    if (value === undefined || value === null) return
    if (typeof value === 'string' && value.trim() === '') return
    values[field.key] = typeof value === 'string' && field.type !== 'textarea' ? value.trim() : value
  })
  return values
}

function SchemaFields({ fields }) {
  if (!fields?.length) return <Alert type="info" showIcon message="该工具没有可配置项" />
  return fields.map((field) => {
    if (field.type === 'boolean') {
      return (
        <Form.Item key={field.key} label={field.label || field.key} name={field.key} valuePropName="checked">
          <Switch />
        </Form.Item>
      )
    }
    if (field.type === 'number') {
      return (
        <Form.Item key={field.key} label={field.label || field.key} name={field.key}>
          <InputNumber style={{ width: '100%' }} />
        </Form.Item>
      )
    }
    if (field.type === 'select') {
      return (
        <Form.Item key={field.key} label={field.label || field.key} name={field.key}>
          <Select options={(field.options || []).map((value) => ({ label: value, value }))} />
        </Form.Item>
      )
    }
    if (field.type === 'textarea') {
      return (
        <Form.Item key={field.key} label={field.label || field.key} name={field.key} extra={field.description}>
          <Input.TextArea rows={7} className="mono" />
        </Form.Item>
      )
    }
    return (
      <Form.Item key={field.key} label={field.label || field.key} name={field.key} extra={field.description}>
        <Input />
      </Form.Item>
    )
  })
}

export default function ClusterTools() {
  const clusterId = useAppStore((state) => state.clusterId)
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)
  const [busy, setBusy] = useState('')
  const [modal, setModal] = useState(null)
  const [schema, setSchema] = useState(null)
  const [schemaLoading, setSchemaLoading] = useState(false)
  const [form] = Form.useForm()
  const [version, setVersion] = useState('')

  const load = async (silent = false) => {
    if (!clusterId) {
      setRows([])
      return
    }
    if (!silent) setLoading(true)
    try {
      const list = await fetchClusterTools(clusterId)
      setRows(Array.isArray(list) ? list : [])
    } catch (err) {
      if (!silent) message.error(err.message || '加载集群工具失败')
    } finally {
      if (!silent) setLoading(false)
    }
  }

  useEffect(() => {
    load()
  }, [clusterId])

  const hasActiveJob = rows.some((row) => ['installing', 'upgrading', 'configuring', 'uninstalling', 'removing-crds', 'pending'].includes(row.status))
  useEffect(() => {
    if (!hasActiveJob || !clusterId) return undefined
    const timer = setInterval(() => load(true), 4000)
    return () => clearInterval(timer)
  }, [hasActiveJob, clusterId])

  const openAction = async (row, mode) => {
    setModal({ row, mode })
    setSchema(null)
    setVersion(row.version || row.defaultVersion || '')
    form.resetFields()
    if (mode === 'install' || mode === 'upgrade' || mode === 'configure') {
      setSchemaLoading(true)
      try {
        const result = await fetchClusterToolSchema(row.id, mode === 'configure' ? (row.version || row.defaultVersion) : (row.defaultVersion || ''))
        setSchema(result)
        form.setFieldsValue(defaultFormValues(result, row))
      } catch (err) {
        message.error(err.message || '加载工具配置失败')
      } finally {
        setSchemaLoading(false)
      }
    }
  }

  const submitModal = async () => {
    if (!modal) return
    const { row, mode } = modal
    const formValues = mode === 'uninstall' || mode === 'remove-crds' ? {} : await form.validateFields().catch(() => null)
    if (formValues === null) return
    const overrides = schema ? collectOverrides(schema, formValues) : {}
    setBusy(`${row.id}:${mode}`)
    try {
      if (mode === 'install') await installClusterTool({ cluster: clusterId, tool: row.id, version: version.trim() || row.defaultVersion, values: overrides })
      else if (mode === 'upgrade') await upgradeClusterTool({ cluster: clusterId, tool: row.id, version: version.trim() || row.defaultVersion, values: overrides })
      else if (mode === 'configure') await configureClusterTool(row.id, { cluster: clusterId, values: overrides })
      else if (mode === 'uninstall') await uninstallClusterTool({ cluster: clusterId, tool: row.id })
      else if (mode === 'remove-crds') await removeClusterToolCrds({ cluster: clusterId, tool: row.id })
      const labels = { install: '安装任务已提交', upgrade: '升级任务已提交', configure: '配置更新任务已提交', uninstall: '卸载任务已提交', 'remove-crds': '删除 CRD 任务已提交' }
      message.success(labels[mode] || '任务已提交')
      setModal(null)
      await load(true)
    } catch (err) {
      message.error(err.message || '操作失败')
    } finally {
      setBusy('')
    }
  }

  const launch = async (row) => {
    try {
      const result = await launchClusterTool(row.id, clusterId)
      if (result.path && result.ticket) {
        window.open(`${result.path}?ticket=${encodeURIComponent(result.ticket)}`, '_blank', 'noopener')
      }
    } catch (err) {
      message.error(err.message || '无法打开工具界面')
    }
  }

  const columns = useMemo(() => [
    {
      title: '工具', dataIndex: 'name', key: 'name',
      render: (value, row) => (
        <div>
          <div style={{ fontWeight: 600 }}>{TOOL_LABELS[row.id] || value || row.id}</div>
          <div className="muted" style={{ fontSize: 12 }}>{row.id} · {row.description}</div>
        </div>
      ),
    },
    {
      title: '状态', dataIndex: 'status', key: 'status',
      render: (value, row) => (
        <Space direction="vertical" size={2}>
          <Tag color={value === 'ready' ? 'success' : value === 'degraded' || value === 'failed' ? 'error' : value === 'not-installed' ? 'default' : 'processing'} bordered={false}>
            {statusLabel(value)}
          </Tag>
          {row.installed && <span className="muted" style={{ fontSize: 12 }}>release: {row.releaseStatus || '-'}</span>}
          {row.enabled === false && <Tag color="warning" bordered={false}>Feature 已关闭</Tag>}
        </Space>
      ),
    },
    { title: '版本', dataIndex: 'version', key: 'version', render: (value, row) => <span className="mono">{value || row.defaultVersion}</span> },
    { title: '命名空间', dataIndex: 'namespace', key: 'namespace', render: (value) => <span className="mono">{value}</span> },
    {
      title: '工作负载', key: 'workloads',
      render: (_, row) => {
        const list = row.workloads || []
        if (!row.installed) return <span className="muted">-</span>
        const ready = list.filter((item) => item.ready).length
        return <span className={ready === list.length && list.length > 0 ? '' : 'muted'}>{ready}/{list.length} 就绪</span>
      },
    },
    {
      title: '最近操作', key: 'job',
      render: (_, row) => row.job ? (
        <div>
          <div>{row.job.action?.replace('cluster-tool-', '')} · <StatusTag value={row.job.status} /></div>
          {row.job.error && <div className="muted" style={{ fontSize: 12, color: '#d9534f' }}>{row.job.error}</div>}
        </div>
      ) : <span className="muted">-</span>,
    },
    {
      title: '操作', key: 'actions', fixed: 'right', width: 360,
      render: (_, row) => (
        <Space wrap size={[4, 4]}>
          {!row.installed && <Button size="small" type="primary" icon={<CloudDownloadOutlined />} loading={busy === `${row.id}:install`} onClick={() => openAction(row, 'install')}>安装</Button>}
          {row.installed && <Button size="small" onClick={() => openAction(row, 'upgrade')}>升级</Button>}
          {row.installed && <Button size="small" onClick={() => openAction(row, 'configure')}>配置</Button>}
          {row.launchable && row.installed && <Button size="small" icon={<RocketOutlined />} onClick={() => launch(row)}>打开 UI</Button>}
          {row.installed && <Button size="small" danger onClick={() => Modal.confirm({
            title: `卸载 ${TOOL_LABELS[row.id] || row.id}`,
            content: '只卸载主 Helm release，保留命名空间、CRD 与用户创建的自定义资源；需要彻底清理时再使用「删除 CRD」。',
            okText: '确认卸载', okButtonProps: { danger: true }, cancelText: '取消',
            onOk: () => openAction(row, 'uninstall'),
          })}>卸载</Button>}
          {row.crdChartName && !row.installed && <Button size="small" danger onClick={() => Modal.confirm({
            title: `删除 ${TOOL_LABELS[row.id] || row.id} CRD`,
            content: '将卸载 CRD chart 并删除其清单内的 CRD，CRD 内的所有自定义资源会一并删除，此操作不可恢复。',
            okText: '确认删除 CRD', okButtonProps: { danger: true }, cancelText: '取消',
            onOk: () => openAction(row, 'remove-crds'),
          })}>删除 CRD</Button>}
        </Space>
      ),
    },
  ], [busy, clusterId])

  const modalTitle = modal ? `${({ install: '安装', upgrade: '升级', configure: '配置', uninstall: '卸载', 'remove-crds': '删除 CRD' }[modal.mode] || '')} ${TOOL_LABELS[modal.row.id] || modal.row.id}` : ''

  return (
    <>
      <PageHead
        title="集群工具"
        desc="统一安装与管理 Monitoring、Logging、Alerting Drivers、Istio、OPA Gatekeeper、NeuVector、Longhorn；版本来自默认 Catalog 仓库 rancher-charts（Rancher v2.11 对齐版本）。"
        extra={<Button icon={<ReloadOutlined />} loading={loading} onClick={() => load()}>刷新</Button>}
      />
      {!clusterId && <Alert type="warning" showIcon message="请先在顶部选择一个已导入集群" style={{ marginBottom: 14 }} />}
      <Alert type="info" showIcon style={{ marginBottom: 14 }} message="安装/升级/卸载为异步 Helm 操作，任务状态与日志落库在 Helm 操作记录中；卸载只删主 release，CRD 与用户资源保留。" />
      <section className="panel table-panel">
        <Table
          rowKey="id"
          size="middle"
          loading={loading}
          columns={columns}
          dataSource={rows}
          pagination={false}
          scroll={{ x: 1400 }}
          expandable={{
            expandedRowRender: (row) => (
              <div style={{ padding: '4px 0' }}>
                <div style={{ marginBottom: 6 }}><b>验收状态：</b>{row.acceptance || '未验收'} {row.feature ? `· Feature ${row.feature}: ${row.enabled ? '开启' : '关闭'}` : ''}</div>
                {(row.workloads || []).length > 0 && (
                  <div style={{ marginBottom: 6 }}>
                    <b>工作负载：</b>
                    {(row.workloads || []).map((item) => (
                      <Tag key={`${item.kind}/${item.name}`} color={item.ready ? 'success' : 'warning'} bordered={false} style={{ marginBottom: 4 }}>
                        {item.kind}/{item.name} {item.readyReplicas}/{item.desired}
                      </Tag>
                    ))}
                  </div>
                )}
                {(row.crds?.missing || []).length > 0 && (
                  <div style={{ color: '#c5821e' }}><b>缺失 CRD：</b>{(row.crds.missing || []).join('、')}</div>
                )}
                {row.error && <div style={{ color: '#d9534f' }}><b>错误：</b>{row.error}</div>}
              </div>
            ),
          }}
        />
      </section>
      <Modal
        title={modalTitle}
        open={Boolean(modal)}
        onCancel={() => setModal(null)}
        onOk={submitModal}
        confirmLoading={modal ? busy === `${modal.row.id}:${modal.mode}` : false}
        okText={modal?.mode === 'uninstall' || modal?.mode === 'remove-crds' ? '确认' : '提交'}
        okButtonProps={modal?.mode === 'uninstall' || modal?.mode === 'remove-crds' ? { danger: true } : undefined}
        cancelText="取消"
        width={720}
        destroyOnClose
      >
        {modal && (
          <>
            {modal.mode === 'uninstall' && <Alert type="warning" showIcon style={{ marginBottom: 12 }} message="只卸载主 Helm release，命名空间、CRD 与用户自定义资源保留。" />}
            {modal.mode === 'remove-crds' && <Alert type="error" showIcon style={{ marginBottom: 12 }} message="将删除该 chart 清单内的 CRD 及全部自定义资源，不可恢复。" />}
            {(modal.mode === 'install' || modal.mode === 'upgrade') && (
              <Form.Item label="版本" style={{ marginBottom: 12 }}>
                <Input value={version} onChange={(event) => setVersion(event.target.value)} placeholder={modal.row.defaultVersion} />
              </Form.Item>
            )}
            {schemaLoading && <Alert type="info" showIcon message="正在加载配置表单..." />}
            {!schemaLoading && schema && (
              <Form form={form} layout="vertical" style={{ maxHeight: 520, overflow: 'auto', paddingRight: 6 }}>
                <SchemaFields fields={schema.fields} />
              </Form>
            )}
          </>
        )}
      </Modal>
    </>
  )
}
