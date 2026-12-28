import { useCallback, useEffect, useMemo, useState } from 'react'
import { Alert, Button, Drawer, Form, Input, InputNumber, Modal, Select, Space, Switch, Table, Tag, message } from 'antd'
import { AppstoreOutlined, EditOutlined, InfoCircleOutlined, PlusOutlined, ReloadOutlined, SyncOutlined } from '@ant-design/icons'
import { PageHead, Panel, StatusTag } from '../components/ui.jsx'
import { createResource, fetchAll, fetchBlob, removeResource, runResourceAction, updateResource } from '../api/client'

const TYPE_LABELS = {
  helm: 'HTTP Helm',
  oci: 'OCI Registry',
  git: 'Git Catalog',
}

const TYPE_HELP = {
  helm: '填写仓库根地址或完整 index.yaml 地址，支持基本认证、自定义 CA 与跳过 TLS 校验。',
  oci: '填写 oci://registry/path 或 oci://registry，刷新时读取 SemVer 标签；仓库根地址会枚举 Registry 下的 Repositories。',
  git: '填写 Git 仓库地址与分支。优先读取仓库内 index.yaml，没有 index 时扫描 Chart 目录和 tgz 包生成索引。',
}

function ChartIcon({ repoId, chart }) {
  const [src, setSrc] = useState('')
  const iconKey = chart?.iconURL || chart?.icon || chart?.iconPath || ''

  useEffect(() => {
    if (!repoId || !iconKey || !chart?.name) {
      setSrc('')
      return undefined
    }
    let active = true
    let objectUrl = ''
    fetchBlob(`/workload/catalog-repos/${repoId}/icon`, {
      chartName: chart.name,
      version: chart.version || '',
    }).then((blob) => {
      if (!active) return
      objectUrl = URL.createObjectURL(blob)
      setSrc(objectUrl)
    }).catch(() => {
      if (active) setSrc('')
    })
    return () => {
      active = false
      if (objectUrl) URL.revokeObjectURL(objectUrl)
    }
  }, [repoId, chart?.name, chart?.version, iconKey])

  if (src) {
    return (
      <img
        src={src}
        alt={chart?.name || 'chart icon'}
        style={{ width: 36, height: 36, objectFit: 'contain', borderRadius: 8, background: '#fff', border: '1px solid #eef1f5' }}
      />
    )
  }
  return (
    <div style={{ width: 36, height: 36, display: 'grid', placeItems: 'center', borderRadius: 8, background: '#f5f7fa', color: '#9aa7b5' }}>
      <AppstoreOutlined />
    </div>
  )
}

