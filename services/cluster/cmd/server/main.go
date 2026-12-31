package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/notifyclient"
	"kcloude/kcloude-common/response"
)

var importMu sync.Mutex

func targetName(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// 集群模块：集群、节点、运维任务。默认端口 9001。
var resources = []*crud.Resource{
	{
		Name:          "clusters",
		Table:         "cluster_clusters",
		NameField:     "name",
		Search:        []string{"name", "id", "provider", "region", "env"},
		Filter:        []string{"status", "env", "provider"},
		Sort:          []string{"name", "nodes", "readyNodes", "pods", "cpu", "mem", "disk", "updatedAt"},
		Numeric:       []string{"nodes", "readyNodes", "pods", "cpu", "mem", "disk"},
		Hidden:        []string{"kubeconfigEnc", "agentCredentialHash"},
		ClusterScoped: true,
		ClusterField:  "name",
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			return fmt.Errorf("集群只能通过 Agent 注册或导入 kubeconfig 接入")
		},
		BeforeWrite: func(body map[string]any) {
			// 凭据只能由导入流程写入加密后的 kubeconfig，通用编辑接口不得覆盖或注入。
			delete(body, "kubeconfigEnc")
			delete(body, "agentCredentialHash")
			delete(body, "clusterId")
			delete(body, "importMode")
			delete(body, "driver")
			delete(body, "agentStatus")
			delete(body, "agentLastHeartbeatAt")
		},
		ValidateUpdate: func(ctx context.Context, conn *sql.DB, id uint64, current, body map[string]any) error {
			return validateClusterPSATemplateReference(ctx, conn, body)
		},
		BeforeDeleteDB: func(ctx context.Context, conn *sql.DB, id uint64, current map[string]any) error {
			return cleanupClusterData(ctx, conn, current)
		},
		Actions: map[string]crud.ActionFunc{
			"selfcheck":          selfCheckClusterAction,
			"upgrade":            upgradeClusterAction,
			"upgradeKubernetes":  upgradeKubernetesAction,
			"upgradeAgent":       upgradeAgentAction,
			"sync":               syncClusterAction,
			"resetRegistration":  resetRegistrationAction,
			"generateKubeconfig": generateKubeconfigAction,
			"revokeKubeconfig":   revokeKubeconfigAction,
			"shellTicket":        shellTicketAction,
			"fleetWorkspace":     clusterFleetWorkspaceAction,
		},
	},
	{
		Name:          "nodes",
		Table:         "cluster_nodes",
		NameField:     "name",
		Search:        []string{"name", "ip", "cluster", "roles", "os"},
		Filter:        []string{"cluster", "status", "roles"},
		Sort:          []string{"name", "cluster", "status", "cpu", "mem", "pods", "podsMax"},
		Numeric:       []string{"cpu", "mem", "pods", "podsMax"},
		ClusterScoped: true,
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			return fmt.Errorf("节点信息由集群同步维护，请使用调度或驱逐操作")
		},
		BeforeDelete: func(ctx context.Context, current map[string]any) error {
			// 只删数据库记录会留下“节点已移除”的假象，下一次同步它又会回来。
			return fmt.Errorf("节点由集群维护，请先在集群中移除节点，平台会在下次同步时更新列表")
		},
		Actions: map[string]crud.ActionFunc{
			"cordon":   nodeCordonAction,
			"uncordon": nodeUncordonAction,
			"drain":    nodeDrainAction,
			"metadata": nodeMetadataAction,
		},
	},
	{
		Name:          "ops",
		Table:         "cluster_ops",
		NameField:     "id",
		Search:        []string{"id", "type", "target", "operator", "status"},
		Filter:        []string{"status", "type", "target"},
		Sort:          []string{"id", "startedAt", "target"},
		DefaultSort:   "id",
		DefaultOrder:  "descend",
		ClusterScoped: true,
		ClusterField:  "target",
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			// 运维记录是只追加的台账，唯一键是 (目标集群, 编号)，而登记表单不要求填写编号：
			// 编号缺失时每条记录的 name 列都是空串，同一集群的第二条记录就会撞唯一键。
			if crud.TextField(body, "id") == "" {
				body["id"] = crud.GenerateID("OPS")
			}
			if crud.TextField(body, "type") == "" {
				body["type"] = "其他"
			}
			if crud.TextField(body, "status") == "" {
				body["status"] = "成功"
			}
			if crud.TextField(body, "operator") == "" {
				body["operator"] = middleware.ActorFromContext(ctx)
			}
			if crud.TextField(body, "startedAt") == "" {
				body["startedAt"] = crud.Now()
			}
			return nil
		},
		Actions: map[string]crud.ActionFunc{
			// 该模块只登记运维操作记录，并不实际执行任务；“日志”返回记录摘要，而不是编造的执行日志。
			"logs": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				lines := []string{
					"以下为运维记录摘要（平台未执行该任务，无实时日志）",
					fmt.Sprintf("任务：%s（%s）", targetName(a.Current["id"]), targetName(a.Current["type"])),
					fmt.Sprintf("目标集群：%s", targetName(a.Current["target"])),
					fmt.Sprintf("变更：%s -> %s", targetName(a.Current["from"]), targetName(a.Current["to"])),
					fmt.Sprintf("操作人：%s，状态：%s，耗时：%s", targetName(a.Current["operator"]), targetName(a.Current["status"]), targetName(a.Current["duration"])),
					fmt.Sprintf("开始时间：%s", targetName(a.Current["startedAt"])),
				}
				if notes := targetName(a.Current["notes"]); notes != "" && notes != "<nil>" {
					lines = append(lines, "备注："+notes)
				}
				return map[string]any{"name": targetName(a.Current["id"]), "lines": lines}, nil
			},
			"rerun": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				return nil, fmt.Errorf("该记录仅用于登记运维操作，平台不支持重新执行；请在集群中执行后重新登记")
			},
		},
	},
	psaTemplateResource(),
}

type kubeNode struct {
	Metadata struct {
		Name              string            `json:"name"`
		Labels            map[string]string `json:"labels"`
		Annotations       map[string]string `json:"annotations"`
		CreationTimestamp string            `json:"creationTimestamp"`
	} `json:"metadata"`
	Spec struct {
		// unschedulable 位于 spec 而不是 status，对应 kubectl cordon。
		Unschedulable bool `json:"unschedulable"`
		Taints        []struct {
			Key    string `json:"key"`
			Value  string `json:"value"`
			Effect string `json:"effect"`
		} `json:"taints"`
	} `json:"spec"`
	Status struct {
		Capacity   map[string]string `json:"capacity"`
		Conditions []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
		} `json:"conditions"`
		Addresses []struct {
			Type    string `json:"type"`
			Address string `json:"address"`
		} `json:"addresses"`
		NodeInfo struct {
			OSImage        string `json:"osImage"`
			KubeletVersion string `json:"kubeletVersion"`
		} `json:"nodeInfo"`
		Allocatable map[string]string `json:"allocatable"`
	} `json:"status"`
}

type kubeResourceMeta struct {
	Name              string            `json:"name"`
	Namespace         string            `json:"namespace"`
	CreationTimestamp string            `json:"creationTimestamp"`
	Annotations       map[string]string `json:"annotations"`
	Labels            map[string]string `json:"labels"`
}

type kubeContainer struct {
	Name      string `json:"name"`
	Image     string `json:"image"`
	Resources struct {
		Requests map[string]string `json:"requests"`
		Limits   map[string]string `json:"limits"`
	} `json:"resources"`
}

type kubePod struct {
	Metadata kubeResourceMeta `json:"metadata"`
	Spec     struct {
		NodeName   string          `json:"nodeName"`
		Containers []kubeContainer `json:"containers"`
	} `json:"spec"`
	Status struct {
		Phase             string `json:"phase"`
		PodIP             string `json:"podIP"`
		ContainerStatuses []struct {
			Name         string `json:"name"`
			RestartCount int    `json:"restartCount"`
			State        struct {
				Waiting *struct {
					Reason string `json:"reason"`
				} `json:"waiting"`
				Terminated *struct {
					Reason string `json:"reason"`
				} `json:"terminated"`
			} `json:"state"`
		} `json:"containerStatuses"`
	} `json:"status"`
}

type kubeDeployment struct {
	Metadata kubeResourceMeta `json:"metadata"`
	Spec     struct {
		Replicas *int `json:"replicas"`
		Template struct {
			Spec struct {
				Containers []kubeContainer `json:"containers"`
			} `json:"spec"`
		} `json:"template"`
	} `json:"spec"`
	Status struct {
		Replicas          int `json:"replicas"`
		ReadyReplicas     int `json:"readyReplicas"`
		AvailableReplicas int `json:"availableReplicas"`
		UpdatedReplicas   int `json:"updatedReplicas"`
		Conditions        []struct {
			LastUpdateTime string `json:"lastUpdateTime"`
			Type           string `json:"type"`
		} `json:"conditions"`
	} `json:"status"`
}

type kubeStatefulSet struct {
	Metadata kubeResourceMeta `json:"metadata"`
	Spec     struct {
		Replicas *int `json:"replicas"`
		Template struct {
			Spec struct {
				Containers []kubeContainer `json:"containers"`
			} `json:"spec"`
		} `json:"template"`
		VolumeClaimTemplates []struct {
			Spec struct {
				Resources struct {
					Requests map[string]string `json:"requests"`
				} `json:"resources"`
			} `json:"spec"`
		} `json:"volumeClaimTemplates"`
	} `json:"spec"`
	Status struct {
		Replicas      int `json:"replicas"`
		ReadyReplicas int `json:"readyReplicas"`
	} `json:"status"`
}

type kubeDaemonSet struct {
	Metadata kubeResourceMeta `json:"metadata"`
	Spec     struct {
		Template struct {
			Spec struct {
				Containers []kubeContainer `json:"containers"`
			} `json:"spec"`
		} `json:"template"`
	} `json:"spec"`
	Status struct {
		DesiredNumberScheduled int `json:"desiredNumberScheduled"`
		NumberReady            int `json:"numberReady"`
		NumberAvailable        int `json:"numberAvailable"`
	} `json:"status"`
}

