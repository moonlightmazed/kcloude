package main

import (
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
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
	"kcloude/kcloude-common/logger"
)

var snapshotGVR = schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshots"}

const (
	backupLabel = "kcloudde.io/backup"
	batchLabel  = "kcloudde.io/backup-batch"
)

// backupJobTimeout 是单个备份任务的执行上限；等待快照就绪最长需要 2 分钟，远超网关对同步请求的 60 秒超时。
const backupJobTimeout = 10 * time.Minute

// runningBackups 记录正在后台执行的备份任务，避免同一策略被调度器与手动触发重复执行。
var runningBackups = struct {
	sync.Mutex
	m map[uint64]bool
}{m: map[uint64]bool{}}

// backupJobStart 尝试把备份任务标记为执行中；已有任务在执行时返回 false。
func backupJobStart(id uint64) bool {
	runningBackups.Lock()
	defer runningBackups.Unlock()
	if runningBackups.m[id] {
		return false
	}
	runningBackups.m[id] = true
	return true
}

func backupJobFinish(id uint64) {
	runningBackups.Lock()
	delete(runningBackups.m, id)
	runningBackups.Unlock()
}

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

var (
	retentionDaysPattern  = regexp.MustCompile(`(\d+)\s*(天|日|d)`)
	retentionWeeksPattern = regexp.MustCompile(`(\d+)\s*(周|星期|w)`)
	retentionPlainPattern = regexp.MustCompile(`^(\d+)$`)
)

// parseRetentionDays 解析保留期（如“7 天”“30d”“2 周”）；未填写、永久或无法识别时返回 0，表示不自动清理。
func parseRetentionDays(raw string) int {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" || raw == "<nil>" || raw == "-" || strings.Contains(raw, "永久") || strings.Contains(raw, "永不") {
		return 0
	}
	if m := retentionWeeksPattern.FindStringSubmatch(raw); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n * 7
	}
	if m := retentionDaysPattern.FindStringSubmatch(raw); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	if m := retentionPlainPattern.FindStringSubmatch(raw); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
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

// backupNamespaceScope 返回备份策略覆盖的命名空间范围；all=true 表示集群内全部命名空间。
// 之前“全部”被悄悄替换成 default，界面显示与实际备份范围不一致。
func backupNamespaceScope(namespace string) (ns string, all bool) {
	namespace = strings.TrimSpace(namespace)
	if namespace == "" || namespace == "<nil>" {
		return "default", false
	}
	if namespace == "全部" || strings.EqualFold(namespace, "all") {
		return metav1.NamespaceAll, true
	}
	return namespace, false
}

// snapshotRef 定位一个 VolumeSnapshot；覆盖全部命名空间时快照分散在不同命名空间中。
type snapshotRef struct {
	namespace string
	name      string
}

func (s snapshotRef) String() string { return s.namespace + "/" + s.name }

// snapshotNameFor 生成快照名称；哈希基于完整的“命名空间/PVC”，避免不同命名空间的同名 PVC 截断后冲突。
func snapshotNameFor(ns, pvc, batch string) string {
	return "bk-" + sanitizeKubeName(pvc) + "-" + shortHash(ns+"/"+pvc+"-"+batch) + "-" + batch
}

// pruneBackupSnapshots 删除由指定备份策略创建、且早于保留期的快照。
func pruneBackupSnapshots(ctx context.Context, clients *kubeclient.Clients, listNamespace, label string, keepDays int) (int, error) {
	list, err := clients.Dynamic.Resource(snapshotGVR).Namespace(listNamespace).List(ctx, metav1.ListOptions{
		LabelSelector: backupLabel + "=" + label,
	})
	if err != nil {
		return 0, fmt.Errorf("查询备份快照失败: %w", err)
	}
	cutoff := time.Now().AddDate(0, 0, -keepDays)
	pruned := 0
	for _, item := range list.Items {
		created := item.GetCreationTimestamp().Time
		if created.IsZero() || created.After(cutoff) {
			continue
		}
		if err := clients.Dynamic.Resource(snapshotGVR).Namespace(item.GetNamespace()).Delete(ctx, item.GetName(), metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return pruned, fmt.Errorf("删除过期快照 %s/%s 失败: %w", item.GetNamespace(), item.GetName(), err)
		}
		pruned++
	}
	return pruned, nil
}

