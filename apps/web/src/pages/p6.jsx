import { useEffect, useState } from 'react'
import { Button, Form, Input, InputNumber, Modal, Select, Switch, Table, message } from 'antd'
import { PlusOutlined, CloudDownloadOutlined, SafetyCertificateOutlined, DatabaseOutlined, ReloadOutlined } from '@ant-design/icons'
import { DataTablePage, PageHead, StatusTag, RowActions, ServerTable, Panel } from '../components/ui.jsx'
import { createResource, listResource, postJson, request, resourceFetcher, runResourceAction } from '../api/client'
import { useAppStore } from '../store/useAppStore'

const fetchPlatformBackups = resourceFetcher('ops', 'platform-backups')
const fetchPlatformRestores = resourceFetcher('ops', 'platform-restores')
const fetchResourceSets = resourceFetcher('ops', 'resource-sets')
const fetchClusterScans = resourceFetcher('ops', 'cluster-scans')
const fetchScanProfiles = resourceFetcher('ops', 'scan-profiles')
const fetchScanReports = resourceFetcher('ops', 'scan-reports')
const fetchPSATemplates = resourceFetcher('cluster', 'psa-templates')

function downloadContent(filename, content, contentType = 'application/json') {
  const blob = new Blob([content], { type: contentType })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  a.click()
  URL.revokeObjectURL(url)
}

