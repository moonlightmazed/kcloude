import { useState } from 'react'
import { Button, message, Modal, Form, Input, InputNumber } from 'antd'
import { PlusOutlined, DownloadOutlined, AccountBookOutlined, TeamOutlined, FileTextOutlined, ThunderboltOutlined } from '@ant-design/icons'
import { DataTablePage, PageHead, StatusTag, RowActions, UsageBar, ServerTable } from '../components/ui.jsx'
import { downloadCsv, fetchAll, listResource, resourceFetcher, runResourceAction, updateResource } from '../api/client'

const fetchTickets = resourceFetcher('operation', 'tickets')

export function Billing() {
  const [tab, setTab] = useState('cost')
  const [exporting, setExporting] = useState(false)
  const [budgetOpen, setBudgetOpen] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [budgetForm] = Form.useForm()

  const exportReport = async () => {
    setExporting(true)
    try {
      const rows = await fetchAll('operation', 'cost-rows')
      downloadCsv(`cost-report-${Date.now()}.csv`, [
        { key: 'tenant', label: '租户' }, { key: 'cluster', label: '集群' }, { key: 'cpu', label: 'CPU 用量' },
        { key: 'mem', label: '内存用量' }, { key: 'storage', label: '存储用量' }, { key: 'month', label: '本月费用' },
        { key: 'trend', label: '环比' }, { key: 'budget', label: '预算使用(%)' },
      ], rows)
      message.success(`已导出 ${rows.length} 条成本数据`)
    } catch (err) {
      message.error(err.message || '导出失败')
    } finally {
      setExporting(false)
    }
  }

  const submitBudget = async () => {
    let v
    try {
      v = await budgetForm.validateFields()
    } catch {
      return
    }
    setSubmitting(true)
    try {
      const res = await listResource('operation', 'cost-rows', { page: 1, pageSize: 100 })
      const tenant = v.tenant.trim()
      const cluster = (v.cluster || '').trim()
      const rows = res.data.filter((r) => r.tenant === tenant)
      const row = cluster
        ? rows.find((r) => r.cluster.split('/').map((c) => c.trim()).includes(cluster))
        : rows[0]
      if (!row) throw new Error('未找到对应的租户/集群成本记录')
      const body = { ...row, budget: v.budget }
      delete body._id
      await updateResource('operation', 'cost-rows', row, body)
      window.dispatchEvent(new CustomEvent('kcloudde:data-changed'))
      message.success('预算已更新')
      setBudgetOpen(false)
    } catch (err) {
      message.error(err.message || '设置预算失败')
    } finally {
      setSubmitting(false)
    }
  }
  const costCols = [
    { title: '租户', dataIndex: 'tenant', render: (v) => <b>{v}</b> },
    { title: '集群', dataIndex: 'cluster' },
    { title: 'CPU 用量', dataIndex: 'cpu' },
    { title: '内存用量', dataIndex: 'mem' },
    { title: '存储用量', dataIndex: 'storage' },
    { title: '本月费用', dataIndex: 'month', render: (v) => <b style={{ color: '#1c2733' }}>{v}</b> },
    { title: '环比', dataIndex: 'trend', render: (v) => <span style={{ color: v.startsWith('+') ? '#d9534f' : v.startsWith('−') ? '#1f8a5b' : undefined }}>{v}</span> },
    { title: '预算使用', dataIndex: 'budget', render: (v) => <UsageBar percent={v} /> },
  ]
  const invoiceCols = [
    { title: '账单编号', dataIndex: 'id', render: (v) => <span className="mono">{v}</span> },
    { title: '租户', dataIndex: 'tenant' },
    { title: '账期', dataIndex: 'period' },
    { title: '计费项', dataIndex: 'items', render: (v) => <span className="muted">{v}</span> },
    { title: '金额', dataIndex: 'amount', render: (v) => <b>{v}</b> },
    { title: '到期日', dataIndex: 'due' },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '操作', key: 'op', render: (_, r) => <div style={{ display: 'flex' }}><Button type="link" size="small" onClick={() => runResourceAction('operation', 'invoices', r, 'applyInvoice').then(() => message.success('发票已申请')).catch((e) => message.error(e.message || '申请失败'))}>申请发票</Button><RowActions items={['查看明细', '下载账单', '删除']} resource={{ module: 'operation', resource: 'invoices', row: r }} /></div> },
  ]
  return (
    <>
      <PageHead
        title="成本与账单"
        desc="按租户、集群、命名空间分摊资源成本，提供预算告警、账单明细与发票管理。"
        extra={
          <>
            <Button icon={<DownloadOutlined />} loading={exporting} onClick={exportReport}>导出报表</Button>
            <Button type="primary" icon={<PlusOutlined />} onClick={() => setBudgetOpen(true)}>设置预算</Button>
          </>
        }
      />
      <div className="grid stat-grid" style={{ gridTemplateColumns: 'repeat(4, minmax(0, 1fr))', marginBottom: 14 }}>
        <section className="panel mini-card"><div className="label"><AccountBookOutlined /> 本月总费用</div><div className="value">¥ 145,780</div><div className="foot">环比 +1.8%</div></section>
        <section className="panel mini-card"><div className="label"><ThunderboltOutlined /> 计算资源</div><div className="value">¥ 96,320</div><div className="foot">CPU / 内存 · 8 个节点池</div></section>
        <section className="panel mini-card"><div className="label"><FileTextOutlined /> 存储资源</div><div className="value">¥ 41,260</div><div className="foot">块存储 + 对象存储</div></section>
        <section className="panel mini-card"><div className="label"><TeamOutlined /> 活跃租户</div><div className="value">4</div><div className="foot">1 个租户预算已超 80%</div></section>
      </div>
      <div className="panel table-panel" style={{ padding: '6px 12px 10px' }}>
        <div className="toolbar" style={{ marginTop: 8 }}>
          <Button type={tab === 'cost' ? 'primary' : 'default'} onClick={() => setTab('cost')}>成本分摊</Button>
          <Button type={tab === 'invoice' ? 'primary' : 'default'} onClick={() => setTab('invoice')}>账单与发票</Button>
        </div>
        {tab === 'cost' ? (
          <ServerTable module="operation" resource="cost-rows" columns={costCols} rowKey={(r) => r._id ?? (r.tenant + r.cluster)} pagination={false} />
        ) : (
          <ServerTable module="operation" resource="invoices" columns={invoiceCols} rowKey={(r) => r._id ?? r.id} pagination={false} />
        )}
      </div>
      <Modal title="设置预算" open={budgetOpen} onCancel={() => setBudgetOpen(false)} onOk={submitBudget} confirmLoading={submitting} okText="保存" cancelText="取消" destroyOnClose>
        <Form form={budgetForm} layout="vertical" style={{ marginTop: 12 }}>
          <Form.Item label="租户" name="tenant" rules={[{ required: true, message: '请输入租户名称' }]}><Input placeholder="例如 电商业务部" /></Form.Item>
          <Form.Item label="集群" name="cluster"><Input placeholder="例如 prod-sh（留空则匹配第一个）" /></Form.Item>
          <Form.Item label="预算使用率（%）" name="budget" rules={[{ required: true, message: '请输入预算百分比' }]}><InputNumber style={{ width: '100%' }} min={0} max={100} /></Form.Item>
        </Form>
      </Modal>
    </>
  )
}

