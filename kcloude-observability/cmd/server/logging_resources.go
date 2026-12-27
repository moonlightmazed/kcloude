package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/response"
	"kcloude/kcloude-common/search"
)

const (
	loggingGroup      = "logging.banzaicloud.io"
	loggingAPIVersion = "v1beta1"
)

var (
	gvrLoggingFlows         = schema.GroupVersionResource{Group: loggingGroup, Version: loggingAPIVersion, Resource: "flows"}
	gvrLoggingOutputs       = schema.GroupVersionResource{Group: loggingGroup, Version: loggingAPIVersion, Resource: "outputs"}
	gvrLoggingInstances     = schema.GroupVersionResource{Group: loggingGroup, Version: loggingAPIVersion, Resource: "loggings"}
	knownLoggingOutputTypes = map[string]bool{
		"awsElasticsearch": true, "azurestorage": true, "cloudwatch": true, "datadog": true,
		"elasticsearch": true, "file": true, "forward": true, "gcs": true, "gelf": true,
		"http": true, "kafka": true, "kinesisStream": true, "logdna": true, "logz": true,
		"loki": true, "newrelic": true, "nullout": true, "opensearch": true, "oss": true,
		"redis": true, "s3": true, "splunkHec": true, "sqs": true, "sumologic": true,
		"syslog": true, "fluentd": true,
	}
	logLevelPrefixPattern = regexp.MustCompile(`(?i)\b(error|err|warn|warning|info|debug|trace|fatal|panic)\b`)
)

func registerLoggingResourceRoutes(h *server.Hertz) {
	flowConfig := kubeclient.LiveResourceConfig{
		Module:                     "observability",
		Resource:                   "log-flows",
		NotInstalledMessage:        "Logging 组件未安装，无法管理日志采集与输出资源",
		GVR:                        gvrLoggingFlows,
		Kind:                       "Flow",
		Namespaced:                 true,
		ProtectedNamespaceWritable: true,
		WriteGuard:                 loggingResourceWriteGuard,
	}
	outputConfig := kubeclient.LiveResourceConfig{
		Module:                     "observability",
		Resource:                   "log-outputs",
		NotInstalledMessage:        "Logging 组件未安装，无法管理日志采集与输出资源",
		GVR:                        gvrLoggingOutputs,
		Kind:                       "Output",
		Namespaced:                 true,
		ProtectedNamespaceWritable: true,
		WriteGuard:                 loggingResourceWriteGuard,
		Redact:                     redactLoggingObject,
	}
	clusterFlowConfig := kubeclient.LiveResourceConfig{
		Module:                     "observability",
		Resource:                   "cluster-log-flows",
		NotInstalledMessage:        "Logging 组件未安装，无法管理日志采集与输出资源",
		GVR:                        gvrLoggingClusterFlows,
		Kind:                       "ClusterFlow",
		Namespaced:                 true,
		ProtectedNamespaceWritable: true,
		WriteGuard:                 loggingResourceWriteGuard,
	}
	clusterOutputConfig := kubeclient.LiveResourceConfig{
		Module:                     "observability",
		Resource:                   "cluster-log-outputs",
		NotInstalledMessage:        "Logging 组件未安装，无法管理日志采集与输出资源",
		GVR:                        gvrLoggingClusterOutputs,
		Kind:                       "ClusterOutput",
		Namespaced:                 true,
		ProtectedNamespaceWritable: true,
		WriteGuard:                 loggingResourceWriteGuard,
		Redact:                     redactLoggingObject,
	}
	for _, cfg := range []kubeclient.LiveResourceConfig{
		flowConfig, outputConfig, clusterFlowConfig, clusterOutputConfig,
	} {
		kubeclient.RegisterLiveResource(h, cfg)
	}
	h.GET("/api/observability/logging-instances", loggingInstanceListHandler)
	h.GET("/api/observability/logging-instances/:name", loggingInstanceGetHandler)
}

