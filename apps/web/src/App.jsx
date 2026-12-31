import { Navigate, Route, Routes } from 'react-router-dom'
import AppLayout from './layout/AppLayout.jsx'
import Login from './pages/Login.jsx'
import Dashboard from './pages/Dashboard.jsx'
import { Clusters, Nodes, ClusterOps } from './pages/cluster.jsx'
import { KubernetesResources } from './pages/k8s_resources.jsx'
import { Deployments, Pods, StatefulAndDaemon, Jobs } from './pages/workloads.jsx'
import { HelmApps } from './pages/helm_apps.jsx'
import { HelmCatalog } from './pages/helm_catalog.jsx'
import { ReplicaSets } from './pages/replicasets.jsx'
import { Services, Ingresses, NetworkPolicies } from './pages/network.jsx'
import { PersistentVolumes, StorageClasses, Snapshots } from './pages/storage.jsx'
import { PersistentVolumeInventory, SnapshotClasses } from './pages/storage_live.jsx'
import { Configs, Autoscaling } from './pages/config.jsx'
import { ConfigPolicies } from './pages/config_policies.jsx'
import { ProjectCredentials } from './pages/project_credentials.jsx'
import { Users, Tenants, AuditLogs } from './pages/security.jsx'
import {
  RoleTemplates,
  GlobalRoles,
  GlobalRoleBindings,
  ClusterRoleTemplateBindings,
  ProjectRoleTemplateBindings,
  Projects,
  ProjectNamespaces,
  ProjectQuotas,
  AuthProviders,
} from './pages/rbac.jsx'
import {
  Monitoring,
  AlertRules,
  AlertEvents,
  Alertmanager,
  MonitoringResources,
  LoggingPipelines,
  Logs,
  EventsCenter,
} from './pages/observability.jsx'
import { Backup } from './pages/ops.jsx'
import { PlatformBackup, ClusterScan, Certificates, PSATemplates } from './pages/p6.jsx'
import { Releases } from './pages/delivery.jsx'
import { Fleet } from './pages/fleet.jsx'
import Provisioning from './pages/provisioning.jsx'
import ClusterTools from './pages/cluster_tools.jsx'
import { IstioVirtualServices, IstioDestinationRules } from './pages/istio.jsx'
import { GatekeeperTemplates, GatekeeperConstraints } from './pages/gatekeeper.jsx'
import { Billing, Tickets } from './pages/operation.jsx'
import Settings from './pages/Settings.jsx'
import { useAppStore } from './store/useAppStore.js'

function RequireAuth({ children }) {
  const token = useAppStore((s) => s.token)
  if (!token) return <Navigate to="/login" replace />
  return children
}