type kubeJob struct {
	Metadata kubeResourceMeta `json:"metadata"`
	Spec     struct {
		Completions *int `json:"completions"`
	} `json:"spec"`
	Status struct {
		Succeeded      int    `json:"succeeded"`
		Failed         int    `json:"failed"`
		Active         int    `json:"active"`
		StartTime      string `json:"startTime"`
		CompletionTime string `json:"completionTime"`
	} `json:"status"`
}

type kubeCronJob struct {
	Metadata kubeResourceMeta `json:"metadata"`
	Spec     struct {
		Schedule string `json:"schedule"`
		Suspend  bool   `json:"suspend"`
	} `json:"spec"`
	Status struct {
		LastScheduleTime string `json:"lastScheduleTime"`
	} `json:"status"`
}

type kubeService struct {
	Metadata kubeResourceMeta `json:"metadata"`
	Spec     struct {
		Type      string            `json:"type"`
		ClusterIP string            `json:"clusterIP"`
		Selector  map[string]string `json:"selector"`
		Ports     []struct {
			Name     string `json:"name"`
			Protocol string `json:"protocol"`
			Port     int    `json:"port"`
		} `json:"ports"`
	} `json:"spec"`
}

type kubeEndpoint struct {
	Metadata kubeResourceMeta `json:"metadata"`
	Subsets  []struct {
		Addresses         []struct{} `json:"addresses"`
		NotReadyAddresses []struct{} `json:"notReadyAddresses"`
	} `json:"subsets"`
}

type kubeIngress struct {
	Metadata kubeResourceMeta `json:"metadata"`
	Spec     struct {
		IngressClassName string `json:"ingressClassName"`
		TLS              []struct {
			Hosts      []string `json:"hosts"`
			SecretName string   `json:"secretName"`
		} `json:"tls"`
		Rules []struct {
			Host string `json:"host"`
			HTTP *struct {
				Paths []struct {
					Path    string `json:"path"`
					Backend struct {
						Service struct {
							Name string `json:"name"`
							Port struct {
								Name   string `json:"name"`
								Number int    `json:"number"`
							} `json:"port"`
						} `json:"service"`
					} `json:"backend"`
				} `json:"paths"`
			} `json:"http"`
		} `json:"rules"`
	} `json:"spec"`
	Status struct {
		LoadBalancer struct {
			Ingress []struct {
				IP       string `json:"ip"`
				Hostname string `json:"hostname"`
			} `json:"ingress"`
		} `json:"loadBalancer"`
	} `json:"status"`
}

type kubeNetworkPolicy struct {
	Metadata kubeResourceMeta `json:"metadata"`
	Spec     struct {
		PodSelector struct {
			MatchLabels map[string]string `json:"matchLabels"`
		} `json:"podSelector"`
		PolicyTypes []string `json:"policyTypes"`
		Ingress     []any    `json:"ingress"`
		Egress      []any    `json:"egress"`
	} `json:"spec"`
}

type kubeVolumeSnapshot struct {
	Metadata kubeResourceMeta `json:"metadata"`
	Spec     struct {
		VolumeSnapshotClassName string `json:"volumeSnapshotClassName"`
		Source                  struct {
			PersistentVolumeClaimName string `json:"persistentVolumeClaimName"`
		} `json:"source"`
	} `json:"spec"`
	Status struct {
		ReadyToUse   *bool  `json:"readyToUse"`
		RestoreSize  string `json:"restoreSize"`
		CreationTime string `json:"creationTime"`
	} `json:"status"`
}

type kubeConfigMap struct {
	Metadata   kubeResourceMeta  `json:"metadata"`
	Data       map[string]string `json:"data"`
	BinaryData map[string]string `json:"binaryData"`
	Immutable  *bool             `json:"immutable"`
}

type kubeSecret struct {
	Metadata  kubeResourceMeta  `json:"metadata"`
	Type      string            `json:"type"`
	Data      map[string]string `json:"data"`
	Immutable *bool             `json:"immutable"`
}

type kubePVC struct {
	Metadata kubeResourceMeta `json:"metadata"`
	Spec     struct {
		AccessModes      []string `json:"accessModes"`
		StorageClassName string   `json:"storageClassName"`
		VolumeName       string   `json:"volumeName"`
		Resources        struct {
			Requests map[string]string `json:"requests"`
		} `json:"resources"`
	} `json:"spec"`
	Status struct {
		Phase string `json:"phase"`
	} `json:"status"`
}

type kubeStorageClass struct {
	Metadata struct {
		Name              string            `json:"name"`
		Annotations       map[string]string `json:"annotations"`
		CreationTimestamp string            `json:"creationTimestamp"`
	} `json:"metadata"`
	Provisioner          string `json:"provisioner"`
	ReclaimPolicy        string `json:"reclaimPolicy"`
	VolumeBindingMode    string `json:"volumeBindingMode"`
	AllowVolumeExpansion bool   `json:"allowVolumeExpansion"`
}

type kubeHPA struct {
	Metadata kubeResourceMeta `json:"metadata"`
	Spec     struct {
		ScaleTargetRef struct {
			Kind string `json:"kind"`
			Name string `json:"name"`
		} `json:"scaleTargetRef"`
		MinReplicas *int             `json:"minReplicas"`
		MaxReplicas int              `json:"maxReplicas"`
		Metrics     []map[string]any `json:"metrics"`
		Behavior    map[string]any   `json:"behavior"`
	} `json:"spec"`
	Status struct {
		CurrentReplicas int              `json:"currentReplicas"`
		DesiredReplicas int              `json:"desiredReplicas"`
		LastScaleTime   string           `json:"lastScaleTime"`
		Conditions      []map[string]any `json:"conditions"`
	} `json:"status"`
}

func hpaMetricText(item map[string]any) string {
	metricType := strings.TrimSpace(fmt.Sprint(item["type"]))
	if metricType == "" || metricType == "<nil>" {
		return ""
	}
	if resource, ok := item["resource"].(map[string]any); ok {
		return hpaResourceMetricText(resource)
	}
	if container, ok := item["containerResource"].(map[string]any); ok {
		text := hpaResourceMetricText(container)
		if name := strings.TrimSpace(fmt.Sprint(container["container"])); name != "" && name != "<nil>" {
			return name + "/" + text
		}
		return text
	}
	if pods, ok := item["pods"].(map[string]any); ok {
		if metric, ok := pods["metric"].(map[string]any); ok {
			if name := strings.TrimSpace(fmt.Sprint(metric["name"])); name != "" && name != "<nil>" {
				return name
			}
		}
	}
	if object, ok := item["object"].(map[string]any); ok {
		if metric, ok := object["metric"].(map[string]any); ok {
			if name := strings.TrimSpace(fmt.Sprint(metric["name"])); name != "" && name != "<nil>" {
				return name
			}
		}
	}
	if external, ok := item["external"].(map[string]any); ok {
		if metric, ok := external["metric"].(map[string]any); ok {
			if name := strings.TrimSpace(fmt.Sprint(metric["name"])); name != "" && name != "<nil>" {
				return name
			}
		}
	}
	return metricType
}

func hpaResourceMetricText(resource map[string]any) string {
	name := strings.ToUpper(strings.TrimSpace(fmt.Sprint(resource["name"])))
	if name == "" || name == "<NIL>" {
		name = "RESOURCE"
	}
	target, _ := resource["target"].(map[string]any)
	if target == nil {
		return name
	}
	if value, ok := target["averageUtilization"]; ok && value != nil {
		return fmt.Sprintf("%s %v%%", name, value)
	}
	if value := strings.TrimSpace(fmt.Sprint(target["averageValue"])); value != "" && value != "<nil>" {
		return name + " " + value
	}
	if value := strings.TrimSpace(fmt.Sprint(target["value"])); value != "" && value != "<nil>" {
		return name + " " + value
	}
	return name
}

func formatKubeTime(raw string) string {
	if raw == "" {
		return "-"
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return raw
	}
	return t.Local().Format("2006-01-02 15:04:05")
}

func deploymentStatusFromKube(d kubeDeployment) string {
	desired := 1
	if d.Spec.Replicas != nil {
		desired = *d.Spec.Replicas
	}
	if desired == 0 {
		return "Running"
	}
	status := "Running"
	if d.Status.ReadyReplicas < desired || d.Status.UpdatedReplicas < desired {
		status = "Updating"
	}
	for _, cond := range d.Status.Conditions {
		if cond.Type == "Available" && d.Status.AvailableReplicas == 0 {
			status = "Degraded"
		}
	}
	return status
}

func averageNodeMetric(nodes []map[string]any, key string) float64 {
	if len(nodes) == 0 {
		return 0
	}
	total := 0.0
	for _, node := range nodes {
		switch v := node[key].(type) {
		case float64:
			total += v
		case int:
			total += float64(v)
		case int64:
			total += float64(v)
		}
	}
	return float64(int(total/float64(len(nodes))*10+0.5)) / 10
}

func kubeAge(raw string) string {
	if raw == "" {
		return "0 分钟"
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return "未知"
	}
	d := time.Since(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%d 天", int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf("%d 小时", int(d.Hours()))
	case d >= time.Minute:
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	default:
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	}
}

func parseCPU(v string) float64 {
	v = strings.TrimSpace(v)
	if strings.HasSuffix(v, "m") {
		n, _ := strconv.ParseFloat(strings.TrimSuffix(v, "m"), 64)
		return n
	}
	n, _ := strconv.ParseFloat(v, 64)
	return n * 1000
}

func formatCPU(m float64) string {
	if m <= 0 {
		return "0"
	}
	if m >= 1000 {
		return strconv.FormatFloat(m/1000, 'f', -1, 64)
	}
	return fmt.Sprintf("%dm", int(m))
}

