import { Navigate, Route, Routes } from 'react-router-dom'
import AppLayout from './layout/AppLayout.jsx'
import Login from './pages/Login.jsx'
import Dashboard from './pages/Dashboard.jsx'
import { Clusters, Nodes, ClusterOps } from './pages/cluster.jsx'
import { Deployments, Pods, StatefulAndDaemon, Jobs, HelmApps } from './pages/workloads.jsx'
import { Services, Ingresses, NetworkPolicies } from './pages/network.jsx'
import { PersistentVolumes, StorageClasses, Snapshots } from './pages/storage.jsx'
import { Configs, Autoscaling } from './pages/config.jsx'
import { Users, Tenants, AuditLogs, SecurityChecks } from './pages/security.jsx'
import { Monitoring, AlertRules, AlertEvents, Logs } from './pages/observability.jsx'
import { Backup, Inspection } from './pages/ops.jsx'
import { GitOps, Releases } from './pages/delivery.jsx'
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
        <Route path="/nodes" element={<Nodes />} />
        <Route path="/cluster-ops" element={<ClusterOps />} />
        <Route path="/workloads/deployments" element={<Deployments />} />
        <Route path="/workloads/pods" element={<Pods />} />
        <Route path="/workloads/stateful" element={<StatefulAndDaemon />} />
        <Route path="/workloads/jobs" element={<Jobs />} />
        <Route path="/workloads/helm" element={<HelmApps />} />
        <Route path="/network/services" element={<Services />} />
        <Route path="/network/ingress" element={<Ingresses />} />
        <Route path="/network/policies" element={<NetworkPolicies />} />
        <Route path="/storage/volumes" element={<PersistentVolumes />} />
        <Route path="/storage/classes" element={<StorageClasses />} />
        <Route path="/storage/snapshots" element={<Snapshots />} />
        <Route path="/config/configs" element={<Configs />} />
        <Route path="/config/autoscaling" element={<Autoscaling />} />
        <Route path="/security/users" element={<Users />} />
        <Route path="/security/tenants" element={<Tenants />} />
        <Route path="/security/audit" element={<AuditLogs />} />
        <Route path="/security/checks" element={<SecurityChecks />} />
        <Route path="/observability/monitoring" element={<Monitoring />} />
        <Route path="/observability/alerts" element={<AlertRules />} />
        <Route path="/observability/events" element={<AlertEvents />} />
        <Route path="/observability/logs" element={<Logs />} />
        <Route path="/ops/backup" element={<Backup />} />
        <Route path="/ops/inspection" element={<Inspection />} />
        <Route path="/delivery/gitops" element={<GitOps />} />
        <Route path="/delivery/releases" element={<Releases />} />
        <Route path="/billing" element={<Billing />} />
        <Route path="/tickets" element={<Tickets />} />
        <Route path="/settings" element={<Settings />} />
        <Route path="*" element={<Navigate to="/overview" replace />} />
      </Route>
    </Routes>
  )
}
