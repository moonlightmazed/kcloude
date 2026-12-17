// 所有页面的 mock 数据。接入后端时按页面逐个替换即可。

export const clusters = [
  { id: 'prod-sh', name: 'prod-sh', status: 'Healthy', version: 'v1.31.4', provider: '自建 IDC', region: '华东 · 上海', nodes: 24, readyNodes: 24, pods: 612, cpu: 61, mem: 68, disk: 54, updatedAt: '2026-12-17 23:08:05', env: '生产' },
  { id: 'prod-bj', name: 'prod-bj', status: 'Degraded', version: 'v1.30.8', provider: '阿里云 ACK', region: '华北 · 北京', nodes: 16, readyNodes: 15, pods: 402, cpu: 77, mem: 74, disk: 61, updatedAt: '2026-12-17 23:02:11', env: '生产' },
  { id: 'staging', name: 'staging', status: 'Healthy', version: 'v1.31.4', provider: '腾讯云 TKE', region: '华东 · 杭州', nodes: 8, readyNodes: 8, pods: 143, cpu: 38, mem: 45, disk: 32, updatedAt: '2026-12-17 22:58:40', env: '预发' },
  { id: 'dev', name: 'dev', status: 'Healthy', version: 'v1.32.0', provider: '自建 IDC', region: '华东 · 上海', nodes: 6, readyNodes: 6, pods: 88, cpu: 24, mem: 31, disk: 28, updatedAt: '2026-12-17 23:05:20', env: '开发' },
]

export const nodes = [
  { name: 'node-sh-01', cluster: 'prod-sh', status: 'Ready', roles: 'control-plane,master', ip: '10.20.1.11', os: 'Ubuntu 24.04.4 LTS', kubelet: 'v1.31.4', cpu: 58, mem: 71, pods: 32, podsMax: 110, uptime: '128 天', taints: '无' },
  { name: 'node-sh-02', cluster: 'prod-sh', status: 'Ready', roles: 'control-plane,master', ip: '10.20.1.12', os: 'Ubuntu 24.04.4 LTS', kubelet: 'v1.31.4', cpu: 52, mem: 63, pods: 29, podsMax: 110, uptime: '128 天', taints: '无' },
  { name: 'node-sh-03', cluster: 'prod-sh', status: 'Ready', roles: 'control-plane,master', ip: '10.20.1.13', os: 'Ubuntu 24.04.4 LTS', kubelet: 'v1.31.4', cpu: 47, mem: 59, pods: 27, podsMax: 110, uptime: '128 天', taints: '无' },
  { name: 'node-sh-11', cluster: 'prod-sh', status: 'Ready', roles: 'worker', ip: '10.20.1.21', os: 'Ubuntu 24.04.4 LTS', kubelet: 'v1.31.4', cpu: 66, mem: 74, pods: 48, podsMax: 110, uptime: '97 天', taints: '无' },
  { name: 'node-sh-12', cluster: 'prod-sh', status: 'Ready', roles: 'worker', ip: '10.20.1.22', os: 'Ubuntu 24.04.4 LTS', kubelet: 'v1.31.4', cpu: 71, mem: 78, pods: 51, podsMax: 110, uptime: '97 天', taints: '无' },
  { name: 'node-sh-13', cluster: 'prod-sh', status: 'NotReady', roles: 'worker', ip: '10.20.1.23', os: 'Ubuntu 24.04.4 LTS', kubelet: 'v1.31.4', cpu: 0, mem: 0, pods: 0, podsMax: 110, uptime: '0 天', taints: 'node.kubernetes.io/unreachable' },
  { name: 'node-sh-gpu01', cluster: 'prod-sh', status: 'Ready', roles: 'worker', ip: '10.20.1.31', os: 'Ubuntu 24.04.4 LTS', kubelet: 'v1.31.4', cpu: 42, mem: 51, pods: 14, podsMax: 110, uptime: '40 天', taints: 'nvidia.com/gpu=true:NoSchedule' },
  { name: 'node-bj-01', cluster: 'prod-bj', status: 'Ready', roles: 'worker', ip: '10.30.1.11', os: 'Alibaba Cloud Linux 3', kubelet: 'v1.30.8', cpu: 77, mem: 73, pods: 41, podsMax: 110, uptime: '64 天', taints: '无' },
  { name: 'node-bj-02', cluster: 'prod-bj', status: 'Ready', roles: 'worker', ip: '10.30.1.12', os: 'Alibaba Cloud Linux 3', kubelet: 'v1.30.8', cpu: 69, mem: 70, pods: 38, podsMax: 110, uptime: '64 天', taints: '无' },
  { name: 'node-stg-01', cluster: 'staging', status: 'Ready', roles: 'worker', ip: '10.40.1.11', os: 'Ubuntu 22.04.5 LTS', kubelet: 'v1.31.4', cpu: 35, mem: 44, pods: 22, podsMax: 110, uptime: '22 天', taints: '无' },
  { name: 'node-dev-01', cluster: 'dev', status: 'Ready', roles: 'worker', ip: '10.50.1.11', os: 'Ubuntu 22.04.5 LTS', kubelet: 'v1.32.0', cpu: 21, mem: 28, pods: 15, podsMax: 110, uptime: '9 天', taints: '无' },
]

export const clusterOps = [
  { id: 'op-2026-1201', type: '版本升级', target: 'prod-sh', from: 'v1.31.2', to: 'v1.31.4', status: '成功', operator: 'admin', startedAt: '2026-12-01 01:00:00', duration: '18 分钟' },
  { id: 'op-2026-1128', type: 'etcd 备份', target: 'prod-sh', from: '-', to: 'snapshot-20261128', status: '成功', operator: '系统计划', startedAt: '2026-11-28 03:00:00', duration: '42 秒' },
  { id: 'op-2026-1125', type: '证书续期', target: 'prod-bj', from: '剩余 12 天', to: '剩余 365 天', status: '成功', operator: 'admin', startedAt: '2026-11-25 10:20:00', duration: '3 分钟' },
  { id: 'op-2026-1120', type: '节点扩容', target: 'staging', from: '6 节点', to: '8 节点', status: '成功', operator: 'ops-zhang', startedAt: '2026-11-20 14:00:00', duration: '6 分钟' },
  { id: 'op-2026-1118', type: 'etcd 恢复演练', target: 'dev', from: '-', to: 'snapshot-20261117', status: '失败', operator: 'ops-li', startedAt: '2026-11-18 16:30:00', duration: '2 分钟' },
]