export function PlatformBackup() {
  const [createOpen, setCreateOpen] = useState(false)
  const [restoreOpen, setRestoreOpen] = useState(false)
  const [filesOpen, setFilesOpen] = useState(false)
  const [files, setFiles] = useState([])
  const [submitting, setSubmitting] = useState(false)
  const [backupForm] = Form.useForm()
  const [restoreForm] = Form.useForm()
  const [resourceSets, setResourceSets] = useState([])

  useEffect(() => {
    fetchResourceSets({ page: 1, pageSize: 100 }).then((res) => setResourceSets(res.data || [])).catch(() => {})
  }, [])

  const submitBackup = async () => {
    let v
    try { v = await backupForm.validateFields() } catch { return }
    setSubmitting(true)
    try {
      const storageLocation = {}
      if (v.s3Endpoint) {
        storageLocation.s3 = {
          endpoint: v.s3Endpoint, bucket: v.s3Bucket || '', region: v.s3Region || 'us-east-1',
          folder: v.s3Folder || '', accessKeySecretName: v.accessKeySecretName || '',
          secretKeySecretName: v.secretKeySecretName || '', insecureSkipTLSVerify: Boolean(v.insecureSkipTLSVerify),
        }
      }
      await createResource('ops', 'platform-backups', {
        name: v.name, description: v.description || '', schedule: v.schedule || '',
        retentionCount: Number(v.retentionCount || 10), resourceSetName: v.resourceSetName || 'kcloude-full',
        encryptionSecretName: v.encryptionSecretName || '', storageLocation,
      })
      message.success('平台备份策略已创建')
      setCreateOpen(false)
      backupForm.resetFields()
    } catch (err) {
      message.error(err.message || '创建失败')
    } finally {
      setSubmitting(false)
    }
  }

  const submitRestore = async () => {
    let v
    try { v = await restoreForm.validateFields() } catch { return }
    setSubmitting(true)
    try {
      await createResource('ops', 'platform-restores', {
        name: v.name, backupFilename: v.backupFilename, prune: v.prune !== false,
        encryptionSecretName: v.encryptionSecretName || '', ignoreErrors: Boolean(v.ignoreErrors),
      })
      message.success('恢复任务已提交，平台进入维护模式')
      setRestoreOpen(false)
      restoreForm.resetFields()
    } catch (err) {
      message.error(err.message || '恢复失败')
    } finally {
      setSubmitting(false)
    }
  }

  const showFiles = async (row) => {
    try {
      const res = await request(`/ops/platform-backups/${row._id}/files`)
      setFiles(res.data || [])
      setFilesOpen(true)
    } catch (err) {
      message.error(err.message || '读取备份文件失败')
    }
  }

  const columns = [
    { title: '策略', dataIndex: 'name', render: (v) => <b>{v}</b> },
    { title: '调度', dataIndex: 'schedule', render: (v) => <span className="mono">{v || '仅按需'}</span> },
    { title: '保留份数', dataIndex: 'retentionCount' },
    { title: 'ResourceSet', dataIndex: 'resourceSetName' },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '最近快照', dataIndex: 'lastSnapshotTs', render: (v) => <span className="muted">{v || '-'}</span> },
    { title: '下次快照', dataIndex: 'nextSnapshotAt', render: (v) => v || '-' },
    { title: '文件', dataIndex: 'filename', render: (v) => <span className="mono" style={{ fontSize: 12 }}>{v || '-'}</span> },
    {
      title: '操作', key: 'op', fixed: 'right',
      render: (_, r) => (
        <div style={{ display: 'flex' }}>
          <Button type="link" size="small" onClick={() => runResourceAction('ops', 'platform-backups', r, 'runNow').then(() => message.success('备份任务已入队')).catch((e) => message.error(e.message))}>立即备份</Button>
          <Button type="link" size="small" onClick={() => showFiles(r)}>文件</Button>
          <RowActions items={['删除']} resource={{ module: 'ops', resource: 'platform-backups', row: r }} />
        </div>
      ),
    },
  ]
  const restoreColumns = [
    { title: '恢复任务', dataIndex: 'name', render: (v) => <b>{v}</b> },
    { title: '备份文件', dataIndex: 'backupFilename', render: (v) => <span className="mono" style={{ fontSize: 12 }}>{v}</span> },
    { title: 'prune', dataIndex: 'prune', render: (v) => (v === false ? '否' : '是') },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '完成时间', dataIndex: 'restoreCompletionTs', render: (v) => <span className="muted">{v || '-'}</span> },
    { title: '错误', dataIndex: 'lastError', render: (v) => <span style={{ color: '#d9534f' }}>{v || '-'}</span> },
  ]
  return (
    <>
      <DataTablePage
        title="平台备份"
        desc="备份 Kcloude 平台自身数据（MySQL 业务表、设置、密钥材料与认证配置），支持本地目录或 S3/MinIO、AES-256-GCM 加密、按份数保留与恢复。"
        fetchData={fetchPlatformBackups}
        module="ops"
        resource="platform-backups"
        columns={columns}
        searchPlaceholder="搜索备份策略 / ResourceSet"
        extra={<Button type="primary" icon={<PlusOutlined />} onClick={() => setCreateOpen(true)}>创建平台备份</Button>}
      />
      <Panel title="恢复记录" extra={<Button size="small" onClick={() => setRestoreOpen(true)}>新建恢复</Button>} style={{ marginTop: 16 }}>
        <ServerTable module="ops" resource="platform-restores" columns={restoreColumns} pagination={false} />
      </Panel>
      <Panel title="ResourceSet" style={{ marginTop: 16 }}>
        <ServerTable module="ops" resource="resource-sets" columns={[
          { title: '名称', dataIndex: 'name' }, { title: '说明', dataIndex: 'description' },
          { title: '内置', dataIndex: 'builtin', render: (v) => (v ? '是' : '否') },
        ]} pagination={false} />
      </Panel>
      <Modal title="创建平台备份" open={createOpen} onCancel={() => setCreateOpen(false)} onOk={submitBackup} confirmLoading={submitting} okText="创建" cancelText="取消" destroyOnClose width={720}>
        <Form form={backupForm} layout="vertical" style={{ marginTop: 12 }} initialValues={{ retentionCount: 10, resourceSetName: 'kcloude-full', schedule: '0 2 * * *' }}>
          <Form.Item label="策略名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input /></Form.Item>
          <Form.Item label="调度（5 段 cron，可空=仅按需）" name="schedule"><Input placeholder="0 2 * * *" /></Form.Item>
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr', gap: 12 }}>
            <Form.Item label="保留份数" name="retentionCount"><InputNumber min={1} style={{ width: '100%' }} /></Form.Item>
            <Form.Item label="ResourceSet" name="resourceSetName"><Select options={resourceSets.map((x) => ({ label: x.name, value: x.name }))} /></Form.Item>
          </div>
          <Form.Item label="加密 Secret（管理集群 default 命名空间，可空=不加密）" name="encryptionSecretName"><Input placeholder="backup-encryption" /></Form.Item>
          <Form.Item label="S3 Endpoint（可空=本地目录）" name="s3Endpoint"><Input placeholder="http://127.0.0.1:9000" /></Form.Item>
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr', gap: 12 }}>
            <Form.Item label="S3 Bucket" name="s3Bucket"><Input /></Form.Item>
            <Form.Item label="S3 Region" name="s3Region"><Input placeholder="us-east-1" /></Form.Item>
            <Form.Item label="S3 Folder" name="s3Folder"><Input placeholder="kcloude" /></Form.Item>
            <Form.Item label="AccessKey Secret" name="accessKeySecretName"><Input placeholder="minio-access" /></Form.Item>
            <Form.Item label="SecretKey Secret" name="secretKeySecretName"><Input placeholder="minio-secret" /></Form.Item>
            <Form.Item label="跳过 TLS 校验" name="insecureSkipTLSVerify" valuePropName="checked"><Switch /></Form.Item>
          </div>
        </Form>
      </Modal>
      <Modal title="新建恢复" open={restoreOpen} onCancel={() => setRestoreOpen(false)} onOk={submitRestore} confirmLoading={submitting} okText="确认恢复" cancelText="取消" destroyOnClose>
        <Form form={restoreForm} layout="vertical" style={{ marginTop: 12 }} initialValues={{ prune: true }}>
          <Form.Item label="恢复任务名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input /></Form.Item>
          <Form.Item label="备份文件名" name="backupFilename" rules={[{ required: true, message: '请输入备份文件名' }]}><Input placeholder="my-backup-20261228T020000Z.json" /></Form.Item>
          <Form.Item label="加密 Secret（备份加密时必填）" name="encryptionSecretName"><Input /></Form.Item>
          <Form.Item label="prune（删除备份后新增记录）" name="prune" valuePropName="checked"><Switch /></Form.Item>
          <Form.Item label="忽略错误" name="ignoreErrors" valuePropName="checked"><Switch /></Form.Item>
        </Form>
      </Modal>
      <Modal title="备份文件" open={filesOpen} onCancel={() => setFilesOpen(false)} footer={null} width={720}>
        <Table rowKey="name" dataSource={files} columns={[
          { title: '文件名', dataIndex: 'name', render: (v) => <span className="mono">{v}</span> },
          { title: '大小', dataIndex: 'size', render: (v) => `${v} B` },
          { title: '时间', dataIndex: 'time' },
          { title: '加密', dataIndex: 'encrypted', render: (v) => (v ? '是' : '否') },
        ]} pagination={false} />
      </Modal>
    </>
  )
}

