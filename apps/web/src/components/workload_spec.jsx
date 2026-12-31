import { useEffect, useState } from 'react'
import { Collapse, Form, Input, InputNumber, Modal, Select, message } from 'antd'
import { request, updateResource } from '../api/client'
import { useAppStore } from '../store/useAppStore'

const WORKLOAD_GVR = {
  deployments: { group: 'apps', version: 'v1' },
  statefulsets: { group: 'apps', version: 'v1' },
  daemonsets: { group: 'apps', version: 'v1' },
  cronjobs: { group: 'batch', version: 'v1' },
}

export function workloadAdvancedDefaults(containerName = 'app') {
  return {
    containerName,
    imagePullPolicy: 'IfNotPresent',
    command: '',
    commandArrayText: '',
    argsText: '',
    cpuRequest: '',
    cpuLimit: '',
    memoryRequest: '',
    memoryLimit: '',
    envText: '',
    portsText: '',
    serviceAccountName: '',
    initContainersText: '',
    nodeSelectorText: '',
    livenessProbeText: '',
    readinessProbeText: '',
    startupProbeText: '',
    tolerationsText: '',
    affinityText: '',
    volumesText: '',
    volumeMountsText: '',
    imagePullSecretsText: '',
    podSecurityContextText: '',
    securityContextText: '',
    terminationGraceSec: null,
    deploymentStrategy: 'RollingUpdate',
    maxUnavailable: '25%',
    maxSurge: '25%',
    minReadySeconds: '',
    progressDeadlineSeconds: '',
    revisionHistoryLimit: '',
    podManagementPolicy: 'OrderedReady',
    updateStrategy: 'RollingUpdate',
    updatePartition: '',
    updateMaxUnavailable: '',
    updateMaxSurge: '',
    volumeClaimTemplatesText: '',
    completions: '',
    parallelism: '',
    backoffLimit: '',
    activeDeadlineSeconds: '',
    ttlSecondsAfterFinished: '',
    concurrencyPolicy: 'Allow',
    startingDeadlineSeconds: '',
    successfulJobsHistoryLimit: '',
    failedJobsHistoryLimit: '',
    timeZone: '',
    suspend: false,
  }
}

const parseJSON = (text, label) => {
  try {
    return JSON.parse(text)
  } catch (err) {
    throw new Error(`${label} 不是合法 JSON: ${err.message}`)
  }
}

const parsePortText = (raw) => {
  const ports = []
  for (const chunk of String(raw || '').split(/[,\n]/)) {
    const item = chunk.trim()
    if (!item) continue
    let name = ''
    let portAndProtocol = item
    const colon = item.indexOf(':')
    if (colon > 0 && !/^\d+$/.test(item.slice(0, colon))) {
      name = item.slice(0, colon).trim()
      portAndProtocol = item.slice(colon + 1).trim()
    }
    const [portRaw, protocolRaw = 'TCP'] = portAndProtocol.split('/')
    const port = Number(portRaw)
    const protocol = protocolRaw.trim().toUpperCase()
    if (!Number.isInteger(port) || port < 1 || port > 65535) {
      throw new Error(`容器端口格式无效: ${item}（示例 8080/TCP 或 http:8080/TCP）`)
    }
    if (!['TCP', 'UDP', 'SCTP'].includes(protocol)) {
      throw new Error(`不支持的容器端口协议: ${protocol}`)
    }
    ports.push({
      ...(name ? { name } : { name: `${protocol.toLowerCase()}-${port}` }),
      containerPort: port,
      protocol,
    })
  }
  return ports
}

const putJSON = (payload, key, raw, label, expectedArray = false) => {
  if (!String(raw ?? '').trim()) return
  const value = parseJSON(raw, label)
  if (value === null) {
    payload[key] = null
    return
  }
  if (expectedArray && !Array.isArray(value)) {
    throw new Error(`${label} 必须是 JSON 数组`)
  }
  if (!expectedArray && (typeof value !== 'object' || Array.isArray(value))) {
    throw new Error(`${label} 必须是 JSON 对象`)
  }
  payload[key] = value
}

