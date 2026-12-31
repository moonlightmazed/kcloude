import { useCallback, useEffect, useMemo, useState } from 'react'
import { Button, Drawer, Input, Modal, Space, Table, Tag, message } from 'antd'
import { ApartmentOutlined, DeleteOutlined, EyeOutlined, ReloadOutlined } from '@ant-design/icons'
import { PageHead, Panel, StatusTag } from '../components/ui.jsx'
import { removeLiveResource, request, watchClusterEvents } from '../api/client'
import { useAppStore } from '../store/useAppStore'

export function ReplicaSets() {
  const cluster = useAppStore((s) => s.clusterId)
  const [rows, setRows] = useState([])
  const [loading, setLoading] = useState(false)
  const [namespaceInput, setNamespaceInput] = useState('')
  const [namespace, setNamespace] = useState('')
  const [keyword, setKeyword] = useState('')
  const [detail, setDetail] = useState(null)

  const load = useCallback(async () => {
    if (!cluster) {
      setRows([])
      return
    }
    setLoading(true)
    try {
      const res = await request('/workload/replicasets', {
        params: { cluster, ...(namespace ? { namespace } : {}) },
      })
      setRows(res.data || [])
    } catch (err) {
      setRows([])
      message.error(err.message || '读取 ReplicaSet 失败')
    } finally {
      setLoading(false)
    }
  }, [cluster, namespace])

  useEffect(() => {
    load()
    const onChanged = () => load()
    window.addEventListener('kcloudde:data-changed', onChanged)
    const unwatch = watchClusterEvents(cluster, (event) => {
      if (!event.resource || ['replicasets', 'deployments', 'pods', 'sync'].includes(event.resource)) load()
    })
    return () => {
      window.removeEventListener('kcloudde:data-changed', onChanged)
      unwatch()
    }
  }, [cluster, load])

  const removeRow = (row) => {
    Modal.confirm({
      title: '删除 ReplicaSet',
      content: `确定删除 ${row.namespace}/${row.name} 吗？若它由 Deployment 管理，控制器会按期望副本数重新创建。`,
      okText: '删除',
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          await removeLiveResource('workload', 'replicasets', row)
          message.success('ReplicaSet 已删除')
          await load()
        } catch (err) {
          message.error(err.message || '删除失败')
          throw err
        }
      },
    })
  }

  const filtered = useMemo(() => {
    const kw = keyword.trim().toLowerCase()
    if (!kw) return rows
    return rows.filter((row) => [row.name, row.namespace, row.owner, row.images]
      .some((value) => String(value || '').toLowerCase().includes(kw)))
  }, [rows, keyword])

  const columns = [
    {
      title: '名称', dataIndex: 'name',
      render: (value, row) => (
        <div>
          <div style={{ fontWeight: 600 }}>{value}</div>
          <div className="muted" style={{ fontSize: 12 }}>{row.namespace} · {row.cluster}</div>
        </div>
      ),
    },
    { title: '状态', dataIndex: 'status', render: (value) => <StatusTag value={value} /> },
    { title: '就绪 / 期望', key: 'replicas', render: (_, row) => <b>{row.ready ?? 0} / {row.replicas ?? 0}</b> },
    { title: '所属 Deployment', dataIndex: 'owner', render: (value) => value ? <span className="tag-soft mono">{value}</span> : <span className="muted">独立 ReplicaSet</span> },
    { title: '版本', dataIndex: 'revision', render: (value) => value || '-' },
    { title: '镜像', dataIndex: 'images', render: (value) => <span className="mono" style={{ fontSize: 12 }}>{value || '-'}</span> },
    { title: '创建时间', dataIndex: 'created', render: (value) => <span className="muted">{value || '-'}</span> },
    {
      title: '操作', key: 'op', fixed: 'right', width: 180,
      render: (_, row) => (
        <Space size={2}>
          <Button type="link" size="small" icon={<EyeOutlined />} onClick={() => setDetail(row)}>查看对象</Button>
          <Button type="link" size="small" danger icon={<DeleteOutlined />} onClick={() => removeRow(row)}>删除</Button>
        </Space>
      ),
    },
  ]

  return (
    <>
      <PageHead
        title="ReplicaSet"
        desc="查看 Deployment 的副本历史、Pod 模板与镜像版本；数据直接来自 Kubernetes，删除操作受当前用户的下游 RBAC 约束。"
        extra={<Button icon={<ReloadOutlined />} onClick={load}>刷新</Button>}
      />
      <Panel
        title="ReplicaSet 历史"
        icon={<ApartmentOutlined />}
        extra={(
          <Space>
            <Input.Search
              allowClear
              value={namespaceInput}
              onChange={(event) => setNamespaceInput(event.target.value)}
              onSearch={(value) => setNamespace(value.trim())}
              placeholder="Namespace（留空全部）"
              style={{ width: 230 }}
            />
            <Input
              allowClear
              value={keyword}
              onChange={(event) => setKeyword(event.target.value)}
              placeholder="搜索名称 / 镜像 / Deployment"
              style={{ width: 260 }}
            />
          </Space>
        )}
      >
        <Table
          rowKey={(row) => `${row.namespace}/${row.name}`}
          columns={columns}
          dataSource={filtered}
          loading={loading}
          size="middle"
          scroll={{ x: 'max-content' }}
          pagination={{ pageSize: 20, showSizeChanger: true }}
        />
      </Panel>

      <Drawer title={`ReplicaSet · ${detail?.namespace || ''}/${detail?.name || ''}`} open={Boolean(detail)} onClose={() => setDetail(null)} width={760}>
        {detail && (
          <>
            <Space wrap style={{ marginBottom: 12 }}>
              <Tag>{detail.kind}</Tag>
              <Tag color="blue">副本 {detail.ready}/{detail.replicas}</Tag>
              {detail.owner && <Tag>Deployment: {detail.owner}</Tag>}
              {detail.revision && <Tag>Revision {detail.revision}</Tag>}
            </Space>
            <pre className="mono" style={{ margin: 0, fontSize: 12, whiteSpace: 'pre-wrap', maxHeight: 650, overflow: 'auto' }}>
              {JSON.stringify(detail.object || {}, null, 2)}
            </pre>
          </>
        )}
      </Drawer>
    </>
  )
}
