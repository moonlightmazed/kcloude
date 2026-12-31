package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

func networkSystemSetting(ctx context.Context, key string) string {
	target := strings.TrimRight(config.Get("SVC_SYSTEM", "http://127.0.0.1:9011"), "/") + "/internal/settings?key=" + url.QueryEscape(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return ""
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return ""
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	var parsed struct {
		Data struct {
			Value any `json:"value"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &parsed) != nil || parsed.Data.Value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(parsed.Data.Value))
}

func ingressDefaultDomain(ctx context.Context, name, namespace string) string {
	suffix := networkSystemSetting(ctx, "ingress-ip-domain")
	if suffix == "" {
		raw := networkSystemSetting(ctx, "server-url")
		if parsed, err := url.Parse(raw); err == nil && parsed.Hostname() != "" {
			suffix = parsed.Hostname()
		}
	}
	suffix = strings.Trim(strings.TrimSpace(suffix), ".")
	if suffix == "" {
		return ""
	}
	return name + "." + namespace + "." + suffix
}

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
	h.Use(istioFeatureMiddleware())
	registerIstioLiveResources(h)
	h.GET("/api/network/services/:id/endpoints", func(ctx context.Context, c *app.RequestContext) {
		id, err := strconv.ParseUint(strings.TrimSpace(string(c.Param("id"))), 10, 64)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, "无效的 Service ID")
			return
		}
		var raw []byte
		if err := conn.QueryRowContext(ctx, "SELECT data FROM `network_services` WHERE id = ?", id).Scan(&raw); err != nil {
			response.Fail(c, http.StatusNotFound, "Service 不存在")
			return
		}
		record := map[string]any{}
		if err := json.Unmarshal(raw, &record); err != nil {
			response.Fail(c, http.StatusInternalServerError, "Service 数据异常")
			return
		}
		cluster := valueString(record["cluster"])
		namespace := valueString(record["namespace"])
		name := valueString(record["name"])
		clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
		if err != nil {
			response.Fail(c, http.StatusBadGateway, "连接集群失败: "+err.Error())
			return
		}
		endpoints := make([]map[string]any, 0)
		addresses := make([]string, 0)
		ports := make([]map[string]any, 0)
		if ep, err := clients.Kube.CoreV1().Endpoints(namespace).Get(ctx, name, metav1.GetOptions{}); err == nil {
			for _, subset := range ep.Subsets {
				for _, addr := range subset.Addresses {
					addresses = append(addresses, addr.IP)
					endpoints = append(endpoints, map[string]any{"ip": addr.IP, "nodeName": addr.NodeName, "ready": true})
				}
				for _, addr := range subset.NotReadyAddresses {
					addresses = append(addresses, addr.IP)
					endpoints = append(endpoints, map[string]any{"ip": addr.IP, "nodeName": addr.NodeName, "ready": false})
				}
				for _, port := range subset.Ports {
					ports = append(ports, map[string]any{"name": port.Name, "port": port.Port, "protocol": string(port.Protocol)})
				}
			}
		}
		slices, _ := clients.Kube.DiscoveryV1().EndpointSlices(namespace).List(ctx, metav1.ListOptions{LabelSelector: "kubernetes.io/service-name=" + name})
		if slices != nil {
			for _, slice := range slices.Items {
				for _, endpoint := range slice.Endpoints {
					ready := endpoint.Conditions.Ready == nil || *endpoint.Conditions.Ready
					for _, addr := range endpoint.Addresses {
						if !containsString(addresses, addr) {
							addresses = append(addresses, addr)
						}
						endpoints = append(endpoints, map[string]any{"ip": addr, "nodeName": endpoint.NodeName, "ready": ready})
					}
				}
				for _, port := range slice.Ports {
					if port.Port == nil {
						continue
					}
					ports = append(ports, map[string]any{"name": valueString(port.Name), "port": *port.Port, "protocol": valueString(port.Protocol)})
				}
			}
		}
		public := make([]string, 0)
		if svc, err := clients.Kube.CoreV1().Services(namespace).Get(ctx, name, metav1.GetOptions{}); err == nil {
			switch svc.Spec.Type {
			case "NodePort":
				for _, port := range svc.Spec.Ports {
					if port.NodePort > 0 {
						public = append(public, fmt.Sprintf("NodePort:%d", port.NodePort))
					}
				}
			case "LoadBalancer":
				for _, lb := range svc.Status.LoadBalancer.Ingress {
					addr := lb.IP
					if addr == "" {
						addr = lb.Hostname
					}
					if addr != "" {
						public = append(public, addr)
					}
				}
			case "ExternalName":
				public = append(public, svc.Spec.ExternalName)
			}
		}
		response.OK(c, map[string]any{
			"service":   map[string]any{"id": id, "cluster": cluster, "namespace": namespace, "name": name},
			"addresses": addresses, "endpoints": endpoints, "ports": ports, "publicEndpoints": public,
		})
	})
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
