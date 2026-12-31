package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
)

func fieldText(m map[string]any, key, fallback string) string {
	if v, ok := m[key]; ok && v != nil {
		s := strings.TrimSpace(fmt.Sprint(v))
		if s != "" && s != "<nil>" {
			return s
		}
	}
	return fallback
}

func boolField(m map[string]any, key string, fallback bool) bool {
	v, ok := m[key]
	if !ok || v == nil {
		return fallback
	}
	switch t := v.(type) {
	case bool:
		return t
	case string:
		s := strings.ToLower(strings.TrimSpace(t))
		if s == "true" || s == "1" || s == "是" {
			return true
		}
		if s == "false" || s == "0" || s == "否" {
			return false
		}
	case float64:
		return t != 0
	}
	return fallback
}

func parseAccessModes(raw string) ([]corev1.PersistentVolumeAccessMode, error) {
	modes := make([]corev1.PersistentVolumeAccessMode, 0)
	seen := map[corev1.PersistentVolumeAccessMode]bool{}
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		mode := corev1.PersistentVolumeAccessMode(item)
		switch mode {
		case corev1.ReadWriteOnce, corev1.ReadWriteMany, corev1.ReadOnlyMany, corev1.ReadWriteOncePod:
			if !seen[mode] {
				seen[mode] = true
				modes = append(modes, mode)
			}
		default:
			return nil, fmt.Errorf("不支持的访问模式: %s", item)
		}
	}
	if len(modes) == 0 {
		return nil, fmt.Errorf("至少需要一个访问模式")
	}
	return modes, nil
}

func volumeBeforeCreate(ctx context.Context, body map[string]any) error {
	name := fieldText(body, "name", "")
	namespace := fieldText(body, "namespace", "default")
	cluster := fieldText(body, "cluster", "")
	if name == "" {
		return fmt.Errorf("PVC 名称不能为空")
	}
	capacityRaw := fieldText(body, "capacity", "10Gi")
	qty, err := resource.ParseQuantity(capacityRaw)
	if err != nil || qty.Sign() <= 0 {
		return fmt.Errorf("容量格式无效: %s（示例 10Gi）", capacityRaw)
	}
	modes, err := parseAccessModes(fieldText(body, "accessMode", "ReadWriteOnce"))
	if err != nil {
		return err
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	spec := corev1.PersistentVolumeClaimSpec{
		AccessModes: modes,
		Resources: corev1.VolumeResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceStorage: qty},
		},
	}
	if sc := fieldText(body, "storageClass", ""); sc != "" {
		spec.StorageClassName = &sc
	}
	if modeRaw := strings.TrimSpace(fieldText(body, "volumeMode", "")); modeRaw != "" {
		mode := corev1.PersistentVolumeFilesystem
		switch strings.ToLower(modeRaw) {
		case "filesystem":
			mode = corev1.PersistentVolumeFilesystem
		case "block":
			mode = corev1.PersistentVolumeBlock
		default:
			return fmt.Errorf("不支持的 volumeMode: %s", modeRaw)
		}
		spec.VolumeMode = &mode
	}
	if rawSelector, ok := body["selector"].(map[string]any); ok && len(rawSelector) > 0 {
		selector := map[string]string{}
		for k, v := range rawSelector {
			selector[k] = fmt.Sprint(v)
		}
		spec.Selector = &metav1.LabelSelector{MatchLabels: selector}
	}
	if rawDS, ok := body["dataSource"].(map[string]any); ok && len(rawDS) > 0 {
		kind := strings.TrimSpace(fieldText(rawDS, "kind", ""))
		dsName := strings.TrimSpace(fieldText(rawDS, "name", ""))
		if kind == "" || dsName == "" {
			return fmt.Errorf("dataSource 需要 kind 与 name")
		}
		group := strings.TrimSpace(fieldText(rawDS, "apiGroup", ""))
		if group == "" {
			if strings.EqualFold(kind, "VolumeSnapshot") {
				group = "snapshot.storage.k8s.io"
			} else if strings.EqualFold(kind, "PersistentVolumeClaim") {
				group = ""
			}
		}
		apiGroup := group
		spec.DataSource = &corev1.TypedLocalObjectReference{APIGroup: &apiGroup, Kind: kind, Name: dsName}
	}
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec:       spec,
	}
	if _, err := clients.Kube.CoreV1().PersistentVolumeClaims(namespace).Create(ctx, pvc, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("PVC %s 已存在于命名空间 %s", name, namespace)
		}
		return fmt.Errorf("创建 PVC 失败: %v", err)
	}
	got, err := clients.Kube.CoreV1().PersistentVolumeClaims(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil
	}
	body["name"] = got.Name
	body["namespace"] = got.Namespace
	body["cluster"] = cluster
	body["status"] = string(got.Status.Phase)
	capText := qty.String()
	if v, ok := got.Status.Capacity[corev1.ResourceStorage]; ok {
		capText = v.String()
	}
	body["capacity"] = capText
	modeTexts := make([]string, 0, len(got.Spec.AccessModes))
	for _, m := range got.Spec.AccessModes {
		modeTexts = append(modeTexts, string(m))
	}
	body["accessMode"] = strings.Join(modeTexts, ", ")
	sc := ""
	if got.Spec.StorageClassName != nil {
		sc = *got.Spec.StorageClassName
	}
	body["storageClass"] = sc
	claim := got.Spec.VolumeName
	if claim == "" {
		claim = "-"
	}
	body["claim"] = claim
	body["created"] = got.CreationTimestamp.Time.Local().Format("2006-01-02 15:04:05")
	return nil
}