func parseMem(v string) float64 {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	units := []struct {
		suffix string
		factor float64
	}{
		{"Ti", 1 << 40}, {"Gi", 1 << 30}, {"Mi", 1 << 20}, {"Ki", 1 << 10},
		{"T", 1e12}, {"G", 1e9}, {"M", 1e6}, {"K", 1e3},
	}
	for _, u := range units {
		if strings.HasSuffix(v, u.suffix) {
			n, _ := strconv.ParseFloat(strings.TrimSuffix(v, u.suffix), 64)
			return n * u.factor
		}
	}
	n, _ := strconv.ParseFloat(v, 64)
	return n
}

func formatMem(b float64) string {
	if b <= 0 {
		return "0"
	}
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.1f Gi", b/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.0f Mi", b/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.0f Ki", b/(1<<10))
	default:
		return fmt.Sprintf("%.0f B", b)
	}
}

func containerSize(containers []kubeContainer, key string, limits bool) string {
	var total float64
	for _, c := range containers {
		m := c.Resources.Requests
		if limits {
			m = c.Resources.Limits
		}
		if key == "cpu" {
			total += parseCPU(m["cpu"])
		} else {
			total += parseMem(m["memory"])
		}
	}
	if key == "cpu" {
		return formatCPU(total)
	}
	return formatMem(total)
}

func resourcePair(containers []kubeContainer, key string) string {
	return containerSize(containers, key, false) + " / " + containerSize(containers, key, true)
}

func firstImage(containers []kubeContainer) string {
	if len(containers) == 0 {
		return "-"
	}
	return containers[0].Image
}

func resourceKey(m map[string]any) string {
	name := targetName(m["name"])
	ns := targetName(m["namespace"])
	if ns == "" || ns == "<nil>" {
		return name
	}
	return ns + "/" + name
}

func syncProvenanceKey(table string) string {
	if table == "storage_snapshots" {
		// VolumeSnapshot uses source for the source PVC, so K8s sync ownership
		// must be tracked separately instead of overwriting it with "k8s".
		return "origin"
	}
	return "source"
}

func syncRowOwnedByK8s(data map[string]any) bool {
	return targetName(data["source"]) == "k8s" || targetName(data["origin"]) == "k8s"
}

// syncTable 将某集群的同步结果按 (namespace/name) 幂等写入表：
// 已有记录原地更新并保留平台扩展字段（如 metrics），K8s 已删除且来源为 k8s 的记录被清理。
func syncTable(ctx context.Context, conn sqlExecutor, table, cluster string, rows []map[string]any) error {

	type existingRow struct {
		id   uint64
		data map[string]any
	}
	existing := map[string]existingRow{}
	clusterColumnExpr := "JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster'))"
	if table == "cluster_nodes" {
		clusterColumnExpr = "JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster'))"
	}
	result, err := conn.QueryContext(ctx,
		fmt.Sprintf("SELECT id, data FROM `%s` WHERE %s = ?", table, clusterColumnExpr), cluster)
	if err != nil {
		return err
	}
	for result.Next() {
		var id uint64
		var raw []byte
		if err := result.Scan(&id, &raw); err != nil {
			continue
		}
		data := map[string]any{}
		if json.Unmarshal(raw, &data) != nil {
			continue
		}
		if targetName(data["cluster"]) == cluster {
			existing[resourceKey(data)] = existingRow{id: id, data: data}
		}
	}
	_ = result.Close()
	if err := result.Err(); err != nil {
		return err
	}

	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		row[syncProvenanceKey(table)] = "k8s"
		key := resourceKey(row)
		seen[key] = true
		if cur, ok := existing[key]; ok {
			merged := make(map[string]any, len(cur.data)+len(row))
			for k, v := range cur.data {
				merged[k] = v
			}
			delete(merged, "_id")
			for k, v := range row {
				merged[k] = v
			}
			raw, err := json.Marshal(merged)
			if err != nil {
				return err
			}
			if _, err := conn.ExecContext(ctx, fmt.Sprintf("UPDATE `%s` SET name = ?, data = ? WHERE id = ?", table), targetName(merged["name"]), raw, cur.id); err != nil {
				return err
			}
			continue
		}
		raw, err := json.Marshal(row)
		if err != nil {
			return err
		}
		name := targetName(row["name"])
		if name == "" {
			name = targetName(row["id"])
		}
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("INSERT INTO `%s` (name, data) VALUES (?, ?)", table), name, raw); err != nil {
			return err
		}
	}
	for key, cur := range existing {
		if seen[key] {
			continue
		}
		if syncRowOwnedByK8s(cur.data) {
			if _, err := conn.ExecContext(ctx, fmt.Sprintf("DELETE FROM `%s` WHERE id = ?", table), cur.id); err != nil {
				return err
			}
		}
	}
	return nil
}

type kubeResourceSpec struct {
	gvr           schema.GroupVersionResource
	clusterScoped bool
}

