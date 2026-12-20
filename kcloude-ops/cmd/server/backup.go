package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
)

var snapshotGVR = schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshots"}

const (
	backupLabel = "kcloudde.io/backup"
	batchLabel  = "kcloudde.io/backup-batch"
)

func nextBackupTime(schedule string) string {
	schedule = strings.TrimSpace(schedule)
	if schedule == "" || schedule == "<nil>" {
		return "-"
	}
	spec, err := cron.ParseStandard(schedule)
	if err != nil {
		return "-"
	}
	return spec.Next(time.Now()).Format("2006-01-02 15:04:05")
}

func parseSizeGiB(raw string) float64 {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return 0
	}
	n, err := strconv.ParseFloat(strings.TrimSuffix(fields[0], "Gi"), 64)
	if err != nil {
		n, err = strconv.ParseFloat(fields[0], 64)
		if err != nil {
			return 0
		}
	}
	if len(fields) < 2 {
		// 纯数字按 GiB 处理
		return n
	}
	unit := strings.ToLower(fields[1])
	switch {
	case strings.HasPrefix(unit, "t"):
		return n * 1024
	case strings.HasPrefix(unit, "g"):
		return n
	case strings.HasPrefix(unit, "m"):
		return n / 1024
	case strings.HasPrefix(unit, "k"):
		return n / (1024 * 1024)
	default:
		return n / (1024 * 1024 * 1024)
	}
}

func formatGiB(bytes float64) string {
	return fmt.Sprintf("%.1f Gi", bytes/(1024*1024*1024))
}

func shortHash(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:])[:8]
}

func backupLabelValue(name string) string {
	base := sanitizeKubeName(name)
	if len(base) > 46 {
		base = base[:46]
	}
	return base + "-" + shortHash(name)
}

func kubeNameWithHash(prefix, base, suffix string) string {
	maxBase := 63 - len(prefix) - len(suffix) - 9
	if maxBase < 1 {
		maxBase = 1
	}
	if len(base) > maxBase {
		base = base[:maxBase]
	}
	base = strings.Trim(base, "-")
	if base == "" {
		base = "x"
	}
	return prefix + base + "-" + shortHash(prefix+base+suffix) + suffix
}