export default function App() {
  return (
    <Routes>
      <Route path="/login" element={<Login />} />
      <Route
        element={
          <RequireAuth>
            <AppLayout />
          </RequireAuth>
        }
      >
        <Route path="/" element={<Navigate to="/overview" replace />} />
        <Route path="/overview" element={<Dashboard />} />
        <Route path="/clusters" element={<Clusters />} />
        <Route path="/provisioning/clusters" element={<Provisioning initialTab="clusters" />} />
        <Route path="/provisioning/provisioned" element={<Provisioning initialTab="provisioned" />} />
        <Route path="/provisioning/machine-configs" element={<Provisioning initialTab="machine-configs" />} />
        <Route path="/provisioning/templates" element={<Provisioning initialTab="templates" />} />
        <Route path="/provisioning/machines" element={<Provisioning initialTab="machines" />} />
        <Route path="/provisioning/snapshots" element={<Provisioning initialTab="snapshots" />} />
        <Route path="/provisioning/drivers" element={<Provisioning initialTab="drivers" />} />
        <Route path="/k8s-resources" element={<KubernetesResources />} />
        <Route path="/nodes" element={<Nodes />} />
        <Route path="/cluster-ops" element={<ClusterOps />} />
        <Route path="/workloads/deployments" element={<Deployments />} />
        <Route path="/workloads/pods" element={<Pods />} />
        <Route path="/workloads/stateful" element={<StatefulAndDaemon />} />
        <Route path="/workloads/replicasets" element={<ReplicaSets />} />
        <Route path="/workloads/jobs" element={<Jobs />} />
        <Route path="/workloads/helm" element={<HelmApps />} />
        <Route path="/workloads/catalog" element={<HelmCatalog />} />
        <Route path="/workloads/cluster-tools" element={<ClusterTools />} />
        <Route path="/network/services" element={<Services />} />
        <Route path="/network/ingress" element={<Ingresses />} />
        <Route path="/network/policies" element={<NetworkPolicies />} />
        <Route path="/network/istio-virtual-services" element={<IstioVirtualServices />} />
        <Route path="/network/istio-destination-rules" element={<IstioDestinationRules />} />
        <Route path="/storage/volumes" element={<PersistentVolumes />} />
        <Route path="/storage/persistent-volumes" element={<PersistentVolumeInventory />} />
        <Route path="/storage/classes" element={<StorageClasses />} />
        <Route path="/storage/snapshot-classes" element={<SnapshotClasses />} />
        <Route path="/storage/snapshots" element={<Snapshots />} />
        <Route path="/config/configs" element={<Configs />} />
        <Route path="/config/autoscaling" element={<Autoscaling />} />
        <Route path="/config/policies" element={<ConfigPolicies />} />
        <Route path="/config/project-resources" element={<ProjectCredentials />} />
        <Route path="/config/gatekeeper-templates" element={<GatekeeperTemplates />} />
        <Route path="/config/gatekeeper-constraints" element={<GatekeeperConstraints />} />
        <Route path="/security/users" element={<Users />} />
        <Route path="/security/role-templates" element={<RoleTemplates />} />
        <Route path="/security/global-roles" element={<GlobalRoles />} />
        <Route path="/security/global-bindings" element={<GlobalRoleBindings />} />
        <Route path="/security/cluster-bindings" element={<ClusterRoleTemplateBindings />} />
        <Route path="/security/project-bindings" element={<ProjectRoleTemplateBindings />} />
        <Route path="/security/auth-providers" element={<AuthProviders />} />
        <Route path="/security/tenants" element={<Tenants />} />
        <Route path="/security/projects" element={<Projects />} />
        <Route path="/security/project-namespaces" element={<ProjectNamespaces />} />
        <Route path="/security/project-quotas" element={<ProjectQuotas />} />
        <Route path="/security/audit" element={<AuditLogs />} />
        <Route path="/observability/monitoring" element={<Monitoring />} />
        <Route path="/observability/alerts" element={<AlertRules />} />
        <Route path="/observability/alertmanager" element={<Alertmanager />} />
        <Route path="/observability/events" element={<AlertEvents />} />
        <Route path="/observability/monitoring-resources" element={<MonitoringResources />} />
        <Route path="/observability/logging" element={<LoggingPipelines />} />
        <Route path="/observability/logs" element={<Logs />} />
        <Route path="/observability/k8s-events" element={<EventsCenter />} />
        <Route path="/ops/backup" element={<Backup />} />
        <Route path="/ops/platform-backup" element={<PlatformBackup />} />
        <Route path="/ops/cluster-scan" element={<ClusterScan />} />
        <Route path="/cluster/certificates" element={<Certificates />} />
        <Route path="/security/psa-templates" element={<PSATemplates />} />
        <Route path="/delivery/fleet" element={<Fleet />} />
        <Route path="/delivery/releases" element={<Releases />} />
        <Route path="/billing" element={<Billing />} />
        <Route path="/tickets" element={<Tickets />} />
        <Route path="/settings" element={<Settings />} />
        <Route path="*" element={<Navigate to="/overview" replace />} />
      </Route>
    </Routes>
  )
}