var kubeResourceSpecs = map[string]kubeResourceSpec{
	"deployments":              {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}},
	"statefulsets":             {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "statefulsets"}},
	"daemonsets":               {gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}},
	"pods":                     {gvr: schema.GroupVersionResource{Version: "v1", Resource: "pods"}},
	"services":                 {gvr: schema.GroupVersionResource{Version: "v1", Resource: "services"}},
	"endpoints":                {gvr: schema.GroupVersionResource{Version: "v1", Resource: "endpoints"}},
	"configmaps":               {gvr: schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}},
	"secrets":                  {gvr: schema.GroupVersionResource{Version: "v1", Resource: "secrets"}},
	"persistentvolumeclaims":   {gvr: schema.GroupVersionResource{Version: "v1", Resource: "persistentvolumeclaims"}},
	"nodes":                    {gvr: schema.GroupVersionResource{Version: "v1", Resource: "nodes"}, clusterScoped: true},
	"jobs":                     {gvr: schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"}},
	"cronjobs":                 {gvr: schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "cronjobs"}},
	"ingresses":                {gvr: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"}},
	"networkpolicies":          {gvr: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "networkpolicies"}},
	"storageclasses":           {gvr: schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "storageclasses"}, clusterScoped: true},
	"volumesnapshots":          {gvr: schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshots"}},
	"horizontalpodautoscalers": {gvr: schema.GroupVersionResource{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"}},
}

func getKubeItems(ctx context.Context, dyn dynamic.Interface, resource string, out any) error {
	spec, ok := kubeResourceSpecs[resource]
	if !ok {
		return fmt.Errorf("未知 Kubernetes 资源类型: %s", resource)
	}
	listCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var items []map[string]any
	if spec.clusterScoped {
		list, err := dyn.Resource(spec.gvr).List(listCtx, metav1.ListOptions{})
		if err != nil {
			return err
		}
		items = make([]map[string]any, 0, len(list.Items))
		for i := range list.Items {
			items = append(items, list.Items[i].Object)
		}
	} else {
		list, err := dyn.Resource(spec.gvr).Namespace(metav1.NamespaceAll).List(listCtx, metav1.ListOptions{})
		if err != nil {
			return err
		}
		items = make([]map[string]any, 0, len(list.Items))
		for i := range list.Items {
			items = append(items, list.Items[i].Object)
		}
	}
	raw, err := json.Marshal(map[string]any{"items": items})
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("解析 %s 失败: %w", resource, err)
	}
	return nil
}

func isResourceUnavailable(err error) bool {
	if err == nil {
		return true
	}
	return apierrors.IsNotFound(err) || apierrors.IsMethodNotSupported(err)
}

type sqlExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func syncKubeResources(ctx context.Context, conn sqlExecutor, dyn dynamic.Interface, cluster string) (map[string]int, map[string]int, error) {
	counts := map[string]int{}
	podCounts := map[string]int{}

	var deployments struct {
		Items []kubeDeployment `json:"items"`
	}
	if err := getKubeItems(ctx, dyn, "deployments", &deployments); err != nil {
		return counts, podCounts, err
	}
	deployRows := make([]map[string]any, 0, len(deployments.Items))
	for _, d := range deployments.Items {
		desired := 1
		if d.Spec.Replicas != nil {
			desired = *d.Spec.Replicas
		}
		status := deploymentStatusFromKube(d)
		updated := formatKubeTime(d.Metadata.CreationTimestamp)
		for _, cond := range d.Status.Conditions {
			if cond.Type == "Available" && cond.LastUpdateTime != "" {
				updated = formatKubeTime(cond.LastUpdateTime)
				break
			}
		}
		containers := d.Spec.Template.Spec.Containers
		deployRows = append(deployRows, map[string]any{
			"name": d.Metadata.Name, "namespace": d.Metadata.Namespace, "cluster": cluster,
			"status": status, "replicas": fmt.Sprintf("%d/%d", d.Status.ReadyReplicas, desired),
			"image": firstImage(containers), "cpu": resourcePair(containers, "cpu"),
			"mem": resourcePair(containers, "memory"), "updated": updated,
		})
	}
	if err := syncTable(ctx, conn, "workload_deployments", cluster, deployRows); err != nil {
		return counts, podCounts, err
	}
	counts["deployments"] = len(deployRows)

	var pods struct {
		Items []kubePod `json:"items"`
	}
	if err := getKubeItems(ctx, dyn, "pods", &pods); err != nil {
		return counts, podCounts, err
	}
	podRows := make([]map[string]any, 0, len(pods.Items))
	for _, p := range pods.Items {
		if p.Spec.NodeName != "" {
			podCounts[p.Spec.NodeName]++
		}
		status := p.Status.Phase
		for _, cs := range p.Status.ContainerStatuses {
			if cs.State.Waiting != nil && cs.State.Waiting.Reason != "" {
				status = cs.State.Waiting.Reason
			}
		}
		restarts := 0
		for _, cs := range p.Status.ContainerStatuses {
			restarts += cs.RestartCount
		}
		containers := p.Spec.Containers
		podRows = append(podRows, map[string]any{
			"name": p.Metadata.Name, "namespace": p.Metadata.Namespace, "cluster": cluster,
			"node": p.Spec.NodeName, "status": status, "restarts": restarts,
			"ip": p.Status.PodIP, "cpu": containerSize(containers, "cpu", false),
			"mem": containerSize(containers, "memory", false), "age": kubeAge(p.Metadata.CreationTimestamp),
			"image": firstImage(containers),
		})
	}
	if err := syncTable(ctx, conn, "workload_pods", cluster, podRows); err != nil {
		return counts, podCounts, err
	}
	counts["pods"] = len(podRows)

	var statefulsets struct {
		Items []kubeStatefulSet `json:"items"`
	}
	if err := getKubeItems(ctx, dyn, "statefulsets", &statefulsets); err != nil {
		return counts, podCounts, err
	}
	stsRows := make([]map[string]any, 0, len(statefulsets.Items))
	for _, s := range statefulsets.Items {
		desired := 1
		if s.Spec.Replicas != nil {
			desired = *s.Spec.Replicas
		}
		status := "Running"
		if s.Status.ReadyReplicas < desired {
			status = "Updating"
		}
		storage := "-"
		if len(s.Spec.VolumeClaimTemplates) > 0 {
			capacity := s.Spec.VolumeClaimTemplates[0].Spec.Resources.Requests["storage"]
			storage = fmt.Sprintf("%s × %d", capacity, desired)
		}
		containers := s.Spec.Template.Spec.Containers
		stsRows = append(stsRows, map[string]any{
			"name": s.Metadata.Name, "namespace": s.Metadata.Namespace, "cluster": cluster,
			"status": status, "replicas": fmt.Sprintf("%d/%d", s.Status.ReadyReplicas, desired),
			"storage": storage, "image": firstImage(containers), "updated": formatKubeTime(s.Metadata.CreationTimestamp),
		})
	}
	if err := syncTable(ctx, conn, "workload_statefulsets", cluster, stsRows); err != nil {
		return counts, podCounts, err
	}
	counts["statefulsets"] = len(stsRows)

	var daemonsets struct {
		Items []kubeDaemonSet `json:"items"`
	}
	if err := getKubeItems(ctx, dyn, "daemonsets", &daemonsets); err != nil {
		return counts, podCounts, err
	}
	dsRows := make([]map[string]any, 0, len(daemonsets.Items))
	for _, d := range daemonsets.Items {
		status := "Running"
		if d.Status.NumberReady < d.Status.DesiredNumberScheduled {
			status = "Updating"
		}
		dsRows = append(dsRows, map[string]any{
			"name": d.Metadata.Name, "namespace": d.Metadata.Namespace, "cluster": cluster,
			"status": status, "desired": d.Status.DesiredNumberScheduled, "ready": d.Status.NumberReady,
			"image": firstImage(d.Spec.Template.Spec.Containers),
		})
	}
	if err := syncTable(ctx, conn, "workload_daemonsets", cluster, dsRows); err != nil {
		return counts, podCounts, err
	}
	counts["daemonsets"] = len(dsRows)

	var jobs struct {
		Items []kubeJob `json:"items"`
	}
	if err := getKubeItems(ctx, dyn, "jobs", &jobs); err != nil {
		return counts, podCounts, err
	}
	jobRows := make([]map[string]any, 0, len(jobs.Items))
	for _, j := range jobs.Items {
		status := "Running"
		if j.Status.Succeeded > 0 {
			status = "Success"
		} else if j.Status.Failed > 0 {
			status = "Failed"
		}
		completions := 1
		if j.Spec.Completions != nil {
			completions = *j.Spec.Completions
		}
		duration := "进行中"
		if j.Status.StartTime != "" && j.Status.CompletionTime != "" {
			if st, e1 := time.Parse(time.RFC3339, j.Status.StartTime); e1 == nil {
				if ct, e2 := time.Parse(time.RFC3339, j.Status.CompletionTime); e2 == nil {
					duration = ct.Sub(st).Round(time.Second).String()
				}
			}
		}
		jobRows = append(jobRows, map[string]any{
			"name": j.Metadata.Name, "namespace": j.Metadata.Namespace, "cluster": cluster,
			"status": status, "completions": fmt.Sprintf("%d/%d", j.Status.Succeeded, completions),
			"duration": duration, "startedAt": formatKubeTime(j.Status.StartTime),
		})
	}
	if err := syncTable(ctx, conn, "workload_jobs", cluster, jobRows); err != nil {
		return counts, podCounts, err
	}
	counts["jobs"] = len(jobRows)

	var cronjobs struct {
		Items []kubeCronJob `json:"items"`
	}
	if err := getKubeItems(ctx, dyn, "cronjobs", &cronjobs); err != nil {
		return counts, podCounts, err
	}
	cronRows := make([]map[string]any, 0, len(cronjobs.Items))
	for _, c := range cronjobs.Items {
		status := "Active"
		if c.Spec.Suspend {
			status = "Suspended"
		}
		cronRows = append(cronRows, map[string]any{
			"name": c.Metadata.Name, "namespace": c.Metadata.Namespace, "cluster": cluster,
			"status": status, "schedule": c.Spec.Schedule,
			"lastRun": formatKubeTime(c.Status.LastScheduleTime), "suspend": c.Spec.Suspend,
		})
	}
	if err := syncTable(ctx, conn, "workload_cronjobs", cluster, cronRows); err != nil {
		return counts, podCounts, err
	}
	counts["cronjobs"] = len(cronRows)

	var endpoints struct {
		Items []kubeEndpoint `json:"items"`
	}
	if err := getKubeItems(ctx, dyn, "endpoints", &endpoints); err != nil {
		return counts, podCounts, err
	}
	endpointMap := map[string]string{}
	for _, ep := range endpoints.Items {
		ready, total := 0, 0
		for _, subset := range ep.Subsets {
			ready += len(subset.Addresses)
			total += len(subset.Addresses) + len(subset.NotReadyAddresses)
		}
		endpointMap[ep.Metadata.Namespace+"/"+ep.Metadata.Name] = fmt.Sprintf("%d/%d", ready, total)
	}
	var services struct {
		Items []kubeService `json:"items"`
	}
	if err := getKubeItems(ctx, dyn, "services", &services); err != nil {
		return counts, podCounts, err
	}
	svcRows := make([]map[string]any, 0, len(services.Items))
	for _, s := range services.Items {
		ports := make([]string, 0, len(s.Spec.Ports))
		for _, p := range s.Spec.Ports {
			proto := p.Protocol
			if proto == "" {
				proto = "TCP"
			}
			ports = append(ports, fmt.Sprintf("%d/%s", p.Port, proto))
		}
		selector := make([]string, 0, len(s.Spec.Selector))
		for k, v := range s.Spec.Selector {
			selector = append(selector, k+"="+v)
		}
		sort.Strings(selector)
		endpointsText := endpointMap[s.Metadata.Namespace+"/"+s.Metadata.Name]
		if endpointsText == "" {
			endpointsText = "0/0"
		}
		svcRows = append(svcRows, map[string]any{
			"name": s.Metadata.Name, "namespace": s.Metadata.Namespace, "cluster": cluster,
			"type": s.Spec.Type, "clusterIP": s.Spec.ClusterIP,
			"ports": strings.Join(ports, ", "), "selector": strings.Join(selector, ", "),
			"endpoints": endpointsText,
		})
	}
	if err := syncTable(ctx, conn, "network_services", cluster, svcRows); err != nil {
		return counts, podCounts, err
	}
	counts["services"] = len(svcRows)

	var ingresses struct {
		Items []kubeIngress `json:"items"`
	}
	if err := getKubeItems(ctx, dyn, "ingresses", &ingresses); err != nil {
		return counts, podCounts, err
	}
	ingRows := make([]map[string]any, 0, len(ingresses.Items))
	for _, ing := range ingresses.Items {
		hosts := make([]string, 0)
		backends := make([]string, 0)
		for _, rule := range ing.Spec.Rules {
			if rule.Host != "" {
				hosts = append(hosts, rule.Host)
			}
			if rule.HTTP == nil {
				continue
			}
			for _, p := range rule.HTTP.Paths {
				port := p.Backend.Service.Port.Name
				if port == "" && p.Backend.Service.Port.Number > 0 {
					port = strconv.Itoa(p.Backend.Service.Port.Number)
				}
				if p.Backend.Service.Name != "" {
					backends = append(backends, p.Backend.Service.Name+":"+port)
				}
			}
		}
		for _, t := range ing.Spec.TLS {
			hosts = append(hosts, t.Hosts...)
		}
		tls := "未启用"
		if len(ing.Spec.TLS) > 0 {
			tls = "启用"
			if ing.Spec.TLS[0].SecretName != "" {
				tls = "启用（" + ing.Spec.TLS[0].SecretName + "）"
			}
		}
		addresses := make([]string, 0)
		for _, lb := range ing.Status.LoadBalancer.Ingress {
			if lb.IP != "" {
				addresses = append(addresses, lb.IP)
			} else if lb.Hostname != "" {
				addresses = append(addresses, lb.Hostname)
			}
		}
		addrText := "-"
		if len(addresses) > 0 {
			addrText = strings.Join(addresses, ", ")
		}
		backendText := "-"
		if len(backends) > 0 {
			backendText = strings.Join(backends, ", ")
		}
		ingRows = append(ingRows, map[string]any{
			"name": ing.Metadata.Name, "namespace": ing.Metadata.Namespace, "cluster": cluster,
			"hosts": strings.Join(hosts, ", "), "class": ing.Spec.IngressClassName,
			"tls": tls, "backend": backendText, "addresses": addrText,
			"age": kubeAge(ing.Metadata.CreationTimestamp),
		})
	}
	if err := syncTable(ctx, conn, "network_ingresses", cluster, ingRows); err != nil {
		return counts, podCounts, err
	}
	counts["ingresses"] = len(ingRows)

	var policies struct {
		Items []kubeNetworkPolicy `json:"items"`
	}
	if err := getKubeItems(ctx, dyn, "networkpolicies", &policies); err != nil {
		logger.Printf("[cluster] 获取 NetworkPolicy 失败: %v", err)
		if !isResourceUnavailable(err) {
			return counts, podCounts, fmt.Errorf("获取 NetworkPolicy 失败: %w", err)
		}
	} else {
		policyRows := make([]map[string]any, 0, len(policies.Items))
		for _, p := range policies.Items {
			selector := "全部 Pod"
			if len(p.Spec.PodSelector.MatchLabels) > 0 {
				parts := make([]string, 0, len(p.Spec.PodSelector.MatchLabels))
				for k, v := range p.Spec.PodSelector.MatchLabels {
					parts = append(parts, k+"="+v)
				}
				sort.Strings(parts)
				selector = strings.Join(parts, ", ")
			}
			policyTypes := append([]string{}, p.Spec.PolicyTypes...)
			if len(policyTypes) == 0 {
				if len(p.Spec.Ingress) > 0 {
					policyTypes = append(policyTypes, "Ingress")
				}
				if len(p.Spec.Egress) > 0 {
					policyTypes = append(policyTypes, "Egress")
				}
			}
			typeText := strings.Join(policyTypes, ", ")
			if typeText == "" {
				typeText = "-"
			}
			rules := len(p.Spec.Ingress) + len(p.Spec.Egress)
			policyRows = append(policyRows, map[string]any{
				"name": p.Metadata.Name, "namespace": p.Metadata.Namespace, "cluster": cluster,
				"podSelector": selector, "policyTypes": typeText,
				"rules": fmt.Sprintf("%d 条规则", rules), "age": kubeAge(p.Metadata.CreationTimestamp),
			})
		}
		if err := syncTable(ctx, conn, "network_policies", cluster, policyRows); err != nil {
			return counts, podCounts, err
		}
		counts["networkpolicies"] = len(policyRows)
	}

	var snapshots struct {
		Items []kubeVolumeSnapshot `json:"items"`
	}
	if err := getKubeItems(ctx, dyn, "volumesnapshots", &snapshots); err != nil {
		logger.Printf("[cluster] 获取 VolumeSnapshot 失败（可能未安装 snapshot CRD），已跳过: %v", err)
		if !isResourceUnavailable(err) {
			return counts, podCounts, fmt.Errorf("获取 VolumeSnapshot 失败: %w", err)
		}
		if err := syncTable(ctx, conn, "storage_snapshots", cluster, nil); err != nil {
			return counts, podCounts, err
		}
	} else {
		snapRows := make([]map[string]any, 0, len(snapshots.Items))
		for _, snap := range snapshots.Items {
			source := snap.Spec.Source.PersistentVolumeClaimName
			if source == "" {
				source = "-"
			}
			size := snap.Status.RestoreSize
			if size == "" {
				size = "-"
			}
			status := "Pending"
			if snap.Status.ReadyToUse != nil && *snap.Status.ReadyToUse {
				status = "Ready"
			}
			created := snap.Status.CreationTime
			if created == "" {
				created = snap.Metadata.CreationTimestamp
			}
			snapRows = append(snapRows, map[string]any{
				"name": snap.Metadata.Name, "namespace": snap.Metadata.Namespace, "cluster": cluster,
				"source": source, "snapshotClass": snap.Spec.VolumeSnapshotClassName,
				"size": size, "status": status,
				"created": formatKubeTime(created), "expires": "-",
			})
		}
		if err := syncTable(ctx, conn, "storage_snapshots", cluster, snapRows); err != nil {
			return counts, podCounts, err
		}
		counts["snapshots"] = len(snapRows)
	}

	var configmaps struct {
		Items []kubeConfigMap `json:"items"`
	}
	if err := getKubeItems(ctx, dyn, "configmaps", &configmaps); err != nil {
		return counts, podCounts, err
	}
	cmRows := make([]map[string]any, 0, len(configmaps.Items))
	for _, cm := range configmaps.Items {
		cmRows = append(cmRows, map[string]any{
			"name": cm.Metadata.Name, "namespace": cm.Metadata.Namespace, "cluster": cluster,
			"keys": len(cm.Data) + len(cm.BinaryData), "binaryKeyCount": len(cm.BinaryData),
			"immutable": cm.Immutable != nil && *cm.Immutable, "usedBy": "-",
			"updated": formatKubeTime(cm.Metadata.CreationTimestamp),
		})
	}
	if err := syncTable(ctx, conn, "config_configmaps", cluster, cmRows); err != nil {
		return counts, podCounts, err
	}
	counts["configmaps"] = len(cmRows)

	var secrets struct {
		Items []kubeSecret `json:"items"`
	}
	if err := getKubeItems(ctx, dyn, "secrets", &secrets); err != nil {
		return counts, podCounts, err
	}
	secretRows := make([]map[string]any, 0, len(secrets.Items))
	for _, sec := range secrets.Items {
		secretRows = append(secretRows, map[string]any{
			"name": sec.Metadata.Name, "namespace": sec.Metadata.Namespace, "cluster": cluster,
			"type": sec.Type, "keys": len(sec.Data), "expires": "-",
			"immutable": sec.Immutable != nil && *sec.Immutable,
			"updated":   formatKubeTime(sec.Metadata.CreationTimestamp),
		})
	}
	if err := syncTable(ctx, conn, "config_secrets", cluster, secretRows); err != nil {
		return counts, podCounts, err
	}
	counts["secrets"] = len(secretRows)

	// 从 Helm v3 存储 Secret（type=helm.sh/release.v1）中提取每个发布的最新版本信息。
	helmByKey := map[string]*k8s.HelmRelease{}
	helmRepoByKey := map[string]string{}
	for _, sec := range secrets.Items {
		if sec.Type != "helm.sh/release.v1" {
			continue
		}
		encoded := sec.Data["release"]
		if strings.TrimSpace(encoded) == "" {
			continue
		}
		outer, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			logger.Printf("[cluster] 解码 Helm Secret %s/%s 失败: %v", sec.Metadata.Namespace, sec.Metadata.Name, err)
			continue
		}
		release, err := k8s.DecodeHelmRelease(outer)
		if err != nil {
			logger.Printf("[cluster] 解析 Helm Release %s/%s 失败: %v", sec.Metadata.Namespace, sec.Metadata.Name, err)
			continue
		}
		ns := release.Namespace
		if ns == "" {
			ns = sec.Metadata.Namespace
		}
		key := ns + "/" + release.Name
		if cur := helmByKey[key]; cur == nil || release.Version > cur.Version {
			helmByKey[key] = release
			helmRepoByKey[key] = strings.TrimSpace(sec.Metadata.Labels["catalog.cattle.io/cluster-repo-name"])
		}
	}
	helmRows := make([]map[string]any, 0, len(helmByKey))
	for key, release := range helmByKey {
		ns := release.Namespace
		if ns == "" {
			ns = "default"
		}
		updated := release.Info.LastDeployed
		if updated == "" {
			updated = release.Info.FirstDeployed
		}
		if t, err := time.Parse(time.RFC3339, updated); err == nil {
			updated = t.Local().Format("2006-01-02 15:04:05")
		}
		repo := helmRepoByKey[key]
		if repo == "" {
			repo = "-"
		}
		helmRows = append(helmRows, map[string]any{
			"name":       release.Name,
			"namespace":  ns,
			"cluster":    cluster,
			"chart":      release.Chart.Metadata.Name,
			"repo":       repo,
			"version":    release.Chart.Metadata.Version,
			"appVersion": release.Chart.Metadata.AppVersion,
			"status":     strings.ToLower(release.Info.Status),
			"updated":    updated,
		})
	}
	if err := syncTable(ctx, conn, "workload_helm_apps", cluster, helmRows); err != nil {
		return counts, podCounts, err
	}
	counts["helmapps"] = len(helmRows)

	var pvcs struct {
		Items []kubePVC `json:"items"`
	}
	if err := getKubeItems(ctx, dyn, "persistentvolumeclaims", &pvcs); err != nil {
		return counts, podCounts, err
	}
	pvcRows := make([]map[string]any, 0, len(pvcs.Items))
	for _, pvc := range pvcs.Items {
		claim := pvc.Spec.VolumeName
		if claim == "" {
			claim = "-"
		}
		pvcRows = append(pvcRows, map[string]any{
			"name": pvc.Metadata.Name, "namespace": pvc.Metadata.Namespace, "cluster": cluster,
			"status": pvc.Status.Phase, "capacity": pvc.Spec.Resources.Requests["storage"],
			"accessMode":   strings.Join(pvc.Spec.AccessModes, ", "),
			"storageClass": pvc.Spec.StorageClassName, "claim": claim,
			"created": formatKubeTime(pvc.Metadata.CreationTimestamp),
		})
	}
	if err := syncTable(ctx, conn, "storage_volumes", cluster, pvcRows); err != nil {
		return counts, podCounts, err
	}
	counts["pvc"] = len(pvcRows)

	pvcByClass := map[string]int{}
	for _, pvc := range pvcs.Items {
		if pvc.Spec.StorageClassName != "" {
			pvcByClass[pvc.Spec.StorageClassName]++
		}
	}
	var storageClasses struct {
		Items []kubeStorageClass `json:"items"`
	}
	if err := getKubeItems(ctx, dyn, "storageclasses", &storageClasses); err != nil {
		return counts, podCounts, err
	}
	scRows := make([]map[string]any, 0, len(storageClasses.Items))
	for _, sc := range storageClasses.Items {
		isDefault := sc.Metadata.Annotations["storageclass.kubernetes.io/is-default-class"] == "true" ||
			sc.Metadata.Annotations["storageclass.beta.kubernetes.io/is-default-class"] == "true"
		reclaim := sc.ReclaimPolicy
		if reclaim == "" {
			reclaim = "Delete"
		}
		mode := sc.VolumeBindingMode
		if mode == "" {
			mode = "Immediate"
		}
		scRows = append(scRows, map[string]any{
			"name": sc.Metadata.Name, "cluster": cluster, "provisioner": sc.Provisioner,
			"reclaimPolicy": reclaim, "bindingMode": mode,
			"allowExpansion": sc.AllowVolumeExpansion, "isDefault": isDefault,
			"volumes": pvcByClass[sc.Metadata.Name],
		})
	}
	if err := syncTable(ctx, conn, "storage_classes", cluster, scRows); err != nil {
		return counts, podCounts, err
	}
	counts["storageclasses"] = len(scRows)

	var hpas struct {
		Items []kubeHPA `json:"items"`
	}
	if err := getKubeItems(ctx, dyn, "horizontalpodautoscalers", &hpas); err != nil {
		return counts, podCounts, err
	}
	hpaRows := make([]map[string]any, 0, len(hpas.Items))
	for _, hpa := range hpas.Items {
		minReplicas := 1
		if hpa.Spec.MinReplicas != nil {
			minReplicas = *hpa.Spec.MinReplicas
		}
		metricParts := make([]string, 0, len(hpa.Spec.Metrics))
		for _, item := range hpa.Spec.Metrics {
			if text := hpaMetricText(item); text != "" {
				metricParts = append(metricParts, text)
			}
		}
		metric := strings.Join(metricParts, ", ")
		if metric == "" {
			metric = "-"
		}
		status := "Stable"
		if hpa.Status.DesiredReplicas > hpa.Status.CurrentReplicas {
			status = "Scaling"
		}
		targetKind := hpa.Spec.ScaleTargetRef.Kind
		if targetKind == "" {
			targetKind = "Deployment"
		}
		metrics := hpa.Spec.Metrics
		if metrics == nil {
			metrics = []map[string]any{}
		}
		var behavior any
		if len(hpa.Spec.Behavior) > 0 {
			behavior = hpa.Spec.Behavior
		}
		hpaRows = append(hpaRows, map[string]any{
			"name": hpa.Metadata.Name, "namespace": hpa.Metadata.Namespace, "cluster": cluster,
			"target": targetKind + "/" + hpa.Spec.ScaleTargetRef.Name,
			"min":    minReplicas, "max": hpa.Spec.MaxReplicas,
			"current": hpa.Status.CurrentReplicas, "metric": metric, "status": status,
			"metrics": metrics, "behavior": behavior,
		})
	}
	if err := syncTable(ctx, conn, "config_hpas", cluster, hpaRows); err != nil {
		return counts, podCounts, err
	}
	counts["hpas"] = len(hpaRows)

	return counts, podCounts, nil
}

