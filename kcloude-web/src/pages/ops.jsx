import { useState } from 'react'
import { Button, message, Modal, Form, Input } from 'antd'
import { PlusOutlined, PlayCircleOutlined, DatabaseOutlined } from '@ant-design/icons'
import { DataTablePage, PageHead, StatusTag, RowActions, ServerTable, doAction, showActionOutput } from '../components/ui.jsx'
import { createResource, request, resourceFetcher } from '../api/client'
import { useAppStore } from '../store/useAppStore'

const fetchBackups = resourceFetcher('ops', 'backups')

const BACKUP_EDIT_FIELDS = [
  { name: 'namespace', label: '范围（命名空间，填“全部”表示所有命名空间）' },
  { name: 'schedule', label: '调度表达式（5 段 cron）' },
  { name: 'retentionCount', label: '保留份数（默认 10）', type: 'number', initialValue: 10 },
]

export function Backup() {
  const showRepos = async () => {
    try {
      const cluster = useAppStore.getState().clusterId || ''
      const res = await request('/ops/backup-repository', { params: cluster ? { cluster } : undefined })
      const repo = res.data || {}
      Modal.info({
        title: '备份仓库',
        okText: '关闭',
        content: (
          <div style={{ marginTop: 8 }}>
            <div className="kv-row"><span className="k">策略数量</span><span className="v">{repo.strategyCount ?? 0}</span></div>
            <div className="kv-row"><span className="k">覆盖集群</span><span className="v">{(repo.clusters || []).join('、') || '-'}</span></div>
            <div className="kv-row"><span className="k">备份总大小</span><span className="v">{Number(repo.totalSize || 0).toFixed(1)} GiB</span></div>
            <div className="kv-row"><span className="k">存储位置</span><span className="v mono">{repo.location || '未配置'}</span></div>
          </div>
        ),
      })
    } catch (err) {
      message.error(err.message || '加载备份仓库失败')
    }
  }
  const columns = [
    { title: '备份策略', dataIndex: 'name', render: (v) => <b>{v}</b> },
    { title: '范围', dataIndex: 'namespace' },
    { title: '集群', dataIndex: 'cluster' },
    { title: '调度', dataIndex: 'schedule', render: (v) => <span className="mono">{v}</span> },
    { title: '上次备份', dataIndex: 'lastBackup', render: (v) => <span className="muted">{v}</span> },
    { title: '下次备份', dataIndex: 'nextBackup' },
    { title: '大小', dataIndex: 'size' },
    { title: '保留份数', dataIndex: 'retentionCount' },
    { title: '状态', dataIndex: 'status', render: (v) => <StatusTag value={v === 'Paused' ? 'Paused' : v} /> },
    { title: '操作', key: 'op', fixed: 'right', render: (_, r) => <div style={{ display: 'flex' }}><Button type="link" size="small" icon={<PlayCircleOutlined />} onClick={() => doAction('ops', 'backups', r, 'run', undefined, '已在后台执行备份，稍后刷新查看结果')}>立即备份</Button><RowActions items={['恢复到新 PVC', '暂停/启用', '查看备份记录', '编辑策略', '删除']} resource={{ module: 'ops', resource: 'backups', row: r, editFields: BACKUP_EDIT_FIELDS }} actionMap={{ '恢复到新 PVC': 'restore', '暂停/启用': 'toggle' }} /></div> },
  ]
  return (
    <>
      <DataTablePage
        title="备份恢复"
        desc="按命名空间定时为 PVC 创建 VolumeSnapshot（需集群安装 snapshot-controller），按保留期自动清理旧快照，并可从快照恢复出新的 PVC。"
        fetchData={fetchBackups}
        module="ops"
        resource="backups"
        columns={columns}
        searchPlaceholder="搜索策略 / 命名空间"
        filters={[{ key: 'cluster', label: '集群' }, { key: 'status', label: '状态' }]}
        extra={<Button icon={<DatabaseOutlined />} onClick={showRepos}>备份仓库</Button>}
        createText="创建备份策略"
        createFields={[
          { name: 'name', label: '策略名称', required: true },
          { name: 'namespace', label: '范围（命名空间，填“全部”表示所有命名空间）', required: true, placeholder: 'default 或 全部' },
          { name: 'cluster', label: '集群', required: true, initialValue: useAppStore.getState().clusterId || '' },
          { name: 'schedule', label: '调度表达式（5 段 cron）', required: true, initialValue: '0 2 * * *', placeholder: '0 2 * * *' },
          { name: 'retentionCount', label: '保留份数', type: 'number', initialValue: 10 },
        ]}
      />
    </>
  )
}