// loggingResourceWriteGuard 只校验写入内容；删除没有期望对象，权限由网关 RBAC 与集群 API Server 判定。
func loggingResourceWriteGuard(desired, existing *unstructured.Unstructured, verb string) error {
	if verb == "delete" {
		return nil
	}
	if err := validateLoggingResourceAgainst(desired, existing); err != nil {
		return err
	}
	kind := desired.GetKind()
	if kind == "ClusterFlow" || kind == "ClusterOutput" {
		if desired.GetNamespace() != loggingNamespace {
			return fmt.Errorf("%s 必须位于 Logging controlNamespace %s", kind, loggingNamespace)
		}
	}
	return nil
}

// loggingOutputRefs 返回 Flow spec 中指定字段里的输出引用总数。
func loggingOutputRefs(spec map[string]any, fields ...string) []any {
	refs := make([]any, 0)
	for _, field := range fields {
		values, _ := spec[field].([]any)
		refs = append(refs, values...)
	}
	return refs
}

func validateLoggingResource(object *unstructured.Unstructured) error {
	return validateLoggingResourceAgainst(object, nil)
}

func validateLoggingResourceAgainst(object, existing *unstructured.Unstructured) error {
	if object == nil {
		return fmt.Errorf("Logging 资源对象不能为空")
	}
	spec, _ := object.Object["spec"].(map[string]any)
	if spec == nil {
		return fmt.Errorf("Logging 资源缺少 spec")
	}
	kind := strings.TrimSpace(object.GetKind())
	switch kind {
	case "Flow":
		if !loggingMatchConfigured(spec["match"]) {
			return fmt.Errorf("Flow 必须配置非空 match")
		}
		// logging-operator 4.x 用 localOutputRefs / globalOutputRefs 引用输出，outputRefs 为兼容保留的废弃字段。
		if len(loggingOutputRefs(spec, "localOutputRefs", "globalOutputRefs", "outputRefs")) == 0 {
			return fmt.Errorf("Flow 至少需要一个 localOutputRef、globalOutputRef 或 outputRef")
		}
	case "ClusterFlow":
		if err := validateManagedClusterLoggingName(object, existing, "ClusterFlow"); err != nil {
			return err
		}
		if !loggingMatchConfigured(spec["match"]) {
			return fmt.Errorf("ClusterFlow 必须配置非空 match")
		}
		if object.GetNamespace() != loggingNamespace {
			return fmt.Errorf("ClusterFlow 必须位于 Logging controlNamespace %s", loggingNamespace)
		}
		if len(loggingOutputRefs(spec, "globalOutputRefs", "outputRefs")) == 0 {
			return fmt.Errorf("ClusterFlow 至少需要一个 globalOutputRef 或 outputRef")
		}
	case "Output":
		if err := validateOneLoggingOutputType(spec); err != nil {
			return err
		}
	case "ClusterOutput":
		if err := validateManagedClusterLoggingName(object, existing, "ClusterOutput"); err != nil {
			return err
		}
		if object.GetNamespace() != loggingNamespace {
			return fmt.Errorf("ClusterOutput 必须位于 Logging controlNamespace %s", loggingNamespace)
		}
		if err := validateOneLoggingOutputType(spec); err != nil {
			return err
		}
	default:
		return fmt.Errorf("不支持的 Logging CRD 类型 %q", kind)
	}
	return nil
}

func loggingMatchConfigured(value any) bool {
	matches, ok := value.([]any)
	return ok && len(matches) > 0
}

func validateManagedClusterLoggingName(object, existing *unstructured.Unstructured, kind string) error {
	name := strings.TrimSpace(object.GetName())
	if !strings.HasPrefix(name, "kcloude-") {
		return nil
	}
	if existing != nil && existing.GetLabels()["kcloude.io/managed"] == "true" {
		return nil
	}
	return fmt.Errorf("%s 名称前缀 kcloude- 保留给 Kcloude 托管采集链路", kind)
}