export function HelmCatalog() {
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)
  const [refreshingId, setRefreshingId] = useState(null)
  const [togglingId, setTogglingId] = useState(null)
  const [keyword, setKeyword] = useState('')
  const [editing, setEditing] = useState(null)
  const [modalOpen, setModalOpen] = useState(false)
  const [saving, setSaving] = useState(false)
  const [detailRow, setDetailRow] = useState(null)
  const [infoOpen, setInfoOpen] = useState(false)
  const [infoLoading, setInfoLoading] = useState(false)
  const [infoData, setInfoData] = useState(null)
  const [form] = Form.useForm()
  const repoType = Form.useWatch('type', form) || 'helm'

  const load = useCallback(async () => {
    setLoading(true)
    try {
      setRows(await fetchAll('workload', 'catalog-repos'))
    } catch (err) {
      setRows([])
      message.error(err.message || '读取 Helm Catalog 仓库失败')
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    load()
    window.addEventListener('kcloudde:data-changed', load)
    return () => window.removeEventListener('kcloudde:data-changed', load)
  }, [load])

  const openCreate = () => {
    setEditing(null)
    form.resetFields()
    form.setFieldsValue({
      type: 'helm',
      enabled: true,
      refreshInterval: 3600,
      minWait: 300,
      maxWait: 1200,
      maxRetries: 3,
      serviceAccount: '',
      serviceAccountNamespace: '',
      insecurePlainHttp: false,
      insecureSkipTLSVerify: false,
      disableSameOriginCheck: false,
      username: '',
      password: '',
      sshPrivateKey: '',
      sshKnownHosts: '',
      caBundle: '',
    })
    setModalOpen(true)
  }

  const openEdit = (row) => {
    setEditing(row)
    form.resetFields()
    form.setFieldsValue({
      type: row.type || 'helm',
      name: row.name,
      url: row.url || '',
      gitRepo: row.gitRepo || (row.type === 'git' ? row.url : '') || '',
      gitBranch: row.gitBranch || '',
      description: row.description || '',
      username: row.username || '',
      password: '',
      sshPrivateKey: '',
      sshKnownHosts: row.sshKnownHosts || '',
      caBundle: row.caBundle || '',
      enabled: row.enabled !== false,
      refreshInterval: Number(row.refreshInterval) || (row.type === 'oci' ? 86400 : 3600),
      minWait: Number(row.exponentialBackOffValues?.minWait) || (row.type === 'oci' ? 1 : 300),
      maxWait: Number(row.exponentialBackOffValues?.maxWait) || (row.type === 'oci' ? 5 : 1200),
      maxRetries: Number(row.exponentialBackOffValues?.maxRetries ?? (row.type === 'oci' ? 5 : 3)),
      serviceAccount: row.serviceAccount || '',
      serviceAccountNamespace: row.serviceAccountNamespace || '',
      insecurePlainHttp: Boolean(row.insecurePlainHttp),
      insecureSkipTLSVerify: Boolean(row.insecureSkipTLSVerify),
      disableSameOriginCheck: Boolean(row.disableSameOriginCheck),
    })
    setModalOpen(true)
  }

  const submit = async () => {
    let values
    try { values = await form.validateFields() } catch { return }
    const type = values.type || 'helm'
    const payload = {
      name: editing ? editing.name : values.name.trim(),
      type,
      description: values.description || '',
      username: (values.username || '').trim(),
      caBundle: values.caBundle || '',
      insecureSkipTLSVerify: Boolean(values.insecureSkipTLSVerify),
      enabled: values.enabled !== false,
      refreshInterval: Number(values.refreshInterval) || 0,
      exponentialBackOffValues: {
        minWait: Number(values.minWait) || 1,
        maxWait: Number(values.maxWait) || 1,
        maxRetries: Number(values.maxRetries) || 0,
      },
      serviceAccount: (values.serviceAccount || '').trim(),
      serviceAccountNamespace: (values.serviceAccountNamespace || '').trim(),
    }
    if (type === 'helm') {
      payload.url = values.url.trim()
      payload.disableSameOriginCheck = Boolean(values.disableSameOriginCheck)
    } else if (type === 'oci') {
      payload.url = values.url.trim()
      payload.insecurePlainHttp = Boolean(values.insecurePlainHttp)
    } else {
      payload.gitRepo = values.gitRepo.trim()
      payload.gitBranch = (values.gitBranch || '').trim()
      payload.sshKnownHosts = values.sshKnownHosts || ''
    }
    if (values.password) payload.password = values.password
    if (type === 'git' && values.sshPrivateKey) payload.sshPrivateKey = values.sshPrivateKey

    setSaving(true)
    try {
      if (editing) {
        await updateResource('workload', 'catalog-repos', editing, payload)
        message.success('Catalog 仓库已更新并刷新')
      } else {
        await createResource('workload', 'catalog-repos', payload)
        message.success('Catalog 仓库已创建并刷新')
      }
      setModalOpen(false)
      await load()
    } catch (err) {
      message.error(err.message || '保存 Catalog 仓库失败')
    } finally {
      setSaving(false)
    }
  }

  const refresh = async (row) => {
    setRefreshingId(row._id)
    try {
      const updated = await runResourceAction('workload', 'catalog-repos', row, 'refresh')
      if (updated?.status === 'Error') {
        message.warning(`刷新失败：${updated.error || '无法读取仓库索引'}`)
      } else {
        message.success(`已刷新 ${updated?.chartCount || 0} 个 Chart、${updated?.versionCount || 0} 个版本`)
      }
      await load()
      if (detailRow?._id === row._id) {
        setDetailRow(updated)
      }
    } catch (err) {
      message.error(err.message || '刷新 Catalog 失败')
    } finally {
      setRefreshingId(null)
    }
  }

  const toggleEnabled = async (row) => {
    const action = row.enabled === false ? 'enable' : 'disable'
    setTogglingId(row._id)
    try {
      const updated = await runResourceAction('workload', 'catalog-repos', row, action)
      message.success(action === 'enable' ? 'Catalog 仓库已启用' : 'Catalog 仓库已停用')
      await load()
      if (detailRow?._id === row._id) setDetailRow(updated)
    } catch (err) {
      message.error(err.message || (action === 'enable' ? '启用失败' : '停用失败'))
    } finally {
      setTogglingId(null)
    }
  }

  const remove = (row) => {
    Modal.confirm({
      title: '删除 Catalog 仓库',
      content: `确定删除 ${TYPE_LABELS[row.type] || row.type} 仓库 ${row.name} 吗？已安装的 Release 不会卸载。`,
      okText: '删除',
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          await removeResource('workload', 'catalog-repos', row)
          message.success('Catalog 仓库已删除')
          await load()
        } catch (err) {
          message.error(err.message || '删除失败')
          throw err
        }
      },
    })
  }

  const loadChartInfo = async (chart) => {
    setInfoData(null)
    setInfoOpen(true)
    setInfoLoading(true)
    try {
      const data = await runResourceAction('workload', 'catalog-repos', detailRow, 'info', {
        chartName: chart.name,
        version: chart.version,
      })
      setInfoData({ ...data, name: chart.name, version: chart.version })
    } catch (err) {
      setInfoOpen(false)
      message.error(err.message || '读取 Chart 详情失败')
    } finally {
      setInfoLoading(false)
    }
  }

  const filtered = useMemo(() => {
    const kw = keyword.trim().toLowerCase()
    if (!kw) return rows
    return rows.filter((row) => [row.name, row.url, row.type, row.description, row.status]
      .some((value) => String(value || '').toLowerCase().includes(kw)))
  }, [rows, keyword])

  const columns = [
    {
      title: '仓库', dataIndex: 'name',
      render: (value, row) => (
        <div>
          <div style={{ fontWeight: 600 }}>{value}</div>
          <div className="muted mono" style={{ fontSize: 12 }}>{row.url}</div>
          {row.gitBranch && <Tag bordered={false} style={{ marginTop: 4 }}>分支 {row.gitBranch}</Tag>}
        </div>
      ),
    },
    { title: '类型', dataIndex: 'type', render: (value) => <Tag bordered={false} color={value === 'oci' ? 'geekblue' : value === 'git' ? 'purple' : 'blue'}>{TYPE_LABELS[value] || value || 'HTTP Helm'}</Tag> },
    {
      title: '启用', dataIndex: 'enabled',
      render: (value, row) => (
        <Switch
          size="small"
          checked={value !== false}
          loading={togglingId === row._id}
          onChange={() => toggleEnabled(row)}
        />
      ),
    },
    {
      title: '状态', dataIndex: 'status',
      render: (value, row) => (
        <div>
          <StatusTag value={value || 'Pending'} />
          {value === 'Disabled' && <Tag bordered={false} style={{ marginLeft: 4 }}>已停用</Tag>}
          {Number(row.numberOfRetries || 0) > 0 && <div className="muted" style={{ fontSize: 12 }}>重试 {row.numberOfRetries} 次</div>}
          {row.nextRetryAt && <div className="muted" style={{ fontSize: 12 }}>下次重试 {row.nextRetryAt}</div>}
          {Array.isArray(row.conditions) && row.conditions.length > 0 && (
            <div className="muted" style={{ fontSize: 12 }}>
              {row.conditions.map((condition) => `${condition.type}=${condition.status}${condition.reason ? `(${condition.reason})` : ''}`).join(' · ')}
            </div>
          )}
        </div>
      ),
    },
    { title: 'Chart 数', dataIndex: 'chartCount', render: (value) => value ?? 0 },
    { title: '版本数', dataIndex: 'versionCount', render: (value) => value ?? 0 },
    { title: '刷新间隔', dataIndex: 'refreshInterval', render: (value) => <span className="muted">{value ? `${value}s` : '-'}</span> },
    { title: '最近刷新', dataIndex: 'lastSyncAt', render: (value) => <span className="muted">{value || '-'}</span> },
    { title: '说明', dataIndex: 'description', render: (value) => value || <span className="muted">-</span> },
    {
      title: '错误', dataIndex: 'error',
      render: (value) => value ? <span style={{ color: '#c0392b', fontSize: 12 }}>{value}</span> : <span className="muted">-</span>,
    },
    {
      title: '操作', key: 'op', fixed: 'right', width: 320,
      render: (_, row) => (
        <Space size={2}>
          <Button type="link" size="small" icon={<AppstoreOutlined />} onClick={() => setDetailRow(row)}>Charts</Button>
          <Button type="link" size="small" icon={<SyncOutlined />} loading={refreshingId === row._id} disabled={row.enabled === false} onClick={() => refresh(row)}>刷新</Button>
          <Button type="link" size="small" icon={<EditOutlined />} onClick={() => openEdit(row)}>编辑</Button>
          <Button type="link" size="small" danger onClick={() => remove(row)}>删除</Button>
        </Space>
      ),
    },
  ]

  const charts = Array.isArray(detailRow?.charts) ? detailRow.charts : []
  const schemaText = infoData?.valuesSchema
    ? JSON.stringify(infoData.valuesSchema, null, 2)
    : (infoData?.schemaText || '')

  return (
    <>
      <PageHead
        title="Helm Chart 仓库"
        desc="管理全局 HTTP/OCI/Git Helm Catalog，刷新并缓存 index；Chart 详情按需读取真实归档中的默认 values、values.schema.json、questions.yaml 与 README。"
        extra={<Space><Button icon={<ReloadOutlined />} onClick={load}>刷新列表</Button><Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>添加仓库</Button></Space>}
      />
      <Panel
        title="Catalog 仓库"
        icon={<AppstoreOutlined />}
        extra={<Input allowClear value={keyword} onChange={(event) => setKeyword(event.target.value)} placeholder="搜索仓库 / URL / 类型 / 状态" style={{ width: 300 }} />}
      >
        <Table
          rowKey={(row) => row.name}
          columns={columns}
          dataSource={filtered}
          loading={loading}
          size="middle"
          scroll={{ x: 'max-content' }}
          pagination={{ pageSize: 20, hideOnSinglePage: true }}
        />
      </Panel>

      <Modal
        title={editing ? `编辑仓库 · ${editing.name}` : '添加 Helm 仓库'}
        open={modalOpen}
        onCancel={() => setModalOpen(false)}
        onOk={submit}
        confirmLoading={saving}
        okText={editing ? '保存并刷新' : '创建并刷新'}
        cancelText="取消"
        width={640}
        destroyOnClose
      >
        <Form form={form} layout="vertical" style={{ marginTop: 12 }}>
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
            <Form.Item label="仓库名称" name="name" rules={[{ required: true, message: '请输入名称' }]}>
              <Input disabled={Boolean(editing)} placeholder="例如 bitnami" />
            </Form.Item>
            <Form.Item label="仓库类型" name="type" rules={[{ required: true }]}>
              <Select
                options={[
                  { label: 'HTTP Helm', value: 'helm' },
                  { label: 'OCI Registry', value: 'oci' },
                  { label: 'Git Catalog', value: 'git' },
                ]}
              />
            </Form.Item>
          </div>
          <Alert type="info" showIcon message={TYPE_HELP[repoType]} style={{ marginBottom: 12 }} />

          {repoType === 'git' ? (
            <>
              <Form.Item label="Git 仓库地址" name="gitRepo" rules={[{ required: true, message: '请输入 Git 仓库地址' }]}>
                <Input className="mono" placeholder="https://git.example.com/team/charts.git" />
              </Form.Item>
              <Form.Item label="Git 分支" name="gitBranch" extra="留空使用远程默认分支。">
                <Input placeholder="main" />
              </Form.Item>
            </>
          ) : (
            <Form.Item
              label={repoType === 'oci' ? 'OCI URL' : 'HTTP 仓库 URL'}
              name="url"
              rules={[
                { required: true, message: '请输入仓库 URL' },
                {
                  validator: (_, value) => {
                    if (!value) return Promise.resolve()
                    if (repoType === 'oci' && !/^oci:\/\/[^/\s]+/i.test(value)) return Promise.reject(new Error('OCI URL 必须以 oci:// 开头'))
                    if (repoType === 'helm' && !/^https?:\/\/[^/\s]+/i.test(value)) return Promise.reject(new Error('HTTP 仓库 URL 必须以 http:// 或 https:// 开头'))
                    return Promise.resolve()
                  },
                },
              ]}
              extra={repoType === 'helm' ? '可填写仓库根地址或完整 index.yaml 地址。' : '可填写单个 OCI 仓库或 Registry 根地址。'}
            >
              <Input className="mono" placeholder={repoType === 'oci' ? 'oci://registry.example.com/team' : 'https://charts.example.com/stable'} />
            </Form.Item>
          )}

          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
            <Form.Item label="用户名" name="username" extra="用于 HTTP Basic / OCI / Git HTTPS 认证。">
              <Input autoComplete="off" />
            </Form.Item>
            <Form.Item label={editing ? '密码（留空保留已保存密码）' : '密码'} name="password">
              <Input.Password autoComplete="new-password" />
            </Form.Item>
          </div>

          {repoType === 'git' && (
            <>
              <Form.Item label={editing ? 'SSH 私钥（留空保留已保存私钥）' : 'SSH 私钥'} name="sshPrivateKey" extra="SSH 仓库认证；私钥会加密保存，不随 API 返回。">
                <Input.TextArea rows={4} className="mono" placeholder="-----BEGIN OPENSSH PRIVATE KEY-----" />
              </Form.Item>
              <Form.Item label="SSH known_hosts（可选）" name="sshKnownHosts" extra="填写后启用严格主机校验；留空使用 SSH accept-new。">
                <Input.TextArea rows={2} className="mono" />
              </Form.Item>
            </>
          )}

          <Form.Item label="CA Bundle（PEM，可选）" name="caBundle">
            <Input.TextArea rows={3} className="mono" placeholder="-----BEGIN CERTIFICATE-----" />
          </Form.Item>

          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr 1fr' }}>
            <Form.Item label="刷新间隔（秒）" name="refreshInterval" extra="≤0 使用默认值（HTTP/Git 3600，OCI 86400）。">
              <InputNumber style={{ width: '100%' }} min={0} />
            </Form.Item>
            <Form.Item label="退避最小等待（秒）" name="minWait" rules={[{ required: true, message: 'minWait' }]}>
              <InputNumber style={{ width: '100%' }} min={1} />
            </Form.Item>
            <Form.Item label="退避最大等待（秒）" name="maxWait" rules={[{ required: true, message: 'maxWait' }]}>
              <InputNumber style={{ width: '100%' }} min={1} />
            </Form.Item>
          </div>
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr 1fr' }}>
            <Form.Item label="最大重试次数" name="maxRetries" rules={[{ required: true, message: 'maxRetries' }]}>
              <InputNumber style={{ width: '100%' }} min={0} />
            </Form.Item>
            <Form.Item label="ServiceAccount（展示）" name="serviceAccount">
              <Input placeholder="可选" />
            </Form.Item>
            <Form.Item label="ServiceAccount 命名空间" name="serviceAccountNamespace">
              <Input placeholder="可选" />
            </Form.Item>
          </div>
          <Space size={24} wrap>
            <Form.Item label="启用仓库" name="enabled" valuePropName="checked" style={{ marginBottom: 8 }}>
              <Switch />
            </Form.Item>
            {repoType === 'oci' && (
              <Form.Item label="允许 OCI Plain HTTP" name="insecurePlainHttp" valuePropName="checked" style={{ marginBottom: 8 }}>
                <Switch />
              </Form.Item>
            )}
            <Form.Item label="跳过 TLS 校验" name="insecureSkipTLSVerify" valuePropName="checked" style={{ marginBottom: 8 }}>
              <Switch />
            </Form.Item>
            {repoType === 'helm' && (
              <Form.Item label="跨源发送 Basic Auth" name="disableSameOriginCheck" valuePropName="checked" style={{ marginBottom: 8 }}>
                <Switch />
              </Form.Item>
            )}
          </Space>
          <Form.Item label="说明" name="description"><Input /></Form.Item>
        </Form>
      </Modal>

      <Drawer title={`Charts · ${detailRow?.name || ''}`} open={Boolean(detailRow)} onClose={() => setDetailRow(null)} width={1000}>
        {detailRow?.error && <Alert type="error" showIcon message={detailRow.error} style={{ marginBottom: 10 }} />}
        {detailRow && (
          <Alert
            type="info"
            showIcon
            message={`${TYPE_LABELS[detailRow.type] || detailRow.type} · ${detailRow.chartCount || 0} Charts / ${detailRow.versionCount || 0} 版本`}
            style={{ marginBottom: 10 }}
          />
        )}
        <Table
          rowKey={(row) => `${row.name}/${row.version}`}
          dataSource={charts}
          pagination={{ pageSize: 20, showSizeChanger: true }}
          size="small"
          columns={[
            { title: '', key: 'icon', width: 54, render: (_, chart) => <ChartIcon repoId={detailRow?._id} chart={chart} /> },
            { title: 'Chart', dataIndex: 'name', render: (value) => <span className="mono" style={{ fontWeight: 600 }}>{value}</span> },
            { title: 'Chart 版本', dataIndex: 'version', render: (value) => <Tag bordered={false}>{value}</Tag> },
            { title: '应用版本', dataIndex: 'appVersion', render: (value) => value || '-' },
            { title: '说明', dataIndex: 'description', render: (value) => value || <span className="muted">-</span> },
            { title: '创建时间', dataIndex: 'created', render: (value) => <span className="muted" style={{ fontSize: 12 }}>{value || '-'}</span> },
            {
              title: '详情', key: 'info', width: 90,
              render: (_, chart) => <Button type="link" size="small" icon={<InfoCircleOutlined />} onClick={() => loadChartInfo(chart)}>查看</Button>,
            },
          ]}
        />
      </Drawer>

      <Modal
        title={`Chart 详情 · ${infoData?.name || ''}${infoData?.version ? ` ${infoData.version}` : ''}`}
        open={infoOpen}
        onCancel={() => setInfoOpen(false)}
        footer={<Button onClick={() => setInfoOpen(false)}>关闭</Button>}
        width={920}
      >
        {infoLoading ? (
          <div className="muted" style={{ padding: 24 }}>正在读取 Chart 归档与 values schema…</div>
        ) : infoData && (
          <div style={{ maxHeight: '68vh', overflow: 'auto' }}>
            {infoData.valuesSchema && <Alert type="success" showIcon message="Chart 包含 values.schema.json，安装/升级 values 将受 Helm schema 校验。" style={{ marginBottom: 12 }} />}
            {infoData.valuesSchemaError && <Alert type="warning" showIcon message={`values.schema.json 解析失败：${infoData.valuesSchemaError}`} style={{ marginBottom: 12 }} />}
            {schemaText && (
              <section style={{ marginBottom: 16 }}>
                <div style={{ fontWeight: 600, marginBottom: 6 }}>values.schema.json</div>
                <pre className="mono" style={{ margin: 0, padding: 12, borderRadius: 8, background: '#f7f9fb', whiteSpace: 'pre-wrap', maxHeight: 260, overflow: 'auto' }}>{schemaText}</pre>
              </section>
            )}
            <section style={{ marginBottom: 16 }}>
              <div style={{ fontWeight: 600, marginBottom: 6 }}>Chart 默认 values</div>
              <pre className="mono" style={{ margin: 0, padding: 12, borderRadius: 8, background: '#f7f9fb', whiteSpace: 'pre-wrap', maxHeight: 260, overflow: 'auto' }}>{JSON.stringify(infoData.values || {}, null, 2)}</pre>
            </section>
            {infoData.questions && (
              <section style={{ marginBottom: 16 }}>
                <div style={{ fontWeight: 600, marginBottom: 6 }}>questions.yaml</div>
                <pre className="mono" style={{ margin: 0, padding: 12, borderRadius: 8, background: '#f7f9fb', whiteSpace: 'pre-wrap', maxHeight: 220, overflow: 'auto' }}>{JSON.stringify(infoData.questions, null, 2)}</pre>
              </section>
            )}
            {(infoData.readme || infoData.appReadme) && (
              <section>
                <div style={{ fontWeight: 600, marginBottom: 6 }}>README</div>
                <pre style={{ margin: 0, padding: 12, borderRadius: 8, background: '#f7f9fb', whiteSpace: 'pre-wrap', maxHeight: 280, overflow: 'auto' }}>{infoData.readme || infoData.appReadme}</pre>
              </section>
            )}
          </div>
        )}
      </Modal>
    </>
  )
}
