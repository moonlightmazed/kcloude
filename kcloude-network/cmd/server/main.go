package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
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

func valueString(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// 网络模块：Service、Ingress、NetworkPolicy。默认端口 9003。
var resources = []*crud.Resource{
	{
		Name:          "services",
		Table:         "network_services",
		NameField:     "name",
		Search:        []string{"name", "namespace", "cluster", "type", "clusterIP", "selector"},
		Filter:        []string{"namespace", "cluster", "type"},
		Sort:          []string{"name", "namespace", "cluster"},
		ClusterScoped: true,
		BeforeCreate:  serviceBeforeCreate,
		BeforeUpdate:  serviceBeforeUpdate,
		BeforeDelete:  serviceBeforeDelete,
	},
	{
		Name:          "ingresses",
		Table:         "network_ingresses",
		NameField:     "name",
		Search:        []string{"name", "namespace", "cluster", "hosts", "class", "backend"},
		Filter:        []string{"namespace", "cluster", "class"},
		Sort:          []string{"name", "namespace", "cluster"},
		ClusterScoped: true,
		BeforeCreate:  ingressBeforeCreate,
		BeforeUpdate:  ingressBeforeUpdate,
		BeforeDelete:  ingressBeforeDelete,
		Actions: map[string]crud.ActionFunc{
			"tls": ingressTLSAction,
		},
	},
	{
		Name:          "policies",
		Table:         "network_policies",
		NameField:     "name",
		Search:        []string{"name", "namespace", "cluster", "podSelector", "policyTypes"},
		Filter:        []string{"namespace", "cluster"},
		Sort:          []string{"name", "namespace", "cluster"},
		ClusterScoped: true,
		BeforeCreate:  policyBeforeCreate,
		BeforeUpdate:  policyBeforeUpdate,
		BeforeDelete:  policyBeforeDelete,
	},
}

func start(h *server.Hertz, _ *crud.Registry, conn *sql.DB) error {
	h.GET("/api/network/controllers", func(ctx context.Context, c *app.RequestContext) {
		cluster := strings.TrimSpace(string(c.Query("cluster")))
		allowed, restricted := middleware.ClusterScopeFromRequest(c)
		if restricted && (cluster == "" || !allowed[cluster]) {
			response.Fail(c, http.StatusForbidden, "当前账号无权访问该集群控制器")
			return
		}
		clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
		if err != nil {
			response.Fail(c, http.StatusBadGateway, "连接集群失败: "+err.Error())
			return
		}
		classes, err := clients.Kube.NetworkingV1().IngressClasses().List(ctx, metav1.ListOptions{})
		if err != nil {
			response.Fail(c, http.StatusBadGateway, "读取 IngressClass 失败: "+err.Error())
			return
		}
		type controller struct {
			Name       string   `json:"name"`
			Controller string   `json:"controller,omitempty"`
			Default    bool     `json:"default"`
			Ingresses  int      `json:"ingresses"`
			Clusters   []string `json:"clusters"`
			Addresses  []string `json:"addresses"`
		}
		byClass := map[string]*controller{}
		for _, class := range classes.Items {
			byClass[class.Name] = &controller{
				Name: class.Name, Controller: class.Spec.Controller, Default: class.Annotations["ingressclass.kubernetes.io/is-default-class"] == "true",
				Clusters: []string{cluster}, Addresses: []string{},
			}
		}
		ingresses, err := clients.Kube.NetworkingV1().Ingresses(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
		if err != nil {
			response.Fail(c, http.StatusBadGateway, "读取 Ingress 失败: "+err.Error())
			return
		}
		for _, ing := range ingresses.Items {
			class := "未指定"
			if ing.Spec.IngressClassName != nil && strings.TrimSpace(*ing.Spec.IngressClassName) != "" {
				class = *ing.Spec.IngressClassName
			}
			ctrl := byClass[class]
			if ctrl == nil {
				ctrl = &controller{Name: class, Clusters: []string{cluster}, Addresses: []string{}}
				byClass[class] = ctrl
			}
			ctrl.Ingresses++
			for _, lb := range ing.Status.LoadBalancer.Ingress {
				address := lb.IP
				if address == "" {
					address = lb.Hostname
				}
				if address != "" && !containsString(ctrl.Addresses, address) {
					ctrl.Addresses = append(ctrl.Addresses, address)
				}
			}
		}
		services, err := clients.Kube.CoreV1().Services(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
		if err == nil {
			for _, service := range services.Items {
				if service.Spec.Type != "LoadBalancer" {
					continue
				}
				for _, lb := range service.Status.LoadBalancer.Ingress {
					address := lb.IP
					if address == "" {
						address = lb.Hostname
					}
					if address == "" {
						continue
					}
					owner := "LoadBalancer/" + service.Namespace + "/" + service.Name
					ctrl := byClass[owner]
					if ctrl == nil {
						ctrl = &controller{Name: owner, Controller: "kubernetes.io/service-loadbalancer", Clusters: []string{cluster}}
						byClass[owner] = ctrl
					}
					if !containsString(ctrl.Addresses, address) {
						ctrl.Addresses = append(ctrl.Addresses, address)
					}
				}
			}
		}
		out := make([]*controller, 0, len(byClass))
		for _, ctrl := range byClass {
			out = append(out, ctrl)
		}
		for i := 0; i < len(out); i++ {
			for j := i + 1; j < len(out); j++ {
				if out[j].Name < out[i].Name {
					out[i], out[j] = out[j], out[i]
				}
			}
		}
		response.OK(c, out)
	})
	return nil
}

func containsString(items []string, value string) bool {
	for _, item := range items {
		if item == value {
			return true
		}
	}
	return false
}

func main() {
	if err := crud.Serve("network", "127.0.0.1:9003", resources, start); err != nil {
		logger.Fatal(err)
	}
}
