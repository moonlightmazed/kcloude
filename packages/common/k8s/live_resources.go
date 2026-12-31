package k8s

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

type LiveResourceWriteGuard func(desired, existing *unstructured.Unstructured, verb string) error

type LiveResourceConfig struct {
	Module     string
	Resource   string
	GVR        schema.GroupVersionResource
	Kind       string
	Namespaced bool
	Summary    func(object map[string]any, cluster string) map[string]any
	WriteGuard LiveResourceWriteGuard
	Redact     func(object map[string]any) map[string]any
	// ProtectedNamespaceWritable 允许集群所有者在系统命名空间内写该资源，用于必须落在组件
	// 控制命名空间的集群级自定义资源（如 cattle-logging-system 里的 ClusterFlow / ClusterOutput）。
	// 网关 RBAC 仍要求集群级写权限，下游 Kubernetes RBAC 是最终边界；与 Rancher 一致。
	ProtectedNamespaceWritable bool
	// NotInstalledMessage 是目标集群缺少该资源类型对应的 CRD 时返回的提示；为空时使用通用提示。
	NotInstalledMessage string
}

// RegisterLiveResource mounts list/get/create/update/delete routes for a
// Kubernetes resource without copying its state into MySQL. The data remains
// live and every request uses the signed caller identity for impersonation.
func RegisterLiveResource(h *server.Hertz, cfg LiveResourceConfig) {
	base := "/api/" + cfg.Module + "/" + cfg.Resource
	h.GET(base, liveResourceListHandler(cfg))
	h.POST(base, liveResourceCreateHandler(cfg))
	h.GET(base+"/:name", liveResourceGetHandler(cfg))
	h.PUT(base+"/:name", liveResourceUpdateHandler(cfg))
	h.DELETE(base+"/:name", liveResourceDeleteHandler(cfg))
}

func liveResourceClients(ctx context.Context, c *app.RequestContext) (*Clients, string, error) {
	return liveClientsForCluster(ctx, c, strings.TrimSpace(string(c.Query("cluster"))))
}

func liveClientsForCluster(ctx context.Context, c *app.RequestContext, cluster string) (*Clients, string, error) {
	cluster = strings.TrimSpace(cluster)
	if cluster == "" {
		return nil, "", fmt.Errorf("缺少 cluster 参数")
	}
	ctx = middleware.WithIdentityGroups(ctx, string(c.GetHeader(middleware.HeaderAuthUser)), middleware.RolesFromRequest(c), middleware.GroupsFromRequest(c))
	clients, err := ClientsForClusterFromContext(ctx, cluster)
	return clients, cluster, err
}

func liveResourceRow(cfg LiveResourceConfig, object *unstructured.Unstructured, cluster string) map[string]any {
	raw := object.Object
	responseObject := raw
	if cfg.Redact != nil {
		responseObject = cfg.Redact(raw)
	}
	row := map[string]any{
		"_id":             object.GetNamespace() + "/" + object.GetName(),
		"name":            object.GetName(),
		"namespace":       object.GetNamespace(),
		"cluster":         cluster,
		"kind":            cfg.Kind,
		"created":         object.GetCreationTimestamp().Time.Format("2006-01-02 15:04:05"),
		"resourceVersion": object.GetResourceVersion(),
		"object":          RedactKubernetesObject(cfg.Kind, responseObject),
	}
	if strings.Trim(row["namespace"].(string), "/") == "" {
		row["_id"] = object.GetName()
	}
	if cfg.Summary != nil {
		for key, value := range cfg.Summary(raw, cluster) {
			row[key] = value
		}
	}
	return row
}