func cloneRecord(data map[string]any) map[string]any {
	out := map[string]any{}
	raw, err := json.Marshal(data)
	if err != nil {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	return out
}

func performBackup(ctx context.Context, current map[string]any) (map[string]any, []string, error) {
	name := strings.TrimSpace(fmt.Sprint(current["name"]))
	cluster := strings.TrimSpace(fmt.Sprint(current["cluster"]))
	namespace, _ := backupNamespaceScope(fmt.Sprint(current["namespace"]))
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
	created := make([]snapshotRef, 0, len(pvcs.Items))
	lines := make([]string, 0, len(pvcs.Items)+2)
	for _, pvc := range pvcs.Items {
		ns := pvc.Namespace
		snapName := snapshotNameFor(ns, pvc.Name, batch)
		obj := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "snapshot.storage.k8s.io/v1",
			"kind":       "VolumeSnapshot",
			"metadata": map[string]any{
				"name":      snapName,
				"namespace": ns,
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
		if _, err := clients.Dynamic.Resource(snapshotGVR).Namespace(ns).Create(ctx, obj, metav1.CreateOptions{}); err != nil {
			// 当前批次前序快照已创建，失败时做 best-effort 清理，避免留下半批次快照。
			for _, ref := range created {
				_ = clients.Dynamic.Resource(snapshotGVR).Namespace(ref.namespace).Delete(ctx, ref.name, metav1.DeleteOptions{})
			}
			return current, nil, fmt.Errorf("创建 VolumeSnapshot %s/%s 失败（请确认集群已安装 snapshot CRD）: %w", ns, snapName, err)
		}
		created = append(created, snapshotRef{namespace: ns, name: snapName})
		if q, ok := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; ok {
			totalBytes += float64(q.Value())
		}
		lines = append(lines, fmt.Sprintf("已为 PVC %s/%s 创建快照 %s", ns, pvc.Name, snapName))
	}
	// 等待快照控制器确认 ReadyToUse，避免把刚创建的对象误报为成功。
	readyCount := 0
	if len(created) > 0 {
		deadline := time.Now().Add(2 * time.Minute)
		allReady := false
		for time.Now().Before(deadline) {
			readyCount = 0
			for _, ref := range created {
				obj, getErr := clients.Dynamic.Resource(snapshotGVR).Namespace(ref.namespace).Get(ctx, ref.name, metav1.GetOptions{})
				if getErr != nil {
					continue
				}
				status, _ := obj.Object["status"].(map[string]any)
				if ready, ok := status["readyToUse"].(bool); ok && ready {
					readyCount++
				}
			}
			if readyCount == len(created) {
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
			return current, nil, fmt.Errorf("备份批次 %s 在等待窗口内未全部就绪（%d/%d）", batch, readyCount, len(created))
		}
	}
	// 按保留期清理旧快照；保留期未配置时不做任何删除。
	if keepDays := parseRetentionDays(fmt.Sprint(current["retention"])); keepDays > 0 {
		pruned, err := pruneBackupSnapshots(ctx, clients, namespace, backupLabelValue(name), keepDays)
		if err != nil {
			lines = append(lines, "清理过期快照失败: "+err.Error())
		} else if pruned > 0 {
			current["lastPruned"] = pruned
			lines = append(lines, fmt.Sprintf("已按保留策略清理 %d 个超过 %d 天的旧快照", pruned, keepDays))
		}
	}
	snapshots := make([]string, 0, len(created))
	for _, ref := range created {
		snapshots = append(snapshots, ref.String())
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
	lines = append(lines, fmt.Sprintf("备份批次 %s 完成，共 %d 个快照，容量约 %s", batch, len(created), formatGiB(totalBytes)))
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

// startBackupJob 在后台执行一次备份任务，并在结束时把结果写回策略记录；同一策略同时只允许一个任务。
// 返回 false 表示该策略已有任务在执行。
func startBackupJob(conn *sql.DB, invalidate func(ctx context.Context, table string), id uint64, data map[string]any) bool {
	if !backupJobStart(id) {
		return false
	}
	record := cloneRecord(data)
	name := fmt.Sprint(record["name"])
	record["lastRunAt"] = crud.Now()
	record["lastResult"] = "执行中"
	go func() {
		defer backupJobFinish(id)
		ctx, cancel := context.WithTimeout(context.Background(), backupJobTimeout)
		defer cancel()
		updated, lines, err := performBackup(ctx, record)
		saveCtx, saveCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer saveCancel()
		if err != nil {
			logger.Printf("[ops] 备份任务 %s 执行失败: %v", name, err)
			updated["lastRunAt"] = crud.Now()
			updated["lastResult"] = "失败: " + err.Error()
		} else {
			logger.Printf("[ops] 备份任务 %s 执行完成: %v", name, lines)
		}
		raw, marshalErr := json.Marshal(updated)
		if marshalErr != nil {
			return
		}
		if _, dbErr := conn.ExecContext(saveCtx, "UPDATE `ops_backups` SET name = ?, data = ? WHERE id = ?", name, raw, id); dbErr != nil {
			logger.Printf("[ops] 保存备份任务 %s 的结果失败: %v", name, dbErr)
			return
		}
		invalidate(saveCtx, "ops_backups")
	}()
	return true
}

// runBackupAction 立即备份：任务在后台执行，接口立即返回，避免等待快照就绪时超过网关超时。
func runBackupAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	if !startBackupJob(a.DB, a.Invalidate, a.ID, a.Current) {
		return nil, fmt.Errorf("该策略已有备份任务在执行中，请稍后刷新查看结果")
	}
	a.Current["lastRunAt"] = crud.Now()
	a.Current["lastResult"] = "执行中"
	return map[string]any{
		"name":    fmt.Sprint(a.Current["name"]),
		"started": true,
		"message": "备份已在后台执行，快照就绪通常需要 1 ~ 2 分钟，请稍后刷新查看结果",
	}, nil
}

func restoreBackupAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name := strings.TrimSpace(fmt.Sprint(a.Current["name"]))
	cluster := strings.TrimSpace(fmt.Sprint(a.Current["cluster"]))
	namespace, allNamespaces := backupNamespaceScope(fmt.Sprint(a.Current["namespace"]))
	listNamespace := namespace
	if allNamespaces {
		listNamespace = metav1.NamespaceAll
	}
	if cluster == "<nil>" {
		cluster = ""
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return nil, err
	}
	list, err := clients.Dynamic.Resource(snapshotGVR).Namespace(listNamespace).List(ctx, metav1.ListOptions{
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
		// 快照与它来源的 PVC 位于同一命名空间，恢复时必须用快照自己的命名空间。
		itemNamespace := item.GetNamespace()
		spec, _ := item.Object["spec"].(map[string]any)
		source, _ := spec["source"].(map[string]any)
		sourcePVC, _ := source["persistentVolumeClaimName"].(string)
		if sourcePVC == "" {
			continue
		}
		status, _ := item.Object["status"].(map[string]any)
		if ready, ok := status["readyToUse"].(bool); !ok || !ready {
			return nil, fmt.Errorf("最近备份批次的快照 %s/%s 尚未就绪，不能恢复", itemNamespace, item.GetName())
		}
		sizeText, _ := status["restoreSize"].(string)
		accessModes := []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}
		storageClass := ""
		capacity := resource.MustParse("1Gi")
		if orig, err := clients.Kube.CoreV1().PersistentVolumeClaims(itemNamespace).Get(ctx, sourcePVC, metav1.GetOptions{}); err == nil {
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
				Namespace: itemNamespace,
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
		if _, err := clients.Kube.CoreV1().PersistentVolumeClaims(itemNamespace).Create(ctx, pvc, metav1.CreateOptions{}); err != nil {
			if apierrors.IsAlreadyExists(err) {
				lines = append(lines, fmt.Sprintf("PVC %s/%s 已存在，跳过恢复", itemNamespace, restoreName))
				continue
			}
			for _, created := range restored {
				parts := strings.SplitN(created, "/", 2)
				if len(parts) == 2 {
					_ = clients.Kube.CoreV1().PersistentVolumeClaims(parts[0]).Delete(ctx, parts[1], metav1.DeleteOptions{})
				}
			}
			return nil, fmt.Errorf("从快照 %s/%s 恢复 PVC 失败: %w", itemNamespace, item.GetName(), err)
		}
		restored = append(restored, itemNamespace+"/"+restoreName)
		lines = append(lines, fmt.Sprintf("已从快照 %s/%s 恢复到新 PVC %s/%s", itemNamespace, item.GetName(), itemNamespace, restoreName))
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