/** 将结构化表单值转换为 workload typed API 的 PodTemplate 字段。 */
export function workloadAdvancedPayload(values = {}) {
  const payload = {}
  const text = (key) => String(values[key] ?? '').trim()
  if (text('containerName')) payload.containerName = text('containerName')
  if (text('imagePullPolicy')) payload.imagePullPolicy = text('imagePullPolicy')
  if (text('command') && text('commandArrayText')) {
    throw new Error('启动命令与 command 数组只能填写一个')
  }
  if (text('command')) payload.command = text('command')
  if (text('commandArrayText')) {
    const command = parseJSON(values.commandArrayText, 'command 数组')
    if (!Array.isArray(command) || command.some((item) => typeof item !== 'string')) {
      throw new Error('command 数组必须是 JSON 字符串数组')
    }
    payload.command = command
  }
  if (text('serviceAccountName')) payload.serviceAccountName = text('serviceAccountName')
  for (const key of ['cpuRequest', 'cpuLimit', 'memoryRequest', 'memoryLimit', 'priorityClassName']) {
    if (text(key)) payload[key] = text(key)
  }
  if (text('portsText')) payload.ports = parsePortText(values.portsText)
  if (values.terminationGraceSec !== undefined && values.terminationGraceSec !== null && values.terminationGraceSec !== '') {
    payload.terminationGraceSec = Number(values.terminationGraceSec)
  }

  putJSON(payload, 'args', values.argsText, 'args', true)
  putJSON(payload, 'env', values.envText, 'env', true)
  putJSON(payload, 'livenessProbe', values.livenessProbeText, 'livenessProbe')
  putJSON(payload, 'readinessProbe', values.readinessProbeText, 'readinessProbe')
  putJSON(payload, 'startupProbe', values.startupProbeText, 'startupProbe')
  putJSON(payload, 'nodeSelector', values.nodeSelectorText, 'nodeSelector')
  putJSON(payload, 'tolerations', values.tolerationsText, 'tolerations', true)
  putJSON(payload, 'affinity', values.affinityText, 'affinity')
  putJSON(payload, 'volumes', values.volumesText, 'volumes', true)
  putJSON(payload, 'volumeMounts', values.volumeMountsText, 'volumeMounts', true)
  putJSON(payload, 'imagePullSecrets', values.imagePullSecretsText, 'imagePullSecrets', true)
  putJSON(payload, 'initContainers', values.initContainersText, 'initContainers', true)
  putJSON(payload, 'podSecurityContext', values.podSecurityContextText, 'podSecurityContext')
  putJSON(payload, 'securityContext', values.securityContextText, 'securityContext')
  return payload
}

const prettyJSON = (value) => {
  if (value === undefined || value === null) return ''
  if (Array.isArray(value) && value.length === 0) return ''
  if (typeof value === 'object' && !Array.isArray(value) && Object.keys(value).length === 0) return ''
  return JSON.stringify(value, null, 2)
}

/** 从真实 K8s 对象提取 PodSpec 与首个容器，兼容 JobTemplate。 */
export function workloadPodTemplate(object, resource) {
  if (resource === 'cronjobs') {
    const pod = object?.spec?.jobTemplate?.spec?.template?.spec || {}
    return { pod, container: pod.containers?.[0] || {} }
  }
  const pod = object?.spec?.template?.spec || {}
  return { pod, container: pod.containers?.[0] || {} }
}

/** 把 K8s PodTemplate 映射回结构化编辑表单。 */
export function workloadAdvancedFormValues(object, resource) {
  const { pod, container } = workloadPodTemplate(object, resource)
  const resources = container.resources || {}
  const command = Array.isArray(container.command) ? container.command : []
  const shellCommand = command.length === 3 && command[0] === 'sh' && command[1] === '-c'
  const ports = (container.ports || [])
    .map((port) => `${port.name ? `${port.name}:` : ''}${port.containerPort || 0}/${port.protocol || 'TCP'}`)
    .join(', ')
  return {
    ...workloadAdvancedDefaults(container.name || 'app'),
    image: container.image || '',
    containerName: container.name || 'app',
    imagePullPolicy: container.imagePullPolicy || '',
    command: shellCommand ? command[2] : '',
    commandArrayText: command.length && !shellCommand ? JSON.stringify(command, null, 2) : '',
    argsText: prettyJSON(container.args),
    cpuRequest: resources.requests?.cpu || '',
    cpuLimit: resources.limits?.cpu || '',
    memoryRequest: resources.requests?.memory || '',
    memoryLimit: resources.limits?.memory || '',
    envText: prettyJSON(container.env),
    portsText: ports,
    serviceAccountName: pod.serviceAccountName || '',
    initContainersText: prettyJSON(pod.initContainers),
    nodeSelectorText: prettyJSON(pod.nodeSelector),
    livenessProbeText: prettyJSON(container.livenessProbe),
    readinessProbeText: prettyJSON(container.readinessProbe),
    startupProbeText: prettyJSON(container.startupProbe),
    tolerationsText: prettyJSON(pod.tolerations),
    affinityText: prettyJSON(pod.affinity),
    volumesText: prettyJSON(pod.volumes),
    volumeMountsText: prettyJSON(container.volumeMounts),
    imagePullSecretsText: prettyJSON(pod.imagePullSecrets),
    podSecurityContextText: prettyJSON(pod.securityContext),
    securityContextText: prettyJSON(container.securityContext),
    terminationGraceSec: pod.terminationGracePeriodSeconds ?? null,
    priorityClassName: pod.priorityClassName || '',
  }
}

