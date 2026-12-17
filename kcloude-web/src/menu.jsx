import {
  AppstoreOutlined,
  ClusterOutlined,
  DeploymentUnitOutlined,
  ApartmentOutlined,
  DatabaseOutlined,
  SettingOutlined,
  SafetyCertificateOutlined,
  FundOutlined,
  CloudServerOutlined,
  BranchesOutlined,
  AccountBookOutlined,
  ToolOutlined,
  GlobalOutlined,
  HddOutlined,
  SlidersOutlined,
} from '@ant-design/icons'

export const menuGroups = [
  {
    key: 'g-overview',
    label: '',
    items: [{ key: '/overview', label: '概览', icon: <AppstoreOutlined /> }],
  },
  {
    key: 'g-cluster',
    label: '集群',
    items: [
      { key: '/clusters', label: '集群管理', icon: <ClusterOutlined /> },
      { key: '/nodes', label: '节点管理', icon: <CloudServerOutlined /> },
      { key: '/cluster-ops', label: '集群运维', icon: <ToolOutlined /> },
    ],
  },
  {
    key: 'g-workload',
    label: '工作负载',
    items: [
      { key: '/workloads/deployments', label: '无状态负载', icon: <DeploymentUnitOutlined /> },
      { key: '/workloads/pods', label: 'Pod', icon: <ApartmentOutlined /> },
      { key: '/workloads/stateful', label: '有状态与守护', icon: <DatabaseOutlined /> },
      { key: '/workloads/jobs', label: '任务', icon: <BranchesOutlined /> },
      { key: '/workloads/helm', label: 'Helm 应用', icon: <AppstoreOutlined /> },
    ],
  },
  {
    key: 'g-network',
    label: '网络',
    items: [
      { key: '/network/services', label: 'Service', icon: <GlobalOutlined /> },
      { key: '/network/ingress', label: 'Ingress', icon: <ApartmentOutlined /> },
      { key: '/network/policies', label: '网络策略', icon: <SafetyCertificateOutlined /> },
    ],
  },
  {
    key: 'g-storage',
    label: '存储',
    items: [
      { key: '/storage/volumes', label: '存储卷', icon: <HddOutlined /> },
      { key: '/storage/classes', label: 'StorageClass', icon: <DatabaseOutlined /> },
      { key: '/storage/snapshots', label: '卷快照', icon: <AppstoreOutlined /> },
    ],
  },
  {
    key: 'g-config',
    label: '配置',
    items: [
      { key: '/config/configs', label: '配置与密钥', icon: <SettingOutlined /> },
      { key: '/config/autoscaling', label: '弹性伸缩', icon: <SlidersOutlined /> },
    ],
  },
  {
    key: 'g-security',
    label: '权限与安全',
    items: [
      { key: '/security/users', label: '用户与角色', icon: <SafetyCertificateOutlined /> },
      { key: '/security/tenants', label: '多租户', icon: <ClusterOutlined /> },
      { key: '/security/audit', label: '审计日志', icon: <FundOutlined /> },
      { key: '/security/checks', label: '安全检查', icon: <SafetyCertificateOutlined /> },
    ],
  },
  {
    key: 'g-observability',
    label: '可观测性',
    items: [
      { key: '/observability/monitoring', label: '监控中心', icon: <FundOutlined /> },
      { key: '/observability/alerts', label: '告警规则', icon: <FundOutlined /> },
      { key: '/observability/events', label: '告警事件', icon: <BranchesOutlined /> },
      { key: '/observability/logs', label: '日志中心', icon: <AppstoreOutlined /> },
    ],
  },
  {
    key: 'g-ops',
    label: '运维与容灾',
    items: [
      { key: '/ops/backup', label: '备份恢复', icon: <DatabaseOutlined /> },
      { key: '/ops/inspection', label: '巡检任务', icon: < ToolOutlined /> },
    ],
  },
  {
    key: 'g-delivery',
    label: '应用交付',
    items: [
      { key: '/delivery/gitops', label: 'GitOps', icon: <BranchesOutlined /> },
      { key: '/delivery/releases', label: '发布管理', icon: <DeploymentUnitOutlined /> },
    ],
  },
  {
    key: 'g-operation',
    label: '运营',
    items: [
      { key: '/billing', label: '成本与账单', icon: <AccountBookOutlined /> },
      { key: '/tickets', label: '工单支持', icon: <SafetyCertificateOutlined /> },
    ],
  },
  {
    key: 'g-system',
    label: '系统',
    items: [{ key: '/settings', label: '系统设置', icon: <SettingOutlined /> }],
  },
]

export const routeTitles = Object.fromEntries(
  menuGroups.flatMap((g) => g.items.map((i) => [i.key, i.label])),
)
