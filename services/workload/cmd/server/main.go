package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

func metricPercent(v any) float64 {
	var f float64
	switch t := v.(type) {
	case float64:
		f = t
	case int:
		f = float64(t)
	case int64:
		f = float64(t)
	case string:
		f, _ = strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(t), "%")), 64)
	}
	if f < 0 {
		return 0
	}
	if f > 100 {
		return 100
	}
	return f
}

// scaleAction 把副本数设为 replicas，并同步 status/updated 字段；
// 传入 metrics 时同步保存统一自动扩缩容指标（CPU占用率、内存占用率、IO读取占用）。
func scaleAction(min int) crud.ActionFunc {
	return func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
		n, ok := crud.Int(a.Body, "replicas")
		if !ok {
			return nil, fmt.Errorf("缺少副本数 replicas")
		}
		if n < min {
			return nil, fmt.Errorf("副本数不能小于 %d", min)
		}
		if n > 1000 {
			return nil, fmt.Errorf("副本数不能大于 1000")
		}
		if raw, ok := a.Body["metrics"].(map[string]any); ok {
			a.Current["metrics"] = map[string]any{
				"cpu": metricPercent(raw["cpu"]),
				"mem": metricPercent(raw["mem"]),
				"io":  metricPercent(raw["io"]),
			}
		}
		if a.Resource == "deployments" {
			if err := kubectlScaleDeployment(ctx, a, n); err != nil {
				return nil, err
			}
			return a.Save(ctx)
		}
		a.Current["replicas"] = fmt.Sprintf("%d/%d", n, n)
		if _, ok := a.Current["status"]; ok {
			a.Current["status"] = "Running"
		}
		if _, ok := a.Current["updated"]; ok {
			a.Current["updated"] = crud.Now()
		}
		return a.Save(ctx)
	}
}

func restartAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	if a.Resource == "deployments" {
		if err := kubectlRestartDeployment(ctx, a); err != nil {
			return nil, err
		}
		return a.Save(ctx)
	}
	a.Current["status"] = "Running"
	if _, ok := a.Current["updated"]; ok {
		a.Current["updated"] = crud.Now()
	}
	if _, ok := a.Current["restarts"]; ok {
		a.Current["restarts"] = 0
	}
	if _, ok := a.Current["age"]; ok {
		a.Current["age"] = "刚刚"
	}
	if _, ok := a.Current["ready"]; ok {
		if desired, ok2 := a.Current["desired"]; ok2 {
			a.Current["ready"] = desired
		}
	}
	return a.Save(ctx)
}

// rollbackAction 把记录标记为回滚完成；可传 revision 覆盖当前版本。
func rollbackAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	if a.Resource == "deployments" {
		if err := kubectlRollbackDeployment(ctx, a); err != nil {
			return nil, err
		}
		return a.Save(ctx)
	}
	if rev, ok := a.Body["revision"].(string); ok && rev != "" {
		a.Current["revision"] = rev
	}
	if _, ok := a.Current["status"]; ok {
		a.Current["status"] = "Running"
	}
	if _, ok := a.Current["updated"]; ok {
		a.Current["updated"] = crud.Now()
	}
	return a.Save(ctx)
}

func helmRevision(m map[string]any) map[string]any {
	return map[string]any{
		"name":       fmt.Sprint(m["name"]),
		"chart":      fmt.Sprint(m["chart"]),
		"version":    fmt.Sprint(m["version"]),
		"appVersion": fmt.Sprint(m["appVersion"]),
		"status":     fmt.Sprint(m["status"]),
		"updated":    fmt.Sprint(m["updated"]),
	}
}

func helmHistory(m map[string]any) []any {
	if v, ok := m["history"].([]any); ok {
		return v
	}
	return []any{}
}

