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
  KeyOutlined,
  CameraOutlined,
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
      { key: '/provisioning/clusters', label: '托管集群（未验收）', icon: <CloudServerOutlined /> },
      { key: '/provisioning/drivers', label: '集群驱动', icon: <AppstoreOutlined /> },
      { key: '/k8s-resources', label: 'Kubernetes 资源', icon: <ApartmentOutlined /> },
      { key: '/nodes', label: '节点管理', icon: <CloudServerOutlined /> },
      { key: '/cluster-ops', label: '集群运维', icon: <ToolOutlined /> },
      { key: '/cluster/certificates', label: '证书到期', icon: <SafetyCertificateOutlined /> },
    ],
  },
  {
    key: 'g-workload',
    label: '工作负载',
    items: [
      { key: '/workloads/deployments', label: '无状态负载', icon: <DeploymentUnitOutlined /> },
      { key: '/workloads/pods', label: 'Pod', icon: <ApartmentOutlined /> },
      { key: '/workloads/stateful', label: '有状态与守护', icon: <DatabaseOutlined /> },
      { key: '/workloads/replicasets', label: 'ReplicaSet', icon: <ApartmentOutlined /> },
      { key: '/workloads/jobs', label: '任务', icon: <BranchesOutlined /> },
      { key: '/workloads/helm', label: 'Helm 应用', icon: <AppstoreOutlined /> },
      { key: '/workloads/catalog', label: 'Chart 仓库', icon: <DatabaseOutlined /> },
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
      { key: '/storage/volumes', label: '存储卷（PVC）', icon: <HddOutlined /> },
      { key: '/storage/persistent-volumes', label: '持久卷（PV）', icon: <HddOutlined /> },
      { key: '/storage/classes', label: 'StorageClass', icon: <DatabaseOutlined /> },
      { key: '/storage/snapshot-classes', label: '快照类', icon: <CameraOutlined /> },
      { key: '/storage/snapshots', label: '卷快照', icon: <AppstoreOutlined /> },
    ],
  },
  {
    key: 'g-config',
    label: '配置',
    items: [
      { key: '/config/configs', label: '配置与密钥', icon: <SettingOutlined /> },
      { key: '/config/autoscaling', label: '弹性伸缩', icon: <SlidersOutlined /> },
      { key: '/config/policies', label: '策略与配额', icon: <SafetyCertificateOutlined /> },
      { key: '/config/project-resources', label: 'Project 凭据', icon: <KeyOutlined /> },
    ],
  },
  {
    key: 'g-security',
    label: '权限与安全',
    items: [
      { key: '/security/users', label: '用户与角色', icon: <SafetyCertificateOutlined /> },
      { key: '/security/role-templates', label: '角色模板', icon: <SafetyCertificateOutlined /> },
      { key: '/security/global-roles', label: '全局角色', icon: <SafetyCertificateOutlined /> },
      { key: '/security/global-bindings', label: '全局绑定', icon: <SafetyCertificateOutlined /> },
      { key: '/security/cluster-bindings', label: '集群成员', icon: <ClusterOutlined /> },
      { key: '/security/project-bindings', label: '项目成员', icon: <ClusterOutlined /> },
      { key: '/security/auth-providers', label: '认证源', icon: <KeyOutlined /> },
      { key: '/security/tenants', label: '多租户', icon: <ClusterOutlined /> },
      { key: '/security/projects', label: '项目', icon: <ClusterOutlined /> },
      { key: '/security/project-namespaces', label: '项目命名空间', icon: <ApartmentOutlined /> },
      { key: '/security/project-quotas', label: '项目配额', icon: <SlidersOutlined /> },
      { key: '/security/psa-templates', label: 'PSA 模板', icon: <SafetyCertificateOutlined /> },
      { key: '/security/audit', label: '审计日志', icon: <FundOutlined /> },
    ],
  },
  {
    key: 'g-observability',
    label: '可观测性',
    items: [
      { key: '/observability/monitoring', label: '监控中心', icon: <FundOutlined /> },
      { key: '/observability/alerts', label: '告警规则', icon: <FundOutlined /> },
      { key: '/observability/alertmanager', label: 'Alertmanager', icon: <FundOutlined /> },
      { key: '/observability/events', label: '告警事件', icon: <BranchesOutlined /> },
      { key: '/observability/monitoring-resources', label: '监控资源', icon: <SlidersOutlined /> },
      { key: '/observability/logging', label: '日志采集', icon: <AppstoreOutlined /> },
      { key: '/observability/logs', label: '日志中心', icon: <AppstoreOutlined /> },
      { key: '/observability/k8s-events', label: '事件中心', icon: <BranchesOutlined /> },
    ],
  },
  {
    key: 'g-ops',
    label: '运维与容灾',
    items: [
      { key: '/ops/backup', label: '卷快照备份', icon: <DatabaseOutlined /> },
      { key: '/ops/platform-backup', label: '平台备份', icon: <DatabaseOutlined /> },
      { key: '/ops/cluster-scan', label: '集群扫描', icon: <SafetyCertificateOutlined /> },
    ],
  },
  {
    key: 'g-delivery',
    label: '应用交付',
    items: [
      { key: '/delivery/fleet', label: 'Fleet 多集群 GitOps', icon: <CloudServerOutlined /> },
      { key: '/delivery/releases', label: 'Kcloude 发布（自有）', icon: <DeploymentUnitOutlined /> },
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