export const deployments = [
  { name: 'gateway-api', namespace: 'gateway', cluster: 'prod-sh', replicas: '6/6', image: 'registry.local/gateway:v2.14.0', status: 'Running', updated: '2026-12-17 22:41:00', cpu: '1.2 / 3.0 核', mem: '2.1 / 4.0 GB' },
  { name: 'order-service', namespace: 'shop', cluster: 'prod-sh', replicas: '8/8', image: 'registry.local/order:v3.8.2', status: 'Running', updated: '2026-12-17 20:12:00', cpu: '3.4 / 8.0 核', mem: '6.8 / 12 GB' },
  { name: 'payment-service', namespace: 'shop', cluster: 'prod-sh', replicas: '4/4', image: 'registry.local/payment:v1.9.0', status: 'Running', updated: '2026-12-16 11:08:00', cpu: '1.8 / 4.0 核', mem: '3.2 / 8.0 GB' },
  { name: 'user-center', namespace: 'shop', cluster: 'prod-sh', replicas: '4/4', image: 'registry.local/user:v2.2.1', status: 'Running', updated: '2026-12-15 09:30:00', cpu: '0.9 / 2.0 核', mem: '1.6 / 4.0 GB' },
  { name: 'ingress-nginx', namespace: 'ingress-nginx', cluster: 'prod-sh', replicas: '3/3', image: 'registry.k8s.io/ingress-nginx:v1.12.0', status: 'Running', updated: '2026-12-10 16:20:00', cpu: '0.6 / 1.5 核', mem: '0.9 / 2.0 GB' },
  { name: 'prometheus', namespace: 'monitoring', cluster: 'prod-sh', replicas: '2/2', image: 'quay.io/prometheus:v2.55.1', status: 'Running', updated: '2026-12-09 10:00:00', cpu: '1.1 / 2.0 核', mem: '4.6 / 8.0 GB' },
  { name: 'recommend-engine', namespace: 'shop', cluster: 'prod-bj', replicas: '3/5', image: 'registry.local/recommend:v4.0.0', status: 'Updating', updated: '2026-12-17 23:01:00', cpu: '4.2 / 8.0 核', mem: '9.1 / 12 GB' },
  { name: 'report-worker', namespace: 'data', cluster: 'prod-bj', replicas: '2/2', image: 'registry.local/report:v1.3.5', status: 'Running', updated: '2026-12-14 18:00:00', cpu: '0.5 / 2.0 核', mem: '1.1 / 4.0 GB' },
  { name: 'canary-gateway', namespace: 'shop', cluster: 'staging', replicas: '1/1', image: 'registry.local/gateway:v2.15.0-rc1', status: 'Running', updated: '2026-12-17 19:00:00', cpu: '0.2 / 1.0 核', mem: '0.4 / 1.0 GB' },
]

export const pods = [
  { name: 'gateway-api-7d9c8b6f5-x2k4m', namespace: 'gateway', node: 'node-sh-11', status: 'Running', restarts: 0, age: '3 天', ip: '10.244.3.18', cpu: '210 m', mem: '356 Mi', image: 'registry.local/gateway:v2.14.0' },
  { name: 'gateway-api-7d9c8b6f5-p8q2r', namespace: 'gateway', node: 'node-sh-12', status: 'Running', restarts: 1, age: '3 天', ip: '10.244.4.22', cpu: '198 m', mem: '340 Mi', image: 'registry.local/gateway:v2.14.0' },
  { name: 'order-service-6f4b7c8d9-a1b2c', namespace: 'shop', node: 'node-sh-11', status: 'Running', restarts: 0, age: '5 天', ip: '10.244.3.41', cpu: '612 m', mem: '1.1 Gi', image: 'registry.local/order:v3.8.2' },
  { name: 'order-service-6f4b7c8d9-d3e4f', namespace: 'shop', node: 'node-sh-12', status: 'Running', restarts: 2, age: '2 天', ip: '10.244.4.55', cpu: '580 m', mem: '1.0 Gi', image: 'registry.local/order:v3.8.2' },
  { name: 'payment-service-5b8f9c6d7-g5h6i', namespace: 'shop', node: 'node-sh-11', status: 'Running', restarts: 0, age: '6 天', ip: '10.244.3.67', cpu: '301 m', mem: '640 Mi', image: 'registry.local/payment:v1.9.0' },
  { name: 'recommend-engine-8c7d6e5f4-j7k8l', namespace: 'shop', node: 'node-bj-01', status: 'CrashLoopBackOff', restarts: 7, age: '1 天', ip: '10.244.6.12', cpu: '120 m', mem: '2.4 Gi', image: 'registry.local/recommend:v4.0.0' },
  { name: 'recommend-engine-8c7d6e5f4-m9n0p', namespace: 'shop', node: 'node-bj-02', status: 'Running', restarts: 0, age: '1 天', ip: '10.244.7.14', cpu: '1.8 核', mem: '3.1 Gi', image: 'registry.local/recommend:v4.0.0' },
  { name: 'cron-backup-29173842-q1w2e', namespace: 'ops', node: 'node-sh-11', status: 'Succeeded', restarts: 0, age: '4 小时', ip: '10.244.3.101', cpu: '0 m', mem: '0 Mi', image: 'registry.local/backup:v2.0.1' },
  { name: 'cron-cleanup-29173700-r3t4y', namespace: 'ops', node: 'node-sh-12', status: 'Failed', restarts: 0, age: '8 小时', ip: '10.244.4.98', cpu: '0 m', mem: '0 Mi', image: 'registry.local/cleanup:v1.1.0' },
  { name: 'user-center-7a8b9c0d1-u5i6o', namespace: 'shop', node: 'node-sh-12', status: 'Pending', restarts: 0, age: '12 分钟', ip: '-', cpu: '0 m', mem: '0 Mi', image: 'registry.local/user:v2.2.1' },
]