func performBackup(ctx context.Context, current map[string]any) (map[string]any, []string, error) {
	name := strings.TrimSpace(fmt.Sprint(current["name"]))
	namespace := strings.TrimSpace(fmt.Sprint(current["namespace"]))
	cluster := strings.TrimSpace(fmt.Sprint(current["cluster"]))
	if namespace == "" || namespace == "<nil>" || namespace == "全部" {
		namespace = "default"
	}
	if cluster == "<nil>" {
		cluster = ""
	}
	if name == "" || name == "<nil>" {
		return current, nil, fmt.Errorf("缺少备份策略名称")
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return current, nil, err
	}
	pvcs, err := clients.Kube.CoreV1().PersistentVolumeClaims(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return current, nil, fmt.Errorf("读取命名空间 %s 的 PVC 失败: %w", namespace, err)
	}
	if len(pvcs.Items) == 0 {
		return current, nil, fmt.Errorf("命名空间 %s 中未找到 PVC，无法创建卷快照备份", namespace)
	}
	batch := strconv.FormatInt(time.Now().Unix(), 10)
	totalBytes := 0.0
	snapshots := make([]string, 0, len(pvcs.Items))
	lines := make([]string, 0, len(pvcs.Items)+1)
	for _, pvc := range pvcs.Items {
		snapName := kubeNameWithHash("bk-", sanitizeKubeName(pvc.Name), "-"+batch)
		obj := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "snapshot.storage.k8s.io/v1",
			"kind":       "VolumeSnapshot",
			"metadata": map[string]any{
				"name":      snapName,
				"namespace": namespace,
				"labels": map[string]any{
					backupLabel: backupLabelValue(name),
					batchLabel:  batch,
				},
			},
			"spec": map[string]any{
				"source": map[string]any{
					"persistentVolumeClaimName": pvc.Name,
				},
			},
		}}
		if _, err := clients.Dynamic.Resource(snapshotGVR).Namespace(namespace).Create(ctx, obj, metav1.CreateOptions{}); err != nil {
			// 当前批次前序快照已创建，失败时做 best-effort 清理，避免留下半批次快照。
			for _, created := range snapshots {
				_ = clients.Dynamic.Resource(snapshotGVR).Namespace(namespace).Delete(ctx, created, metav1.DeleteOptions{})
			}
			return current, nil, fmt.Errorf("创建 VolumeSnapshot %s 失败（请确认集群已安装 snapshot CRD）: %w", snapName, err)
		}
		snapshots = append(snapshots, snapName)
		if q, ok := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; ok {
			totalBytes += float64(q.Value())
		}
		lines = append(lines, fmt.Sprintf("已为 PVC %s/%s 创建快照 %s", namespace, pvc.Name, snapName))
	}
	// 等待快照控制器确认 ReadyToUse，避免把刚创建的对象误报为成功。
	if len(snapshots) > 0 {
		deadline := time.Now().Add(2 * time.Minute)
		allReady := false
		readyCount := 0
		for time.Now().Before(deadline) {
			readyCount = 0
			for _, snapName := range snapshots {
				obj, getErr := clients.Dynamic.Resource(snapshotGVR).Namespace(namespace).Get(ctx, snapName, metav1.GetOptions{})
				if getErr != nil {
					continue
				}
				status, _ := obj.Object["status"].(map[string]any)
				if ready, ok := status["readyToUse"].(bool); ok && ready {
					readyCount++
				}
			}
			if readyCount == len(snapshots) {
				allReady = true
				break
			}
			select {
			case <-ctx.Done():
				return current, nil, ctx.Err()
			case <-time.After(2 * time.Second):
			}
		}
		if !allReady {
			return current, nil, fmt.Errorf("备份批次 %s 在等待窗口内未全部就绪（%d/%d）", batch, readyCount, len(snapshots))
		}
	}
	now := crud.Now()
	current["lastBackup"] = now
	current["lastRunAt"] = now
	current["lastResult"] = "成功"
	current["size"] = formatGiB(totalBytes)
	current["nextBackup"] = nextBackupTime(fmt.Sprint(current["schedule"]))
	current["status"] = "Active"
	current["lastSnapshots"] = snapshots
	current["lastBatch"] = batch
	lines = append(lines, fmt.Sprintf("备份批次 %s 完成，共 %d 个快照，容量约 %s", batch, len(snapshots), formatGiB(totalBytes)))
	return current, lines, nil
}

func sanitizeKubeName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			continue
		}
		s = strings.ReplaceAll(s, string(r), "-")
	}
	s = strings.Trim(s, "-")
	if len(s) > 30 {
		s = s[:30]
	}
	if s == "" {
		return "backup"
	}
	return s
}

func runBackupAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	updated, lines, err := performBackup(ctx, a.Current)
	if err != nil {
		return nil, err
	}
	for k, v := range updated {
		a.Current[k] = v
	}
	saved, err := a.Save(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for k, v := range saved {
		out[k] = v
	}
	out["lines"] = lines
	return out, nil
}

func restoreBackupAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name := strings.TrimSpace(fmt.Sprint(a.Current["name"]))
	namespace := strings.TrimSpace(fmt.Sprint(a.Current["namespace"]))
	cluster := strings.TrimSpace(fmt.Sprint(a.Current["cluster"]))
	if namespace == "" || namespace == "<nil>" || namespace == "全部" {
		namespace = "default"
	}
	if cluster == "<nil>" {
		cluster = ""
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return nil, err
	}
	list, err := clients.Dynamic.Resource(snapshotGVR).Namespace(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: backupLabel + "=" + backupLabelValue(name),
	})
	if err != nil {
		return nil, fmt.Errorf("查询备份快照失败: %w", err)
	}
	if len(list.Items) == 0 {
		return nil, fmt.Errorf("未找到备份策略 %s 创建的 VolumeSnapshot，请先执行立即备份", name)
	}
	batches := map[string]bool{}
	for _, item := range list.Items {
		batches[item.GetLabels()[batchLabel]] = true
	}
	batchKeys := make([]string, 0, len(batches))
	for b := range batches {
		batchKeys = append(batchKeys, b)
	}
	sort.Strings(batchKeys)
	latestBatch := batchKeys[len(batchKeys)-1]
	snapshotAPIGroup := "snapshot.storage.k8s.io"
	restored := make([]string, 0)
	lines := make([]string, 0)
	for _, item := range list.Items {
		if item.GetLabels()[batchLabel] != latestBatch {
			continue
		}
		spec, _ := item.Object["spec"].(map[string]any)
		source, _ := spec["source"].(map[string]any)
		sourcePVC, _ := source["persistentVolumeClaimName"].(string)
		if sourcePVC == "" {
			continue
		}
		status, _ := item.Object["status"].(map[string]any)
		if ready, ok := status["readyToUse"].(bool); !ok || !ready {
			return nil, fmt.Errorf("最近备份批次的快照 %s 尚未就绪，不能恢复", item.GetName())
		}
		sizeText, _ := status["restoreSize"].(string)
		accessModes := []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}
		storageClass := ""
		capacity := resource.MustParse("1Gi")
		if orig, err := clients.Kube.CoreV1().PersistentVolumeClaims(namespace).Get(ctx, sourcePVC, metav1.GetOptions{}); err == nil {
			accessModes = orig.Spec.AccessModes
			if orig.Spec.StorageClassName != nil {
				storageClass = *orig.Spec.StorageClassName
			}
			if q, ok := orig.Spec.Resources.Requests[corev1.ResourceStorage]; ok {
				capacity = q
			}
		}
		if sizeText != "" {
			if q, err := resource.ParseQuantity(sizeText); err == nil && q.Sign() > 0 {
				capacity = q
			}
		}
		restoreName := kubeNameWithHash("", sourcePVC, "-r-"+latestBatch)
		pvc := &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{
				Name:      restoreName,
				Namespace: namespace,
				Labels:    map[string]string{"kcloudde.io/restored-from": backupLabelValue(name)},
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: accessModes,
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceStorage: capacity},
				},
				DataSource: &corev1.TypedLocalObjectReference{
					APIGroup: &snapshotAPIGroup,
					Kind:     "VolumeSnapshot",
					Name:     item.GetName(),
				},
			},
		}
		if storageClass != "" {
			pvc.Spec.StorageClassName = &storageClass
		}
		if _, err := clients.Kube.CoreV1().PersistentVolumeClaims(namespace).Create(ctx, pvc, metav1.CreateOptions{}); err != nil {
			if apierrors.IsAlreadyExists(err) {
				lines = append(lines, fmt.Sprintf("PVC %s 已存在，跳过恢复", restoreName))
				continue
			}
			for _, created := range restored {
				_ = clients.Kube.CoreV1().PersistentVolumeClaims(namespace).Delete(ctx, created, metav1.DeleteOptions{})
			}
			return nil, fmt.Errorf("从快照 %s 恢复 PVC 失败: %w", item.GetName(), err)
		}
		restored = append(restored, restoreName)
		lines = append(lines, fmt.Sprintf("已从快照 %s 恢复到新 PVC %s/%s", item.GetName(), namespace, restoreName))
	}
	if len(restored) == 0 {
		return nil, fmt.Errorf("备份批次 %s 没有可恢复的快照（目标 PVC 可能已存在）", latestBatch)
	}
	now := crud.Now()
	a.Current["lastRestore"] = now
	a.Current["lastRestoreResult"] = "成功"
	a.Current["lastRestoreAt"] = now
	a.Current["lastRestoredPVCs"] = restored
	saved, err := a.Save(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for k, v := range saved {
		out[k] = v
	}
	out["lines"] = lines
	return out, nil
}

func toggleBackupAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	if fmt.Sprint(a.Current["status"]) == "Paused" {
		a.Current["status"] = "Active"
		a.Current["nextBackup"] = nextBackupTime(fmt.Sprint(a.Current["schedule"]))
	} else {
		a.Current["status"] = "Paused"
		a.Current["nextBackup"] = "-"
	}
	return a.Save(ctx)
}