/**
 * 编辑表单是从真实对象回填的，因此空值代表“清除该字段”，而不是“未修改”。
 * 这样用户可以删除已有 env/probe/command/资源限制，同时不会触碰未展示的字段。
 */
export function workloadAdvancedEditPayload(values = {}) {
  const payload = workloadAdvancedPayload(values)
  payload.image = String(values.image ?? '').trim()
  if (!payload.containerName) payload.containerName = 'app'
  if (!payload.imagePullPolicy) payload.imagePullPolicy = ''
  if (!String(values.command ?? '').trim() && !String(values.commandArrayText ?? '').trim()) {
    payload.command = null
  }
  payload.args = payload.args ?? []
  payload.env = payload.env ?? []
  payload.ports = payload.ports ?? []
  payload.livenessProbe = payload.livenessProbe ?? null
  payload.readinessProbe = payload.readinessProbe ?? null
  payload.startupProbe = payload.startupProbe ?? null
  payload.nodeSelector = payload.nodeSelector ?? null
  payload.tolerations = payload.tolerations ?? []
  payload.affinity = payload.affinity ?? null
  payload.volumes = payload.volumes ?? []
  payload.volumeMounts = payload.volumeMounts ?? []
  payload.imagePullSecrets = payload.imagePullSecrets ?? []
  payload.initContainers = payload.initContainers ?? []
  payload.podSecurityContext = payload.podSecurityContext ?? null
  payload.securityContext = payload.securityContext ?? null
  payload.serviceAccountName = String(values.serviceAccountName ?? '').trim()
  payload.priorityClassName = String(values.priorityClassName ?? '').trim()
  for (const key of ['cpuRequest', 'cpuLimit', 'memoryRequest', 'memoryLimit']) {
    payload[key] = String(values[key] ?? '').trim()
  }
  payload.terminationGraceSec = values.terminationGraceSec === undefined || values.terminationGraceSec === null
    ? null
    : Number(values.terminationGraceSec)
  return payload
}

const optionalText = (value) => String(value ?? '').trim()

const putOptionalInt = (payload, key, raw, { edit = false, positive = false } = {}) => {
  const text = optionalText(raw)
  if (!text) {
    if (edit) payload[key] = null
    return
  }
  const value = Number(text)
  if (!Number.isInteger(value)) throw new Error(`${key} 必须是整数`)
  if (positive && value <= 0) throw new Error(`${key} 必须大于 0`)
  if (!positive && value < 0) throw new Error(`${key} 不能为负数`)
  payload[key] = value
}

const putIntOrString = (payload, key, raw, edit) => {
  const text = optionalText(raw)
  if (!text) {
    if (edit) payload[key] = null
    return
  }
  payload[key] = text
}