func liveResourceListHandler(cfg LiveResourceConfig) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		clients, cluster, err := liveResourceClients(ctx, c)
		if err != nil {
			response.Fail(c, http.StatusBadGateway, err.Error())
			return
		}
		namespace := strings.TrimSpace(string(c.Query("namespace")))
		allowedNamespaces, restrictedNamespaces := middleware.NamespaceScopeFromRequest(c)
		namespaces, allNamespaces, scopeErr := liveResourceListNamespaces(namespace, cfg.Namespaced, allowedNamespaces, restrictedNamespaces)
		if scopeErr != nil {
			response.Fail(c, http.StatusForbidden, "当前账号无权访问命名空间 "+namespace)
			return
		}
		var list *unstructured.UnstructuredList
		if cfg.Namespaced && !allNamespaces {
			combined := make([]unstructured.Unstructured, 0)
			for _, itemNamespace := range namespaces {
				part, listErr := clients.Dynamic.Resource(cfg.GVR).Namespace(itemNamespace).List(ctx, metav1.ListOptions{})
				if listErr != nil {
					failLiveKubeError(c, cfg.NotInstalledMessage, listErr)
					return
				}
				combined = append(combined, part.Items...)
			}
			list = &unstructured.UnstructuredList{Items: combined}
		} else if cfg.Namespaced {
			list, err = clients.Dynamic.Resource(cfg.GVR).Namespace(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
		} else {
			list, err = clients.Dynamic.Resource(cfg.GVR).List(ctx, metav1.ListOptions{})
		}
		if err != nil {
			failLiveKubeError(c, cfg.NotInstalledMessage, err)
			return
		}
		rows := make([]map[string]any, 0, len(list.Items))
		for i := range list.Items {
			if cfg.Namespaced && restrictedNamespaces && !allowedNamespaces[list.Items[i].GetNamespace()] {
				continue
			}
			rows = append(rows, liveResourceRow(cfg, &list.Items[i], cluster))
		}
		response.List(c, rows, int64(len(rows)), 1, len(rows))
	}
}

func liveResourceListNamespaces(namespace string, namespaced bool, allowedNamespaces map[string]bool, restrictedNamespaces bool) ([]string, bool, error) {
	if !namespaced {
		return nil, true, nil
	}
	namespace = strings.TrimSpace(namespace)
	if namespace != "" {
		if restrictedNamespaces && !allowedNamespaces[namespace] {
			return nil, false, fmt.Errorf("当前账号无权访问命名空间 %s", namespace)
		}
		return []string{namespace}, false, nil
	}
	if !restrictedNamespaces {
		return nil, true, nil
	}
	namespaces := make([]string, 0, len(allowedNamespaces))
	for item := range allowedNamespaces {
		namespaces = append(namespaces, item)
	}
	sort.Strings(namespaces)
	return namespaces, false, nil
}

func liveResourceObjectFromBody(c *app.RequestContext) (*unstructured.Unstructured, string, string, error) {
	raw, err := c.Body()
	if err != nil {
		return nil, "", "", err
	}
	object, cluster, namespace, err := decodeLiveResourceObject(raw)
	if err != nil {
		return nil, "", "", err
	}
	if value := strings.TrimSpace(string(c.Query("cluster"))); value != "" {
		cluster = value
	}
	if value := strings.TrimSpace(string(c.Query("namespace"))); value != "" {
		namespace = value
	}
	return object, cluster, namespace, nil
}