export function ClusterScan() {
  const [scanOpen, setScanOpen] = useState(false)
  const [profileOpen, setProfileOpen] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [benchmarks, setBenchmarks] = useState([])
  const [scanForm] = Form.useForm()
  const [profileForm] = Form.useForm()
  const cluster = useAppStore.getState().clusterId || ''

  const loadBenchmarks = async () => {
    try {
      const res = await request('/ops/scan-benchmarks', { params: cluster ? { cluster } : undefined })
      setBenchmarks(res.data || [])
    } catch { setBenchmarks([]) }
  }
  useEffect(() => { loadBenchmarks() }, [cluster])

  const installCIS = async () => {
    try {
      await postJson('/ops/cis/install', { cluster })
      message.success('CIS Benchmark 安装任务已完成')
      loadBenchmarks()
    } catch (err) {
      message.error(err.message || '安装 CIS 失败')
    }
  }

  const submitScan = async () => {
    let v
    try { v = await scanForm.validateFields() } catch { return }
    setSubmitting(true)
    try {
      const scheduledScanConfig = {}
      if (v.cronSchedule) {
        scheduledScanConfig.cronSchedule = v.cronSchedule
        scheduledScanConfig.retentionCount = Number(v.retentionCount || 3)
        scheduledScanConfig.scanAlertRule = { alertOnComplete: Boolean(v.alertOnComplete), alertOnFailure: Boolean(v.alertOnFailure) }
      }
      await createResource('ops', 'cluster-scans', {
        cluster: v.cluster, name: v.name, scanProfileName: v.scanProfileName,
        scheduledScanConfig, scoreWarning: v.scoreWarning || '',
      })
      message.success('扫描已创建')
      setScanOpen(false)
      scanForm.resetFields()
    } catch (err) {
      message.error(err.message || '创建扫描失败')
    } finally {
      setSubmitting(false)
    }
  }

  const submitProfile = async () => {
    let v
    try { v = await profileForm.validateFields() } catch { return }
    setSubmitting(true)
    try {
      await createResource('ops', 'scan-profiles', {
        cluster: v.cluster, name: v.name, benchmarkVersion: v.benchmarkVersion,
        skipTests: (v.skipTests || '').split(',').map((x) => x.trim()).filter(Boolean),
      })
      message.success('扫描 Profile 已创建')
      setProfileOpen(false)
      profileForm.resetFields()
    } catch (err) {
      message.error(err.message || '创建 Profile 失败')
    } finally {
      setSubmitting(false)
    }
  }

  const downloadReport = async (row, action) => {
    try {
      const data = await runResourceAction('ops', 'cluster-scans', row, action)
      if (data.content) {
        downloadContent(data.filename || 'report.json', data.content, data.contentType || 'application/json')
      } else if (data.contentBase64) {
        const bytes = Uint8Array.from(atob(data.contentBase64), (c) => c.charCodeAt(0))
        downloadContent(data.filename || 'reports.zip', bytes, data.contentType || 'application/zip')
      }
      message.success('报告已下载')
    } catch (err) {
      message.error(err.message || '下载报告失败')
    }
  }

  const scanColumns = [
    { title: '扫描', dataIndex: 'name', render: (v) => <b>{v}</b> },
    { title: '集群', dataIndex: 'cluster' },
    { title: 'Profile', dataIndex: 'scanProfileName' },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '最近运行', dataIndex: 'lastRunTimestamp', render: (v) => <span className="muted">{v || '-'}</span> },
    { title: '汇总', dataIndex: 'summary', render: (v) => v ? `总 ${v.total ?? 0} / 通过 ${v.pass ?? 0} / 失败 ${v.fail ?? 0} / 警告 ${v.warn ?? 0}` : '-' },
    {
      title: '操作', key: 'op', fixed: 'right',
      render: (_, r) => (
        <div style={{ display: 'flex' }}>
          <Button type="link" size="small" onClick={() => downloadReport(r, 'downloadLatestReport')}>最新报告</Button>
          <Button type="link" size="small" onClick={() => downloadReport(r, 'downloadAllReports')}>全部报告</Button>
          <RowActions items={['删除']} resource={{ module: 'ops', resource: 'cluster-scans', row: r }} />
        </div>
      ),
    },
  ]
  const profileColumns = [
    { title: 'Profile', dataIndex: 'name', render: (v) => <b>{v}</b> },
    { title: '集群', dataIndex: 'cluster' },
    { title: 'Benchmark', dataIndex: 'benchmarkVersion' },
    { title: '跳过测试', dataIndex: 'skipTests', render: (v) => (Array.isArray(v) && v.length ? v.join(', ') : '-') },
    { title: '操作', key: 'op', render: (_, r) => <RowActions items={['删除']} resource={{ module: 'ops', resource: 'scan-profiles', row: r }} /> },
  ]
  const reportColumns = [
    { title: '报告', dataIndex: 'name', render: (v) => <span className="mono" style={{ fontSize: 12 }}>{v}</span> },
    { title: '集群', dataIndex: 'cluster' },
    { title: '扫描', dataIndex: 'scan' },
    { title: 'Benchmark', dataIndex: 'benchmarkVersion' },
    { title: '时间', dataIndex: 'lastRunTimestamp' },
  ]
  return (
    <>
      <PageHead
        title="集群扫描"
        desc="基于 rancher-cis-benchmark operator 的 ClusterScan / Profile / Benchmark / Report，并内置 Kcloude 巡检与安全扫描自定义 Benchmark。"
        extra={<div style={{ display: 'flex', gap: 8 }}><Button icon={<CloudDownloadOutlined />} onClick={installCIS}>安装 CIS 组件</Button><Button icon={<ReloadOutlined />} onClick={loadBenchmarks}>刷新 Benchmark</Button><Button type="primary" icon={<PlusOutlined />} onClick={() => setScanOpen(true)}>创建扫描</Button></div>}
      />
      <DataTablePage
        title="扫描任务"
        desc=""
        fetchData={fetchClusterScans}
        module="ops"
        resource="cluster-scans"
        columns={scanColumns}
        searchPlaceholder="搜索扫描 / 集群 / Profile"
        extra={<Button onClick={() => setProfileOpen(true)}>创建 Profile</Button>}
      />
      <Panel title="扫描 Profile" style={{ marginTop: 16 }}>
        <ServerTable module="ops" resource="scan-profiles" columns={profileColumns} pagination={false} />
      </Panel>
      <Panel title="Benchmark" style={{ marginTop: 16 }}>
        <Table rowKey="name" dataSource={benchmarks} columns={[
          { title: '名称', dataIndex: 'name', render: (v) => <b>{v}</b> },
          { title: 'Provider', dataIndex: 'clusterProvider', render: (v, r) => v || r.provider || '-' },
          { title: '自定义', dataIndex: 'custom', render: (v) => (v ? '是' : '否') },
          { title: '说明', dataIndex: 'description', render: (v) => v || '-' },
        ]} pagination={false} />
      </Panel>
      <Panel title="扫描报告" style={{ marginTop: 16 }}>
        <ServerTable module="ops" resource="scan-reports" columns={reportColumns} pagination={false} />
      </Panel>
      <Modal title="创建扫描" open={scanOpen} onCancel={() => setScanOpen(false)} onOk={submitScan} confirmLoading={submitting} okText="创建" cancelText="取消" destroyOnClose>
        <Form form={scanForm} layout="vertical" style={{ marginTop: 12 }} initialValues={{ cluster }}>
          <Form.Item label="集群" name="cluster" rules={[{ required: true, message: '请输入集群' }]}><Input /></Form.Item>
          <Form.Item label="扫描名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input /></Form.Item>
          <Form.Item label="Profile 名称" name="scanProfileName" rules={[{ required: true, message: '请输入 Profile' }]}><Input placeholder="cis-1.9 或 kcloude-inspection" /></Form.Item>
          <Form.Item label="周期 cron（可空=一次性）" name="cronSchedule"><Input placeholder="0 2 * * *" /></Form.Item>
          <Form.Item label="保留报告数" name="retentionCount"><InputNumber min={1} style={{ width: '100%' }} /></Form.Item>
          <Form.Item label="完成告警" name="alertOnComplete" valuePropName="checked"><Switch /></Form.Item>
          <Form.Item label="失败告警" name="alertOnFailure" valuePropName="checked"><Switch /></Form.Item>
          <Form.Item label="scoreWarning" name="scoreWarning"><Input placeholder="可选" /></Form.Item>
        </Form>
      </Modal>
      <Modal title="创建扫描 Profile" open={profileOpen} onCancel={() => setProfileOpen(false)} onOk={submitProfile} confirmLoading={submitting} okText="创建" cancelText="取消" destroyOnClose>
        <Form form={profileForm} layout="vertical" style={{ marginTop: 12 }} initialValues={{ cluster }}>
          <Form.Item label="集群" name="cluster" rules={[{ required: true, message: '请输入集群' }]}><Input /></Form.Item>
          <Form.Item label="Profile 名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input /></Form.Item>
          <Form.Item label="Benchmark 版本" name="benchmarkVersion" rules={[{ required: true, message: '请输入 Benchmark' }]}><Input placeholder="cis-1.9 或 kcloude-security" /></Form.Item>
          <Form.Item label="跳过测试（逗号分隔）" name="skipTests"><Input /></Form.Item>
        </Form>
      </Modal>
    </>
  )
}

