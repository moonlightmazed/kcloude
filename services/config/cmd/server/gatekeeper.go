package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

const (
	gatekeeperConstraintsGroup   = "constraints.gatekeeper.sh"
	gatekeeperConstraintsVersion = "v1beta1"
	gatekeeperTemplatesGroup     = "templates.gatekeeper.sh"
	gatekeeperTemplatesVersion   = "v1beta1"
	gatekeeperNotInstalled       = "OPA Gatekeeper 未安装，请先在集群工具中安装"
)

var gvrGatekeeperTemplates = schema.GroupVersionResource{Group: gatekeeperTemplatesGroup, Version: gatekeeperTemplatesVersion, Resource: "constrainttemplates"}

func registerGatekeeperResources(h *server.Hertz) {
	kubeclient.RegisterLiveResource(h, kubeclient.LiveResourceConfig{
		Module: "config", Resource: "gatekeeper-templates",
		GVR: gvrGatekeeperTemplates, Kind: "ConstraintTemplate", Namespaced: false,
		Summary:             gatekeeperTemplateSummary,
		NotInstalledMessage: gatekeeperNotInstalled,
	})
	h.GET("/api/config/gatekeeper-constraints", gatekeeperConstraintsListHandler)
	h.POST("/api/config/gatekeeper-constraints", gatekeeperConstraintsCreateHandler)
	h.GET("/api/config/gatekeeper-constraints/:kind/:name", gatekeeperConstraintsGetHandler)
	h.PUT("/api/config/gatekeeper-constraints/:kind/:name", gatekeeperConstraintsUpdateHandler)
	h.DELETE("/api/config/gatekeeper-constraints/:kind/:name", gatekeeperConstraintsDeleteHandler)
}

func gatekeeperTemplateSummary(object map[string]any, _ string) map[string]any {
	spec, _ := object["spec"].(map[string]any)
	targetKind := ""
	targetGroup := ""
	if crd, ok := spec["crd"].(map[string]any); ok {
		if crdSpec, ok := crd["spec"].(map[string]any); ok {
			if names, ok := crdSpec["names"].(map[string]any); ok {
				if value := strings.TrimSpace(fmt.Sprint(names["kind"])); value != "" && value != "<nil>" {
					targetKind = value
				}
			}
		}
	}
	if target, ok := spec["target"].(map[string]any); ok {
		if targetKind == "" {
			if value := strings.TrimSpace(fmt.Sprint(target["kind"])); value != "" && value != "<nil>" {
				targetKind = value
			}
		}
		if value := strings.TrimSpace(fmt.Sprint(target["group"])); value != "" && value != "<nil>" {
			targetGroup = value
		}
	}
	rego := ""
	if targets, ok := spec["targets"].([]any); ok && len(targets) > 0 {
		for _, item := range targets {
			target, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if value := strings.TrimSpace(fmt.Sprint(target["rego"])); value != "" && value != "<nil>" {
				rego = value
			}
			if targetGroup == "" {
				if value := strings.TrimSpace(fmt.Sprint(target["target"])); value != "" && value != "<nil>" {
					targetGroup = gatekeeperConstraintsGroup
				}
			}
		}
	}
	status := map[string]any{}
	if raw, ok := object["status"].(map[string]any); ok {
		status = raw
	}
	return map[string]any{
		"targetKind": targetKind, "targetGroup": targetGroup,
		"hasRego": rego != "", "createdTemplates": status["created"] == true,
	}
}

func gatekeeperRequestContext(ctx context.Context, c *app.RequestContext) context.Context {
	return middleware.WithIdentityGroups(
		ctx,
		string(c.GetHeader(middleware.HeaderAuthUser)),
		middleware.RolesFromRequest(c),
		middleware.GroupsFromRequest(c),
	)
}

func gatekeeperClients(ctx context.Context, c *app.RequestContext, cluster string) (*kubeclient.Clients, string, error) {
	cluster = strings.TrimSpace(cluster)
	if cluster == "" {
		return nil, "", fmt.Errorf("缺少 cluster 参数")
	}
	requestCtx := gatekeeperRequestContext(ctx, c)
	clients, err := kubeclient.ClientsForClusterFromContext(requestCtx, cluster)
	if err != nil {
		return nil, "", err
	}
	return clients, cluster, nil
}

func gatekeeperConstraintResources(clients *kubeclient.Clients) ([]schema.GroupVersionResource, error) {
	list, err := clients.Kube.Discovery().ServerResourcesForGroupVersion(gatekeeperConstraintsGroup + "/" + gatekeeperConstraintsVersion)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]schema.GroupVersionResource, 0, len(list.APIResources))
	for _, resource := range list.APIResources {
		if strings.Contains(resource.Name, "/") || resource.Kind == "" {
			continue
		}
		out = append(out, schema.GroupVersionResource{Group: gatekeeperConstraintsGroup, Version: gatekeeperConstraintsVersion, Resource: resource.Name})
	}
	return out, nil
}

