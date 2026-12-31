package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/response"
)

var (
	crdGVR        = schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}
	apiServiceGVR = schema.GroupVersionResource{Group: "apiregistration.k8s.io", Version: "v1", Resource: "apiservices"}
)

func crdClients(ctx context.Context, c *app.RequestContext) (*kubeclient.Clients, string, error) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	if cluster == "" {
		var body struct {
			Cluster string `json:"cluster"`
		}
		raw, _ := c.Body()
		if len(raw) > 0 && json.Unmarshal(raw, &body) == nil {
			cluster = strings.TrimSpace(body.Cluster)
		}
	}
	if cluster == "" {
		return nil, "", fmt.Errorf("缺少 cluster 参数")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	return clients, cluster, err
}

func crdListHandler(ctx context.Context, c *app.RequestContext) {
	clients, _, err := crdClients(ctx, c)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	list, err := clients.Dynamic.Resource(crdGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		response.Fail(c, http.StatusBadGateway, "读取 CRD 失败: "+err.Error())
		return
	}
	items := make([]map[string]any, 0, len(list.Items))
	for _, item := range list.Items {
		record := map[string]any{
			"name": item.GetName(), "group": nestedString(item.Object, "spec", "group"),
			"kind":     nestedString(item.Object, "spec", "names", "kind"),
			"plural":   nestedString(item.Object, "spec", "names", "plural"),
			"scope":    nestedString(item.Object, "spec", "scope"),
			"versions": crdVersions(item.Object), "created": item.GetCreationTimestamp().Time,
			"labels": item.GetLabels(), "annotations": item.GetAnnotations(),
		}
		items = append(items, record)
	}
	response.OK(c, map[string]any{"items": items, "total": len(items)})
}

func nestedString(obj map[string]any, fields ...string) string {
	var current any = obj
	for _, field := range fields {
		m, ok := current.(map[string]any)
		if !ok {
			return ""
		}
		current = m[field]
	}
	if current == nil {
		return ""
	}
	return fmt.Sprint(current)
}

func crdVersions(obj map[string]any) []string {
	versions, _ := obj["spec"].(map[string]any)["versions"].([]any)
	out := make([]string, 0, len(versions))
	for _, item := range versions {
		if m, ok := item.(map[string]any); ok {
			if name := targetName(m["name"]); name != "" {
				out = append(out, name)
			}
		}
	}
	return out
}

func crdGetHandler(ctx context.Context, c *app.RequestContext) {
	clients, _, err := crdClients(ctx, c)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(string(c.Param("name")))
	item, err := clients.Dynamic.Resource(crdGVR).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		response.Fail(c, http.StatusNotFound, "CRD 不存在")
		return
	}
	if err != nil {
		response.Fail(c, http.StatusBadGateway, "读取 CRD 失败: "+err.Error())
		return
	}
	response.OK(c, item.Object)
}

func crdWriteHandler(ctx context.Context, c *app.RequestContext) {
	clients, _, err := crdClients(ctx, c)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	body := map[string]any{}
	raw, _ := c.Body()
	if len(raw) == 0 || json.Unmarshal(raw, &body) != nil {
		response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
		return
	}
	name := strings.TrimSpace(string(c.Param("name")))
	if name == "" {
		metadata, _ := body["metadata"].(map[string]any)
		name = targetName(metadata["name"])
	}
	if name == "" {
		response.Fail(c, http.StatusBadRequest, "缺少 CRD 名称")
		return
	}
	body["apiVersion"] = "apiextensions.k8s.io/v1"
	body["kind"] = "CustomResourceDefinition"
	metadata, _ := body["metadata"].(map[string]any)
	if metadata == nil {
		metadata = map[string]any{}
		body["metadata"] = metadata
	}
	metadata["name"] = name
	object := &unstructured.Unstructured{Object: body}
	if string(c.Request.Method()) == http.MethodPost {
		created, err := clients.Dynamic.Resource(crdGVR).Create(ctx, object, metav1.CreateOptions{})
		if err != nil {
			response.Fail(c, http.StatusBadRequest, "创建 CRD 失败: "+err.Error())
			return
		}
		response.Created(c, created.Object)
		return
	}
	existing, err := clients.Dynamic.Resource(crdGVR).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		response.Fail(c, http.StatusNotFound, "CRD 不存在")
		return
	}
	object.SetResourceVersion(existing.GetResourceVersion())
	updated, err := clients.Dynamic.Resource(crdGVR).Update(ctx, object, metav1.UpdateOptions{})
	if err != nil {
		response.Fail(c, http.StatusBadRequest, "更新 CRD 失败: "+err.Error())
		return
	}
	response.OK(c, updated.Object)
}