func volumeBeforeUpdate(ctx context.Context, id uint64, current, body map[string]any) error {
	merged := mergeStorageFields(current, body)
	name := fieldText(merged, "name", "")
	namespace := fieldText(merged, "namespace", "default")
	cluster := fieldText(merged, "cluster", "")
	if name == "" {
		return fmt.Errorf("PVC 名称不能为空")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	pvc, err := clients.Kube.CoreV1().PersistentVolumeClaims(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 PVC 失败: %v", err)
	}
	if raw := fieldText(merged, "capacity", ""); raw != "" {
		qty, err := resource.ParseQuantity(raw)
		if err != nil || qty.Sign() <= 0 {
			return fmt.Errorf("容量格式无效: %s", raw)
		}
		if cur, ok := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; ok && qty.Cmp(cur) < 0 {
			return fmt.Errorf("目标容量不能小于当前容量 %s", cur.String())
		}
		if pvc.Spec.Resources.Requests == nil {
			pvc.Spec.Resources.Requests = corev1.ResourceList{}
		}
		pvc.Spec.Resources.Requests[corev1.ResourceStorage] = qty
	}
	if raw := fieldText(merged, "accessMode", ""); raw != "" {
		modes, err := parseAccessModes(raw)
		if err != nil {
			return err
		}
		pvc.Spec.AccessModes = modes
	}
	if sc := fieldText(merged, "storageClass", ""); sc != "" {
		pvc.Spec.StorageClassName = &sc
	}
	updated, err := clients.Kube.CoreV1().PersistentVolumeClaims(namespace).Update(ctx, pvc, metav1.UpdateOptions{})
	if err != nil {
		return fmt.Errorf("更新 PVC 失败: %v", err)
	}
	body["name"] = updated.Name
	body["namespace"] = updated.Namespace
	body["cluster"] = cluster
	qty := updated.Spec.Resources.Requests[corev1.ResourceStorage]
	body["capacity"] = qty.String()
	body["status"] = string(updated.Status.Phase)
	return nil
}

func volumeBeforeDelete(ctx context.Context, current map[string]any) error {
	name := fieldText(current, "name", "")
	namespace := fieldText(current, "namespace", "default")
	cluster := fieldText(current, "cluster", "")
	if name == "" {
		return fmt.Errorf("缺少 PVC 名称")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	if err := clients.Kube.CoreV1().PersistentVolumeClaims(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 PVC 失败: %v", err)
	}
	return nil
}

func expandVolumeAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	capacityRaw := fieldText(a.Body, "capacity", "")
	if capacityRaw == "" {
		return nil, fmt.Errorf("缺少目标容量 capacity")
	}
	qty, err := resource.ParseQuantity(capacityRaw)
	if err != nil || qty.Sign() <= 0 {
		return nil, fmt.Errorf("容量格式无效: %s", capacityRaw)
	}
	name := fieldText(a.Current, "name", "")
	namespace := fieldText(a.Current, "namespace", "default")
	cluster := fieldText(a.Current, "cluster", "")
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	pvc, err := clients.Kube.CoreV1().PersistentVolumeClaims(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 PVC 失败: %v", err)
	}
	if cur, ok := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; ok && qty.Cmp(cur) < 0 {
		return nil, fmt.Errorf("目标容量不能小于当前容量 %s", cur.String())
	} else if ok && qty.Cmp(cur) == 0 {
		return nil, fmt.Errorf("目标容量与当前容量相同（%s），无需扩容", cur.String())
	}
	// 卷扩容要求 StorageClass 开启 allowVolumeExpansion，否则请求只会一直停留在 Pending 或被 API 拒绝。
	if className := pvc.Spec.StorageClassName; className != nil && *className != "" {
		sc, err := clients.Kube.StorageV1().StorageClasses().Get(ctx, *className, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("读取 StorageClass %s 失败: %v", *className, err)
		}
		if sc.AllowVolumeExpansion == nil || !*sc.AllowVolumeExpansion {
			return nil, fmt.Errorf("StorageClass %s 未开启卷扩容（allowVolumeExpansion），无法扩容该 PVC", *className)
		}
	}
	if pvc.Spec.Resources.Requests == nil {
		pvc.Spec.Resources.Requests = corev1.ResourceList{}
	}
	pvc.Spec.Resources.Requests[corev1.ResourceStorage] = qty
	updated, err := clients.Kube.CoreV1().PersistentVolumeClaims(namespace).Update(ctx, pvc, metav1.UpdateOptions{})
	if err != nil {
		return nil, fmt.Errorf("扩容 PVC 失败: %v", err)
	}
	a.Current["capacity"] = qty.String()
	if updated.Status.Phase != "" {
		a.Current["status"] = string(updated.Status.Phase)
	}
	return a.Save(ctx)
}

func parseStringListField(raw any) []string {
	switch t := raw.(type) {
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s := strings.TrimSpace(fmt.Sprint(item)); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return t
	case string:
		parts := strings.FieldsFunc(t, func(r rune) bool { return r == ',' || r == '\n' || r == ';' })
		out := make([]string, 0, len(parts))
		for _, part := range parts {
			if s := strings.TrimSpace(part); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func parseTopologyField(raw any) []corev1.TopologySelectorTerm {
	if raw == nil {
		return nil
	}
	var decoded []corev1.TopologySelectorTerm
	switch t := raw.(type) {
	case string:
		if strings.TrimSpace(t) == "" {
			return nil
		}
		if err := json.Unmarshal([]byte(t), &decoded); err != nil {
			return nil
		}
	case []any:
		buf, _ := json.Marshal(t)
		if err := json.Unmarshal(buf, &decoded); err != nil {
			return nil
		}
	case []corev1.TopologySelectorTerm:
		return t
	}
	return decoded
}

func classBeforeCreate(ctx context.Context, body map[string]any) error {
	name := fieldText(body, "name", "")
	cluster := fieldText(body, "cluster", "")
	provisioner := fieldText(body, "provisioner", "")
	if name == "" || provisioner == "" {
		return fmt.Errorf("StorageClass 名称和 provisioner 不能为空")
	}
	reclaim := corev1.PersistentVolumeReclaimDelete
	switch fieldText(body, "reclaimPolicy", "Delete") {
	case "Retain":
		reclaim = corev1.PersistentVolumeReclaimRetain
	case "Delete":
		reclaim = corev1.PersistentVolumeReclaimDelete
	default:
		return fmt.Errorf("不支持的回收策略")
	}
	binding := storagev1.VolumeBindingImmediate
	switch fieldText(body, "bindingMode", "Immediate") {
	case "Immediate":
		binding = storagev1.VolumeBindingImmediate
	case "WaitForFirstConsumer":
		binding = storagev1.VolumeBindingWaitForFirstConsumer
	default:
		return fmt.Errorf("不支持的绑定模式")
	}
	allowExpansion := boolField(body, "allowExpansion", true)
	isDefault := boolField(body, "isDefault", false)
	annotations := map[string]string{}
	if isDefault {
		annotations["storageclass.kubernetes.io/is-default-class"] = "true"
	}
	sc := &storagev1.StorageClass{
		ObjectMeta:           metav1.ObjectMeta{Name: name, Annotations: annotations},
		Provisioner:          provisioner,
		ReclaimPolicy:        &reclaim,
		VolumeBindingMode:    &binding,
		AllowVolumeExpansion: &allowExpansion,
	}
	parameters, err := parseClassParameters(fieldText(body, "parameters", ""))
	if err != nil {
		return err
	}
	sc.Parameters = parameters
	if mountOptions := parseStringListField(body["mountOptions"]); len(mountOptions) > 0 {
		sc.MountOptions = mountOptions
	}
	if allowed := parseTopologyField(body["allowedTopologies"]); len(allowed) > 0 {
		sc.AllowedTopologies = allowed
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	// 新的默认 StorageClass 必须撤销其它类的默认标记，否则会出现多个默认类（API 会拒绝创建）。
	if isDefault {
		if err := clearOtherDefaultClasses(ctx, clients, name); err != nil {
			return err
		}
	}
	if _, err := clients.Kube.StorageV1().StorageClasses().Create(ctx, sc, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("StorageClass %s 已存在", name)
		}
		return fmt.Errorf("创建 StorageClass 失败: %v", err)
	}
	body["name"] = name
	body["cluster"] = cluster
	body["provisioner"] = provisioner
	body["reclaimPolicy"] = string(reclaim)
	body["bindingMode"] = string(binding)
	body["allowExpansion"] = allowExpansion
	body["isDefault"] = isDefault
	body["volumes"] = 0
	if len(parameters) > 0 {
		raw, _ := json.Marshal(parameters)
		body["parameters"] = string(raw)
	} else {
		delete(body, "parameters")
	}
	return nil
}

// parseClassParameters 解析 StorageClass 参数（JSON 对象，键值均为字符串）。
func parseClassParameters(raw string) (map[string]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	params := map[string]string{}
	if err := json.Unmarshal([]byte(raw), &params); err != nil {
		return nil, fmt.Errorf("StorageClass 参数必须是 JSON 对象，例如 {\"type\":\"gp3\"}")
	}
	return params, nil
}

// clearOtherDefaultClasses 撤销除 except 之外所有 StorageClass 的默认标记。
func clearOtherDefaultClasses(ctx context.Context, clients *kubeclient.Clients, except string) error {
	list, err := clients.Kube.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("读取 StorageClass 失败: %v", err)
	}
	for i := range list.Items {
		item := &list.Items[i]
		if item.Name == except || item.Annotations[defaultClassAnnotation] != "true" {
			continue
		}
		if item.Annotations == nil {
			continue
		}
		item.Annotations[defaultClassAnnotation] = "false"
		if _, err := clients.Kube.StorageV1().StorageClasses().Update(ctx, item, metav1.UpdateOptions{}); err != nil {
			return fmt.Errorf("更新 StorageClass %s 失败: %v", item.Name, err)
		}
	}
	return nil
}

// defaultClassAnnotation 是 Kubernetes 识别默认 StorageClass 的注解。
const defaultClassAnnotation = "storageclass.kubernetes.io/is-default-class"

func classBeforeUpdate(ctx context.Context, id uint64, current, body map[string]any) error {
	merged := mergeStorageFields(current, body)
	name := fieldText(merged, "name", "")
	cluster := fieldText(merged, "cluster", "")
	if name == "" {
		return fmt.Errorf("StorageClass 名称不能为空")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	sc, err := clients.Kube.StorageV1().StorageClasses().Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 StorageClass 失败: %v", err)
	}
	if provisioner := fieldText(merged, "provisioner", ""); provisioner != "" && provisioner != sc.Provisioner {
		return fmt.Errorf("StorageClass provisioner 创建后不可修改")
	}
	if reclaimText := fieldText(merged, "reclaimPolicy", ""); reclaimText != "" {
		switch reclaimText {
		case "Retain":
			value := corev1.PersistentVolumeReclaimRetain
			sc.ReclaimPolicy = &value
		case "Delete":
			value := corev1.PersistentVolumeReclaimDelete
			sc.ReclaimPolicy = &value
		default:
			return fmt.Errorf("不支持的回收策略")
		}
	}
	if bindingText := fieldText(merged, "bindingMode", ""); bindingText != "" {
		switch bindingText {
		case "Immediate":
			value := storagev1.VolumeBindingImmediate
			sc.VolumeBindingMode = &value
		case "WaitForFirstConsumer":
			value := storagev1.VolumeBindingWaitForFirstConsumer
			sc.VolumeBindingMode = &value
		default:
			return fmt.Errorf("不支持的绑定模式")
		}
	}
	allowDefault := false
	if sc.AllowVolumeExpansion != nil {
		allowDefault = *sc.AllowVolumeExpansion
	}
	allowExpansion := boolField(merged, "allowExpansion", allowDefault)
	sc.AllowVolumeExpansion = &allowExpansion
	if _, has := body["parameters"]; has {
		parameters, err := parseClassParameters(fieldText(body, "parameters", ""))
		if err != nil {
			return err
		}
		sc.Parameters = parameters
	}
	if _, has := body["mountOptions"]; has {
		sc.MountOptions = parseStringListField(body["mountOptions"])
	}
	if _, has := body["allowedTopologies"]; has {
		sc.AllowedTopologies = parseTopologyField(body["allowedTopologies"])
	}
	isDefault := boolField(merged, "isDefault", false)
	if sc.Annotations == nil {
		sc.Annotations = map[string]string{}
	}
	if isDefault {
		if err := clearOtherDefaultClasses(ctx, clients, name); err != nil {
			return err
		}
		sc.Annotations[defaultClassAnnotation] = "true"
	} else {
		delete(sc.Annotations, defaultClassAnnotation)
	}
	updated, err := clients.Kube.StorageV1().StorageClasses().Update(ctx, sc, metav1.UpdateOptions{})
	if err != nil {
		return fmt.Errorf("更新 StorageClass 失败: %v", err)
	}
	body["name"] = updated.Name
	body["cluster"] = cluster
	body["provisioner"] = updated.Provisioner
	// 回收策略与绑定模式在集群对象上是可选字段，为空时不能解引用。
	body["reclaimPolicy"] = ""
	if updated.ReclaimPolicy != nil {
		body["reclaimPolicy"] = string(*updated.ReclaimPolicy)
	}
	body["bindingMode"] = ""
	if updated.VolumeBindingMode != nil {
		body["bindingMode"] = string(*updated.VolumeBindingMode)
	}
	body["allowExpansion"] = updated.AllowVolumeExpansion != nil && *updated.AllowVolumeExpansion
	body["isDefault"] = updated.Annotations[defaultClassAnnotation] == "true"
	if len(updated.Parameters) > 0 {
		raw, _ := json.Marshal(updated.Parameters)
		body["parameters"] = string(raw)
	} else {
		delete(body, "parameters")
	}
	return nil
}

func classBeforeDelete(ctx context.Context, current map[string]any) error {
	name := fieldText(current, "name", "")
	cluster := fieldText(current, "cluster", "")
	if name == "" {
		return fmt.Errorf("缺少 StorageClass 名称")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	if err := clients.Kube.StorageV1().StorageClasses().Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 StorageClass 失败: %v", err)
	}
	return nil
}

func setDefaultClassAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name := fieldText(a.Current, "name", "")
	cluster := fieldText(a.Current, "cluster", "")
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	list, err := clients.Kube.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 StorageClass 失败: %v", err)
	}
	for i := range list.Items {
		item := &list.Items[i]
		ann := item.Annotations
		if ann == nil {
			ann = map[string]string{}
		}
		if item.Name == name {
			ann["storageclass.kubernetes.io/is-default-class"] = "true"
		} else if ann["storageclass.kubernetes.io/is-default-class"] == "true" {
			ann["storageclass.kubernetes.io/is-default-class"] = "false"
		} else {
			continue
		}
		item.Annotations = ann
		if _, err := clients.Kube.StorageV1().StorageClasses().Update(ctx, item, metav1.UpdateOptions{}); err != nil {
			return nil, fmt.Errorf("更新 StorageClass %s 失败: %v", item.Name, err)
		}
	}
	if _, err := a.DB.ExecContext(ctx,
		"UPDATE `storage_classes` SET data = JSON_SET(data, '$.isDefault', false) WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? AND id <> ?",
		cluster, a.ID,
	); err != nil {
		return nil, err
	}
	a.Current["isDefault"] = true
	return a.Save(ctx)
}

var volumeSnapshotGVR = schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshots"}
var volumeSnapshotClassGVR = schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshotclasses"}

func buildVolumeSnapshotObject(name, namespace, source, className string) *unstructured.Unstructured {
	spec := map[string]any{
		"source": map[string]any{"persistentVolumeClaimName": source},
	}
	if strings.TrimSpace(className) != "" {
		spec["volumeSnapshotClassName"] = className
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "snapshot.storage.k8s.io/v1",
		"kind":       "VolumeSnapshot",
		"metadata":   map[string]any{"name": name, "namespace": namespace},
		"spec":       spec,
	}}
}

