package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"

	"kcloude/kcloude-common/config"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

type genericManifest struct {
	APIVersion   string
	Kind         string
	Name         string
	Namespace    string
	Group        string
	Version      string
	ResourceHint string
	Object       map[string]any
}

func parseGenericManifests(raw string) ([]genericManifest, error) {
	decoder := utilyaml.NewYAMLOrJSONDecoder(strings.NewReader(raw), 4096)
	out := make([]genericManifest, 0)
	for {
		object := map[string]any{}
		if err := decoder.Decode(&object); err != nil {
			if err == io.EOF {
				break
			}
			return nil, fmt.Errorf("解析 YAML 失败: %w", err)
		}
		if len(object) == 0 {
			continue
		}
		apiVersion := strings.TrimSpace(targetName(object["apiVersion"]))
		kind := strings.TrimSpace(targetName(object["kind"]))
		metadata, _ := object["metadata"].(map[string]any)
		name := strings.TrimSpace(targetName(metadata["name"]))
		namespace := strings.TrimSpace(targetName(metadata["namespace"]))
		if apiVersion == "" || kind == "" || name == "" {
			return nil, fmt.Errorf("YAML 资源缺少 apiVersion/kind/metadata.name")
		}
		group, version := "", apiVersion
		if i := strings.Index(apiVersion, "/"); i >= 0 {
			group, version = apiVersion[:i], apiVersion[i+1:]
		}
		out = append(out, genericManifest{
			APIVersion: apiVersion, Kind: kind, Name: name, Namespace: namespace,
			Group: group, Version: version, ResourceHint: strings.ToLower(kind), Object: object,
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("YAML 中没有 Kubernetes 资源")
	}
	return out, nil
}

func genericProtectedNamespaceName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "local", "fleet-local":
		return true
	default:
		return false
	}
}

func genericManifestAllowed(kind, namespace string, admin bool) error {
	if admin {
		return nil
	}
	if kubeclient.PlatformAdminOnlyKind(kind) {
		return fmt.Errorf("非管理员不允许通过通用资源接口写 %s", kind)
	}
	if kubeclient.IsProtectedNamespace(namespace) {
		return fmt.Errorf("系统命名空间 %s 只允许管理员修改", namespace)
	}
	return nil
}

func genericManagedRBACKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "role", "rolebinding", "clusterrole", "clusterrolebinding":
		return true
	}
	return false
}

func genericManagedRBACProtected(ctx context.Context, clients *kubeclient.Clients, meta genericResourceMeta, namespace, name string) (bool, error) {
	if !genericManagedRBACKind(meta.Kind) {
		return false, nil
	}
	var object *unstructured.Unstructured
	var err error
	if meta.Namespaced {
		object, err = clients.Dynamic.Resource(meta.GVR).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	} else {
		object, err = clients.Dynamic.Resource(meta.GVR).Get(ctx, name, metav1.GetOptions{})
	}
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	labels := object.GetLabels()
	return strings.EqualFold(strings.TrimSpace(labels["kcloude.io/managed"]), "true"), nil
}

func genericProjectPolicyKind(kind string) bool {
	return strings.EqualFold(strings.TrimSpace(kind), "ResourceQuota") ||
		strings.EqualFold(strings.TrimSpace(kind), "LimitRange")
}

func genericProjectPolicyNameProtected(name string) bool {
	name = strings.TrimSpace(name)
	return strings.HasPrefix(name, "kcloude-project-") ||
		strings.HasPrefix(name, "kcloude-container-default-")
}