/** 将控制器级结构化字段转换为 workload typed API 字段。 */
export function workloadControllerPayload(values = {}, kind, edit = false) {
  const payload = {}
  if (kind === 'deployments') {
    const strategy = optionalText(values.deploymentStrategy)
    if (strategy) payload.deploymentStrategy = strategy
    if (strategy !== 'Recreate') {
      putIntOrString(payload, 'maxUnavailable', values.maxUnavailable, edit)
      putIntOrString(payload, 'maxSurge', values.maxSurge, edit)
    }
    putOptionalInt(payload, 'minReadySeconds', values.minReadySeconds, { edit })
    putOptionalInt(payload, 'progressDeadlineSeconds', values.progressDeadlineSeconds, { edit, positive: true })
    putOptionalInt(payload, 'revisionHistoryLimit', values.revisionHistoryLimit, { edit })
  } else if (kind === 'statefulsets') {
    const policy = optionalText(values.podManagementPolicy)
    const strategy = optionalText(values.updateStrategy)
    if (policy) payload.podManagementPolicy = policy
    if (strategy) payload.updateStrategy = strategy
    if (strategy !== 'OnDelete') {
      putOptionalInt(payload, 'updatePartition', values.updatePartition, { edit })
      putIntOrString(payload, 'updateMaxUnavailable', values.updateMaxUnavailable, edit)
    }
    putOptionalInt(payload, 'revisionHistoryLimit', values.revisionHistoryLimit, { edit })
    if (optionalText(values.volumeClaimTemplatesText)) {
      const templates = parseJSON(values.volumeClaimTemplatesText, 'volumeClaimTemplates')
      if (!Array.isArray(templates)) throw new Error('volumeClaimTemplates 必须是 JSON 数组')
      payload.volumeClaimTemplates = templates
    }
  } else if (kind === 'daemonsets') {
    const strategy = optionalText(values.updateStrategy)
    if (strategy) payload.updateStrategy = strategy
    if (strategy !== 'OnDelete') {
      putIntOrString(payload, 'updateMaxUnavailable', values.updateMaxUnavailable, edit)
      putIntOrString(payload, 'updateMaxSurge', values.updateMaxSurge, edit)
    }
    putOptionalInt(payload, 'minReadySeconds', values.minReadySeconds, { edit })
    putOptionalInt(payload, 'revisionHistoryLimit', values.revisionHistoryLimit, { edit })
  } else if (kind === 'jobs' || kind === 'cronjobs') {
    putOptionalInt(payload, 'completions', values.completions, { edit })
    putOptionalInt(payload, 'parallelism', values.parallelism, { edit })
    putOptionalInt(payload, 'backoffLimit', values.backoffLimit, { edit })
    putOptionalInt(payload, 'activeDeadlineSeconds', values.activeDeadlineSeconds, { edit, positive: true })
    putOptionalInt(payload, 'ttlSecondsAfterFinished', values.ttlSecondsAfterFinished, { edit })
  }
  if (kind === 'cronjobs') {
    const concurrency = optionalText(values.concurrencyPolicy)
    if (concurrency) payload.concurrencyPolicy = concurrency
    putOptionalInt(payload, 'startingDeadlineSeconds', values.startingDeadlineSeconds, { edit })
    putOptionalInt(payload, 'successfulJobsHistoryLimit', values.successfulJobsHistoryLimit, { edit })
    putOptionalInt(payload, 'failedJobsHistoryLimit', values.failedJobsHistoryLimit, { edit })
    if (edit || optionalText(values.timeZone)) payload.timeZone = optionalText(values.timeZone)
    if (edit || values.suspend !== undefined) payload.suspend = Boolean(values.suspend)
  }
  return payload
}

/** 从真实 K8s 工作负载对象回填控制器级结构化字段。 */
export function workloadControllerFormValues(object, kind) {
  const spec = object?.spec || {}
  const jobSpec = kind === 'cronjobs' ? (spec.jobTemplate?.spec || {}) : spec
  const base = {}
  if (kind === 'deployments') {
    return {
      ...base,
      deploymentStrategy: spec.strategy?.type || 'RollingUpdate',
      maxUnavailable: spec.strategy?.rollingUpdate?.maxUnavailable ?? '25%',
      maxSurge: spec.strategy?.rollingUpdate?.maxSurge ?? '25%',
      minReadySeconds: spec.minReadySeconds ?? '',
      progressDeadlineSeconds: spec.progressDeadlineSeconds ?? '',
      revisionHistoryLimit: spec.revisionHistoryLimit ?? '',
    }
  }
  if (kind === 'statefulsets') {
    return {
      ...base,
      podManagementPolicy: spec.podManagementPolicy || 'OrderedReady',
      updateStrategy: spec.updateStrategy?.type || 'RollingUpdate',
      updatePartition: spec.updateStrategy?.rollingUpdate?.partition ?? '',
      updateMaxUnavailable: spec.updateStrategy?.rollingUpdate?.maxUnavailable ?? '',
      revisionHistoryLimit: spec.revisionHistoryLimit ?? '',
      volumeClaimTemplatesText: prettyJSON(spec.volumeClaimTemplates),
    }
  }
  if (kind === 'daemonsets') {
    return {
      ...base,
      updateStrategy: spec.updateStrategy?.type || 'RollingUpdate',
      updateMaxUnavailable: spec.updateStrategy?.rollingUpdate?.maxUnavailable ?? '',
      updateMaxSurge: spec.updateStrategy?.rollingUpdate?.maxSurge ?? '',
      minReadySeconds: spec.minReadySeconds ?? '',
      revisionHistoryLimit: spec.revisionHistoryLimit ?? '',
    }
  }
  if (kind === 'jobs' || kind === 'cronjobs') {
    return {
      ...base,
      completions: jobSpec.completions ?? '',
      parallelism: jobSpec.parallelism ?? '',
      backoffLimit: jobSpec.backoffLimit ?? '',
      activeDeadlineSeconds: jobSpec.activeDeadlineSeconds ?? '',
      ttlSecondsAfterFinished: jobSpec.ttlSecondsAfterFinished ?? '',
      ...(kind === 'cronjobs' ? {
        concurrencyPolicy: spec.concurrencyPolicy || 'Allow',
        startingDeadlineSeconds: spec.startingDeadlineSeconds ?? '',
        successfulJobsHistoryLimit: spec.successfulJobsHistoryLimit ?? '',
        failedJobsHistoryLimit: spec.failedJobsHistoryLimit ?? '',
        timeZone: spec.timeZone || '',
        suspend: Boolean(spec.suspend),
      } : {}),
    }
  }
  return base
}