func chooseSnapshotClassName(body map[string]any, classes []unstructured.Unstructured) (string, error) {
	if explicit := fieldText(body, "snapshotClass", ""); explicit != "" {
		return explicit, nil
	}
	if len(classes) == 0 {
		return "", fmt.Errorf("集群未安装 VolumeSnapshotClass，请先安装快照 CRD 与 CSI snapshotter")
	}
	defaultName := ""
	for i := range classes {
		if classes[i].GetAnnotations()["snapshot.storage.kubernetes.io/is-default-class"] == "true" {
			defaultName = classes[i].GetName()
			break
		}
	}
	if defaultName != "" {
		return defaultName, nil
	}
	if len(classes) == 1 {
		return classes[0].GetName(), nil
	}
	return "", fmt.Errorf("集群存在多个 VolumeSnapshotClass 且没有默认类，请显式选择 snapshotClass")
}

func snapshotBeforeCreate(ctx context.Context, body map[string]any) error {
	name := fieldText(body, "name", "")
	namespace := fieldText(body, "namespace", "default")
	cluster := fieldText(body, "cluster", "")
	source := fieldText(body, "source", "")
	if name == "" || source == "" || source == "-" {
		return fmt.Errorf("快照名称与来源 PVC 不能为空")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	className := fieldText(body, "snapshotClass", "")
	if className == "" {
		classList, err := clients.Dynamic.Resource(volumeSnapshotClassGVR).List(ctx, metav1.ListOptions{})
		if err != nil {
			return fmt.Errorf("读取 VolumeSnapshotClass 失败（请确认集群已安装 snapshot CRD）: %v", err)
		}
		className, err = chooseSnapshotClassName(body, classList.Items)
		if err != nil {
			return err
		}
	}
	obj := buildVolumeSnapshotObject(name, namespace, source, className)
	if _, err := clients.Dynamic.Resource(volumeSnapshotGVR).Namespace(namespace).Create(ctx, obj, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("快照 %s 已存在于命名空间 %s", name, namespace)
		}
		return fmt.Errorf("创建 VolumeSnapshot 失败（请确认集群已安装 snapshot CRD）: %v", err)
	}
	body["name"] = name
	body["namespace"] = namespace
	body["cluster"] = cluster
	body["source"] = source
	body["snapshotClass"] = className
	body["status"] = "Pending"
	body["created"] = time.Now().Format("2006-01-02 15:04:05")
	body["expires"] = fieldText(body, "expires", "-")
	kubeclient.TriggerClusterSync(cluster)
	return nil
}