// genericProjectPolicyWriteAllowed keeps the Project quota/default LimitRange
// reconciler authoritative for both the typed APIs and the generic YAML
// resource browser. Admins also use the project configuration APIs to change
// these controller-owned objects, so there is one mutation path and one audit
// trail.
func genericProjectPolicyWriteAllowed(meta genericResourceMeta, object map[string]any) error {
	if !genericProjectPolicyKind(meta.Kind) {
		return nil
	}
	metadata, _ := object["metadata"].(map[string]any)
	name := strings.TrimSpace(targetName(metadata["name"]))
	if genericProjectPolicyNameProtected(name) {
		return fmt.Errorf("%s %s 由 Project 配额与默认 LimitRange 控制器管理，请通过项目配额配置修改", meta.Kind, name)
	}
	if labels, ok := metadata["labels"].(map[string]any); ok {
		if _, exists := labels["kcloude.io/project-id"]; exists {
			return fmt.Errorf("%s %s 由 Project 配额控制器管理，不能通过通用资源接口修改或删除", meta.Kind, name)
		}
		if _, exists := labels["kcloude.io/quota-scope"]; exists {
			return fmt.Errorf("%s %s 由 Project 配额控制器管理，不能通过通用资源接口修改或删除", meta.Kind, name)
		}
	}
	if annotations, ok := metadata["annotations"].(map[string]any); ok {
		if _, exists := annotations["field.cattle.io/resourceQuota"]; exists {
			return fmt.Errorf("%s %s 携带 Project 配额请求注解，不能通过通用资源接口修改或删除", meta.Kind, name)
		}
	}
	return nil
}

func genericProjectPolicyGuard(meta genericResourceMeta, object map[string]any, targetName string) error {
	if !genericProjectPolicyKind(meta.Kind) {
		return nil
	}
	if genericProjectPolicyNameProtected(targetName) {
		return fmt.Errorf("%s %s 由 Project 配额与默认 LimitRange 控制器管理，请通过项目配额配置修改", meta.Kind, targetName)
	}
	return genericProjectPolicyWriteAllowed(meta, object)
}

func genericProjectPolicyExistingProtected(ctx context.Context, clients *kubeclient.Clients, meta genericResourceMeta, namespace, name string) (bool, error) {
	if !genericProjectPolicyKind(meta.Kind) {
		return false, nil
	}
	var object *unstructured.Unstructured
	var err error
	if meta.Namespaced {
		object, err = clients.Dynamic.Resource(meta.GVR).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	} else {
		object, err = clients.Dynamic.Resource(meta.GVR).Get(ctx, name, metav1.GetOptions{})
	}
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return genericProjectPolicyWriteAllowed(meta, object.Object) != nil, nil
}