func crdDeleteHandler(ctx context.Context, c *app.RequestContext) {
	clients, _, err := crdClients(ctx, c)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(string(c.Param("name")))
	existing, err := clients.Dynamic.Resource(crdGVR).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		response.Fail(c, http.StatusNotFound, "CRD 不存在")
		return
	}
	if err != nil {
		response.Fail(c, http.StatusBadGateway, "读取 CRD 失败: "+err.Error())
		return
	}
	group := nestedString(existing.Object, "spec", "group")
	version := ""
	if versions := crdVersions(existing.Object); len(versions) > 0 {
		version = versions[0]
	}
	resource := nestedString(existing.Object, "spec", "names", "plural")
	cascade := strings.ToLower(strings.TrimSpace(string(c.Query("cascade"))))
	if cascade == "" {
		body := map[string]any{}
		raw, _ := c.Body()
		_ = json.Unmarshal(raw, &body)
		cascade = strings.ToLower(strings.TrimSpace(targetName(body["cascade"])))
	}
	if cascade == "" {
		cascade = strings.ToLower(strings.TrimSpace(string(c.GetHeader("X-Cascade"))))
	}
	if cascade == "" {
		response.Fail(c, http.StatusPreconditionFailed, "删除 CRD 必须显式指定 cascade=delete 或 cascade=orphan")
		return
	}
	if cascade != "delete" && cascade != "orphan" {
		response.Fail(c, http.StatusBadRequest, "cascade 只能是 delete 或 orphan")
		return
	}
	if cascade == "delete" && group != "" && version != "" && resource != "" {
		gvr := schema.GroupVersionResource{Group: group, Version: version, Resource: resource}
		if list, listErr := clients.Dynamic.Resource(gvr).Namespace("").List(ctx, metav1.ListOptions{}); listErr == nil {
			for _, item := range list.Items {
				if err := clients.Dynamic.Resource(gvr).Namespace(item.GetNamespace()).Delete(ctx, item.GetName(), metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
					response.Fail(c, http.StatusBadGateway, "删除 CR 失败: "+err.Error())
					return
				}
			}
		} else if listCluster, clusterErr := clients.Dynamic.Resource(gvr).List(ctx, metav1.ListOptions{}); clusterErr == nil {
			for _, item := range listCluster.Items {
				if err := clients.Dynamic.Resource(gvr).Delete(ctx, item.GetName(), metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
					response.Fail(c, http.StatusBadGateway, "删除 CR 失败: "+err.Error())
					return
				}
			}
		}
	}
	options := metav1.DeleteOptions{}
	if cascade == "orphan" {
		policy := metav1.DeletePropagationOrphan
		options.PropagationPolicy = &policy
	} else {
		policy := metav1.DeletePropagationBackground
		options.PropagationPolicy = &policy
	}
	if err := clients.Dynamic.Resource(crdGVR).Delete(ctx, name, options); err != nil {
		response.Fail(c, http.StatusBadGateway, "删除 CRD 失败: "+err.Error())
		return
	}
	response.OK(c, map[string]any{"deleted": true, "name": name, "cascade": cascade})
}

func apiServiceListHandler(ctx context.Context, c *app.RequestContext) {
	clients, _, err := crdClients(ctx, c)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	list, err := clients.Dynamic.Resource(apiServiceGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		response.Fail(c, http.StatusBadGateway, "读取 APIService 失败: "+err.Error())
		return
	}
	items := make([]map[string]any, 0, len(list.Items))
	for _, item := range list.Items {
		available := false
		reason := ""
		message := ""
		if conditions, ok := item.Object["status"].(map[string]any)["conditions"].([]any); ok {
			for _, rawCondition := range conditions {
				if condition, ok := rawCondition.(map[string]any); ok && targetName(condition["type"]) == "Available" {
					available = strings.EqualFold(targetName(condition["status"]), "True")
					reason = targetName(condition["reason"])
					message = targetName(condition["message"])
				}
			}
		}
		items = append(items, map[string]any{
			"name": item.GetName(), "group": nestedString(item.Object, "spec", "group"),
			"version": nestedString(item.Object, "spec", "version"), "available": available,
			"reason": reason, "message": message,
		})
	}
	response.OK(c, map[string]any{"items": items, "total": len(items)})
}

var _ = types.MergePatchType