func decodeLiveResourceObject(raw []byte) (*unstructured.Unstructured, string, string, error) {
	// Standard encoding/json turns JSON integers into float64, which the
	// dynamic client rejects during deep copy/serialization. Decode with
	// UseNumber first, then convert to the numeric types unstructured accepts.
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	body := map[string]any{}
	if err := decoder.Decode(&body); err != nil {
		return nil, "", "", fmt.Errorf("请求体必须是 JSON 对象")
	}
	if len(body) == 0 || body == nil {
		return nil, "", "", fmt.Errorf("请求体必须是 JSON 对象")
	}
	body = normalizeLiveResourceJSON(body).(map[string]any)
	cluster := liveResourceText(body, "cluster")
	namespace := liveResourceText(body, "namespace")
	if rawObject, ok := body["object"].(map[string]any); ok {
		object := &unstructured.Unstructured{Object: rawObject}
		if namespace == "" {
			namespace = object.GetNamespace()
		}
		return object, cluster, namespace, nil
	}
	spec, _ := body["spec"].(map[string]any)
	if spec == nil {
		spec = map[string]any{}
		for k, v := range body {
			if k != "name" && k != "namespace" && k != "cluster" && k != "object" && k != "metadata" {
				spec[k] = v
			}
		}
	}
	metadata := map[string]any{}
	if incoming, ok := body["metadata"].(map[string]any); ok {
		for key, value := range incoming {
			metadata[key] = value
		}
	}
	metadata["name"] = liveResourceText(body, "name")
	if namespace != "" {
		metadata["namespace"] = namespace
	}
	object := map[string]any{
		"apiVersion": liveResourceText(body, "apiVersion"),
		"kind":       liveResourceText(body, "kind"),
		"metadata":   metadata,
		"spec":       spec,
	}
	return &unstructured.Unstructured{Object: object}, cluster, namespace, nil
}

func normalizeLiveResourceJSON(value any) any {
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
			typed[key] = normalizeLiveResourceJSON(item)
		}
		return typed
	case []any:
		for index, item := range typed {
			typed[index] = normalizeLiveResourceJSON(item)
		}
		return typed
	default:
		return value
	}
}

func liveResourceText(object map[string]any, key string) string {
	value, ok := object[key]
	if !ok || value == nil {
		return ""
	}
	text := strings.TrimSpace(fmt.Sprint(value))
	if text == "<nil>" {
		return ""
	}
	return text
}

func applyLiveResourceType(cfg LiveResourceConfig, object *unstructured.Unstructured, namespace string) {
	apiVersion := cfg.GVR.Version
	if cfg.GVR.Group != "" {
		apiVersion = cfg.GVR.Group + "/" + cfg.GVR.Version
	}
	object.SetAPIVersion(apiVersion)
	object.SetKind(cfg.Kind)
	if cfg.Namespaced {
		if strings.TrimSpace(namespace) == "" {
			namespace = object.GetNamespace()
		}
		if strings.TrimSpace(namespace) == "" {
			namespace = "default"
		}
		object.SetNamespace(namespace)
	}
}

func liveResourceCreateHandler(cfg LiveResourceConfig) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		object, cluster, namespace, err := liveResourceObjectFromBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		clients, cluster, err := liveClientsForCluster(ctx, c, cluster)
		if err != nil {
			response.Fail(c, http.StatusBadGateway, err.Error())
			return
		}
		applyLiveResourceType(cfg, object, namespace)
		namespace = object.GetNamespace()
		object.SetName(strings.TrimSpace(object.GetName()))
		if object.GetName() == "" {
			response.Fail(c, http.StatusBadRequest, "缺少资源名称")
			return
		}
		if cfg.Namespaced && IsProtectedNamespace(namespace) && !cfg.ProtectedNamespaceWritable && !middleware.IsAdminRequest(c) {
			response.Fail(c, http.StatusForbidden, "系统命名空间只允许管理员修改")
			return
		}
		if cfg.Kind == "Namespace" {
			if err := ValidateContainerDefaultResourceLimit(object.GetAnnotations()); err != nil {
				response.Fail(c, http.StatusBadRequest, err.Error())
				return
			}
		}
		if cfg.WriteGuard != nil {
			if guardErr := cfg.WriteGuard(object, nil, "create"); guardErr != nil {
				response.Fail(c, http.StatusForbidden, guardErr.Error())
				return
			}
		}
		if cfg.Namespaced {
			object, err = clients.Dynamic.Resource(cfg.GVR).Namespace(namespace).Create(ctx, object, metav1.CreateOptions{})
		} else {
			object, err = clients.Dynamic.Resource(cfg.GVR).Create(ctx, object, metav1.CreateOptions{})
		}
		if err != nil {
			failLiveKubeError(c, cfg.NotInstalledMessage, err)
			return
		}
		auditLiveWrite(string(c.GetHeader(middleware.HeaderAuthUser)), cluster, "create", cfg.Resource, namespace, object.GetName(), cfg.Kind, "成功")
		response.Created(c, liveResourceRow(cfg, object, cluster))
	}
}