func diffGenericObjects(before, after map[string]any, prefix string) []map[string]any {
	changes := make([]map[string]any, 0)
	keys := map[string]bool{}
	for k := range before {
		keys[k] = true
	}
	for k := range after {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	for _, key := range sorted {
		path := key
		if prefix != "" {
			path = prefix + "." + key
		}
		left, hasLeft := before[key]
		right, hasRight := after[key]
		leftMap, leftIsMap := left.(map[string]any)
		rightMap, rightIsMap := right.(map[string]any)
		if leftIsMap && rightIsMap {
			changes = append(changes, diffGenericObjects(leftMap, rightMap, path)...)
			continue
		}
		leftRaw, _ := json.Marshal(left)
		rightRaw, _ := json.Marshal(right)
		if hasLeft == hasRight && bytes.Equal(leftRaw, rightRaw) {
			continue
		}
		changes = append(changes, map[string]any{
			"path": path, "before": left, "after": right,
			"removed": !hasRight, "added": !hasLeft,
		})
	}
	return changes
}

func genericGroup(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.EqualFold(raw, "core") {
		return ""
	}
	return raw
}

type genericResourceMeta struct {
	GVR        schema.GroupVersionResource
	Kind       string
	Namespaced bool
	Verbs      []string
}

func discoverGenericResource(ctx context.Context, clients *kubeclient.Clients, group, version, resource string) (genericResourceMeta, error) {
	apiVersion := version
	if group != "" {
		apiVersion = group + "/" + version
	}
	resources, err := clients.Kube.Discovery().ServerResourcesForGroupVersion(apiVersion)
	if err != nil {
		return genericResourceMeta{}, err
	}
	for _, item := range resources.APIResources {
		if item.Name == resource && !strings.Contains(item.Name, "/") {
			return genericResourceMeta{
				GVR:  schema.GroupVersionResource{Group: group, Version: version, Resource: resource},
				Kind: item.Kind, Namespaced: item.Namespaced, Verbs: append([]string(nil), item.Verbs...),
			}, nil
		}
	}
	return genericResourceMeta{}, fmt.Errorf("集群不存在资源 %s/%s %s", group, version, resource)
}

func discoverGenericResourceByKind(ctx context.Context, clients *kubeclient.Clients, apiVersion, kind string) (genericResourceMeta, error) {
	resources, err := clients.Kube.Discovery().ServerResourcesForGroupVersion(apiVersion)
	if err != nil {
		return genericResourceMeta{}, err
	}
	for _, item := range resources.APIResources {
		if item.Kind == kind && !strings.Contains(item.Name, "/") {
			group, version := "", apiVersion
			if i := strings.Index(apiVersion, "/"); i >= 0 {
				group, version = apiVersion[:i], apiVersion[i+1:]
			}
			return genericResourceMeta{
				GVR:  schema.GroupVersionResource{Group: group, Version: version, Resource: item.Name},
				Kind: item.Kind, Namespaced: item.Namespaced, Verbs: append([]string(nil), item.Verbs...),
			}, nil
		}
	}
	return genericResourceMeta{}, fmt.Errorf("集群不存在资源类型 %s %s", apiVersion, kind)
}

func genericClients(ctx context.Context, c *app.RequestContext, cluster string) (*kubeclient.Clients, error) {
	ctx = middleware.WithIdentityGroups(ctx, string(c.GetHeader(middleware.HeaderAuthUser)), middleware.RolesFromRequest(c), middleware.GroupsFromRequest(c))
	if cluster == "" {
		return nil, fmt.Errorf("缺少 cluster 参数")
	}
	return kubeclient.ClientsForClusterFromContext(ctx, cluster)
}

func genericDiscoveryHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	clients, err := genericClients(ctx, c, cluster)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, "读取集群 discovery 失败: "+err.Error())
		return
	}
	_, resourceLists, err := clients.Kube.Discovery().ServerGroupsAndResources()
	if err != nil && len(resourceLists) == 0 {
		response.Fail(c, http.StatusBadGateway, "读取集群 discovery 失败: "+err.Error())
		return
	}
	entries := make([]map[string]any, 0)
	for _, list := range resourceLists {
		group, version := "", list.GroupVersion
		if i := strings.Index(list.GroupVersion, "/"); i >= 0 {
			group, version = list.GroupVersion[:i], list.GroupVersion[i+1:]
		}
		for _, res := range list.APIResources {
			if strings.Contains(res.Name, "/") {
				continue
			}
			entries = append(entries, map[string]any{
				"group": group, "version": version, "resource": res.Name, "kind": res.Kind,
				"namespaced": res.Namespaced, "verbs": res.Verbs, "shortNames": res.ShortNames,
				"categories": res.Categories,
			})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		left := targetName(entries[i]["group"]) + "/" + targetName(entries[i]["version"]) + "/" + targetName(entries[i]["resource"])
		right := targetName(entries[j]["group"]) + "/" + targetName(entries[j]["version"]) + "/" + targetName(entries[j]["resource"])
		return left < right
	})
	response.OK(c, map[string]any{"items": entries, "total": len(entries)})
}

func genericOpenAPIHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	clients, err := genericClients(ctx, c, cluster)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	group := genericGroup(c.Param("group"))
	version := strings.TrimSpace(c.Param("version"))
	key := "apis/" + group + "/" + version
	if group == "" {
		key = "api/" + version
	}
	paths, err := clients.Kube.Discovery().OpenAPIV3().Paths()
	if err != nil {
		response.Fail(c, http.StatusBadGateway, "读取 OpenAPI schema 失败: "+err.Error())
		return
	}
	gv, ok := paths[key]
	if !ok {
		response.Fail(c, http.StatusNotFound, "该 API Group/Version 没有 OpenAPI v3 schema")
		return
	}
	raw, err := gv.Schema("application/json")
	if err != nil {
		response.Fail(c, http.StatusBadGateway, "读取 OpenAPI schema 失败: "+err.Error())
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", raw)
}

func genericListHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	clients, err := genericClients(ctx, c, cluster)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	group := genericGroup(c.Param("group"))
	version := strings.TrimSpace(c.Param("version"))
	resource := strings.TrimSpace(c.Param("resource"))
	meta, err := discoverGenericResource(ctx, clients, group, version, resource)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	namespace := strings.TrimSpace(string(c.Query("namespace")))
	allowedNamespaces, restrictedNamespaces := middleware.NamespaceScopeFromRequest(c)
	if meta.Namespaced && namespace != "" && restrictedNamespaces && !allowedNamespaces[namespace] {
		response.Fail(c, http.StatusForbidden, "当前账号无权访问命名空间 "+namespace)
		return
	}
	options := metav1.ListOptions{
		LabelSelector: strings.TrimSpace(string(c.Query("labelSelector"))),
		FieldSelector: strings.TrimSpace(string(c.Query("fieldSelector"))),
	}
	var list *unstructured.UnstructuredList
	if meta.Namespaced && namespace != "" {
		list, err = clients.Dynamic.Resource(meta.GVR).Namespace(namespace).List(ctx, options)
	} else if meta.Namespaced {
		list, err = clients.Dynamic.Resource(meta.GVR).Namespace(metav1.NamespaceAll).List(ctx, options)
	} else {
		list, err = clients.Dynamic.Resource(meta.GVR).List(ctx, options)
	}
	if err != nil {
		writeKubeError(c, err)
		return
	}
	items := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		object := list.Items[i].Object
		if meta.Namespaced && restrictedNamespaces {
			metadata, _ := object["metadata"].(map[string]any)
			if !allowedNamespaces[targetName(metadata["namespace"])] {
				continue
			}
		}
		items = append(items, kubeclient.RedactKubernetesObject(meta.Kind, object))
	}
	response.OK(c, map[string]any{"items": items, "total": len(items), "kind": meta.Kind, "namespaced": meta.Namespaced})
}

func genericItemHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	clients, err := genericClients(ctx, c, cluster)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	group := genericGroup(c.Param("group"))
	version := strings.TrimSpace(c.Param("version"))
	resource := strings.TrimSpace(c.Param("resource"))
	name := strings.TrimSpace(c.Param("name"))
	meta, err := discoverGenericResource(ctx, clients, group, version, resource)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	namespace := strings.TrimSpace(string(c.Query("namespace")))
	if meta.Namespaced {
		if namespace == "" {
			namespace = "default"
		}
		allowed, restricted := middleware.NamespaceScopeFromRequest(c)
		if restricted && !allowed[namespace] {
			response.Fail(c, http.StatusForbidden, "当前账号无权访问命名空间 "+namespace)
			return
		}
	}
	method := strings.ToUpper(string(c.Request.Method()))
	admin := middleware.IsAdminRequest(c)
	resourceClient := clients.Dynamic.Resource(meta.GVR)
	switch method {
	case http.MethodGet:
		var object *unstructured.Unstructured
		if meta.Namespaced {
			object, err = clients.Dynamic.Resource(meta.GVR).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
		} else {
			object, err = resourceClient.Get(ctx, name, metav1.GetOptions{})
		}
		if err != nil {
			writeKubeError(c, err)
			return
		}
		response.OK(c, kubeclient.RedactKubernetesObject(meta.Kind, object.Object))
	case http.MethodPost:
		body := map[string]any{}
		rawBody, bodyErr := c.Body()
		if bodyErr != nil || json.Unmarshal(rawBody, &body) != nil {
			response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
			return
		}
		if err := genericProjectPolicyGuard(meta, body, name); err != nil {
			response.Fail(c, http.StatusForbidden, err.Error())
			return
		}
		object, err := writeGenericObject(ctx, clients, meta, namespace, name, body, true, admin, false)
		if err != nil {
			writeKubeError(c, err)
			return
		}
		auditGenericWrite(string(c.GetHeader(middleware.HeaderAuthUser)), cluster, "create", resource, namespace, name, meta.Kind, "成功")
		response.Created(c, kubeclient.RedactKubernetesObject(meta.Kind, object.Object))
	case http.MethodPut, http.MethodPatch:
		body := map[string]any{}
		rawBody, bodyErr := c.Body()
		if bodyErr != nil || json.Unmarshal(rawBody, &body) != nil {
			response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
			return
		}
		if err := genericProjectPolicyGuard(meta, body, name); err != nil {
			response.Fail(c, http.StatusForbidden, err.Error())
			return
		}
		if managed, managedErr := genericManagedRBACProtected(ctx, clients, meta, namespace, name); managedErr != nil {
			writeKubeError(c, managedErr)
			return
		} else if managed {
			response.Fail(c, http.StatusForbidden, "该下游 RBAC 资源由平台托管（kcloude.io/managed=true），不能通过通用资源接口修改")
			return
		}
		protected, err := genericProjectPolicyExistingProtected(ctx, clients, meta, namespace, name)
		if err != nil {
			writeKubeError(c, err)
			return
		}
		if protected {
			response.Fail(c, http.StatusForbidden, "该策略对象由 Project 配额与默认 LimitRange 控制器管理，不能通过通用资源接口修改")
			return
		}
		object, err := writeGenericObject(ctx, clients, meta, namespace, name, body, false, admin, method == http.MethodPatch)
		if err != nil {
			writeKubeError(c, err)
			return
		}
		auditGenericWrite(string(c.GetHeader(middleware.HeaderAuthUser)), cluster, "update", resource, namespace, name, meta.Kind, "成功")
		response.OK(c, kubeclient.RedactKubernetesObject(meta.Kind, object.Object))
	case http.MethodDelete:
		if strings.EqualFold(meta.Kind, "Namespace") && genericProtectedNamespaceName(name) {
			response.Fail(c, http.StatusForbidden, "命名空间 "+name+" 受保护，不允许删除")
			return
		}
		if err := genericManifestAllowed(meta.Kind, namespace, admin); err != nil {
			response.Fail(c, http.StatusForbidden, err.Error())
			return
		}
		if managed, managedErr := genericManagedRBACProtected(ctx, clients, meta, namespace, name); managedErr != nil {
			writeKubeError(c, managedErr)
			return
		} else if managed {
			response.Fail(c, http.StatusForbidden, "该下游 RBAC 资源由平台托管（kcloude.io/managed=true），不能通过通用资源接口删除")
			return
		}
		protected, err := genericProjectPolicyExistingProtected(ctx, clients, meta, namespace, name)
		if err != nil {
			writeKubeError(c, err)
			return
		}
		if protected || genericProjectPolicyNameProtected(name) {
			response.Fail(c, http.StatusForbidden, "该策略对象由 Project 配额与默认 LimitRange 控制器管理，不能通过通用资源接口删除")
			return
		}
		if meta.Namespaced {
			err = clients.Dynamic.Resource(meta.GVR).Namespace(namespace).Delete(ctx, name, metav1.DeleteOptions{})
		} else {
			err = resourceClient.Delete(ctx, name, metav1.DeleteOptions{})
		}
		if err != nil {
			writeKubeError(c, err)
			return
		}
		auditGenericWrite(string(c.GetHeader(middleware.HeaderAuthUser)), cluster, "delete", resource, namespace, name, meta.Kind, "成功")
		response.OK(c, map[string]any{"deleted": true, "name": name, "namespace": namespace})
	default:
		response.Fail(c, http.StatusMethodNotAllowed, "不支持的请求方法")
	}
}