export const statefulsets = [
  { name: 'mysql-cluster', namespace: 'database', cluster: 'prod-sh', replicas: '3/3', image: 'mysql:8.4', status: 'Running', storage: '50 Gi × 3', updated: '2026-12-01 08:00:00' },
  { name: 'redis-sentinel', namespace: 'database', cluster: 'prod-sh', replicas: '3/3', image: 'redis:7.4', status: 'Running', storage: '10 Gi × 3', updated: '2026-12-01 08:00:00' },
  { name: 'kafka', namespace: 'data', cluster: 'prod-sh', replicas: '3/3', image: 'bitnami/kafka:3.9', status: 'Running', storage: '200 Gi × 3', updated: '2026-11-26 10:30:00' },
  { name: 'elasticsearch', namespace: 'monitoring', cluster: 'prod-sh', replicas: '3/3', image: 'elasticsearch:8.17', status: 'Running', storage: '100 Gi × 3', updated: '2026-11-20 15:00:00' },
]

export const daemonsets = [
  { name: 'calico-node', namespace: 'kube-system', cluster: 'prod-sh', desired: 24, ready: 24, image: 'calico/node:v3.29.1', status: 'Running' },
  { name: 'kube-proxy', namespace: 'kube-system', cluster: 'prod-sh', desired: 24, ready: 24, image: 'kube-proxy:v1.31.4', status: 'Running' },
  { name: 'node-exporter', namespace: 'monitoring', cluster: 'prod-sh', desired: 24, ready: 24, image: 'prom/node-exporter:v1.8.2', status: 'Running' },
  { name: 'fluent-bit', namespace: 'logging', cluster: 'prod-sh', desired: 24, ready: 23, image: 'fluent/fluent-bit:3.2', status: 'Degraded' },
  { name: 'nvidia-device-plugin', namespace: 'kube-system', cluster: 'prod-sh', desired: 2, ready: 2, image: 'nvidia/k8s-device-plugin:v0.17', status: 'Running' },
]

export const jobs = [
  { name: 'db-migrate-20261217', namespace: 'shop', cluster: 'prod-sh', completions: '1/1', duration: '48 秒', status: 'Succeeded', startedAt: '2026-12-17 02:00:00' },
  { name: 'report-gen-20261216', namespace: 'data', cluster: 'prod-sh', completions: '1/1', duration: '3 分 12 秒', status: 'Succeeded', startedAt: '2026-12-16 23:00:00' },
  { name: 'index-rebuild-20261215', namespace: 'data', cluster: 'prod-bj', completions: '0/1', duration: '12 分钟', status: 'Failed', startedAt: '2026-12-15 01:00:00' },
  { name: 'cache-warm-20261217', namespace: 'shop', cluster: 'prod-sh', completions: '2/3', duration: '进行中', status: 'Running', startedAt: '2026-12-17 22:30:00' },
]

export const cronjobs = [
  { name: 'db-backup', namespace: 'ops', cluster: 'prod-sh', schedule: '0 3 * * *', lastRun: '2026-12-17 03:00:00', status: 'Active', suspend: false },
  { name: 'log-cleanup', namespace: 'ops', cluster: 'prod-sh', schedule: '0 4 * * 0', lastRun: '2026-12-14 04:00:00', status: 'Active', suspend: false },
  { name: 'daily-report', namespace: 'data', cluster: 'prod-sh', schedule: '0 23 * * *', lastRun: '2026-12-16 23:00:00', status: 'Active', suspend: false },
  { name: 'cert-check', namespace: 'ops', cluster: 'prod-bj', schedule: '*/30 * * * *', lastRun: '2026-12-17 22:30:00', status: 'Suspended', suspend: true },
]

export const helmApps = [
  { name: 'ingress-nginx', namespace: 'ingress-nginx', cluster: 'prod-sh', chart: 'ingress-nginx', version: '4.12.0', appVersion: '1.12.0', status: 'deployed', updated: '2026-12-10 16:20:00', repo: 'ingress-nginx' },
  { name: 'prometheus-stack', namespace: 'monitoring', cluster: 'prod-sh', chart: 'kube-prometheus-stack', version: '67.4.0', appVersion: 'v0.78.1', status: 'deployed', updated: '2026-12-09 10:00:00', repo: 'prometheus-community' },
  { name: 'loki', namespace: 'logging', cluster: 'prod-sh', chart: 'loki', version: '6.24.0', appVersion: '3.3.0', status: 'deployed', updated: '2026-12-05 09:12:00', repo: 'grafana' },
  { name: 'cert-manager', namespace: 'cert-manager', cluster: 'prod-sh', chart: 'cert-manager', version: 'v1.17.0', appVersion: 'v1.17.0', status: 'deployed', updated: '2026-11-30 11:40:00', repo: 'jetstack' },
  { name: 'argocd', namespace: 'argocd', cluster: 'prod-sh', chart: 'argo-cd', version: '7.7.0', appVersion: 'v2.13.0', status: 'deployed', updated: '2026-11-28 15:30:00', repo: 'argo' },
  { name: 'redis', namespace: 'cache', cluster: 'staging', chart: 'redis', version: '20.1.0', appVersion: '7.4.1', status: 'failed', updated: '2026-12-16 17:02:00', repo: 'bitnami' },
]