export function Certificates() {
  const [rows, setRows] = useState([])
  const [errors, setErrors] = useState([])
  const [loading, setLoading] = useState(false)
  const [days, setDays] = useState(90)
  const load = async () => {
    setLoading(true)
    try {
      const res = await request('/cluster/certificates', { params: days ? { expiringInDays: days } : undefined })
      setRows(res.data?.items || [])
      setErrors(res.data?.errors || [])
    } catch (err) {
      message.error(err.message || '读取证书失败')
    } finally {
      setLoading(false)
    }
  }
  useEffect(() => { load() }, [days])
  const columns = [
    { title: '集群', dataIndex: 'cluster' },
    { title: '命名空间', dataIndex: 'namespace' },
    { title: 'Secret', dataIndex: 'name', render: (v) => <b>{v}</b> },
    { title: 'Common Name', dataIndex: 'commonName' },
    { title: 'SAN', dataIndex: 'sans', render: (v) => (Array.isArray(v) ? v.join(', ') : '-') },
    { title: '到期时间', dataIndex: 'expiresAt' },
    { title: '剩余天数', dataIndex: 'daysRemaining', render: (v) => <span style={{ color: v <= 30 ? '#d9534f' : v <= 90 ? '#c5821e' : undefined, fontWeight: 600 }}>{v}</span> },
    { title: '算法', dataIndex: 'algorithm' },
    { title: '签发者', dataIndex: 'issuer' },
    { title: '自签', dataIndex: 'selfSigned', render: (v) => (v ? '是' : '否') },
  ]
  return (
    <>
      <PageHead title="证书到期" desc="实时读取各集群 kubernetes.io/tls Secret 并解析证书；默认筛选 90 天内到期，后台每 6 小时写入 CertificatesExpiring 集群条件。" extra={<div style={{ display: 'flex', gap: 8 }}><InputNumber min={0} value={days} onChange={(v) => setDays(v || 0)} style={{ width: 120 }} /><Button icon={<ReloadOutlined />} onClick={load}>刷新</Button></div>} />
      {errors.length > 0 && <div className="panel" style={{ marginBottom: 12, padding: 12, color: '#c5821e' }}>部分集群不可达：{errors.map((e) => `${e.cluster}: ${e.error}`).join('；')}</div>}
      <div className="panel table-panel">
        <Table rowKey={(r) => `${r.cluster}/${r.namespace}/${r.name}`} dataSource={rows} loading={loading} columns={columns} pagination={false} />
      </div>
    </>
  )
}