const jsonHint = (example) => (
  <span className="muted" style={{ fontSize: 11.5 }}>
    JSON 示例：<code>{example}</code>。留空不修改；编辑时填 <code>null</code> 可清除探针/对象字段。
  </span>
)

export function WorkloadAdvancedFields({ containerName = 'app', omitCommand = false } = {}) {
  const items = [
    {
      key: 'container',
      label: '容器、端口与健康检查',
      children: (
        <>
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
            <Form.Item label="容器名称" name="containerName" initialValue={containerName}><Input placeholder="app" /></Form.Item>
            <Form.Item label="镜像拉取策略" name="imagePullPolicy" initialValue="IfNotPresent">
              <Select options={['IfNotPresent', 'Always', 'Never'].map((value) => ({ label: value, value }))} />
            </Form.Item>
          </div>
          {!omitCommand && (
            <>
              <Form.Item label="启动命令（shell，可选）" name="command" extra="按 sh -c 执行；留空使用镜像默认入口。">
                <Input className="mono" placeholder="例如 python app.py --port 8080" />
              </Form.Item>
              <Form.Item label="command 数组（JSON 字符串数组，可选）" name="commandArrayText" extra="与 shell 启动命令二选一，用于精确覆盖镜像 ENTRYPOINT。">
                <Input className="mono" placeholder='["/bin/app","serve"]' />
              </Form.Item>
              <Form.Item label="args（JSON 字符串数组，可选）" name="argsText"><Input className="mono" placeholder='["--port","8080"]' /></Form.Item>
            </>
          )}
          <Form.Item label="容器端口（逗号分隔）" name="portsText" extra="格式：8080/TCP 或 http:8080/TCP；多个端口用逗号分隔。">
            <Input className="mono" placeholder="http:8080/TCP, metrics:9090/TCP" />
          </Form.Item>
          <Form.Item label="环境变量（JSON 数组）" name="envText" extra={jsonHint('[{"name":"APP_ENV","value":"prod"}]')}>
            <Input.TextArea rows={3} className="mono" />
          </Form.Item>
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
            <Form.Item label="Liveness Probe（JSON 对象）" name="livenessProbeText" extra={jsonHint('{"httpGet":{"path":"/healthz","port":8080},"initialDelaySeconds":5}')}>
              <Input.TextArea rows={3} className="mono" />
            </Form.Item>
            <Form.Item label="Readiness Probe（JSON 对象）" name="readinessProbeText" extra={jsonHint('{"httpGet":{"path":"/ready","port":8080},"periodSeconds":10}')}>
              <Input.TextArea rows={3} className="mono" />
            </Form.Item>
          </div>
          <Form.Item label="Startup Probe（JSON 对象，可选）" name="startupProbeText"><Input.TextArea rows={2} className="mono" /></Form.Item>
        </>
      ),
    },
    {
      key: 'resources',
      label: '资源与安全上下文',
      children: (
        <>
          <div className="grid" style={{ gridTemplateColumns: 'repeat(4, minmax(0, 1fr))' }}>
            <Form.Item label="CPU 请求" name="cpuRequest"><Input placeholder="100m" /></Form.Item>
            <Form.Item label="CPU 限制" name="cpuLimit"><Input placeholder="500m" /></Form.Item>
            <Form.Item label="内存请求" name="memoryRequest"><Input placeholder="128Mi" /></Form.Item>
            <Form.Item label="内存限制" name="memoryLimit"><Input placeholder="512Mi" /></Form.Item>
          </div>
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
            <Form.Item label="Pod SecurityContext（JSON 对象）" name="podSecurityContextText" extra={jsonHint('{"runAsNonRoot":true,"fsGroup":1000}')}>
              <Input.TextArea rows={3} className="mono" />
            </Form.Item>
            <Form.Item label="Container SecurityContext（JSON 对象）" name="securityContextText" extra={jsonHint('{"readOnlyRootFilesystem":true,"allowPrivilegeEscalation":false}')}>
              <Input.TextArea rows={3} className="mono" />
            </Form.Item>
          </div>
          <Form.Item label="镜像拉取 Secret（JSON 数组）" name="imagePullSecretsText" extra={jsonHint('[{"name":"registry-auth"}]')}>
            <Input className="mono" />
          </Form.Item>
        </>
      ),
    },
    {
      key: 'scheduling',
      label: '调度、存储与优雅终止',
      children: (
        <>
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
            <Form.Item label="ServiceAccount" name="serviceAccountName"><Input placeholder="default" /></Form.Item>
            <Form.Item label="PriorityClass" name="priorityClassName"><Input placeholder="例如 high-priority" /></Form.Item>
          </div>
          <Form.Item label="InitContainers（JSON 数组，完整 Kubernetes Container 结构）" name="initContainersText" extra={jsonHint('[{"name":"init-data","image":"busybox:1.36","command":["sh","-c","echo init"]}]')}>
            <Input.TextArea rows={3} className="mono" />
          </Form.Item>
          <Form.Item label="NodeSelector（JSON 对象）" name="nodeSelectorText" extra={jsonHint('{"kubernetes.io/os":"linux"}')}>
            <Input className="mono" />
          </Form.Item>
          <Form.Item label="Tolerations（JSON 数组）" name="tolerationsText" extra={jsonHint('[{"key":"dedicated","operator":"Equal","value":"web","effect":"NoSchedule"}]')}>
            <Input.TextArea rows={2} className="mono" />
          </Form.Item>
          <Form.Item label="Affinity（JSON 对象）" name="affinityText" extra={jsonHint('{"nodeAffinity":{...}}')}>
            <Input.TextArea rows={2} className="mono" />
          </Form.Item>
          <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
            <Form.Item label="Volumes（JSON 数组）" name="volumesText" extra={jsonHint('[{"name":"tmp","emptyDir":{}}]')}>
              <Input.TextArea rows={3} className="mono" />
            </Form.Item>
            <Form.Item label="VolumeMounts（JSON 数组）" name="volumeMountsText" extra={jsonHint('[{"name":"tmp","mountPath":"/tmp"}]')}>
              <Input.TextArea rows={3} className="mono" />
            </Form.Item>
          </div>
          <Form.Item label="优雅终止秒数" name="terminationGraceSec"><InputNumber min={0} style={{ width: 180 }} /></Form.Item>
        </>
      ),
    },
  ]
  return <Collapse size="small" items={items} style={{ marginBottom: 12 }} />
}