// loadKubeconfigContent 读取请求体中的 kubeconfig 内容。
// 回退到服务所在机器的本地 kubeconfig 会把“服务器本机的凭据”静默接入平台，仅在显式设置 KUBECONFIG_ALLOW_LOCAL=1 时允许。
func loadKubeconfigContent(body map[string]any) ([]byte, error) {
	if content := targetName(body["kubeconfig"]); strings.TrimSpace(content) != "" {
		return []byte(content), nil
	}
	if !localKubeconfigAllowed() {
		return nil, errors.New("未提供 kubeconfig 内容，请粘贴 kubeconfig 文件内容")
	}
	if env := os.Getenv("KUBECONFIG"); env != "" {
		for _, p := range filepath.SplitList(env) {
			if p == "" {
				continue
			}
			if raw, err := os.ReadFile(p); err == nil {
				return raw, nil
			}
		}
	}
	home, err := os.UserHomeDir()
	if err == nil {
		if raw, err := os.ReadFile(filepath.Join(home, ".kube", "config")); err == nil {
			return raw, nil
		}
	}
	return nil, errors.New("未找到 kubeconfig，请粘贴内容或设置 KUBECONFIG")
}

func localKubeconfigAllowed() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("KUBECONFIG_ALLOW_LOCAL")))
	return v == "1" || v == "true" || v == "yes"
}

