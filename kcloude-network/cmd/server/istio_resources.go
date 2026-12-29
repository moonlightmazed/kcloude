package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"kcloude/kcloude-common/config"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

var (
	gvrIstioVirtualServices  = schema.GroupVersionResource{Group: "networking.istio.io", Version: "v1beta1", Resource: "virtualservices"}
	gvrIstioDestinationRules = schema.GroupVersionResource{Group: "networking.istio.io", Version: "v1beta1", Resource: "destinationrules"}
)

func registerIstioLiveResources(h *server.Hertz) {
	kubeclient.RegisterLiveResource(h, kubeclient.LiveResourceConfig{
		Module: "network", Resource: "istio-virtual-services",
		GVR: gvrIstioVirtualServices, Kind: "VirtualService", Namespaced: true,
		Summary:             istioVirtualServiceSummary,
		NotInstalledMessage: "Istio 未安装，请先在集群工具中安装 Istio",
	})
	kubeclient.RegisterLiveResource(h, kubeclient.LiveResourceConfig{
		Module: "network", Resource: "istio-destination-rules",
		GVR: gvrIstioDestinationRules, Kind: "DestinationRule", Namespaced: true,
		Summary:             istioDestinationRuleSummary,
		NotInstalledMessage: "Istio 未安装，请先在集群工具中安装 Istio",
	})
}

func istioFeatureEnabled(ctx context.Context) bool {
	target := strings.TrimRight(config.Get("SVC_SYSTEM", "http://127.0.0.1:9011"), "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target+"/internal/features?name=istio-virtual-service-ui", nil)
	if err != nil {
		return false
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return false
	}
	var parsed struct {
		Data struct {
			Value bool `json:"value"`
		} `json:"data"`
	}
	if json.NewDecoder(resp.Body).Decode(&parsed) != nil {
		return false
	}
	return parsed.Data.Value
}

func istioFeatureMiddleware() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		path := string(c.Request.URI().Path())
		if strings.HasPrefix(path, "/api/network/istio-") && !istioFeatureEnabled(ctx) {
			response.Fail(c, http.StatusPreconditionFailed, "Feature istio-virtual-service-ui 未开启，无法使用 Istio VirtualService/DestinationRule 页面")
			c.Abort()
			return
		}
		c.Next(ctx)
	}
}

func istioVirtualServiceSummary(object map[string]any, _ string) map[string]any {
	spec, _ := object["spec"].(map[string]any)
	hosts := []string{}
	if list, ok := spec["hosts"].([]any); ok {
		for _, item := range list {
			hosts = append(hosts, fmt.Sprint(item))
		}
	}
	gateways := []string{}
	if list, ok := spec["gateways"].([]any); ok {
		for _, item := range list {
			gateways = append(gateways, fmt.Sprint(item))
		}
	}
	return map[string]any{
		"hosts": strings.Join(hosts, ", "), "gateways": strings.Join(gateways, ", "),
		"httpRoutes": lenAnySlice(spec["http"]), "tcpRoutes": lenAnySlice(spec["tcp"]), "tlsRoutes": lenAnySlice(spec["tls"]),
	}
}

func istioDestinationRuleSummary(object map[string]any, _ string) map[string]any {
	spec, _ := object["spec"].(map[string]any)
	host := ""
	if spec != nil {
		host = fmt.Sprint(spec["host"])
		if host == "<nil>" {
			host = ""
		}
	}
	trafficPolicy := "默认"
	if policy, ok := spec["trafficPolicy"].(map[string]any); ok && policy != nil {
		if connectionPool, ok := policy["connectionPool"].(map[string]any); ok && connectionPool != nil {
			trafficPolicy = "自定义连接池"
		} else if outlier, ok := policy["outlierDetection"].(map[string]any); ok && outlier != nil {
			trafficPolicy = "异常检测"
		} else {
			trafficPolicy = "自定义"
		}
	}
	subsets := lenAnySlice(spec["subsets"])
	return map[string]any{"host": host, "trafficPolicy": trafficPolicy, "subsets": subsets}
}

func lenAnySlice(value any) int {
	if list, ok := value.([]any); ok {
		return len(list)
	}
	return 0
}