export const services = [
  { name: 'gateway-api', namespace: 'gateway', cluster: 'prod-sh', type: 'LoadBalancer', clusterIP: '10.96.12.10', ports: '80/TCP, 443/TCP', selector: 'app=gateway-api', endpoints: '6/6' },
  { name: 'order-service', namespace: 'shop', cluster: 'prod-sh', type: 'ClusterIP', clusterIP: '10.96.24.33', ports: '8080/TCP', selector: 'app=order-service', endpoints: '8/8' },
  { name: 'payment-service', namespace: 'shop', cluster: 'prod-sh', type: 'ClusterIP', clusterIP: '10.96.24.51', ports: '8080/TCP', selector: 'app=payment-service', endpoints: '4/4' },
  { name: 'mysql', namespace: 'database', cluster: 'prod-sh', type: 'ClusterIP', clusterIP: '10.96.31.7', ports: '3306/TCP', selector: 'app=mysql', endpoints: '3/3' },
  { name: 'redis', namespace: 'database', cluster: 'prod-sh', type: 'ClusterIP', clusterIP: '10.96.31.19', ports: '6379/TCP', selector: 'app=redis', endpoints: '3/3' },
  { name: 'prometheus', namespace: 'monitoring', cluster: 'prod-sh', type: 'NodePort', clusterIP: '10.96.44.8', ports: '9090/TCP → 30900', selector: 'app=prometheus', endpoints: '2/2' },
  { name: 'recommend-engine', namespace: 'shop', cluster: 'prod-bj', type: 'ClusterIP', clusterIP: '10.96.18.60', ports: '8000/TCP', selector: 'app=recommend-engine', endpoints: '3/3' },
]

export const ingresses = [
  { name: 'gateway-public', namespace: 'gateway', cluster: 'prod-sh', hosts: 'api.shop.example.com', class: 'nginx', tls: '启用 (Let\'s Encrypt)', backend: 'gateway-api:80', addresses: '203.0.113.45', age: '45 天' },
  { name: 'admin-console', namespace: 'gateway', cluster: 'prod-sh', hosts: 'admin.shop.example.com', class: 'nginx', tls: '启用 (企业证书)', backend: 'admin-web:80', addresses: '203.0.113.45', age: '45 天' },
  { name: 'grafana', namespace: 'monitoring', cluster: 'prod-sh', hosts: 'grafana.internal.example.com', class: 'nginx', tls: '启用 (内部 CA)', backend: 'prometheus-grafana:80', addresses: '10.20.1.21', age: '30 天' },
  { name: 'recommend-api', namespace: 'shop', cluster: 'prod-bj', hosts: 'rec.shop.example.com', class: 'nginx', tls: '未启用', backend: 'recommend-engine:8000', addresses: '47.96.x.x', age: '12 天' },
]

export const networkPolicies = [
  { name: 'default-deny-all', namespace: 'shop', cluster: 'prod-sh', podSelector: '全部 Pod', policyTypes: 'Ingress, Egress', rules: '0 条规则', age: '60 天' },
  { name: 'allow-gateway-to-shop', namespace: 'shop', cluster: 'prod-sh', podSelector: 'app=order-service', policyTypes: 'Ingress', rules: '1 条规则', age: '60 天' },
  { name: 'allow-dns-egress', namespace: 'shop', cluster: 'prod-sh', podSelector: '全部 Pod', policyTypes: 'Egress', rules: '2 条规则', age: '60 天' },
  { name: 'db-only-from-shop', namespace: 'database', cluster: 'prod-sh', podSelector: 'app=mysql', policyTypes: 'Ingress', rules: '1 条规则', age: '48 天' },
]

export const persistentVolumes = [
  { name: 'pvc-mysql-0', namespace: 'database', cluster: 'prod-sh', capacity: '50 Gi', accessMode: 'ReadWriteOnce', storageClass: 'ceph-rbd-ssd', status: 'Bound', claim: 'mysql-data-mysql-0', created: '2026-10-01 10:00:00' },
  { name: 'pvc-redis-0', namespace: 'database', cluster: 'prod-sh', capacity: '10 Gi', accessMode: 'ReadWriteOnce', storageClass: 'ceph-rbd-ssd', status: 'Bound', claim: 'redis-data-redis-0', created: '2026-10-01 10:00:00' },
  { name: 'pvc-kafka-0', namespace: 'data', cluster: 'prod-sh', capacity: '200 Gi', accessMode: 'ReadWriteOnce', storageClass: 'ceph-rbd-hdd', status: 'Bound', claim: 'data-kafka-0', created: '2026-11-26 10:30:00' },
  { name: 'pvc-es-data-0', namespace: 'monitoring', cluster: 'prod-sh', capacity: '100 Gi', accessMode: 'ReadWriteOnce', storageClass: 'ceph-rbd-hdd', status: 'Bound', claim: 'elasticsearch-master-0', created: '2026-11-20 15:00:00' },
  { name: 'pvc-upload-cache', namespace: 'shop', cluster: 'prod-sh', capacity: '500 Gi', accessMode: 'ReadWriteMany', storageClass: 'cephfs-shared', status: 'Pending', claim: 'upload-cache', created: '2026-12-17 09:12:00' },
  { name: 'pvc-prometheus', namespace: 'monitoring', cluster: 'prod-sh', capacity: '200 Gi', accessMode: 'ReadWriteOnce', storageClass: 'local-nvme', status: 'Bound', claim: 'prometheus-db', created: '2026-09-11 08:00:00' },
]

export const storageClasses = [
  { name: 'ceph-rbd-ssd', provisioner: 'rbd.csi.ceph.com', reclaimPolicy: 'Delete', bindingMode: 'Immediate', allowExpansion: true, isDefault: true, volumes: 14 },
  { name: 'ceph-rbd-hdd', provisioner: 'rbd.csi.ceph.com', reclaimPolicy: 'Retain', bindingMode: 'WaitForFirstConsumer', allowExpansion: true, isDefault: false, volumes: 8 },
  { name: 'cephfs-shared', provisioner: 'cephfs.csi.ceph.com', reclaimPolicy: 'Delete', bindingMode: 'Immediate', allowExpansion: true, isDefault: false, volumes: 3 },
  { name: 'local-nvme', provisioner: 'local.csi.k8s.io', reclaimPolicy: 'Retain', bindingMode: 'WaitForFirstConsumer', allowExpansion: false, isDefault: false, volumes: 6 },
]