func validateGenericNamespaceObject(meta genericResourceMeta, object map[string]any) error {
	if meta.Kind != "Namespace" {
		return nil
	}
	metadata, _ := object["metadata"].(map[string]any)
	rawAnnotations, _ := metadata["annotations"].(map[string]any)
	annotations := map[string]string{}
	for key, value := range rawAnnotations {
		if value != nil {
			annotations[key] = fmt.Sprint(value)
		}
	}
	if err := kubeclient.ValidateContainerDefaultResourceLimit(annotations); err != nil {
		return apierrors.NewBadRequest(err.Error())
	}
	return nil
}

func writeGenericObject(ctx context.Context, clients *kubeclient.Clients, meta genericResourceMeta, namespace, name string, body map[string]any, create, admin, mergePatch bool) (*unstructured.Unstructured, error) {
	if err := genericManifestAllowed(meta.Kind, namespace, admin); err != nil {
		return nil, err
	}
	delete(body, "status")
	if err := validateGenericNamespaceObject(meta, body); err != nil {
		return nil, err
	}
	if create {
		if body["apiVersion"] == nil {
			apiVersion := meta.GVR.Version
			if meta.GVR.Group != "" {
				apiVersion = meta.GVR.Group + "/" + meta.GVR.Version
			}
			body["apiVersion"] = apiVersion
		}
		if body["kind"] == nil {
			body["kind"] = meta.Kind
		}
		metadata, _ := body["metadata"].(map[string]any)
		if metadata == nil {
			metadata = map[string]any{}
			body["metadata"] = metadata
		}
		if name != "" {
			metadata["name"] = name
		}
		if meta.Namespaced {
			metadata["namespace"] = namespace
		}
	}
	object := &unstructured.Unstructured{Object: body}
	if create {
		if meta.Namespaced {
			return clients.Dynamic.Resource(meta.GVR).Namespace(namespace).Create(ctx, object, metav1.CreateOptions{})
		}
		return clients.Dynamic.Resource(meta.GVR).Create(ctx, object, metav1.CreateOptions{})
	}
	if mergePatch {
		raw, _ := json.Marshal(body)
		if meta.Namespaced {
			return clients.Dynamic.Resource(meta.GVR).Namespace(namespace).Patch(ctx, name, types.MergePatchType, raw, metav1.PatchOptions{})
		}
		return clients.Dynamic.Resource(meta.GVR).Patch(ctx, name, types.MergePatchType, raw, metav1.PatchOptions{})
	}
	if meta.Namespaced {
		current, err := clients.Dynamic.Resource(meta.GVR).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		if object.GetResourceVersion() == "" {
			object.SetResourceVersion(current.GetResourceVersion())
		}
		if object.GetName() == "" {
			object.SetName(name)
		}
		if object.GetNamespace() == "" {
			object.SetNamespace(namespace)
		}
		return clients.Dynamic.Resource(meta.GVR).Namespace(namespace).Update(ctx, object, metav1.UpdateOptions{})
	}
	current, err := clients.Dynamic.Resource(meta.GVR).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	if object.GetResourceVersion() == "" {
		object.SetResourceVersion(current.GetResourceVersion())
	}
	if object.GetName() == "" {
		object.SetName(name)
	}
	return clients.Dynamic.Resource(meta.GVR).Update(ctx, object, metav1.UpdateOptions{})
}