func liveResourceGetHandler(cfg LiveResourceConfig) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		clients, cluster, err := liveResourceClients(ctx, c)
		if err != nil {
			response.Fail(c, http.StatusBadGateway, err.Error())
			return
		}
		name := strings.TrimSpace(c.Param("name"))
		namespace := strings.TrimSpace(string(c.Query("namespace")))
		var object *unstructured.Unstructured
		if cfg.Namespaced {
			if namespace == "" {
				namespace = "default"
			}
			allowed, restricted := middleware.NamespaceScopeFromRequest(c)
			if restricted && !allowed[namespace] {
				response.Fail(c, http.StatusForbidden, "当前账号无权访问命名空间 "+namespace)
				return
			}
			object, err = clients.Dynamic.Resource(cfg.GVR).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
		} else {
			object, err = clients.Dynamic.Resource(cfg.GVR).Get(ctx, name, metav1.GetOptions{})
		}
		if err != nil {
			failLiveKubeError(c, cfg.NotInstalledMessage, err)
			return
		}
		response.OK(c, liveResourceRow(cfg, object, cluster))
	}
}

func liveResourceUpdateHandler(cfg LiveResourceConfig) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		desired, cluster, namespace, err := liveResourceObjectFromBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		clients, cluster, err := liveClientsForCluster(ctx, c, cluster)
		if err != nil {
			response.Fail(c, http.StatusBadGateway, err.Error())
			return
		}
		name := strings.TrimSpace(c.Param("name"))
		desired.SetName(name)
		applyLiveResourceType(cfg, desired, namespace)
		namespace = desired.GetNamespace()
		var existing *unstructured.Unstructured
		if cfg.Namespaced {
			if IsProtectedNamespace(namespace) && !cfg.ProtectedNamespaceWritable && !middleware.IsAdminRequest(c) {
				response.Fail(c, http.StatusForbidden, "系统命名空间只允许管理员修改")
				return
			}
			existing, err = clients.Dynamic.Resource(cfg.GVR).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
		} else {
			existing, err = clients.Dynamic.Resource(cfg.GVR).Get(ctx, name, metav1.GetOptions{})
		}
		if err != nil {
			failLiveKubeError(c, cfg.NotInstalledMessage, err)
			return
		}
		preserveLiveResourceMetadata(desired, existing)
		if cfg.Kind == "Namespace" {
			if err := ValidateContainerDefaultResourceLimit(desired.GetAnnotations()); err != nil {
				response.Fail(c, http.StatusBadRequest, err.Error())
				return
			}
		}
		if cfg.WriteGuard != nil {
			if guardErr := cfg.WriteGuard(desired, existing, "update"); guardErr != nil {
				response.Fail(c, http.StatusForbidden, guardErr.Error())
				return
			}
		}
		desired.SetResourceVersion(existing.GetResourceVersion())
		if cfg.Namespaced {
			desired, err = clients.Dynamic.Resource(cfg.GVR).Namespace(namespace).Update(ctx, desired, metav1.UpdateOptions{})
		} else {
			desired, err = clients.Dynamic.Resource(cfg.GVR).Update(ctx, desired, metav1.UpdateOptions{})
		}
		if err != nil {
			failLiveKubeError(c, cfg.NotInstalledMessage, err)
			return
		}
		auditLiveWrite(string(c.GetHeader(middleware.HeaderAuthUser)), cluster, "update", cfg.Resource, namespace, name, cfg.Kind, "成功")
		response.OK(c, liveResourceRow(cfg, desired, cluster))
	}
}