export function Tickets() {
  const columns = [
    { title: '工单号', dataIndex: 'id', render: (v) => <span className="mono">{v}</span> },
    { title: '标题', dataIndex: 'title', render: (v) => <b>{v}</b> },
    { title: '租户', dataIndex: 'tenant' },
    { title: '优先级', dataIndex: 'priority', render: (v) => <span style={{ color: v === '高' ? '#d9534f' : v === '中' ? '#c5821e' : '#5b6875', fontWeight: 600 }}>{v}</span> },
    { title: '处理人', dataIndex: 'assignee' },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v} /> },
    { title: '创建时间', dataIndex: 'created', render: (v) => <span className="muted">{v}</span> },
    { title: '操作', key: 'op', fixed: 'right', render: (_, r) => <RowActions items={['查看详情', '分配处理人', '关闭工单', '删除']} resource={{ module: 'operation', resource: 'tickets', row: r }} actionMap={{ 关闭工单: 'close' }} /> },
  ]
  return (
    <DataTablePage
      title="工单支持"
      desc="租户可提交资源申请、故障报修与权限申请，平台侧分配处理人并跟踪服务等级。"
      fetchData={fetchTickets}
      module="operation"
      resource="tickets"
      columns={columns}
      searchPlaceholder="搜索工单号 / 标题 / 租户"
      filters={[{ key: 'status', label: '状态' }, { key: 'priority', label: '优先级' }]}
      createText="创建工单"
      createFields={[
        { name: 'title', label: '标题', required: true },
        { name: 'tenant', label: '租户', required: true },
        { name: 'priority', label: '优先级', type: 'select', options: ['高', '中', '低'], initialValue: '中' },
        { name: 'assignee', label: '处理人' },
        { name: 'status', label: '状态', type: 'select', options: ['待处理', '处理中', '已解决'], initialValue: '待处理' },
        { name: 'created', label: '创建时间', placeholder: '2026-12-17 12:00:00' },
      ]}
    />
  )
}