export const snapshots = [
  { name: 'snap-mysql-20261217', namespace: 'database', cluster: 'prod-sh', source: 'mysql-data-mysql-0', size: '12.4 GiB', status: 'Ready', created: '2026-12-17 03:05:00', expires: '2027-01-16' },
  { name: 'snap-mysql-20261216', namespace: 'database', cluster: 'prod-sh', source: 'mysql-data-mysql-0', size: '12.1 GiB', status: 'Ready', created: '2026-12-16 03:05:00', expires: '2027-01-15' },
  { name: 'snap-es-20261214', namespace: 'monitoring', cluster: 'prod-sh', source: 'elasticsearch-master-0', size: '38.6 GiB', status: 'Ready', created: '2026-12-14 02:00:00', expires: '2027-01-13' },
  { name: 'snap-kafka-20261210', namespace: 'data', cluster: 'prod-sh', source: 'data-kafka-0', size: '64.2 GiB', status: 'Failed', created: '2026-12-10 02:00:00', expires: '-' },
]

export const configMaps = [
  { name: 'gateway-config', namespace: 'gateway', cluster: 'prod-sh', keys: 6, updated: '2026-12-10 11:20:00', usedBy: 'gateway-api' },
  { name: 'order-config', namespace: 'shop', cluster: 'prod-sh', keys: 9, updated: '2026-12-15 16:42:00', usedBy: 'order-service' },
  { name: 'nginx-configuration', namespace: 'ingress-nginx', cluster: 'prod-sh', keys: 3, updated: '2026-12-10 16:20:00', usedBy: 'ingress-nginx' },
  { name: 'prometheus-config', namespace: 'monitoring', cluster: 'prod-sh', keys: 2, updated: '2026-12-09 10:00:00', usedBy: 'prometheus' },
]

export const secrets = [
  { name: 'gateway-tls', namespace: 'gateway', cluster: 'prod-sh', type: 'kubernetes.io/tls', keys: 2, updated: '2026-11-01 00:00:00', expires: '2027-01-30' },
  { name: 'db-credentials', namespace: 'database', cluster: 'prod-sh', type: 'Opaque', keys: 3, updated: '2026-12-01 08:00:00', expires: '-' },
  { name: 'registry-pull', namespace: 'shop', cluster: 'prod-sh', type: 'kubernetes.io/dockerconfigjson', keys: 1, updated: '2026-10-12 14:00:00', expires: '-' },
  { name: 'payment-api-key', namespace: 'shop', cluster: 'prod-sh', type: 'Opaque (外部 KMS 托管)', keys: 1, updated: '2026-12-05 09:00:00', expires: '2027-03-05' },
]

export const hpas = [
  { name: 'gateway-api-hpa', namespace: 'gateway', cluster: 'prod-sh', target: 'Deployment/gateway-api', min: 4, max: 16, current: 6, metric: 'CPU 65%', status: 'Scaling' },
  { name: 'order-service-hpa', namespace: 'shop', cluster: 'prod-sh', target: 'Deployment/order-service', min: 6, max: 24, current: 8, metric: 'CPU 70%', status: 'Stable' },
  { name: 'recommend-hpa', namespace: 'shop', cluster: 'prod-bj', target: 'Deployment/recommend-engine', min: 3, max: 12, current: 5, metric: 'QPS 1200', status: 'Stable' },
]

export const users = [
  { username: 'admin', name: '平台管理员', email: 'admin@example.com', roles: ['platform-admin'], clusters: '全部', mfa: true, status: 'Active', lastLogin: '2026-12-17 22:50:11' },
  { username: 'ops-zhang', name: '张伟', email: 'zhangwei@example.com', roles: ['cluster-ops'], clusters: 'prod-sh, prod-bj', mfa: true, status: 'Active', lastLogin: '2026-12-17 18:22:40' },
  { username: 'ops-li', name: '李娜', email: 'lina@example.com', roles: ['cluster-ops'], clusters: 'staging, dev', mfa: false, status: 'Active', lastLogin: '2026-12-16 09:10:02' },
  { username: 'dev-wang', name: '王强', email: 'wangqiang@example.com', roles: ['developer'], clusters: 'prod-sh (shop 命名空间)', mfa: true, status: 'Active', lastLogin: '2026-12-17 15:44:31' },
  { username: 'audit-chen', name: '陈静', email: 'chenjing@example.com', roles: ['auditor'], clusters: '全部', mfa: true, status: 'Active', lastLogin: '2026-12-15 10:00:00' },
  { username: 'dev-zhao', name: '赵磊', email: 'zhaolei@example.com', roles: ['developer'], clusters: 'dev', mfa: false, status: 'Disabled', lastLogin: '2026-11-02 11:20:00' },
]

export const roleBindings = [
  { role: 'platform-admin', desc: '平台全部权限，包含系统设置与计费', users: 2, permissions: '所有资源 * / *', builtin: true },
  { role: 'cluster-ops', desc: '集群运维：节点、备份、升级、可观测性', users: 5, permissions: '集群运维类资源 / 读写', builtin: true },
  { role: 'developer', desc: '指定命名空间内的工作负载、配置、网络读写', users: 28, permissions: 'namespace 内资源 / 读写', builtin: false },
  { role: 'viewer', desc: '只读查看集群与工作负载', users: 14, permissions: '全部资源 / 只读', builtin: false },
  { role: 'auditor', desc: '查看审计日志与安全报告', users: 3, permissions: '审计与安全 / 只读', builtin: true },
]