func gatekeeperConstraintResourceForKind(clients *kubeclient.Clients, kind string) (schema.GroupVersionResource, string, bool, error) {
	kind = strings.TrimSpace(kind)
	list, err := clients.Kube.Discovery().ServerResourcesForGroupVersion(gatekeeperConstraintsGroup + "/" + gatekeeperConstraintsVersion)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return schema.GroupVersionResource{}, "", false, nil
		}
		return schema.GroupVersionResource{}, "", false, err
	}
	for _, resource := range list.APIResources {
		if strings.Contains(resource.Name, "/") {
			continue
		}
		if strings.EqualFold(resource.Kind, kind) || strings.EqualFold(resource.Name, kind) {
			return schema.GroupVersionResource{Group: gatekeeperConstraintsGroup, Version: gatekeeperConstraintsVersion, Resource: resource.Name}, resource.Kind, true, nil
		}
	}
	return schema.GroupVersionResource{}, "", false, nil
}

func gatekeeperConstraintRow(object *unstructured.Unstructured, cluster string) map[string]any {
	raw := object.Object
	spec, _ := raw["spec"].(map[string]any)
	status, _ := raw["status"].(map[string]any)
	enforcementAction := "deny"
	if spec != nil {
		if value := strings.TrimSpace(fmt.Sprint(spec["enforcementAction"])); value != "" && value != "<nil>" {
			enforcementAction = value
		}
	}
	violations := 0
	if status != nil {
		if list, ok := status["violations"].([]any); ok {
			violations = len(list)
		}
	}
	kind := object.GetKind()
	return map[string]any{
		"_id": kind + "/" + object.GetName(), "name": object.GetName(), "kind": kind,
		"apiVersion": object.GetAPIVersion(), "cluster": cluster,
		"enforcementAction": enforcementAction, "violations": violations,
		"created": object.GetCreationTimestamp().Time.Format("2006-01-02 15:04:05"),
		"object":  raw,
	}
}

func gatekeeperConstraintsListHandler(ctx context.Context, c *app.RequestContext) {
	clients, cluster, err := gatekeeperClients(ctx, c, string(c.Query("cluster")))
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	resources, err := gatekeeperConstraintResources(clients)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	if len(resources) == 0 {
		response.Fail(c, http.StatusPreconditionFailed, gatekeeperNotInstalled)
		return
	}
	rows := make([]map[string]any, 0)
	for _, gvr := range resources {
		list, err := clients.Dynamic.Resource(gvr).List(ctx, metav1.ListOptions{})
		if err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			response.Fail(c, http.StatusBadGateway, err.Error())
			return
		}
		for i := range list.Items {
			rows = append(rows, gatekeeperConstraintRow(&list.Items[i], cluster))
		}
	}
	response.List(c, rows, int64(len(rows)), 1, len(rows))
}

func gatekeeperDecodeBody(c *app.RequestContext) (map[string]any, error) {
	raw, err := c.Body()
	if err != nil {
		return nil, fmt.Errorf("读取请求体失败")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	body := map[string]any{}
	if err := decoder.Decode(&body); err != nil || body == nil {
		return nil, fmt.Errorf("请求体必须是 JSON 对象")
	}
	return body, nil
}

func gatekeeperUnstructuredFromBody(body map[string]any, kind, name, namespace string) (*unstructured.Unstructured, error) {
	if raw, ok := body["object"].(map[string]any); ok {
		normalized := normalizeGatekeeperJSON(raw).(map[string]any)
		object := &unstructured.Unstructured{Object: normalized}
		if strings.TrimSpace(object.GetName()) == "" {
			object.SetName(name)
		}
		if strings.TrimSpace(object.GetKind()) == "" {
			object.SetKind(kind)
		}
		if strings.TrimSpace(object.GetAPIVersion()) == "" {
			object.SetAPIVersion(gatekeeperConstraintsGroup + "/" + gatekeeperConstraintsVersion)
		}
		return object, nil
	}
	spec, _ := body["spec"].(map[string]any)
	if spec == nil {
		spec = map[string]any{}
		for key, value := range body {
			switch key {
			case "name", "namespace", "cluster", "kind", "apiVersion", "metadata", "object":
			default:
				spec[key] = value
			}
		}
	}
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": gatekeeperConstraintsGroup + "/" + gatekeeperConstraintsVersion,
		"kind":       kind,
		"metadata":   map[string]any{"name": name},
		"spec":       normalizeGatekeeperJSON(spec),
	}}
	return object, nil
}

func normalizeGatekeeperJSON(value any) any {
	switch typed := value.(type) {
	case json.Number:
		if integer, err := typed.Int64(); err == nil {
			return integer
		}
		if number, err := typed.Float64(); err == nil {
			return number
		}
		return typed.String()
	case map[string]any:
		for key, item := range typed {
			typed[key] = normalizeGatekeeperJSON(item)
		}
		return typed
	case []any:
		for index, item := range typed {
			typed[index] = normalizeGatekeeperJSON(item)
		}
		return typed
	default:
		return value
	}
}