func snapshotBeforeUpdate(ctx context.Context, id uint64, current, body map[string]any) error {
	// VolumeSnapshot 的可变字段主要是 labels/annotations；状态由快照控制器维护，禁止通过普通 PUT 修改。
	if status := fieldText(body, "status", ""); status != "" && status != fieldText(current, "status", "") {
		return fmt.Errorf("快照状态由 Kubernetes 控制器维护，不能手工修改")
	}
	if source := fieldText(body, "source", ""); source != "" && source != fieldText(current, "source", "") {
		return fmt.Errorf("快照来源 PVC 创建后不可修改")
	}
	return nil
}

func snapshotBeforeDelete(ctx context.Context, current map[string]any) error {
	name := fieldText(current, "name", "")
	namespace := fieldText(current, "namespace", "default")
	cluster := fieldText(current, "cluster", "")
	if name == "" {
		return fmt.Errorf("缺少快照名称")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	err = clients.Dynamic.Resource(volumeSnapshotGVR).Namespace(namespace).Delete(ctx, name, metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 VolumeSnapshot 失败: %v", err)
	}
	return nil
}

func restoreSnapshotAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	snapshotName := fieldText(a.Current, "name", "")
	namespace := fieldText(a.Current, "namespace", "default")
	cluster := fieldText(a.Current, "cluster", "")
	if snapshotName == "" {
		return nil, fmt.Errorf("缺少快照名称")
	}
	targetName := fieldText(a.Body, "target", "")
	if targetName == "" {
		targetName = snapshotName + "-restored-" + time.Now().Format("20060102150405")
	}
	if len(targetName) > 63 {
		targetName = targetName[:63]
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	src, err := clients.Dynamic.Resource(volumeSnapshotGVR).Namespace(namespace).Get(ctx, snapshotName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 VolumeSnapshot 失败: %v", err)
	}
	statusMap, _ := src.Object["status"].(map[string]any)
	if ready, ok := statusMap["readyToUse"].(bool); !ok || !ready {
		return nil, fmt.Errorf("VolumeSnapshot %s 尚未 readyToUse，不能恢复", snapshotName)
	}
	capacityText := fieldText(statusMap, "restoreSize", fieldText(a.Body, "capacity", ""))
	capacity := resource.MustParse("1Gi")
	accessModes := []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}
	var storageClassName *string
	var volumeMode *corev1.PersistentVolumeMode
	sourcePVCName, _, _ := unstructured.NestedString(src.Object, "spec", "source", "persistentVolumeClaimName")
	if sourcePVCName != "" {
		if sourcePVC, pvcErr := clients.Kube.CoreV1().PersistentVolumeClaims(namespace).Get(ctx, sourcePVCName, metav1.GetOptions{}); pvcErr == nil {
			if q, ok := sourcePVC.Spec.Resources.Requests[corev1.ResourceStorage]; ok && q.Sign() > 0 {
				capacity = q.DeepCopy()
			}
			if len(sourcePVC.Spec.AccessModes) > 0 {
				accessModes = append([]corev1.PersistentVolumeAccessMode(nil), sourcePVC.Spec.AccessModes...)
			}
			if sourcePVC.Spec.StorageClassName != nil {
				sc := *sourcePVC.Spec.StorageClassName
				storageClassName = &sc
			}
			if sourcePVC.Spec.VolumeMode != nil {
				mode := *sourcePVC.Spec.VolumeMode
				volumeMode = &mode
			}
		}
	}
	if capacityText != "" {
		if q, err := resource.ParseQuantity(capacityText); err == nil && q.Sign() > 0 {
			capacity = q
		}
	}
	snapshotAPIGroup := "snapshot.storage.k8s.io"
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: targetName, Namespace: namespace, Annotations: map[string]string{"kcloudde.io/restored-from": snapshotName}},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      accessModes,
			VolumeMode:       volumeMode,
			Resources:        corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: capacity}},
			DataSource:       &corev1.TypedLocalObjectReference{APIGroup: &snapshotAPIGroup, Kind: "VolumeSnapshot", Name: snapshotName},
			StorageClassName: storageClassName,
		},
	}
	if sc := fieldText(a.Body, "storageClass", ""); sc != "" {
		pvc.Spec.StorageClassName = &sc
	}
	if rawModes := fieldText(a.Body, "accessMode", ""); rawModes != "" {
		modes, err := parseAccessModes(rawModes)
		if err != nil {
			return nil, err
		}
		pvc.Spec.AccessModes = modes
	}
	if _, err := clients.Kube.CoreV1().PersistentVolumeClaims(namespace).Create(ctx, pvc, metav1.CreateOptions{}); err != nil {
		return nil, fmt.Errorf("从快照恢复 PVC 失败: %v", err)
	}
	return map[string]any{"name": snapshotName, "restoredPVC": targetName, "namespace": namespace, "cluster": cluster, "lines": []string{fmt.Sprintf("已从快照 %s 恢复到新 PVC %s/%s", snapshotName, namespace, targetName)}}, nil
}

func mergeStorageFields(current, body map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range current {
		out[k] = v
	}
	for k, v := range body {
		if v == nil {
			delete(out, k)
		} else {
			out[k] = v
		}
	}
	return out
}