export const tenants = [
  { name: '电商业务部', code: 'shop', owner: '王强', namespaces: 'shop, gateway, database', clusters: 'prod-sh, prod-bj, staging', cpuQuota: '240 核', memQuota: '480 GiB', cpuUsed: 61, memUsed: 68, status: 'Active' },
  { name: '数据平台部', code: 'data', owner: '刘洋', namespaces: 'data, analytics', clusters: 'prod-sh, prod-bj', cpuQuota: '160 核', memQuota: '320 GiB', cpuUsed: 44, memUsed: 52, status: 'Active' },
  { name: '基础架构部', code: 'infra', owner: '张伟', namespaces: 'monitoring, logging, ingress-nginx', clusters: '全部', cpuQuota: '120 核', memQuota: '256 GiB', cpuUsed: 37, memUsed: 41, status: 'Active' },
  { name: 'AI 实验室', code: 'ai-lab', owner: '李娜', namespaces: 'ai-training', clusters: 'dev, staging', cpuQuota: '64 核 / 8 GPU', memQuota: '128 GiB', cpuUsed: 0, memUsed: 0, status: 'Suspended' },
]

export const auditLogs = [
  { id: 1, time: '2026-12-17 23:01:12', user: 'admin', ip: '10.10.8.21', action: '更新 Deployment', resource: 'shop/recommend-engine', cluster: 'prod-bj', result: '成功', detail: '镜像升级 v3.9.1 → v4.0.0' },
  { id: 2, time: '2026-12-17 22:44:07', user: 'ops-zhang', ip: '10.10.8.35', action: '节点隔离', resource: 'node-sh-13', cluster: 'prod-sh', result: '成功', detail: 'cordon node-sh-13' },
  { id: 3, time: '2026-12-17 19:12:30', user: 'dev-wang', ip: '10.10.9.102', action: '扩缩容', resource: 'shop/order-service', cluster: 'prod-sh', result: '成功', detail: '副本 6 → 8' },
  { id: 4, time: '2026-12-17 16:02:55', user: 'dev-zhao', ip: '10.10.9.88', action: '删除 Pod', resource: 'dev/test-api-6c9...', cluster: 'dev', result: '拒绝', detail: 'RBAC 校验失败：无 delete 权限' },
  { id: 5, time: '2026-12-17 14:20:10', user: 'ops-li', ip: '10.10.8.40', action: '创建命名空间', resource: 'staging/perf-test', cluster: 'staging', result: '成功', detail: '附带配额 40 核 / 80 GiB' },
  { id: 6, time: '2026-12-17 11:31:48', user: 'admin', ip: '10.10.8.21', action: '修改 RBAC', resource: 'role/developer', cluster: '全局', result: '成功', detail: '新增 secrets 只读权限' },
  { id: 7, time: '2026-12-17 09:05:22', user: 'system', ip: '-', action: 'etcd 快照', resource: 'prod-sh', cluster: 'prod-sh', result: '成功', detail: '定时任务快照完成' },
]

export const securityChecks = [
  { category: 'Pod 安全', item: 'privileged 容器检查', target: 'shop / order-service', severity: '高危', status: 'Pass', finding: '未发现特权容器', suggestion: '保持现状' },
  { category: '镜像漏洞', item: '镜像 CVE 扫描', target: 'registry.local/recommend:v4.0.0', severity: '高危', status: 'Fail', finding: '发现 3 个高危漏洞（CVE-2026-xxxxx 等）', suggestion: '升级基础镜像并重新构建' },
  { category: 'RBAC', item: 'cluster-admin 绑定检查', target: 'role/developer', severity: '中危', status: 'Warn', finding: '2 个服务账号绑定了过宽权限', suggestion: '收敛到最小权限' },
  { category: '证书', item: 'TLS 证书有效期', target: 'gateway/gateway-tls', severity: '中危', status: 'Warn', finding: '证书将在 44 天后到期', suggestion: '开启 cert-manager 自动续期' },
  { category: '准入策略', item: '必须设置资源限制', target: '全局策略', severity: '低危', status: 'Pass', finding: '有 2 个策略已启用', suggestion: '保持现状' },
  { category: '主机安全', item: 'kubelet 匿名访问', target: 'prod-sh / 全部节点', severity: '高危', status: 'Pass', finding: '已禁用匿名认证', suggestion: '保持现状' },
]

export const alertRules = [
  { name: '节点 CPU 过高', cluster: '全局', expr: 'node_cpu_usage > 85%', for: '5 分钟', severity: '严重', channel: '电话 + 企业微信', status: 'Normal', lastTriggered: '-' },
  { name: '节点内存过高', cluster: '全局', expr: 'node_memory_usage > 85%', for: '5 分钟', severity: '严重', channel: '电话 + 企业微信', status: 'Normal', lastTriggered: '-' },
  { name: 'Pod 频繁重启', cluster: '全局', expr: 'increase(kube_pod_container_status_restarts_total[15m]) > 3', for: '1 分钟', severity: '警告', channel: '企业微信', status: 'Firing', lastTriggered: '2026-12-17 22:31:00' },
  { name: '节点不可用', cluster: '全局', expr: 'kube_node_status_condition{condition="Ready",status="true"} == 0', for: '2 分钟', severity: '严重', channel: '电话 + 短信', status: 'Firing', lastTriggered: '2026-12-17 21:58:00' },
  { name: 'PVC 容量不足', cluster: '全局', expr: '(kubelet_volume_stats_available_bytes / kubelet_volume_stats_capacity_bytes) < 10%', for: '10 分钟', severity: '警告', channel: '邮件', status: 'Normal', lastTriggered: '-' },
  { name: '证书 30 天内到期', cluster: '全局', expr: 'certmanager_certificate_expiration_timestamp_seconds - time() < 30*86400', for: '1 小时', severity: '提示', channel: '邮件', status: 'Normal', lastTriggered: '-' },
]