func gatekeeperConstraintsCreateHandler(ctx context.Context, c *app.RequestContext) {
	body, err := gatekeeperDecodeBody(c)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	cluster := strings.TrimSpace(fmt.Sprint(body["cluster"]))
	if value := strings.TrimSpace(string(c.Query("cluster"))); value != "" {
		cluster = value
	}
	clients, cluster, err := gatekeeperClients(ctx, c, cluster)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	kind := strings.TrimSpace(fmt.Sprint(body["kind"]))
	name := strings.TrimSpace(fmt.Sprint(body["name"]))
	if kind == "" || kind == "<nil>" || name == "" || name == "<nil>" {
		response.Fail(c, http.StatusBadRequest, "缺少 kind 或 name")
		return
	}
	gvr, actualKind, ok, err := gatekeeperConstraintResourceForKind(clients, kind)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	if !ok {
		response.Fail(c, http.StatusBadRequest, fmt.Sprintf("Constraint 类型 %s 不存在，请先创建对应 ConstraintTemplate", kind))
		return
	}
	object, err := gatekeeperUnstructuredFromBody(body, actualKind, name, "")
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	created, err := clients.Dynamic.Resource(gvr).Create(ctx, object, metav1.CreateOptions{})
	if err != nil {
		response.Fail(c, liveKubeErrorStatus(err), err.Error())
		return
	}
	response.OK(c, gatekeeperConstraintRow(created, cluster))
}

func gatekeeperConstraintsGetHandler(ctx context.Context, c *app.RequestContext) {
	clients, cluster, err := gatekeeperClients(ctx, c, string(c.Query("cluster")))
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	gvr, kind, ok, err := gatekeeperConstraintResourceForKind(clients, string(c.Param("kind")))
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	if !ok {
		response.Fail(c, http.StatusNotFound, "Constraint 类型不存在")
		return
	}
	object, err := clients.Dynamic.Resource(gvr).Get(ctx, string(c.Param("name")), metav1.GetOptions{})
	if err != nil {
		response.Fail(c, liveKubeErrorStatus(err), err.Error())
		return
	}
	object.SetKind(kind)
	response.OK(c, gatekeeperConstraintRow(object, cluster))
}

func gatekeeperConstraintsUpdateHandler(ctx context.Context, c *app.RequestContext) {
	body, err := gatekeeperDecodeBody(c)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	cluster := strings.TrimSpace(fmt.Sprint(body["cluster"]))
	if value := strings.TrimSpace(string(c.Query("cluster"))); value != "" {
		cluster = value
	}
	clients, cluster, err := gatekeeperClients(ctx, c, cluster)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	gvr, kind, ok, err := gatekeeperConstraintResourceForKind(clients, string(c.Param("kind")))
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	if !ok {
		response.Fail(c, http.StatusNotFound, "Constraint 类型不存在")
		return
	}
	name := string(c.Param("name"))
	existing, err := clients.Dynamic.Resource(gvr).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		response.Fail(c, liveKubeErrorStatus(err), err.Error())
		return
	}
	object, err := gatekeeperUnstructuredFromBody(body, kind, name, "")
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	object.SetName(name)
	object.SetKind(kind)
	object.SetAPIVersion(gatekeeperConstraintsGroup + "/" + gatekeeperConstraintsVersion)
	object.SetResourceVersion(existing.GetResourceVersion())
	updated, err := clients.Dynamic.Resource(gvr).Update(ctx, object, metav1.UpdateOptions{})
	if err != nil {
		response.Fail(c, liveKubeErrorStatus(err), err.Error())
		return
	}
	response.OK(c, gatekeeperConstraintRow(updated, cluster))
}

func gatekeeperConstraintsDeleteHandler(ctx context.Context, c *app.RequestContext) {
	clients, _, err := gatekeeperClients(ctx, c, string(c.Query("cluster")))
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	gvr, _, ok, err := gatekeeperConstraintResourceForKind(clients, string(c.Param("kind")))
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	if !ok {
		response.Fail(c, http.StatusNotFound, "Constraint 类型不存在")
		return
	}
	if err := clients.Dynamic.Resource(gvr).Delete(ctx, string(c.Param("name")), metav1.DeleteOptions{}); err != nil {
		response.Fail(c, liveKubeErrorStatus(err), err.Error())
		return
	}
	response.OK(c, map[string]any{"deleted": true})
}

func liveKubeErrorStatus(err error) int {
	switch {
	case apierrors.IsForbidden(err):
		return http.StatusForbidden
	case apierrors.IsUnauthorized(err):
		return http.StatusUnauthorized
	case apierrors.IsNotFound(err):
		return http.StatusNotFound
	case apierrors.IsConflict(err), apierrors.IsAlreadyExists(err):
		return http.StatusConflict
	case apierrors.IsBadRequest(err), apierrors.IsInvalid(err):
		return http.StatusBadRequest
	default:
		return http.StatusBadGateway
	}
}