func nodeToMap(node kubeNode, cluster string, podCount int, now time.Time) map[string]any {
	return nodeToMapWithUsage(node, cluster, podCount, now, 0, 0)
}

func nodeToMapWithUsage(node kubeNode, cluster string, podCount int, now time.Time, cpuPercent, memPercent float64) map[string]any {
	status := "NotReady"
	for _, cond := range node.Status.Conditions {
		if cond.Type == "Ready" && cond.Status == "True" {
			status = "Ready"
			break
		}
	}
	roles := make([]string, 0)
	for key := range node.Metadata.Labels {
		if strings.HasPrefix(key, "node-role.kubernetes.io/") {
			if role := strings.TrimPrefix(key, "node-role.kubernetes.io/"); role != "" {
				roles = append(roles, role)
			}
		}
	}
	if len(roles) == 0 {
		roles = append(roles, "worker")
	}
	sort.Strings(roles)
	ip := ""
	for _, addr := range node.Status.Addresses {
		if addr.Type == "InternalIP" {
			ip = addr.Address
			break
		}
	}
	podsMax := 110
	if raw, ok := node.Status.Allocatable["pods"]; ok {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			podsMax = n
		}
	}
	uptime := "未知"
	if node.Metadata.CreationTimestamp != "" {
		if created, err := time.Parse(time.RFC3339, node.Metadata.CreationTimestamp); err == nil {
			uptime = fmt.Sprintf("%d 天", int(now.Sub(created).Hours()/24))
		}
	}
	taints := make([]string, 0)
	for _, taint := range node.Spec.Taints {
		taints = append(taints, taint.Key+":"+taint.Effect)
	}
	taintText := "无"
	if len(taints) > 0 {
		taintText = strings.Join(taints, ", ")
	}
	return map[string]any{
		"name":    node.Metadata.Name,
		"cluster": cluster,
		"status":  status,
		"roles":   strings.Join(roles, ","),
		"ip":      ip,
		"os":      node.Status.NodeInfo.OSImage,
		"kubelet": node.Status.NodeInfo.KubeletVersion,
		"cpu":     cpuPercent,
		"mem":     memPercent,
		"pods":    podCount,
		"podsMax": podsMax,
		"uptime":  uptime,
		"taints":  taintText,
		// schedulable 由节点 spec 得出，平台外执行的 cordon 也能在界面上体现。
		"schedulable": !node.Spec.Unschedulable,
		"labels":      node.Metadata.Labels,
		"annotations": node.Metadata.Annotations,
	}
}

func nodeMetricUsage(ctx context.Context, dyn dynamic.Interface) map[string][2]float64 {
	out := map[string][2]float64{}
	gvr := schema.GroupVersionResource{Group: "metrics.k8s.io", Version: "v1beta1", Resource: "nodes"}
	list, err := dyn.Resource(gvr).List(ctx, metav1.ListOptions{})
	if err != nil {
		return out
	}
	for _, item := range list.Items {
		name := item.GetName()
		usage, _ := item.Object["usage"].(map[string]any)
		cpuText := targetName(usage["cpu"])
		memText := targetName(usage["memory"])
		cpuQty, cpuErr := resource.ParseQuantity(cpuText)
		memQty, memErr := resource.ParseQuantity(memText)
		if cpuErr != nil && memErr != nil {
			continue
		}
		var cpu, mem float64
		if cpuErr == nil {
			cpu = float64(cpuQty.MilliValue())
		}
		if memErr == nil {
			mem = float64(memQty.Value())
		}
		out[name] = [2]float64{cpu, mem}
	}
	return out
}

func nodeUsagePercent(node kubeNode, usage [2]float64) (float64, float64) {
	cpuCap := parseCPU(node.Status.Allocatable["cpu"])
	if cpuCap <= 0 {
		cpuCap = parseCPU(node.Status.Capacity["cpu"])
	}
	memCap := parseMem(node.Status.Allocatable["memory"])
	if memCap <= 0 {
		memCap = parseMem(node.Status.Capacity["memory"])
	}
	cpuPercent, memPercent := 0.0, 0.0
	if cpuCap > 0 {
		cpuPercent = usage[0] / cpuCap * 100
		if cpuPercent > 100 {
			cpuPercent = 100
		}
	}
	if memCap > 0 {
		memPercent = usage[1] / memCap * 100
		if memPercent > 100 {
			memPercent = 100
		}
	}
	return float64(int(cpuPercent*10+0.5)) / 10, float64(int(memPercent*10+0.5)) / 10
}

func upsertCluster(ctx context.Context, conn sqlExecutor, data map[string]any) (map[string]any, error) {
	name := targetName(data["name"])
	clusterID := targetName(data["clusterId"])
	if !stableClusterIDPattern.MatchString(clusterID) {
		generated, err := newClusterID()
		if err != nil {
			return nil, err
		}
		clusterID = generated
	}
	data["clusterId"] = clusterID
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	var id int64
	err = conn.QueryRowContext(ctx, "SELECT id FROM `cluster_clusters` WHERE name = ? ORDER BY id LIMIT 1", name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		res, err := conn.ExecContext(ctx, "INSERT INTO `cluster_clusters` (name, cluster_id, data) VALUES (?, ?, ?)", name, clusterID, raw)
		if err != nil {
			return nil, err
		}
		id, _ = res.LastInsertId()
	} else if err != nil {
		return nil, err
	} else {
		if _, err := conn.ExecContext(ctx, "UPDATE `cluster_clusters` SET cluster_id = ?, data = ? WHERE id = ?", clusterID, raw, id); err != nil {
			return nil, err
		}
	}
	data["_id"] = uint64(id)
	return data, nil
}

func syncClusterNodes(ctx context.Context, conn sqlExecutor, cluster string, nodes []map[string]any) error {
	return syncTable(ctx, conn, "cluster_nodes", cluster, nodes)
}