func validateOneLoggingOutputType(spec map[string]any) error {
	count := 0
	selected := ""
	for key := range knownLoggingOutputTypes {
		if value, exists := spec[key]; exists && value != nil {
			count++
			selected = key
		}
	}
	if count == 0 {
		return fmt.Errorf("Output 必须配置一个有效输出类型")
	}
	if count > 1 {
		return fmt.Errorf("Output 只能配置一个输出类型，当前同时包含多个类型（含 %s）", selected)
	}
	return nil
}

func redactLoggingObject(object map[string]any) map[string]any {
	raw, err := json.Marshal(object)
	if err != nil {
		return object
	}
	copied := map[string]any{}
	if err := json.Unmarshal(raw, &copied); err != nil {
		return object
	}
	redactLoggingMap(copied)
	return copied
}

func redactLoggingMap(value map[string]any) {
	for key, item := range value {
		if loggingSensitiveKey(key) {
			switch typed := item.(type) {
			case string:
				value[key] = "***"
			case map[string]any:
				if _, hasValue := typed["value"]; hasValue {
					typed["value"] = "***"
				}
			}
		}
		switch typed := item.(type) {
		case map[string]any:
			redactLoggingMap(typed)
		case []any:
			for _, nested := range typed {
				if child, ok := nested.(map[string]any); ok {
					redactLoggingMap(child)
				}
			}
		}
	}
}

func loggingSensitiveKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	if lower == "" || strings.Contains(lower, "secretkeyref") || strings.Contains(lower, "valuefrom") || strings.Contains(lower, "mountfrom") {
		return false
	}
	return strings.Contains(lower, "password") ||
		strings.Contains(lower, "token") ||
		strings.Contains(lower, "secret") ||
		strings.Contains(lower, "apikey") ||
		strings.Contains(lower, "api_key") ||
		strings.Contains(lower, "private_key") ||
		strings.Contains(lower, "access_key") ||
		strings.Contains(lower, "credential")
}

func normalizeLogEntry(input map[string]any) map[string]any {
	entry := cloneAnyMap(input)
	if entry == nil {
		entry = map[string]any{}
	}
	kubernetes, _ := entry["kubernetes"].(map[string]any)
	labels, _ := kubernetes["labels"].(map[string]any)
	pod := firstLogText(entry["pod"], kubernetes["pod_name"], kubernetes["pod"], labels["pod"], labels["k8s.pod.name"])
	namespace := firstLogText(entry["namespace"], kubernetes["namespace_name"], kubernetes["namespace"], labels["namespace"], labels["k8s.namespace.name"])
	container := firstLogText(entry["container"], kubernetes["container_name"], kubernetes["container"])
	stream := firstLogText(entry["stream"], kubernetes["stream"])
	cluster := firstLogText(entry["cluster"], kubernetes["cluster"], labels["cluster"])
	msg := firstLogText(entry["msg"], entry["message"], entry["log"])
	levelRaw := firstLogText(entry["level"], entry["severity"], labels["level"], labels["severity"])
	level := normalizeLogLevel(levelRaw, msg)
	timeRaw := firstLogText(entry["time"], entry["@timestamp"], entry["timestamp"])
	logTime := normalizeLogTime(timeRaw)
	id := firstLogText(entry["id"])
	if id == "" {
		id = stableLogID(cluster, namespace, pod, container, logTime, msg)
	}
	entry["id"] = id
	entry["pod"] = pod
	entry["namespace"] = namespace
	entry["container"] = container
	entry["stream"] = stream
	entry["cluster"] = cluster
	entry["msg"] = msg
	entry["level"] = level
	entry["time"] = logTime
	return entry
}

func firstLogText(values ...any) string {
	for _, value := range values {
		if value == nil {
			continue
		}
		text := strings.TrimSpace(fmt.Sprint(value))
		if text != "" && text != "<nil>" {
			return text
		}
	}
	return ""
}

func normalizeLogLevel(raw, message string) string {
	level := strings.ToUpper(strings.TrimSpace(raw))
	if level == "" {
		if match := logLevelPrefixPattern.FindStringSubmatch(message); len(match) == 2 {
			level = strings.ToUpper(match[1])
		}
	}
	switch level {
	case "WARNING":
		return "WARN"
	case "ERR", "FATAL", "PANIC":
		return "ERROR"
	case "TRACE":
		return "DEBUG"
	case "":
		return "INFO"
	default:
		return level
	}
}