export const alertEvents = [
  { id: 1, time: '2026-12-17 22:31:00', rule: 'Pod 频繁重启', target: 'shop/recommend-engine-8c7d6e5f4-j7k8l', cluster: 'prod-bj', severity: '警告', status: 'Firing', value: '15 分钟重启 7 次' },
  { id: 2, time: '2026-12-17 21:58:00', rule: '节点不可用', target: 'node-sh-13', cluster: 'prod-sh', severity: '严重', status: 'Firing', value: 'Ready=False' },
  { id: 3, time: '2026-12-17 18:12:00', rule: 'PVC 容量不足', target: 'monitoring/pvc-prometheus', cluster: 'prod-sh', severity: '警告', status: 'Resolved', value: '可用空间 8.2%' },
  { id: 4, time: '2026-12-17 09:00:00', rule: '证书 30 天内到期', target: 'gateway/gateway-tls', cluster: 'prod-sh', severity: '提示', status: 'Resolved', value: '剩余 28 天' },
  { id: 5, time: '2026-12-16 23:40:00', rule: '节点 CPU 过高', target: 'node-bj-01', cluster: 'prod-bj', severity: '严重', status: 'Resolved', value: 'CPU 92%' },
]

export const logSamples = [
  { time: '23:08:01.211', level: 'INFO', pod: 'gateway-api-7d9c8b6f5-x2k4m', msg: 'GET /api/v1/orders?page=1 200 34ms trace=7f3a9c21' },
  { time: '23:08:01.430', level: 'INFO', pod: 'order-service-6f4b7c8d9-a1b2c', msg: 'order created id=SO2026121700881 user=u_10231 amount=299.00' },
  { time: '23:08:02.015', level: 'WARN', pod: 'order-service-6f4b7c8d9-d3e4f', msg: 'redis pool exhausted, waiting 120ms pool=12/12' },
  { time: '23:08:02.870', level: 'INFO', pod: 'payment-service-5b8f9c6d7-g5h6i', msg: 'payment callback verified tx=T20261217881' },
  { time: '23:08:03.112', level: 'ERROR', pod: 'recommend-engine-8c7d6e5f4-j7k8l', msg: 'panic: runtime error: invalid memory address or nil pointer dereference' },
  { time: '23:08:03.115', level: 'ERROR', pod: 'recommend-engine-8c7d6e5f4-j7k8l', msg: 'goroutine 42 [running]: main.(*Model).Predict(...) model.go:118' },
  { time: '23:08:04.009', level: 'INFO', pod: 'gateway-api-7d9c8b6f5-p8q2r', msg: 'GET /api/v1/recommend?uid=u_10231 503 2ms trace=9c1b2e77' },
  { time: '23:08:05.300', level: 'WARN', pod: 'gateway-api-7d9c8b6f5-p8q2r', msg: 'upstream recommend-engine timeout after 3 retries' },
]

export const backups = [
  { name: 'daily-prod-sh-shop', namespace: 'shop', cluster: 'prod-sh', schedule: '0 2 * * *', lastBackup: '2026-12-17 02:00:00', nextBackup: '2026-12-18 02:00:00', size: '18.4 GiB', retention: '保留 30 天', status: 'Active' },
  { name: 'daily-prod-sh-database', namespace: 'database', cluster: 'prod-sh', schedule: '0 3 * * *', lastBackup: '2026-12-17 03:00:00', nextBackup: '2026-12-18 03:00:00', size: '42.1 GiB', retention: '保留 90 天', status: 'Active' },
  { name: 'weekly-prod-bj', namespace: 'shop', cluster: 'prod-bj', schedule: '0 1 * * 0', lastBackup: '2026-12-14 01:00:00', nextBackup: '2026-12-21 01:00:00', size: '26.8 GiB', retention: '保留 12 周', status: 'Active' },
  { name: 'daily-staging', namespace: '默认', cluster: 'staging', schedule: '0 4 * * *', lastBackup: '2026-12-17 04:00:00', nextBackup: '2026-12-18 04:00:00', size: '4.2 GiB', retention: '保留 7 天', status: 'Paused' },
]

export const inspectTasks = [
  { name: '每日集群巡检', cluster: '全部', schedule: '0 6 * * *', lastRun: '2026-12-17 06:00:00', duration: '1 分 12 秒', passed: 42, warnings: 3, failed: 1, status: '完成' },
  { name: '生产集群深度巡检', cluster: 'prod-sh', schedule: '0 1 * * 0', lastRun: '2026-12-14 01:00:00', duration: '4 分 30 秒', passed: 96, warnings: 5, failed: 0, status: '完成' },
  { name: '证书到期检查', cluster: '全部', schedule: '0 */6 * * *', lastRun: '2026-12-17 18:00:00', duration: '18 秒', passed: 11, warnings: 1, failed: 0, status: '完成' },
  { name: '节点磁盘检查', cluster: 'prod-bj', schedule: '手动触发', lastRun: '2026-12-16 15:22:00', duration: '25 秒', passed: 8, warnings: 2, failed: 0, status: '完成' },
]

export const costRows = [
  { tenant: '电商业务部', cluster: 'prod-sh', cpu: '146 核', mem: '318 GiB', storage: '2.4 TiB', month: '¥ 68,420', trend: '+4.2%', budget: 80 },
  { tenant: '数据平台部', cluster: 'prod-sh / prod-bj', cpu: '70 核', mem: '166 GiB', storage: '4.8 TiB', month: '¥ 41,260', trend: '−2.1%', budget: 62 },
  { tenant: '基础架构部', cluster: 'prod-sh', cpu: '44 核', mem: '105 GiB', storage: '1.2 TiB', month: '¥ 28,900', trend: '+1.0%', budget: 48 },
  { tenant: '电商业务部', cluster: 'staging', cpu: '22 核', mem: '38 GiB', storage: '0.4 TiB', month: '¥ 6,180', trend: '−8.4%', budget: 30 },
  { tenant: 'AI 实验室', cluster: 'dev', cpu: '0 核', mem: '0 GiB', storage: '0.2 TiB', month: '¥ 1,020', trend: '0%', budget: 15 },
]