// importKubeconfig 导入 kubeconfig：解析上下文、校验覆盖风险后执行一次完整同步并保存凭据。
func importKubeconfig(ctx context.Context, conn *sql.DB, body map[string]any) (map[string]any, error) {
	content, err := loadKubeconfigContent(body)
	if err != nil {
		return nil, err
	}
	// 支持在包含多个上下文的 kubeconfig 中指定要接入的上下文；未指定时使用 current-context。
	contextName, clusterName, server, err := k8s.InspectContext(content, strings.TrimSpace(targetName(body["context"])))
	if err != nil {
		return nil, err
	}
	clients, err := k8s.NewClients(content, contextName)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(targetName(body["name"]))
	if name == "" {
		name = contextName
	}
	// 同名集群默认不覆盖：导入表单很容易把另一个集群写进已有记录，导致凭据与同步数据被静默替换。
	if existing := existingClusterServer(ctx, conn, name); existing != "" && server != "" && existing != server {
		if overwrite, _ := body["overwrite"].(bool); !overwrite {
			return nil, fmt.Errorf("集群 %s 已接入（API Server %s），本次导入的是 %s；如确认替换请勾选“覆盖已有集群”", name, existing, server)
		}
	}
	encryptedKubeconfig, err := k8s.EncryptSecret(string(content))
	if err != nil {
		return nil, fmt.Errorf("加密 kubeconfig 失败: %w", err)
	}
	return syncClusterNow(ctx, conn, name, clients, encryptedKubeconfig, map[string]any{
		"env":                targetName(body["env"]),
		"provider":           targetName(body["provider"]),
		"region":             targetName(body["region"]),
		"importMode":         "kubeconfig",
		"driver":             "imported",
		"kubeconfigContext":  contextName,
		"kubeconfigCluster":  clusterName,
		"apiServer":          server,
		"fleetWorkspaceName": fleetDefaultWorkspace(ctx),
		"annotations":        body["annotations"],
	})
}

// existingClusterServer 返回已接入集群的 API Server；集群不存在时返回空串。
func existingClusterServer(ctx context.Context, conn *sql.DB, name string) string {
	var raw []byte
	err := conn.QueryRowContext(ctx, "SELECT data FROM `cluster_clusters` WHERE name = ? ORDER BY id LIMIT 1", name).Scan(&raw)
	if err != nil {
		return ""
	}
	data := map[string]any{}
	if json.Unmarshal(raw, &data) != nil {
		return ""
	}
	return strings.TrimSpace(targetName(data["apiServer"]))
}

// syncClusterNow 用给定客户端执行一次完整同步：拉取业务资源与节点，写回集群记录及各模块同步表。
// 加锁串行化以避免并发同步互相覆盖；encryptedKubeconfig 为空时保留已保存的凭据，meta 中的空值沿用原记录。
func syncClusterNow(ctx context.Context, conn *sql.DB, name string, clients *k8s.Clients, encryptedKubeconfig string, meta map[string]any) (map[string]any, error) {
	importMu.Lock()
	defer importMu.Unlock()
	var existingRaw []byte
	existing := map[string]any{}
	if err := conn.QueryRowContext(ctx, "SELECT data FROM `cluster_clusters` WHERE name = ? ORDER BY id LIMIT 1", name).Scan(&existingRaw); err == nil {
		_ = json.Unmarshal(existingRaw, &existing)
	}
	delete(existing, "_id")
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	resourceCounts, podCounts, err := syncKubeResources(ctx, tx, clients.Dynamic, name)
	if err != nil {
		return nil, err
	}
	var nodeList struct {
		Items []kubeNode `json:"items"`
	}
	if err := getKubeItems(ctx, clients.Dynamic, "nodes", &nodeList); err != nil {
		return nil, fmt.Errorf("读取节点失败: %w", err)
	}
	now := time.Now()
	nodeUsage := nodeMetricUsage(ctx, clients.Dynamic)
	nodes := make([]map[string]any, 0, len(nodeList.Items))
	ready := 0
	version := ""
	for _, node := range nodeList.Items {
		cpuPercent, memPercent := nodeUsagePercent(node, nodeUsage[node.Metadata.Name])
		item := nodeToMapWithUsage(node, name, podCounts[node.Metadata.Name], now, cpuPercent, memPercent)
		if item["status"] == "Ready" {
			ready++
		}
		if version == "" {
			version = node.Status.NodeInfo.KubeletVersion
		}
		nodes = append(nodes, item)
	}
	status := "Healthy"
	if len(nodes) == 0 || ready < len(nodes) {
		status = "Degraded"
	}
	// 以已有记录为基础合并，保留备注、同步状态等平台字段；本次提供的元数据优先。
	cluster := map[string]any{}
	for k, v := range existing {
		cluster[k] = v
	}
	defaults := map[string]string{"env": "开发", "provider": "本地 kubeconfig", "region": "本地"}
	for _, key := range []string{"env", "provider", "region", "importMode", "driver", "kubeconfigContext", "kubeconfigCluster", "apiServer", "fleetWorkspaceName"} {
		if v := strings.TrimSpace(targetName(meta[key])); v != "" {
			cluster[key] = v
		} else if d, ok := defaults[key]; ok && strings.TrimSpace(targetName(cluster[key])) == "" {
			cluster[key] = d
		}
	}
	if annotations, ok := meta["annotations"].(map[string]any); ok && len(annotations) > 0 {
		cluster["annotations"] = annotations
	}
	if strings.TrimSpace(targetName(cluster["fleetWorkspaceName"])) == "" {
		cluster["fleetWorkspaceName"] = fleetDefaultWorkspace(ctx)
	}
	if strings.TrimSpace(targetName(cluster["importMode"])) == "" {
		cluster["importMode"] = "kubeconfig"
	}
	if strings.TrimSpace(targetName(cluster["driver"])) == "" {
		cluster["driver"] = "imported"
	}
	if strings.TrimSpace(targetName(cluster["clusterId"])) == "" {
		clusterID, err := newClusterID()
		if err != nil {
			return nil, err
		}
		cluster["clusterId"] = clusterID
	}
	nowText := crud.Now()
	if upgradeState := reconcileKubernetesUpgradeState(ctx, cluster, clients, nodes); upgradeState != nil {
		cluster["kubernetesUpgrade"] = upgradeState
		phase := targetName(upgradeState["phase"])
		status := "True"
		reason := "Upgraded"
		if phase == "Failed" {
			status = "False"
			reason = "UpgradeFailed"
			go func(clusterName, message string) {
				notifyCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if notifyErr := notifyclient.Send(notifyCtx, notifyclient.Event{
					Title: "Kubernetes 升级失败", Content: "集群 " + clusterName + " 升级失败：" + message,
					Component: "upgrade", Severity: "critical", Cluster: clusterName,
					EventID: "upgrade-failed:" + clusterName + ":" + message,
				}); notifyErr != nil {
					logger.Printf("[cluster] 发送升级失败通知失败: %v", notifyErr)
				}
			}(targetName(cluster["name"]), targetName(upgradeState["message"]))
		}
		cluster["conditions"] = updateClusterConditionList(cluster["conditions"], map[string]any{
			"type": "Upgraded", "status": status, "reason": reason, "message": targetName(upgradeState["message"]),
		}, nowText)
	}
	cluster["conditions"] = updateClusterConditionList(cluster["conditions"], map[string]any{
		"type": "Ready", "status": "True", "reason": "Synced",
		"message": fmt.Sprintf("集群同步完成：%d 个节点，%d 个就绪", len(nodes), ready),
	}, nowText)
	cluster["id"] = name
	cluster["name"] = name
	cluster["status"] = status
	cluster["version"] = version
	cluster["nodes"] = len(nodes)
	cluster["readyNodes"] = ready
	cluster["pods"] = resourceCounts["pods"]
	cluster["cpu"] = averageNodeMetric(nodes, "cpu")
	cluster["mem"] = averageNodeMetric(nodes, "mem")
	cluster["disk"] = 0
	cluster["resourceStats"] = computeClusterResourceStats(ctx, clients)
	cluster["componentStatus"] = computeComponentStatus(ctx, clients, cluster)
	cluster["updatedAt"] = crud.Now()
	cluster["lastSyncAt"] = crud.Now()
	cluster["syncStatus"] = "Success"
	delete(cluster, "syncError")
	if encryptedKubeconfig != "" {
		cluster["kubeconfigEnc"] = encryptedKubeconfig
	}
	cluster, err = upsertCluster(ctx, tx, cluster)
	if err != nil {
		return nil, err
	}
	if err := syncClusterNodes(ctx, tx, name, nodes); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	// 响应中不返回加密后的 kubeconfig。
	delete(cluster, "kubeconfigEnc")
	return map[string]any{"cluster": cluster, "nodes": nodes, "importedNodes": len(nodes), "resources": resourceCounts}, nil
}