// 工作负载模块：Deployment、Pod、StatefulSet、DaemonSet、Job、CronJob、Helm 应用。默认端口 9002。
var resources = []*crud.Resource{
	{
		Name:          "deployments",
		Table:         "workload_deployments",
		NameField:     "name",
		Search:        []string{"name", "namespace", "cluster", "image", "status"},
		Filter:        []string{"namespace", "cluster", "status"},
		Sort:          []string{"name", "updated", "namespace", "cluster"},
		ClusterScoped: true,
		BeforeCreate:  deploymentBeforeCreate,
		BeforeUpdate:  deploymentBeforeUpdate,
		BeforeDelete:  deploymentBeforeDelete,
		Actions: map[string]crud.ActionFunc{
			"scale":    scaleAction(0),
			"restart":  restartAction,
			"rollback": rollbackAction,
			"pause":    deploymentPauseAction(true),
			"resume":   deploymentPauseAction(false),
			"image": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				img, ok := a.Body["image"].(string)
				if !ok || img == "" {
					return nil, fmt.Errorf("缺少镜像地址 image")
				}
				if err := kubectlSetDeploymentImage(ctx, a, img); err != nil {
					return nil, err
				}
				return a.Save(ctx)
			},
			"logs":      deploymentLogsAction,
			"endpoints": workloadEndpointsAction,
		},
	},
	{
		Name:          "pods",
		Table:         "workload_pods",
		NameField:     "name",
		Search:        []string{"name", "namespace", "node", "ip", "image", "status"},
		Filter:        []string{"namespace", "node", "status", "cluster"},
		Sort:          []string{"name", "restarts", "namespace", "node"},
		Numeric:       []string{"restarts"},
		ClusterScoped: true,
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			// 直接创建 Pod 记录只会写数据库，不会在集群中产生 Pod；Pod 应由 Deployment/StatefulSet/Job 等控制器创建。
			return fmt.Errorf("Pod 由工作负载控制器创建，请通过创建 Deployment/StatefulSet/Job 或导入 YAML 生成 Pod")
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			return fmt.Errorf("Pod 状态由 Kubernetes 维护，不支持直接编辑")
		},
		BeforeDelete: podBeforeDelete,
		Actions: map[string]crud.ActionFunc{
			"restart":        podRestartAction,
			"logs":           podLogsAction,
			"terminal":       podTerminalAction,
			"terminalTicket": podTerminalTicketAction,
			"exec":           podTerminalAction,
			"execTicket":     podTerminalTicketAction,
			"events":         podEventsAction,
			"endpoints":      workloadEndpointsAction,
		},
	},
	{
		Name:          "statefulsets",
		Table:         "workload_statefulsets",
		NameField:     "name",
		Search:        []string{"name", "namespace", "cluster", "image", "status"},
		Filter:        []string{"namespace", "cluster", "status"},
		Sort:          []string{"name", "namespace", "cluster"},
		ClusterScoped: true,
		BeforeCreate:  statefulSetBeforeCreate,
		BeforeUpdate:  statefulSetBeforeUpdate,
		BeforeDelete:  statefulSetBeforeDelete,
		Actions: map[string]crud.ActionFunc{
			"scale":   scaleStatefulSetAction,
			"restart": restartStatefulSetAction,
		},
	},
	{
		Name:          "daemonsets",
		Table:         "workload_daemonsets",
		NameField:     "name",
		Search:        []string{"name", "namespace", "cluster", "image", "status"},
		Filter:        []string{"namespace", "cluster", "status"},
		Sort:          []string{"name", "namespace", "cluster"},
		ClusterScoped: true,
		BeforeCreate:  daemonSetBeforeCreate,
		BeforeUpdate:  daemonSetBeforeUpdate,
		BeforeDelete:  daemonSetBeforeDelete,
		Actions: map[string]crud.ActionFunc{
			"restart": restartDaemonSetAction,
		},
	},
	{
		Name:          "jobs",
		Table:         "workload_jobs",
		NameField:     "name",
		Search:        []string{"name", "namespace", "cluster", "status"},
		Filter:        []string{"namespace", "cluster", "status"},
		Sort:          []string{"name", "startedAt", "namespace"},
		ClusterScoped: true,
		BeforeCreate:  jobBeforeCreate,
		BeforeUpdate:  jobBeforeUpdate,
		BeforeDelete:  jobBeforeDelete,
		Actions: map[string]crud.ActionFunc{
			"logs":  jobLogsAction,
			"rerun": jobRerunAction,
		},
	},
	{
		Name:          "cronjobs",
		Table:         "workload_cronjobs",
		NameField:     "name",
		Search:        []string{"name", "namespace", "cluster", "schedule", "status"},
		Filter:        []string{"namespace", "cluster", "status"},
		Sort:          []string{"name", "lastRun", "namespace"},
		ClusterScoped: true,
		BeforeCreate:  cronJobBeforeCreate,
		BeforeUpdate:  cronJobBeforeUpdate,
		BeforeDelete:  cronJobBeforeDelete,
		Actions: map[string]crud.ActionFunc{
			"trigger": cronJobTriggerAction,
			"toggle":  cronJobToggleAction,
		},
	},
	catalogRepoResource(),
	helmOperationsResource(),
	{
		Name:          "helm-apps",
		Table:         "workload_helm_apps",
		NameField:     "name",
		Search:        []string{"name", "namespace", "cluster", "chart", "status", "repo"},
		Filter:        []string{"namespace", "cluster", "status"},
		Sort:          []string{"name", "updated", "namespace"},
		ClusterScoped: true,
		ListWhere:     helmAppsListWhere,
		BeforeCreate:  helmBeforeCreate,
		BeforeUpdate:  helmBeforeUpdate,
		BeforeDelete:  helmBeforeDelete,
		Actions: map[string]crud.ActionFunc{
			"values":    helmValuesAction,
			"history":   helmHistoryAction,
			"upgrade":   helmUpgradeAction,
			"rollback":  helmRollbackAction,
			"uninstall": helmUninstallAction,
		},
	},
}

func start(h *server.Hertz, _ *crud.Registry, conn *sql.DB) error {
	workloadDB = conn
	startHelmOperationQueue(conn)
	startCatalogRepoRefreshLoop(conn)
	registerLiveResources(h)
	registerDeploymentInternalRoutes(h)
	registerClusterToolRoutes(h)
	h.GET("/api/workload/catalog-repos/:id/icon", catalogRepoIconHandler())
	h.GET("/v1/pod-terminal", podTerminalWSHandler())
	h.GET("/api/workload/namespaces", func(ctx context.Context, c *app.RequestContext) {
		cluster := strings.TrimSpace(string(c.Query("cluster")))
		clients, err := kubeclient.ClientsForCluster(ctx, cluster)
		if err != nil {
			response.Fail(c, http.StatusBadGateway, "读取集群命名空间失败: "+err.Error())
			return
		}
		list, err := clients.Kube.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
		if err != nil {
			response.Fail(c, http.StatusBadGateway, "读取集群命名空间失败: "+err.Error())
			return
		}
		allowed, restricted := middleware.NamespaceScopeFromRequest(c)
		names := make([]string, 0, len(list.Items))
		for _, item := range list.Items {
			if restricted && !allowed[item.Name] {
				continue
			}
			names = append(names, item.Name)
		}
		slices.Sort(names)
		response.OK(c, names)
	})
	h.POST("/api/workload/yaml", applyWorkloadYAML)
	return nil
}

func main() {
	if err := crud.Serve("workload", "127.0.0.1:9002", resources, start); err != nil {
		logger.Fatal(err)
	}
}