func preserveLiveResourceMetadata(desired, existing *unstructured.Unstructured) {
	if desired.GetLabels() == nil {
		desired.SetLabels(existing.GetLabels())
	}
	if desired.GetAnnotations() == nil {
		desired.SetAnnotations(existing.GetAnnotations())
	}
	if len(desired.GetFinalizers()) == 0 {
		desired.SetFinalizers(existing.GetFinalizers())
	}
	if len(desired.GetOwnerReferences()) == 0 {
		desired.SetOwnerReferences(existing.GetOwnerReferences())
	}
}

func liveResourceDeleteHandler(cfg LiveResourceConfig) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		clients, cluster, err := liveResourceClients(ctx, c)
		if err != nil {
			response.Fail(c, http.StatusBadGateway, err.Error())
			return
		}
		name := strings.TrimSpace(c.Param("name"))
		namespace := strings.TrimSpace(string(c.Query("namespace")))
		var existing *unstructured.Unstructured
		if cfg.Namespaced {
			if namespace == "" {
				namespace = "default"
			}
			if IsProtectedNamespace(namespace) && !cfg.ProtectedNamespaceWritable && !middleware.IsAdminRequest(c) {
				response.Fail(c, http.StatusForbidden, "系统命名空间只允许管理员修改")
				return
			}
			existing, err = clients.Dynamic.Resource(cfg.GVR).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
		} else {
			existing, err = clients.Dynamic.Resource(cfg.GVR).Get(ctx, name, metav1.GetOptions{})
		}
		if err != nil {
			failLiveKubeError(c, cfg.NotInstalledMessage, err)
			return
		}
		if cfg.WriteGuard != nil {
			if guardErr := cfg.WriteGuard(nil, existing, "delete"); guardErr != nil {
				response.Fail(c, http.StatusForbidden, guardErr.Error())
				return
			}
		}
		if cfg.Namespaced {
			err = clients.Dynamic.Resource(cfg.GVR).Namespace(namespace).Delete(ctx, name, metav1.DeleteOptions{})
		} else {
			err = clients.Dynamic.Resource(cfg.GVR).Delete(ctx, name, metav1.DeleteOptions{})
		}
		if err != nil {
			failLiveKubeError(c, cfg.NotInstalledMessage, err)
			return
		}
		auditLiveWrite(string(c.GetHeader(middleware.HeaderAuthUser)), cluster, "delete", cfg.Resource, namespace, name, cfg.Kind, "成功")
		response.OK(c, map[string]any{"deleted": true, "name": name, "namespace": namespace})
	}
}

// crdMissingError 判断错误是否因为目标集群没有安装该资源类型对应的 CRD。
func crdMissingError(err error) bool {
	if err == nil {
		return false
	}
	if meta.IsNoMatchError(err) {
		return true
	}
	return apierrors.IsNotFound(err) && strings.Contains(err.Error(), "could not find the requested resource")
}

func failLiveKubeError(c *app.RequestContext, notInstalled string, err error) {
	if crdMissingError(err) {
		if strings.TrimSpace(notInstalled) == "" {
			notInstalled = "目标集群未安装该资源类型对应的 CRD，请先安装对应组件"
		}
		response.Fail(c, http.StatusPreconditionFailed, notInstalled)
		return
	}
	if apierrors.IsNotFound(err) {
		response.Fail(c, http.StatusNotFound, "资源不存在")
		return
	}
	response.Fail(c, kubeErrorHTTPStatus(err), err.Error())
}

func kubeErrorHTTPStatus(err error) int {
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
	case apierrors.IsTimeout(err), apierrors.IsServerTimeout(err):
		return http.StatusGatewayTimeout
	default:
		return http.StatusBadGateway
	}
}

func auditLiveWrite(actor, cluster, verb, resource, namespace, name, kind, result string) {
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
			logger.Printf("[k8s] 写入 typed 资源审计失败: %v", err)
			return
		}
		_ = resp.Body.Close()
	}()
}