func genericYAMLBody(c *app.RequestContext) (cluster, rawYAML string, dryRun bool, err error) {
	var body struct {
		Cluster string `json:"cluster"`
		YAML    string `json:"yaml"`
		DryRun  bool   `json:"dryRun"`
	}
	rawBody, bodyErr := c.Body()
	if bodyErr != nil || json.Unmarshal(rawBody, &body) != nil {
		return "", "", false, fmt.Errorf("请求体必须包含 cluster/yaml")
	}
	body.Cluster = strings.TrimSpace(body.Cluster)
	if body.Cluster == "" || strings.TrimSpace(body.YAML) == "" {
		return "", "", false, fmt.Errorf("请求体必须包含 cluster 和 yaml")
	}
	return body.Cluster, body.YAML, body.DryRun, nil
}

func genericApplyHandler(ctx context.Context, c *app.RequestContext) {
	cluster, rawYAML, dryRun, err := genericYAMLBody(c)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	clients, err := genericClients(ctx, c, cluster)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	manifests, err := parseGenericManifests(rawYAML)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	admin := middleware.IsAdminRequest(c)
	type prepared struct {
		manifest genericManifest
		meta     genericResourceMeta
		payload  []byte
	}
	items := make([]prepared, 0, len(manifests))
	for _, manifest := range manifests {
		meta, err := discoverGenericResourceByKind(ctx, clients, manifest.APIVersion, manifest.Kind)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		if meta.Namespaced && manifest.Namespace == "" {
			manifest.Namespace = "default"
			metadata, _ := manifest.Object["metadata"].(map[string]any)
			if metadata == nil {
				metadata = map[string]any{}
				manifest.Object["metadata"] = metadata
			}
			metadata["namespace"] = "default"
		}
		if err := genericManifestAllowed(meta.Kind, manifest.Namespace, admin); err != nil {
			response.Fail(c, http.StatusForbidden, err.Error())
			return
		}
		if err := genericProjectPolicyGuard(meta, manifest.Object, manifest.Name); err != nil {
			response.Fail(c, http.StatusForbidden, err.Error())
			return
		}
		if managed, managedErr := genericManagedRBACProtected(ctx, clients, meta, manifest.Namespace, manifest.Name); managedErr != nil {
			writeKubeError(c, managedErr)
			return
		} else if managed {
			response.Fail(c, http.StatusForbidden, "该下游 RBAC 资源由平台托管（kcloude.io/managed=true），不能通过通用资源接口 Apply")
			return
		}
		protected, err := genericProjectPolicyExistingProtected(ctx, clients, meta, manifest.Namespace, manifest.Name)
		if err != nil {
			writeKubeError(c, err)
			return
		}
		if protected {
			response.Fail(c, http.StatusForbidden, "该策略对象由 Project 配额与默认 LimitRange 控制器管理，不能通过通用资源接口 Apply")
			return
		}
		delete(manifest.Object, "status")
		if err := validateGenericNamespaceObject(meta, manifest.Object); err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		raw, _ := json.Marshal(manifest.Object)
		if meta.Namespaced {
			if _, err := clients.Dynamic.Resource(meta.GVR).Namespace(manifest.Namespace).Patch(ctx, manifest.Name, types.ApplyPatchType, raw, metav1.PatchOptions{FieldManager: "kcloude-generic", Force: boolPtr(true), DryRun: dryRunOptions(true)}); err != nil {
				response.Fail(c, http.StatusBadRequest, fmt.Sprintf("dry-run %s %s/%s 失败: %v", manifest.Kind, manifest.Namespace, manifest.Name, err))
				return
			}
		} else {
			if _, err := clients.Dynamic.Resource(meta.GVR).Patch(ctx, manifest.Name, types.ApplyPatchType, raw, metav1.PatchOptions{FieldManager: "kcloude-generic", Force: boolPtr(true), DryRun: dryRunOptions(true)}); err != nil {
				response.Fail(c, http.StatusBadRequest, fmt.Sprintf("dry-run %s %s 失败: %v", manifest.Kind, manifest.Name, err))
				return
			}
		}
		items = append(items, prepared{manifest: manifest, meta: meta, payload: raw})
	}
	if dryRun {
		results := make([]map[string]any, 0, len(items))
		for _, item := range items {
			results = append(results, map[string]any{"kind": item.manifest.Kind, "namespace": item.manifest.Namespace, "name": item.manifest.Name, "applied": false, "dryRun": true})
		}
		response.OK(c, map[string]any{"applied": 0, "results": results, "dryRun": true})
		return
	}
	results := make([]map[string]any, 0, len(items))
	applied := 0
	for _, item := range items {
		var object *unstructured.Unstructured
		if item.meta.Namespaced {
			object, err = clients.Dynamic.Resource(item.meta.GVR).Namespace(item.manifest.Namespace).Patch(ctx, item.manifest.Name, types.ApplyPatchType, item.payload, metav1.PatchOptions{FieldManager: "kcloude-generic", Force: boolPtr(true)})
		} else {
			object, err = clients.Dynamic.Resource(item.meta.GVR).Patch(ctx, item.manifest.Name, types.ApplyPatchType, item.payload, metav1.PatchOptions{FieldManager: "kcloude-generic", Force: boolPtr(true)})
		}
		result := map[string]any{"kind": item.manifest.Kind, "namespace": item.manifest.Namespace, "name": item.manifest.Name}
		if err != nil {
			result["applied"] = false
			result["error"] = err.Error()
			results = append(results, result)
			response.Fail(c, http.StatusBadRequest, fmt.Sprintf("应用 %s %s 失败（已完成 %d/%d）: %v", item.manifest.Kind, item.manifest.Name, applied, len(items), err))
			return
		}
		applied++
		result["applied"] = true
		result["resourceVersion"] = object.GetResourceVersion()
		results = append(results, result)
	}
	response.OK(c, map[string]any{"applied": applied, "results": results})
	auditGenericWrite(string(c.GetHeader(middleware.HeaderAuthUser)), cluster, "apply", "k8sresources", "", "", "", "成功")
}