export const gitopsApps = [
  { name: 'shop-production', repo: 'git@git.example.com:shop/deploy.git', path: 'k8s/prod', cluster: 'prod-sh', revision: 'a1b2c3d', sync: 'Synced', health: 'Healthy', updated: '2026-12-17 22:10:00' },
  { name: 'shop-staging', repo: 'git@git.example.com:shop/deploy.git', path: 'k8s/staging', cluster: 'staging', revision: 'f6e5d4c', sync: 'Synced', health: 'Healthy', updated: '2026-12-17 19:02:00' },
  { name: 'platform-addons', repo: 'git@git.example.com:infra/platform.git', path: 'addons/prod', cluster: 'prod-sh', revision: '9c8b7a6', sync: 'OutOfSync', health: 'Degraded', updated: '2026-12-17 16:45:00' },
  { name: 'data-platform', repo: 'git@git.example.com:data/deploy.git', path: 'k8s/bj', cluster: 'prod-bj', revision: '1122334', sync: 'Synced', health: 'Progressing', updated: '2026-12-17 23:00:00' },
]

export const releases = [
  { app: 'gateway-api', namespace: 'gateway', cluster: 'prod-sh', strategy: '金丝雀 20%', revision: 'v2.14.0', progress: '100%', status: '已发布', operator: 'admin', time: '2026-12-17 22:41:00' },
  { app: 'recommend-engine', namespace: 'shop', cluster: 'prod-bj', strategy: '金丝雀 20%', revision: 'v4.0.0', progress: '60%', status: '发布中', operator: 'admin', time: '2026-12-17 23:01:00' },
  { app: 'order-service', namespace: 'shop', cluster: 'prod-sh', strategy: '蓝绿发布', revision: 'v3.8.2', progress: '100%', status: '已发布', operator: 'dev-wang', time: '2026-12-17 20:12:00' },
  { app: 'payment-service', namespace: 'shop', cluster: 'prod-sh', strategy: '滚动发布', revision: 'v1.9.0', progress: '100%', status: '已发布', operator: 'dev-wang', time: '2026-12-16 11:08:00' },
  { app: 'report-worker', namespace: 'data', cluster: 'prod-bj', strategy: '滚动发布', revision: 'v1.3.6', progress: '40%', status: '已暂停', operator: 'ops-li', time: '2026-12-15 10:30:00' },
]

export const invoices = [
  { id: 'BILL-2026-11-0018', tenant: '电商业务部', period: '2026-11', items: '计算 146 核 · 内存 318 GiB · 存储 2.4 TiB', amount: '¥ 68,420', status: '已支付', due: '2026-12-05' },
  { id: 'BILL-2026-11-0019', tenant: '数据平台部', period: '2026-11', items: '计算 70 核 · 内存 166 GiB · 存储 4.8 TiB', amount: '¥ 41,260', status: '已支付', due: '2026-12-05' },
  { id: 'BILL-2026-12-0021', tenant: '基础架构部', period: '2026-12', items: '计算 44 核 · 内存 105 GiB · 存储 1.2 TiB', amount: '¥ 28,900', status: '待支付', due: '2027-01-05' },
  { id: 'BILL-2026-12-0022', tenant: '电商业务部', period: '2026-12', items: '计算 146 核 · 内存 318 GiB · 存储 2.4 TiB', amount: '¥ 68,420', status: '待支付', due: '2027-01-05' },
]

export const tickets = [
  { id: 'TK-20261217-0042', title: 'prod-bj 节点扩容申请', tenant: '电商业务部', priority: '高', assignee: '张伟', status: '处理中', created: '2026-12-17 18:20:00' },
  { id: 'TK-20261217-0038', title: '申请新命名空间 perf-test 配额', tenant: '数据平台部', priority: '中', assignee: '李娜', status: '待处理', created: '2026-12-17 11:05:00' },
  { id: 'TK-20261216-0031', title: 'recommend 镜像高危漏洞修复支持', tenant: '电商业务部', priority: '高', assignee: '张伟', status: '处理中', created: '2026-12-16 15:42:00' },
  { id: 'TK-20261215-0024', title: '申请 GPU 节点池使用权限', tenant: 'AI 实验室', priority: '低', assignee: '李娜', status: '已解决', created: '2026-12-15 09:30:00' },
]

export const clusterStatusRows = [
  { name: 'API Server', state: '运行中', detail: '3 / 3 实例正常', ok: true },
  { name: 'etcd', state: '运行中', detail: '3 / 3 成员健康 · 延迟 2.1ms', ok: true },
  { name: 'Scheduler', state: '运行中', detail: '3 / 3 实例正常', ok: true },
  { name: 'Controller Manager', state: '运行中', detail: '3 / 3 实例正常', ok: true },
  { name: 'CoreDNS', state: '运行中', detail: '副本 2 / 2', ok: true },
  { name: 'CNI (Calico)', state: '运行中', detail: 'DaemonSet 24 / 24', ok: true },
  { name: 'CSI (Ceph)', state: '运行中', detail: 'DaemonSet 24 / 24', ok: true },
  { name: 'Ingress Controller', state: '需关注', detail: '1 个副本重启 2 次', ok: false },
]

export const sampleYaml = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: gateway-api
  namespace: gateway
spec:
  replicas: 6
  selector:
    matchLabels:
      app: gateway-api
  template:
    metadata:
      labels:
        app: gateway-api
    spec:
      containers:
        - name: gateway
          image: registry.local/gateway:v2.14.0
          ports:
            - containerPort: 8080
          resources:
            requests:
              cpu: 200m
              memory: 256Mi
            limits:
              cpu: 500m
              memory: 512Mi`