func normalizeLogTime(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nowString()
	}
	if unix, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if len(raw) >= 13 {
			return time.UnixMilli(unix).Local().Format("2006-01-02 15:04:05")
		}
		return time.Unix(unix, 0).Local().Format("2006-01-02 15:04:05")
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.000Z07:00", "2006-01-02 15:04:05.000", "2006-01-02 15:04:05"} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed.Local().Format("2006-01-02 15:04:05")
		}
	}
	return raw
}

func stableLogID(cluster, namespace, pod, container, logTime, msg string) string {
	raw := strings.Join([]string{cluster, namespace, pod, container, logTime, msg}, "\x00")
	sum := sha1.Sum([]byte(raw))
	return "log-" + hex.EncodeToString(sum[:])
}

func logsResource(es *search.Client) *crud.Resource {
	return &crud.Resource{
		Name:          "logs",
		Table:         "observability_logs",
		NameField:     "id",
		Search:        []string{"pod", "level", "msg", "time", "cluster", "namespace", "container"},
		Filter:        []string{"level", "pod", "cluster", "namespace"},
		Sort:          []string{"time", "level", "pod", "cluster", "namespace"},
		DefaultSort:   "time",
		DefaultOrder:  "descend",
		ClusterScoped: true,
		TimeField:     "time",
		ExternalList: func(ctx context.Context, q crud.ListQuery) (crud.ListResult, bool, error) {
			if es == nil {
				return crud.ListResult{}, false, nil
			}
			filters := map[string]string{}
			for key, value := range q.Filters {
				if strings.TrimSpace(value) != "" {
					filters[key] = value
				}
			}
			rows, total, err := es.SearchLogsWithRange(
				ctx, q.Keyword, filters, (q.Page-1)*q.PageSize, q.PageSize,
				q.SortField, q.SortOrder, q.Start, q.End,
			)
			if err != nil {
				return crud.ListResult{}, false, err
			}
			return crud.ListResult{Rows: rows, Total: total}, true, nil
		},
	}
}

func loggingInstanceListHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	if cluster == "" {
		response.Fail(c, http.StatusBadRequest, "缺少 cluster 参数")
		return
	}
	requestCtx := observabilityRequestContext(ctx, c)
	clients, err := kubeclient.ClientsForClusterFromContext(requestCtx, cluster)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	list, err := clients.Dynamic.Resource(gvrLoggingInstances).List(requestCtx, metav1.ListOptions{})
	if err != nil {
		// 与其他实时资源一致：CRD 不存在说明 Logging 组件未安装，返回明确的前置条件错误。
		failObservabilityRequest(c, err)
		return
	}
	rows := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		rows = append(rows, loggingInstanceRow(&list.Items[i], cluster))
	}
	response.List(c, rows, int64(len(rows)), 1, len(rows))
}

func loggingInstanceGetHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	name := strings.TrimSpace(string(c.Param("name")))
	if cluster == "" || name == "" {
		response.Fail(c, http.StatusBadRequest, "缺少 cluster 或 name")
		return
	}
	requestCtx := observabilityRequestContext(ctx, c)
	clients, err := kubeclient.ClientsForClusterFromContext(requestCtx, cluster)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	object, err := clients.Dynamic.Resource(gvrLoggingInstances).Get(requestCtx, name, metav1.GetOptions{})
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	response.OK(c, loggingInstanceRow(object, cluster))
}

func loggingInstanceRow(object *unstructured.Unstructured, cluster string) map[string]any {
	status, _ := object.Object["status"].(map[string]any)
	spec, _ := object.Object["spec"].(map[string]any)
	return map[string]any{
		"name":      object.GetName(),
		"cluster":   cluster,
		"kind":      "Logging",
		"spec":      spec,
		"status":    status,
		"labels":    object.GetLabels(),
		"createdAt": object.GetCreationTimestamp().Time.Format(time.RFC3339),
	}
}