export function WorkloadControllerFields({ kind } = {}) {
  if (kind === 'deployments') {
    return (
      <Collapse size="small" items={[{
        key: 'deployment-controller',
        label: 'Deployment 控制器策略',
        children: (
          <>
            <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
              <Form.Item label="更新策略" name="deploymentStrategy">
                <Select options={[{ label: 'RollingUpdate', value: 'RollingUpdate' }, { label: 'Recreate', value: 'Recreate' }]} />
              </Form.Item>
              <Form.Item label="最小就绪秒数" name="minReadySeconds"><InputNumber min={0} style={{ width: '100%' }} /></Form.Item>
              <Form.Item label="maxUnavailable（RollingUpdate）" name="maxUnavailable"><Input placeholder="25% 或 1" /></Form.Item>
              <Form.Item label="maxSurge（RollingUpdate）" name="maxSurge"><Input placeholder="25% 或 1" /></Form.Item>
              <Form.Item label="进度超时秒数" name="progressDeadlineSeconds"><InputNumber min={1} style={{ width: '100%' }} /></Form.Item>
              <Form.Item label="历史版本保留数" name="revisionHistoryLimit"><InputNumber min={0} style={{ width: '100%' }} /></Form.Item>
            </div>
            <div className="muted" style={{ fontSize: 12 }}>Recreate 会先停止全部旧 Pod 再创建新 Pod；RollingUpdate 才使用 maxUnavailable/maxSurge。</div>
          </>
        ),
      }]} style={{ marginBottom: 12 }} />
    )
  }
  if (kind === 'statefulsets') {
    return (
      <Collapse size="small" items={[{
        key: 'statefulset-controller',
        label: 'StatefulSet 控制器与 PVC 模板',
        children: (
          <>
            <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
              <Form.Item label="Pod 管理策略" name="podManagementPolicy">
                <Select options={[{ label: 'OrderedReady', value: 'OrderedReady' }, { label: 'Parallel', value: 'Parallel' }]} />
              </Form.Item>
              <Form.Item label="更新策略" name="updateStrategy">
                <Select options={[{ label: 'RollingUpdate', value: 'RollingUpdate' }, { label: 'OnDelete', value: 'OnDelete' }]} />
              </Form.Item>
              <Form.Item label="滚动更新 Partition" name="updatePartition"><InputNumber min={0} style={{ width: '100%' }} /></Form.Item>
              <Form.Item label="maxUnavailable（RollingUpdate）" name="updateMaxUnavailable"><Input placeholder="20% 或 1" /></Form.Item>
              <Form.Item label="历史版本保留数" name="revisionHistoryLimit"><InputNumber min={0} style={{ width: '100%' }} /></Form.Item>
            </div>
            <Form.Item label="PVC 模板（JSON 数组，可多个）" name="volumeClaimTemplatesText" extra={jsonHint('[{"metadata":{"name":"data"},"spec":{"accessModes":["ReadWriteOnce"],"resources":{"requests":{"storage":"10Gi"}}}}]')}>
              <Input.TextArea rows={6} className="mono" />
            </Form.Item>
            <div className="muted" style={{ fontSize: 12 }}>填写 volumeClaimTemplates 后不再使用上方简化的单卷“存储”字段。</div>
          </>
        ),
      }]} style={{ marginBottom: 12 }} />
    )
  }
  if (kind === 'daemonsets') {
    return (
      <Collapse size="small" items={[{
        key: 'daemonset-controller',
        label: 'DaemonSet 控制器策略',
        children: (
          <>
            <div className="grid two-col" style={{ gridTemplateColumns: '1fr 1fr' }}>
              <Form.Item label="更新策略" name="updateStrategy">
                <Select options={[{ label: 'RollingUpdate', value: 'RollingUpdate' }, { label: 'OnDelete', value: 'OnDelete' }]} />
              </Form.Item>
              <Form.Item label="maxUnavailable（RollingUpdate）" name="updateMaxUnavailable"><Input placeholder="10% 或 1" /></Form.Item>
              <Form.Item label="maxSurge（RollingUpdate）" name="updateMaxSurge"><Input placeholder="0 或 10%" /></Form.Item>
              <Form.Item label="最小就绪秒数" name="minReadySeconds"><InputNumber min={0} style={{ width: '100%' }} /></Form.Item>
              <Form.Item label="历史版本保留数" name="revisionHistoryLimit"><InputNumber min={0} style={{ width: '100%' }} /></Form.Item>
            </div>
            <div className="muted" style={{ fontSize: 12 }}>RollingUpdate 的 maxUnavailable 与 maxSurge 只能设置一个非零值，Kubernetes 会校验该组合。</div>
          </>
        ),
      }]} style={{ marginBottom: 12 }} />
    )
  }
  if (kind === 'jobs' || kind === 'cronjobs') {
    return (
      <Collapse size="small" items={[{
        key: 'job-controller',
        label: kind === 'cronjobs' ? 'Job 模板与 CronJob 控制器策略' : 'Job 控制器策略',
        children: (
          <>
            <div className="grid" style={{ gridTemplateColumns: 'repeat(3, minmax(0, 1fr))' }}>
              <Form.Item label="完成数 completions" name="completions"><InputNumber min={0} style={{ width: '100%' }} /></Form.Item>
              <Form.Item label="并行度 parallelism" name="parallelism"><InputNumber min={0} style={{ width: '100%' }} /></Form.Item>
              <Form.Item label="失败重试 backoffLimit" name="backoffLimit"><InputNumber min={0} style={{ width: '100%' }} /></Form.Item>
              <Form.Item label="最大运行秒数" name="activeDeadlineSeconds"><InputNumber min={1} style={{ width: '100%' }} /></Form.Item>
              <Form.Item label="完成后 TTL 秒数" name="ttlSecondsAfterFinished"><InputNumber min={0} style={{ width: '100%' }} /></Form.Item>
            </div>
            {kind === 'cronjobs' && (
              <>
                <div className="grid" style={{ gridTemplateColumns: 'repeat(3, minmax(0, 1fr))' }}>
                  <Form.Item label="并发策略" name="concurrencyPolicy">
                    <Select options={['Allow', 'Forbid', 'Replace'].map((value) => ({ value, label: value }))} />
                  </Form.Item>
                  <Form.Item label="启动超时秒数" name="startingDeadlineSeconds"><InputNumber min={0} style={{ width: '100%' }} /></Form.Item>
                  <Form.Item label="时区" name="timeZone"><Input placeholder="Asia/Shanghai" /></Form.Item>
                  <Form.Item label="成功任务历史数" name="successfulJobsHistoryLimit"><InputNumber min={0} style={{ width: '100%' }} /></Form.Item>
                  <Form.Item label="失败任务历史数" name="failedJobsHistoryLimit"><InputNumber min={0} style={{ width: '100%' }} /></Form.Item>
                  <Form.Item label="暂停调度" name="suspend"><Select options={[{ label: '运行', value: false }, { label: '暂停', value: true }]} /></Form.Item>
                </div>
              </>
            )}
          </>
        ),
      }]} style={{ marginBottom: 12 }} />
    )
  }
  return null
}