export function PSATemplates() {
  const [open, setOpen] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [form] = Form.useForm()
  const submit = async () => {
    let v
    try { v = await form.validateFields() } catch { return }
    setSubmitting(true)
    try {
      await createResource('cluster', 'psa-templates', {
        name: v.name, description: v.description || '',
        configuration: {
          defaults: {
            enforce: v.enforce, enforceVersion: v.enforceVersion || 'latest',
            audit: v.audit || v.enforce, auditVersion: v.auditVersion || 'latest',
            warn: v.warn || v.enforce, warnVersion: v.warnVersion || 'latest',
          },
          exemptions: { usernames: [], namespaces: [], runtimeClasses: [] },
        },
      })
      message.success('PSA 模板已创建')
      setOpen(false)
      form.resetFields()
    } catch (err) {
      message.error(err.message || '创建失败')
    } finally {
      setSubmitting(false)
    }
  }
  const columns = [
    { title: '模板', dataIndex: 'name', render: (v) => <b>{v}</b> },
    { title: '说明', dataIndex: 'description' },
    { title: 'Enforce', dataIndex: ['configuration', 'defaults', 'enforce'] },
    { title: 'Audit', dataIndex: ['configuration', 'defaults', 'audit'] },
    { title: 'Warn', dataIndex: ['configuration', 'defaults', 'warn'] },
    { title: '内置', dataIndex: 'builtin', render: (v) => (v ? '是' : '否') },
    { title: '操作', key: 'op', render: (_, r) => <RowActions items={['删除']} resource={{ module: 'cluster', resource: 'psa-templates', row: r }} /> },
  ]
  return (
    <>
      <DataTablePage
        title="PSA 配置模板"
        desc="Pod Security Admission 配置模板；内置 kcloude-privileged 与 kcloude-restricted 锁定不可修改。集群默认模板在集群记录 defaultPodSecurityAdmissionConfigurationTemplateName 中设置。"
        fetchData={fetchPSATemplates}
        module="cluster"
        resource="psa-templates"
        columns={columns}
        searchPlaceholder="搜索模板"
        extra={<Button type="primary" icon={<PlusOutlined />} onClick={() => setOpen(true)}>创建模板</Button>}
      />
      <Modal title="创建 PSA 模板" open={open} onCancel={() => setOpen(false)} onOk={submit} confirmLoading={submitting} okText="创建" cancelText="取消" destroyOnClose>
        <Form form={form} layout="vertical" style={{ marginTop: 12 }} initialValues={{ enforce: 'restricted', enforceVersion: 'latest' }}>
          <Form.Item label="模板名称" name="name" rules={[{ required: true, message: '请输入名称' }]}><Input /></Form.Item>
          <Form.Item label="说明" name="description"><Input /></Form.Item>
          <Form.Item label="Enforce" name="enforce" rules={[{ required: true, message: '请选择级别' }]}><Select options={['privileged', 'baseline', 'restricted'].map((x) => ({ label: x, value: x }))} /></Form.Item>
          <Form.Item label="Enforce 版本" name="enforceVersion"><Input placeholder="latest 或 v1.30" /></Form.Item>
          <Form.Item label="Audit" name="audit"><Select allowClear options={['privileged', 'baseline', 'restricted'].map((x) => ({ label: x, value: x }))} /></Form.Item>
          <Form.Item label="Warn" name="warn"><Select allowClear options={['privileged', 'baseline', 'restricted'].map((x) => ({ label: x, value: x }))} /></Form.Item>
        </Form>
      </Modal>
    </>
  )
}