// cleanupClusterData 删除集群时级联清理该集群的同步数据与运维记录。
func cleanupClusterData(ctx context.Context, conn *sql.DB, current map[string]any) error {
	cluster := targetName(current["name"])
	if strings.TrimSpace(cluster) == "" {
		return nil
	}
	mode := targetName(current["importMode"])
	clusterID := targetName(current["clusterId"])
	tolerateFailures := cleanupFailuresTolerated(mode)
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	tables := []string{
		"cluster_nodes",
	}
	for _, table := range tables {
		if _, err := tx.ExecContext(ctx,
			fmt.Sprintf("DELETE FROM `%s` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ?", table), cluster,
		); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM `cluster_ops` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.target')) = ?", cluster,
	); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if clusterID != "" {
		if _, err := conn.ExecContext(ctx, "DELETE FROM `cluster_registration_tokens` WHERE cluster_id = ?", clusterID); err != nil {
			logger.Printf("[cluster] 清理集群 %s 注册 Token 失败: %v", cluster, err)
		}
		if err := callSystemInternal(ctx, http.MethodPost, "/internal/kubeconfig-tokens/revoke-cluster", map[string]any{
			"clusterId": clusterID,
		}, nil); err != nil {
			logger.Printf("[cluster] 撤销集群 %s kubeconfig Token 失败: %v", cluster, err)
		}
	}
	// 业务模块通过各自内部接口清理本模块数据，禁止 cluster 服务直接写入其他模块表。
	// 安全模块的检查结果按目标集群归属，删除集群时一并清理。
	services, defaults := cleanupServiceURLs()
	payload, err := json.Marshal(map[string]string{"cluster": cluster})
	if err != nil {
		return err
	}
	cleanupErrors := make([]string, 0)
	for _, key := range services {
		target := strings.TrimRight(config.Get(key, defaults[key]), "/")
		err := retryCleanup(ctx, 3, func(ctx context.Context) error {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, target+"/internal/cleanup-cluster", bytes.NewReader(payload))
			if err != nil {
				return err
			}
			req.Header.Set("Content-Type", "application/json")
			middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
			resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
			if err != nil {
				return err
			}
			_ = resp.Body.Close()
			if resp.StatusCode >= 300 {
				return fmt.Errorf("HTTP %d", resp.StatusCode)
			}
			return nil
		})
		if err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Sprintf("%s: %v", key, err))
		}
	}
	if tolerateFailures {
		// 托管集群通过云 API kubeconfig 接入，平台未在其内部部署 Agent 命名空间。
		if mode != "hosted" {
			if err := deleteAgentSystemNamespace(ctx, cluster, clusterID); err != nil {
				cleanupErrors = append(cleanupErrors, "kcloude-system: "+err.Error())
			}
		}
		if len(cleanupErrors) > 0 {
			warnings := formatCleanupWarnings(cluster, cleanupErrors)
			recordClusterCleanupWarning(ctx, conn, cluster, warnings)
			logger.Printf("[cluster] %s", strings.Join(warnings, "; "))
		}
		return nil
	}
	if len(cleanupErrors) > 0 {
		return fmt.Errorf("清理部分业务模块失败，可重试删除集群: %s", strings.Join(cleanupErrors, "; "))
	}
	return nil
}

func invalidateResourceCache(c *cache.Client) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	tables := []string{
		"cluster_clusters", "cluster_nodes",
		"workload_deployments", "workload_pods", "workload_statefulsets", "workload_daemonsets", "workload_jobs", "workload_cronjobs", "workload_helm_apps",
		"network_services", "network_ingresses", "network_policies",
		"config_configmaps", "config_secrets", "config_hpas",
		"storage_volumes", "storage_classes", "storage_snapshots",
		"observability_alert_events", "observability_logs",
		"ops_backups", "ops_platform_backups", "ops_platform_restores", "ops_cluster_scans", "ops_scan_profiles", "ops_scan_reports", "ops_backup_jobs", "ops_platform_backup_jobs", "ops_scan_benchmarks",
		"delivery_releases",
		"operation_cost_rows", "operation_invoices", "operation_tickets",
	}
	for _, table := range tables {
		c.Bump(ctx, "kcloudde:crud:"+table+":ver")
	}
}

func start(h *server.Hertz, _ *crud.Registry, conn *sql.DB) error {
	clusterDB = conn
	if err := ensureClusterIdentitySchema(context.Background(), conn); err != nil {
		return err
	}
	if err := ensureRegistrationSchema(context.Background(), conn); err != nil {
		return err
	}
	if err := ensureBuiltinPSATemplates(context.Background(), conn); err != nil {
		return err
	}
	registerClusterFleetInternalRoutes(h, conn)
	registerProvisioningInternalRoutes(h, conn)
	registerPSAInternalRoutes(h, conn)
	registerCertificateRoutes(h, conn)
	startFleetRegistrationRetryLoop(conn)
	startPSAReconcileLoop(conn)
	startCertificateExpiryLoop(conn)
	cacheClient := cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0)
	invalidateClusterCache := func() { invalidateResourceCache(cacheClient) }
	runtime := &clusterRuntime{conn: conn, registry: clusterAgentRegistry}
	h.GET("/api/k8s/discovery", genericDiscoveryHandler)
	h.GET("/api/k8s/openapi/:group/:version", genericOpenAPIHandler)
	h.GET("/api/k8s/events", genericEventsHandler)
	h.POST("/api/k8s/events/ticket", clusterEventsTicketHandler(conn))
	h.POST("/api/k8s/resources/apply", genericApplyHandler)
	h.POST("/api/k8s/resources/diff", genericDiffHandler)
	h.Any("/api/k8s/resources/:group/:version/:resource", genericListHandler)
	h.Any("/api/k8s/resources/:group/:version/:resource/:name", genericItemHandler)
	h.GET("/api/k8s/crds", crdListHandler)
	h.POST("/api/k8s/crds", crdWriteHandler)
	h.GET("/api/k8s/crds/:name", crdGetHandler)
	h.PUT("/api/k8s/crds/:name", crdWriteHandler)
	h.DELETE("/api/k8s/crds/:name", crdDeleteHandler)
	h.GET("/api/k8s/apiservices", apiServiceListHandler)
	h.POST("/api/cluster/import", agentImportHandler(conn, invalidateClusterCache))
	h.POST("/v1/agent/register", agentRegisterHandler(conn))
	h.GET("/v1/agent/connect", agentConnectHandler(conn, clusterAgentRegistry))
	h.GET("/v1/import/:clusterId/:file", publicRegistrationManifest(conn))
	h.Any("/internal/k8s-proxy/:clusterRef/*target", runtime.internalK8sProxy)
	h.GET("/api/cluster/clusters/:id/kubeconfigs", clusterKubeconfigsHandler(conn))
	h.GET("/api/cluster/clusters/:id/exportYaml", clusterExportYAMLHandler(conn))
	h.POST("/api/cluster/clusters/importYaml", clusterImportYAMLHandler(conn, invalidateClusterCache))
	h.GET("/v1/cluster-shell", clusterShellHandler(conn, clusterAgentRegistry))
	h.GET("/v1/k8s-events", clusterEventsWSHandler())
	h.POST("/api/cluster/import-kubeconfig", func(ctx context.Context, c *app.RequestContext) {
		raw, err := c.Body()
		if err != nil {
			response.Fail(c, http.StatusBadRequest, "读取请求体失败")
			return
		}
		body := map[string]any{}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil || body == nil {
				response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
				return
			}
		}
		result, err := importKubeconfig(ctx, conn, body)
		invalidateResourceCache(cacheClient)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			logger.Printf("[cluster] import kubeconfig: %v", err)
			return
		}
		response.OK(c, result)
	})
	h.GET("/internal/kubeconfig", func(ctx context.Context, c *app.RequestContext) {
		name := strings.TrimSpace(string(c.Query("name")))
		if name == "" {
			response.Fail(c, http.StatusBadRequest, "缺少集群名称")
			return
		}
		var raw []byte
		err := conn.QueryRowContext(ctx,
			"SELECT data FROM `cluster_clusters` WHERE name = ? ORDER BY id LIMIT 1", name,
		).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			response.Fail(c, http.StatusNotFound, "集群不存在")
			return
		}
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取集群失败")
			logger.Printf("[cluster] internal kubeconfig query: %v", err)
			return
		}
		data := map[string]any{}
		if err := json.Unmarshal(raw, &data); err != nil {
			response.Fail(c, http.StatusInternalServerError, "集群数据异常")
			return
		}
		enc := targetName(data["kubeconfigEnc"])
		if enc == "" || enc == "<nil>" {
			response.Fail(c, http.StatusNotFound, "该集群未保存 kubeconfig")
			return
		}
		plain, err := k8s.DecryptSecret(enc)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "解密集群凭据失败")
			logger.Printf("[cluster] decrypt kubeconfig %s: %v", name, err)
			return
		}
		response.OK(c, map[string]any{
			"name":       name,
			"context":    targetName(data["kubeconfigContext"]),
			"kubeconfig": plain,
		})
	})
	h.POST("/api/cluster/kubeconfig-contexts", func(ctx context.Context, c *app.RequestContext) {
		// 解析粘贴的 kubeconfig，返回可选上下文，供导入界面在多集群 kubeconfig 中选择目标集群。
		body := map[string]any{}
		if raw, err := c.Body(); err == nil && len(raw) > 0 {
			if json.Unmarshal(raw, &body) != nil || body == nil {
				response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
				return
			}
		}
		content, err := loadKubeconfigContent(body)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		current, names, err := k8s.ListContexts(content)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		contexts := make([]map[string]any, 0, len(names))
		for _, name := range names {
			ctxName, clusterName, server, err := k8s.InspectContext(content, name)
			if err != nil {
				continue
			}
			contexts = append(contexts, map[string]any{"name": ctxName, "cluster": clusterName, "server": server})
		}
		response.OK(c, map[string]any{"current": current, "contexts": contexts})
	})
	h.POST("/internal/sync-cluster", func(ctx context.Context, c *app.RequestContext) {
		// 供其他模块在直接变更集群资源（如 YAML 导入）后触发同步，使平台数据尽快反映真实状态。
		name := strings.TrimSpace(string(c.Query("cluster")))
		if name == "" {
			body := map[string]any{}
			if raw, err := c.Body(); err == nil && len(raw) > 0 {
				_ = json.Unmarshal(raw, &body)
			}
			name = targetName(body["cluster"])
		}
		if name == "" {
			response.Fail(c, http.StatusBadRequest, "缺少集群名称")
			return
		}
		response.OK(c, map[string]any{"cluster": name, "started": triggerClusterSync(conn, name)})
	})
	startClusterSyncLoop(conn, cacheClient)
	startAgentTimeoutLoop(conn, clusterAgentRegistry)
	return nil
}

func main() {
	if err := crud.Serve("cluster", "127.0.0.1:9001", resources, start); err != nil {
		logger.Fatal(err)
	}
}