/** 工作负载高级配置编辑弹窗：读取集群真实 PodTemplate，保存回 typed API。 */
export function WorkloadConfigModal({ row, resource, onClose }) {
  const activeCluster = useAppStore((s) => s.clusterId)
  const [form] = Form.useForm()
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    if (!row) return undefined
    let alive = true
    const gvr = WORKLOAD_GVR[resource]
    if (!gvr) return undefined
    setLoading(true)
    form.resetFields()
    request(`/k8s/resources/${gvr.group}/${gvr.version}/${resource}/${encodeURIComponent(row.name)}`, {
      params: {
        cluster: row.cluster || activeCluster,
        namespace: row.namespace,
      },
    })
      .then((res) => {
        if (!alive) return
        form.setFieldsValue({
          ...workloadAdvancedFormValues(res.data || {}, resource),
          ...workloadControllerFormValues(res.data || {}, resource),
        })
      })
      .catch((err) => {
        if (!alive) return
        message.error(err.message || '读取真实工作负载配置失败')
        onClose?.()
      })
      .finally(() => {
        if (alive) setLoading(false)
      })
    return () => { alive = false }
  }, [row, resource, activeCluster, form])

  const submit = async () => {
    let values
    try { values = await form.validateFields() } catch { return }
    let payload
    try {
      payload = {
        ...workloadAdvancedEditPayload(values),
        ...workloadControllerPayload(values, resource, true),
      }
    } catch (err) {
      message.error(err.message || '高级配置格式无效')
      return
    }
    if (!payload.image) {
      message.error('镜像地址不能为空')
      return
    }
    setSaving(true)
    try {
      await updateResource('workload', resource, row, payload)
      message.success('工作负载 PodTemplate 已更新')
      onClose?.()
    } catch (err) {
      message.error(err.message || '更新工作负载配置失败')
    } finally {
      setSaving(false)
    }
  }

  return (
    <Modal
      title={`编辑配置 · ${row?.namespace || ''}/${row?.name || ''}`}
      open={Boolean(row)}
      onCancel={onClose}
      onOk={submit}
      confirmLoading={saving}
      okText="保存"
      cancelText="取消"
      width={820}
      destroyOnClose
    >
      <Form form={form} layout="vertical" style={{ marginTop: 12, maxHeight: 640, overflow: 'auto', paddingRight: 6 }} disabled={loading}>
        <Form.Item label="镜像" name="image" rules={[{ required: true, message: '请输入镜像' }]}>
          <Input className="mono" placeholder="registry.local/app:v1.0.0" />
        </Form.Item>
        <WorkloadAdvancedFields />
        <WorkloadControllerFields kind={resource} />
      </Form>
    </Modal>
  )
}