func genericDiffHandler(ctx context.Context, c *app.RequestContext) {
	cluster, rawYAML, _, err := genericYAMLBody(c)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	clients, err := genericClients(ctx, c, cluster)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	manifests, err := parseGenericManifests(rawYAML)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	admin := middleware.IsAdminRequest(c)
	items := make([]map[string]any, 0, len(manifests))
	for _, manifest := range manifests {
		meta, err := discoverGenericResourceByKind(ctx, clients, manifest.APIVersion, manifest.Kind)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		if meta.Namespaced && manifest.Namespace == "" {
			manifest.Namespace = "default"
		}
		if err := genericManifestAllowed(meta.Kind, manifest.Namespace, admin); err != nil {
			response.Fail(c, http.StatusForbidden, err.Error())
			return
		}
		before := map[string]any{}
		var current *unstructured.Unstructured
		if meta.Namespaced {
			current, err = clients.Dynamic.Resource(meta.GVR).Namespace(manifest.Namespace).Get(ctx, manifest.Name, metav1.GetOptions{})
		} else {
			current, err = clients.Dynamic.Resource(meta.GVR).Get(ctx, manifest.Name, metav1.GetOptions{})
		}
		if err == nil {
			before = kubeclient.RedactKubernetesObject(meta.Kind, current.Object)
		}
		after := kubeclient.RedactKubernetesObject(meta.Kind, manifest.Object)
		items = append(items, map[string]any{
			"kind": meta.Kind, "namespace": manifest.Namespace, "name": manifest.Name,
			"before": before, "after": after, "changes": diffGenericObjects(before, after, ""),
		})
	}
	response.OK(c, map[string]any{"items": items})
}

func genericEventsHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	clients, err := genericClients(ctx, c, cluster)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	namespace := strings.TrimSpace(string(c.Query("namespace")))
	allowedNamespaces, restricted := middleware.NamespaceScopeFromRequest(c)
	if namespace != "" && restricted && !allowedNamespaces[namespace] {
		response.Fail(c, http.StatusForbidden, "当前账号无权访问命名空间 "+namespace)
		return
	}
	list, err := clients.Kube.EventsV1().Events(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		writeKubeError(c, err)
		return
	}
	kindFilter := strings.ToLower(strings.TrimSpace(string(c.Query("kind"))))
	nameFilter := strings.TrimSpace(string(c.Query("name")))
	items := make([]map[string]any, 0, len(list.Items))
	for _, event := range list.Items {
		if restricted && !allowedNamespaces[event.Namespace] {
			continue
		}
		if kindFilter != "" && !strings.EqualFold(event.Regarding.Kind, kindFilter) {
			continue
		}
		if nameFilter != "" && event.Regarding.Name != nameFilter {
			continue
		}
		items = append(items, map[string]any{
			"name": event.Name, "namespace": event.Namespace, "type": event.Type,
			"reason": event.Reason, "message": event.Note, "count": event.DeprecatedCount,
			"firstTimestamp": event.DeprecatedFirstTimestamp.Time, "lastTimestamp": event.DeprecatedLastTimestamp.Time,
			"regarding": map[string]any{"kind": event.Regarding.Kind, "namespace": event.Regarding.Namespace, "name": event.Regarding.Name},
		})
	}
	response.OK(c, map[string]any{"items": items, "total": len(items)})
}

func boolPtr(v bool) *bool { return &v }

func dryRunOptions(dryRun bool) []string {
	if dryRun {
		return []string{metav1.DryRunAll}
	}
	return nil
}

func writeKubeError(c *app.RequestContext, err error) {
	status := http.StatusBadGateway
	if apierrors.IsNotFound(err) {
		status = http.StatusNotFound
	} else if apierrors.IsConflict(err) {
		status = http.StatusConflict
	} else if apierrors.IsForbidden(err) {
		status = http.StatusForbidden
	} else if apierrors.IsBadRequest(err) || apierrors.IsInvalid(err) {
		status = http.StatusBadRequest
	}
	response.Fail(c, status, err.Error())
}

func auditGenericWrite(actor, cluster, verb, resource, namespace, name, kind, result string) {
	go func() {
		payload, _ := json.Marshal(map[string]any{
			"actor":    actor,
			"action":   verb,
			"resource": resource,
			"cluster":  cluster,
			"detail":   strings.TrimSpace(kind + " " + namespace + "/" + name),
			"result":   result,
		})
		target := strings.TrimRight(config.Get("SVC_SECURITY", "http://127.0.0.1:9006"), "/") + "/internal/audit"
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(payload))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
		resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
		if err != nil {
			logger.Printf("[cluster] 写入通用资源审计失败: %v", err)
			return
		}
		_ = resp.Body.Close()
	}()
}
