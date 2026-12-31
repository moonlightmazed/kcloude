package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
)

const (
	helmOperationQueueSize  = 256
	helmOperationWorkers    = 2
	helmOperationTimeout    = 4 * time.Minute
	helmOperationStaleAfter = 2 * time.Minute
)

var (
	helmOperationQueueMu  sync.Mutex
	helmOperationQueue    chan uint64
	helmOperationInsertMu sync.Mutex
	helmWorkerIDOnce      sync.Once
	helmWorkerIDValue     string
)

func helmOperationWorkerID() string {
	helmWorkerIDOnce.Do(func() {
		hostname, _ := os.Hostname()
		helmWorkerIDValue = fmt.Sprintf("%s-%d-%d", hostname, os.Getpid(), time.Now().UnixNano())
	})
	return helmWorkerIDValue
}

func helmOperationsResource() *crud.Resource {
	return &crud.Resource{
		Name:           "helm-operations",
		Table:          "workload_helm_operations",
		NameField:      "name",
		IdentityFields: []string{"name"},
		Hidden:         []string{"payload", "roles", "groups"},
		Search:         []string{"action", "release", "namespace", "cluster", "status", "chart"},
		Filter:         []string{"status", "action", "namespace", "cluster"},
		Sort:           []string{"name", "createdAt", "updatedAt", "status", "action"},
		ClusterScoped:  true,
		BeforeCreate:   helmOperationBeforeCreate,
		BeforeUpdate:   helmOperationBeforeUpdate,
		BeforeDelete:   helmOperationBeforeDelete,
		AfterCreate:    helmOperationAfterCreate,
		Actions: map[string]crud.ActionFunc{
			"logs":  helmOperationLogsAction,
			"retry": helmOperationRetryAction,
		},
	}
}

func prepareHelmOperationCreate(ctx context.Context, body map[string]any) error {
	action := strings.ToLower(mapString(body, "action", ""))
	if action != "install" {
		return fmt.Errorf("仅支持通过 Helm 操作安装应用；升级、回滚、卸载请在 Helm 应用上执行对应动作")
	}
	cluster := mapString(body, "cluster", "")
	namespace := mapString(body, "namespace", "default")
	if namespace == "" {
		namespace = "default"
	}
	if cluster == "" {
		return fmt.Errorf("Helm 操作缺少集群")
	}
	if err := validateHelmNamespace(namespace); err != nil {
		return err
	}
	projectID, err := helmProjectIDFromBody(body)
	if err != nil {
		return err
	}
	if err := helmValidateProjectForCluster(ctx, projectID, cluster); err != nil {
		return err
	}
	charts, err := helmChartsFromBody(body, "")
	if err != nil {
		return err
	}
	if len(charts) == 0 {
		return fmt.Errorf("Helm 操作至少需要一个 chart")
	}
	for _, chartReq := range charts {
		if err := validateHelmChartRequest(chartReq); err != nil {
			return err
		}
		if _, err := helmChartValues(chartReq); err != nil {
			return err
		}
	}
	options, err := helmInstallOptionsFromBody(body)
	if err != nil {
		return err
	}
	first := charts[0]
	payload := map[string]any{
		"charts": charts, "timeout": options.Timeout.String(), "wait": options.Wait,
		"noHooks": options.NoHooks, "disableOpenAPIValidation": options.DisableOpenAPIValidation,
		"namespace": namespace, "cluster": cluster,
	}
	if projectID > 0 {
		payload["projectId"] = projectID
	}
	if raw, exists := body["timeout"]; exists && raw != nil {
		payload["timeout"] = raw
	}
	for _, key := range []string{"values", "chartUrl", "chartSource", "chartName", "description", "labels"} {
		if value, exists := first[key]; exists {
			payload[key] = value
		}
	}
	payload["repo"] = mapString(first, "repo", "")
	payload["chart"] = mapString(first, "chartName", "")
	payload["version"] = mapString(first, "version", "")
	payload["releaseName"] = mapString(first, "releaseName", "")
	if value, exists := body["annotations"]; exists {
		payload["annotations"] = value
	}
	for _, key := range []string{"values", "chartUrl", "chartSource", "chartName", "releaseName", "branch", "charts", "annotations", "labels", "timeout", "wait", "noHooks", "disableOpenAPIValidation", "projectId"} {
		delete(body, key)
	}
	body["payload"] = payload
	body["action"] = "install"
	body["release"] = mapString(first, "releaseName", "")
	body["namespace"] = namespace
	body["cluster"] = cluster
	body["repo"] = mapString(first, "repo", "")
	body["chart"] = mapString(first, "chartName", "")
	body["version"] = mapString(first, "version", "")
	body["description"] = mapString(first, "description", mapString(body, "description", "Installed by Kcloude"))
	if projectID > 0 {
		body["projectId"] = projectID
	}
	body["status"] = "Pending"
	body["progress"] = 0
	body["createdAt"] = crud.Now()
	body["updatedAt"] = crud.Now()
	body["logs"] = []string{"操作已进入 Helm 队列"}
	body["name"] = fmt.Sprintf("helm-op-%d", time.Now().UnixNano())
	applyHelmOperationIdentity(ctx, body)
	return nil
}

func applyHelmOperationIdentity(ctx context.Context, body map[string]any) {
	identity := middleware.IdentityFromContext(ctx)
	if identity == nil {
		body["actor"] = "system"
		body["roles"] = []string{}
		body["groups"] = []string{}
		return
	}
	body["actor"] = identity.Actor
	body["roles"] = append([]string{}, identity.Roles...)
	body["groups"] = append([]string{}, identity.Groups...)
}

func helmOperationBeforeCreate(ctx context.Context, body map[string]any) error {
	return prepareHelmOperationCreate(ctx, body)
}

func helmOperationBeforeUpdate(_ context.Context, _ uint64, _, _ map[string]any) error {
	return fmt.Errorf("Helm 操作记录不可修改，请通过重试创建新操作")
}

func helmOperationBeforeDelete(_ context.Context, _ map[string]any) error {
	return fmt.Errorf("Helm 操作记录不可删除")
}

func helmOperationAfterCreate(_ context.Context, _ *sql.DB, id uint64, _ map[string]any) error {
	return enqueueHelmOperationID(id)
}

func helmOperationPublicView(op map[string]any) map[string]any {
	keys := []string{
		"_id", "id", "name", "action", "status", "progress", "release", "namespace", "cluster",
		"chart", "version", "repo", "description", "message", "error", "result", "createdAt",
		"startedAt", "finishedAt", "updatedAt", "retriedFrom", "attempt", "logs",
	}
	out := map[string]any{}
	for _, key := range keys {
		if value, ok := op[key]; ok {
			out[key] = value
		}
	}
	return out
}

func startHelmOperationQueue(conn *sql.DB) {
	workloadDB = conn
	helmOperationQueueMu.Lock()
	if helmOperationQueue != nil {
		helmOperationQueueMu.Unlock()
		return
	}
	queue := make(chan uint64, helmOperationQueueSize)
	helmOperationQueue = queue
	helmOperationQueueMu.Unlock()
	for i := 0; i < helmOperationWorkers; i++ {
		go helmOperationWorker(queue)
	}
	recoverHelmOperations(conn)
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			recoverHelmOperations(conn)
		}
	}()
	logger.Printf("[workload] Helm 操作队列已启动（workers=%d）", helmOperationWorkers)
}

func currentHelmOperationQueue() chan uint64 {
	helmOperationQueueMu.Lock()
	defer helmOperationQueueMu.Unlock()
	return helmOperationQueue
}

func enqueueHelmOperationID(id uint64) error {
	queue := currentHelmOperationQueue()
	if queue == nil {
		return fmt.Errorf("Helm 操作队列暂不可用")
	}
	queue <- id
	return nil
}

func helmOperationHeartbeatStale(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return true
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return time.Since(parsed) > helmOperationStaleAfter
		}
	}
	return true
}

func claimHelmOperation(id uint64) (bool, error) {
	if workloadDB == nil {
		return false, fmt.Errorf("Helm 操作存储不可用")
	}
	now := crud.Now()
	res, err := workloadDB.Exec(
		"UPDATE `workload_helm_operations` SET data = JSON_SET(data, '$.status', 'Running', '$.progress', 10, '$.startedAt', ?, '$.heartbeatAt', ?, '$.workerId', ?, '$.updatedAt', ?) WHERE id = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.status')) = 'Pending'",
		now, now, helmOperationWorkerID(), now, id)
	if err != nil {
		return false, err
	}
	affected, _ := res.RowsAffected()
	if affected > 0 {
		bumpWorkloadCRUDCache("workload_helm_operations")
	}
	return affected > 0, nil
}

func heartbeatHelmOperation(id uint64) {
	if workloadDB == nil {
		return
	}
	_, _ = workloadDB.Exec(
		"UPDATE `workload_helm_operations` SET data = JSON_SET(data, '$.heartbeatAt', ?) WHERE id = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.status')) = 'Running' AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.workerId')) = ?",
		crud.Now(), id, helmOperationWorkerID())
}

func recoverHelmOperations(conn *sql.DB) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rows, err := conn.QueryContext(ctx,
		"SELECT id, data FROM `workload_helm_operations` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.status')) IN ('Pending','Running') ORDER BY id")
	if err != nil {
		logger.Printf("[workload] 恢复 Helm 操作队列失败: %v", err)
		return
	}
	type pendingOperation struct {
		id     uint64
		status string
	}
	pending := make([]pendingOperation, 0)
	for rows.Next() {
		var id uint64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			continue
		}
		data := map[string]any{}
		if json.Unmarshal(raw, &data) != nil {
			continue
		}
		pending = append(pending, pendingOperation{id: id, status: mapString(data, "status", "")})
	}
	_ = rows.Close()
	for _, item := range pending {
		if item.status == "Running" {
			op, loadErr := loadHelmOperation(item.id)
			if loadErr != nil || mapString(op, "status", "") != "Running" {
				continue
			}
			lastSeen := mapString(op, "heartbeatAt", mapString(op, "startedAt", ""))
			if !helmOperationHeartbeatStale(lastSeen) {
				continue
			}
			_ = mutateHelmOperation(item.id, func(current map[string]any) error {
				if mapString(current, "status", "") != "Running" {
					return nil
				}
				current["status"] = "Failed"
				current["error"] = "服务重启或执行实例失联导致 Helm 操作中断，请重试"
				current["finishedAt"] = crud.Now()
				current["updatedAt"] = crud.Now()
				current["logs"] = appendHelmOperationLog(current, "操作因执行实例失联中断")
				return nil
			})
			continue
		}
		_ = enqueueHelmOperationID(item.id)
	}
}

func appendHelmOperationLog(op map[string]any, line string) []any {
	lines := []any{}
	switch current := op["logs"].(type) {
	case []any:
		lines = append(lines, current...)
	case []string:
		for _, item := range current {
			lines = append(lines, item)
		}
	}
	lines = append(lines, fmt.Sprintf("%s %s", crud.Now(), line))
	if len(lines) > 200 {
		lines = lines[len(lines)-200:]
	}
	return lines
}

func helmOperationLogLines(op map[string]any) []string {
	lines := make([]string, 0)
	switch current := op["logs"].(type) {
	case []any:
		for _, item := range current {
			lines = append(lines, fmt.Sprint(item))
		}
	case []string:
		lines = append(lines, current...)
	}
	return lines
}

func helmOperationStringSlice(op map[string]any, key string) []string {
	switch current := op[key].(type) {
	case []string:
		return append([]string{}, current...)
	case []any:
		out := make([]string, 0, len(current))
		for _, item := range current {
			if value := strings.TrimSpace(fmt.Sprint(item)); value != "" {
				out = append(out, value)
			}
		}
		return out
	default:
		return nil
	}
}

func helmOperationContext(parent context.Context, op map[string]any) context.Context {
	ctx := middleware.WithIdentityGroups(parent, mapString(op, "actor", "system"),
		helmOperationStringSlice(op, "roles"), helmOperationStringSlice(op, "groups"))
	return ctx
}

func loadHelmOperation(id uint64) (map[string]any, error) {
	if workloadDB == nil {
		return nil, fmt.Errorf("Helm 操作存储不可用")
	}
	var raw []byte
	if err := workloadDB.QueryRow("SELECT data FROM `workload_helm_operations` WHERE id = ?", id).Scan(&raw); err != nil {
		return nil, err
	}
	op := map[string]any{}
	if err := json.Unmarshal(raw, &op); err != nil {
		return nil, err
	}
	op["_id"] = id
	return op, nil
}

func saveHelmOperation(op map[string]any) error {
	if workloadDB == nil {
		return fmt.Errorf("Helm 操作存储不可用")
	}
	id := helmOperationID(op)
	if id <= 0 {
		return fmt.Errorf("Helm 操作缺少 ID")
	}
	op["updatedAt"] = crud.Now()
	rawData := cloneMap(op)
	delete(rawData, "_id")
	raw, err := json.Marshal(rawData)
	if err != nil {
		return err
	}
	if _, err := workloadDB.Exec("UPDATE `workload_helm_operations` SET data = ? WHERE id = ?", raw, id); err != nil {
		return err
	}
	bumpWorkloadCRUDCache("workload_helm_operations")
	return nil
}

func helmOperationID(op map[string]any) int {
	switch value := op["_id"].(type) {
	case uint64:
		return int(value)
	case int:
		return value
	case int64:
		return int(value)
	case float64:
		return int(value)
	case json.Number:
		n, _ := value.Int64()
		return int(n)
	case string:
		n, _ := strconv.Atoi(value)
		return n
	default:
		return 0
	}
}

func mutateHelmOperation(id uint64, mutate func(map[string]any) error) error {
	op, err := loadHelmOperation(id)
	if err != nil {
		return err
	}
	if err := mutate(op); err != nil {
		return err
	}
	return saveHelmOperation(op)
}

func bumpWorkloadCRUDCache(table string) {
	cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0).
		Bump(context.Background(), "kcloudde:crud:"+table+":ver")
}

func helmOperationWorker(queue chan uint64) {
	for id := range queue {
		runHelmOperation(id)
	}
}

func runHelmOperation(id uint64) {
	op, err := loadHelmOperation(id)
	if err != nil {
		logger.Printf("[workload] 读取 Helm 操作 %d 失败: %v", id, err)
		return
	}
	if mapString(op, "status", "") != "Pending" {
		return
	}
	claimed, claimErr := claimHelmOperation(id)
	if claimErr != nil {
		logger.Printf("[workload] 抢占 Helm 操作 %d 失败: %v", id, claimErr)
		return
	}
	if !claimed {
		return
	}
	if err := mutateHelmOperation(id, func(current map[string]any) error {
		current["logs"] = appendHelmOperationLog(current, "开始执行 "+mapString(current, "action", "")+" "+mapString(current, "release", ""))
		return nil
	}); err != nil {
		logger.Printf("[workload] 更新 Helm 操作 %d 日志失败: %v", id, err)
	}
	stopHeartbeat := make(chan struct{})
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				heartbeatHelmOperation(id)
			case <-stopHeartbeat:
				return
			}
		}
	}()
	defer close(stopHeartbeat)
	parent, cancel := context.WithTimeout(context.Background(), helmOperationTimeoutFor(op))
	defer cancel()
	ctx := helmOperationContext(parent, op)
	result, execErr := executeHelmOperation(ctx, op)
	action := mapString(op, "action", "")
	release := mapString(op, "release", "")
	namespace := mapString(op, "namespace", "default")
	cluster := mapString(op, "cluster", "")
	chart := mapString(op, "chart", "")
	version := mapString(op, "version", "")
	if execErr != nil {
		if !strings.HasPrefix(action, "cluster-tool-") {
			refreshParent, refreshCancel := context.WithTimeout(context.Background(), 20*time.Second)
			refreshCtx := helmOperationContext(refreshParent, op)
			_ = refreshHelmAppFromCluster(refreshCtx, op)
			refreshCancel()
		}
		_ = mutateHelmOperation(id, func(current map[string]any) error {
			current["status"] = "Failed"
			current["progress"] = 0
			current["error"] = execErr.Error()
			current["finishedAt"] = crud.Now()
			current["logs"] = appendHelmOperationLog(current, "操作失败: "+execErr.Error())
			return nil
		})
		auditHelmOperation(mapString(op, "actor", "system"), action, cluster, namespace, release, chart, version, "失败", execErr.Error())
		return
	}
	if err := mutateHelmOperation(id, func(current map[string]any) error {
		current["status"] = "Succeeded"
		current["progress"] = 100
		delete(current, "error")
		current["result"] = result
		current["finishedAt"] = crud.Now()
		current["logs"] = appendHelmOperationLog(current, "操作成功")
		return nil
	}); err != nil {
		logger.Printf("[workload] 保存 Helm 操作 %d 成功结果失败: %v", id, err)
	}
	auditHelmOperation(mapString(op, "actor", "system"), action, cluster, namespace, release, chart, version, "成功", "Helm 操作完成")
}

func helmResultReleases(result map[string]any) []map[string]any {
	if result == nil {
		return nil
	}
	switch list := result["releases"].(type) {
	case []map[string]any:
		return list
	case []any:
		out := make([]map[string]any, 0, len(list))
		for _, item := range list {
			if entry, ok := item.(map[string]any); ok {
				out = append(out, entry)
			}
		}
		return out
	default:
		return nil
	}
}

func helmCompletedError(err error, result map[string]any) error {
	if err == nil {
		return nil
	}
	completed := helmOperationStringSlice(result, "completed")
	if len(completed) == 0 {
		return err
	}
	return fmt.Errorf("%w（已完成: %s）", err, strings.Join(completed, ", "))
}

func persistHelmReleases(ctx context.Context, current map[string]any, appID uint64, releases []map[string]any) (map[string]any, error) {
	currentName := mapString(current, "name", "")
	var primary map[string]any
	for _, summary := range releases {
		if currentName != "" && mapString(summary, "name", "") == currentName {
			updated := mergeWorkloadFields(current, summary)
			if err := saveWorkloadRow(ctx, "workload_helm_apps", appID, updated); err != nil {
				return nil, err
			}
			primary = updated
			continue
		}
		if _, err := upsertHelmAppRow(ctx, summary); err != nil {
			return nil, err
		}
	}
	if primary == nil && len(releases) > 0 {
		primary = mergeWorkloadFields(current, releases[0])
		if err := saveWorkloadRow(ctx, "workload_helm_apps", appID, primary); err != nil {
			return nil, err
		}
	}
	if primary == nil {
		primary = current
	}
	return primary, nil
}

func executeHelmOperation(ctx context.Context, op map[string]any) (map[string]any, error) {
	action := mapString(op, "action", "")
	payload, _ := op["payload"].(map[string]any)
	if payload == nil {
		payload = map[string]any{}
	}
	switch action {
	case "install":
		request := map[string]any{
			"name":      mapString(op, "release", ""),
			"namespace": mapString(op, "namespace", "default"),
			"cluster":   mapString(op, "cluster", ""),
			"repo":      mapString(op, "repo", ""),
			"chart":     mapString(op, "chart", ""),
			"version":   mapString(op, "version", ""),
		}
		for key, value := range payload {
			request[key] = value
		}
		result, err := performHelmInstall(ctx, request)
		releases := helmResultReleases(result)
		if err != nil {
			for _, summary := range releases {
				_, _ = upsertHelmAppRow(ctx, summary)
			}
			return nil, helmCompletedError(err, result)
		}
		appIDs := make([]uint64, 0, len(releases))
		for _, summary := range releases {
			id, upsertErr := upsertHelmAppRow(ctx, summary)
			if upsertErr != nil {
				return nil, fmt.Errorf("保存 Helm 应用记录失败: %w", upsertErr)
			}
			appIDs = append(appIDs, id)
		}
		response := map[string]any{"appIds": appIDs, "releases": releases}
		if len(releases) > 0 {
			response["appId"] = appIDs[0]
			response["release"] = releases[0]
		}
		return response, nil
	case "upgrade":
		appID, ok := crud.Int(payload, "appId")
		if !ok || appID <= 0 {
			return nil, fmt.Errorf("升级操作缺少 Helm 应用 ID")
		}
		current, err := loadWorkloadRowByID(ctx, "workload_helm_apps", uint64(appID))
		if err != nil {
			return nil, fmt.Errorf("读取 Helm 应用失败: %w", err)
		}
		request := map[string]any{}
		for key, value := range payload {
			if key != "appId" {
				request[key] = value
			}
		}
		result, err := performHelmUpgrade(ctx, current, request)
		releases := helmResultReleases(result)
		if err != nil {
			_, _ = persistHelmReleases(ctx, current, uint64(appID), releases)
			return nil, helmCompletedError(err, result)
		}
		updated, err := persistHelmReleases(ctx, current, uint64(appID), releases)
		if err != nil {
			return nil, err
		}
		if len(releases) == 0 {
			updated = mergeWorkloadFields(current, result)
			if err := saveWorkloadRow(ctx, "workload_helm_apps", uint64(appID), updated); err != nil {
				return nil, err
			}
		}
		return map[string]any{"appId": appID, "releases": releases, "release": updated}, nil
	case "rollback":
		appID, ok := crud.Int(payload, "appId")
		revision, hasRevision := crud.Int(payload, "revision")
		if !ok || appID <= 0 || !hasRevision || revision < 1 {
			return nil, fmt.Errorf("回滚操作缺少应用 ID 或有效 revision")
		}
		current, err := loadWorkloadRowByID(ctx, "workload_helm_apps", uint64(appID))
		if err != nil {
			return nil, fmt.Errorf("读取 Helm 应用失败: %w", err)
		}
		updated, err := performHelmRollback(ctx, current, revision)
		if err != nil {
			return nil, err
		}
		if err := saveWorkloadRow(ctx, "workload_helm_apps", uint64(appID), updated); err != nil {
			return nil, err
		}
		newRevision, _ := crud.Int(updated, "revision")
		return map[string]any{"appId": appID, "targetRevision": revision, "newRevision": newRevision, "release": updated}, nil
	case "uninstall":
		appID, ok := crud.Int(payload, "appId")
		if !ok || appID <= 0 {
			return nil, fmt.Errorf("卸载操作缺少 Helm 应用 ID")
		}
		current, err := loadWorkloadRowByID(ctx, "workload_helm_apps", uint64(appID))
		if err != nil {
			return nil, fmt.Errorf("读取 Helm 应用失败: %w", err)
		}
		if err := helmUninstallReleaseWithOptions(ctx, current, payload); err != nil {
			return nil, err
		}
		dryRun, _ := helmBoolOption(payload, "dryRun", false)
		if !dryRun {
			if err := deleteWorkloadRow(ctx, "workload_helm_apps", uint64(appID)); err != nil {
				return nil, err
			}
		}
		return map[string]any{"appId": appID, "uninstalled": !dryRun, "dryRun": dryRun, "release": mapString(current, "name", "")}, nil
	default:
		if strings.HasPrefix(action, "cluster-tool-") {
			return executeClusterToolOperation(ctx, action, payload)
		}
		return nil, fmt.Errorf("不支持的 Helm 操作 %s", action)
	}
}

func loadWorkloadRowByID(ctx context.Context, table string, id uint64) (map[string]any, error) {
	if workloadDB == nil {
		return nil, fmt.Errorf("数据库不可用")
	}
	var raw []byte
	if err := workloadDB.QueryRowContext(ctx, fmt.Sprintf("SELECT data FROM `%s` WHERE id = ?", table), id).Scan(&raw); err != nil {
		return nil, err
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	data["_id"] = id
	return data, nil
}

func saveWorkloadRow(ctx context.Context, table string, id uint64, data map[string]any) error {
	if workloadDB == nil {
		return fmt.Errorf("数据库不可用")
	}
	name := mapString(data, "name", mapString(data, "app", ""))
	rowData := cloneMap(data)
	delete(rowData, "_id")
	raw, err := json.Marshal(rowData)
	if err != nil {
		return err
	}
	if _, err := workloadDB.ExecContext(ctx, fmt.Sprintf("UPDATE `%s` SET name = ?, data = ? WHERE id = ?", table), name, raw, id); err != nil {
		return err
	}
	bumpWorkloadCRUDCache(table)
	return nil
}

func deleteWorkloadRow(ctx context.Context, table string, id uint64) error {
	if workloadDB == nil {
		return fmt.Errorf("数据库不可用")
	}
	if _, err := workloadDB.ExecContext(ctx, fmt.Sprintf("DELETE FROM `%s` WHERE id = ?", table), id); err != nil {
		return err
	}
	bumpWorkloadCRUDCache(table)
	return nil
}

func upsertHelmAppRow(ctx context.Context, summary map[string]any) (uint64, error) {
	if workloadDB == nil {
		return 0, fmt.Errorf("数据库不可用")
	}
	name := mapString(summary, "name", "")
	raw, err := json.Marshal(summary)
	if err != nil {
		return 0, err
	}
	if _, err := workloadDB.ExecContext(ctx,
		"INSERT INTO `workload_helm_apps` (name, data) VALUES (?, ?) ON DUPLICATE KEY UPDATE name = VALUES(name), data = VALUES(data)",
		name, raw); err != nil {
		return 0, err
	}
	var id uint64
	err = workloadDB.QueryRowContext(ctx,
		"SELECT id FROM `workload_helm_apps` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.namespace')) = ? AND name = ? LIMIT 1",
		mapString(summary, "cluster", ""), mapString(summary, "namespace", "default"), name).Scan(&id)
	bumpWorkloadCRUDCache("workload_helm_apps")
	return id, err
}

func refreshHelmAppFromCluster(ctx context.Context, op map[string]any) error {
	payload, _ := op["payload"].(map[string]any)
	appID, _ := crud.Int(payload, "appId")
	cluster := mapString(op, "cluster", "")
	namespace := mapString(op, "namespace", "default")
	release := mapString(op, "release", "")
	repo := mapString(op, "repo", "-")
	var current map[string]any
	var err error
	if appID > 0 {
		current, err = loadWorkloadRowByID(ctx, "workload_helm_apps", uint64(appID))
		if err != nil {
			return err
		}
		repo = mapString(current, "repo", repo)
	}
	releases, err := helmReleaseHistory(ctx, cluster, namespace, release)
	if err != nil || len(releases) == 0 {
		return err
	}
	latest := releases[len(releases)-1]
	summary := storedHelmReleaseSummary(latest, repo)
	summary["cluster"] = cluster
	summary["namespace"] = namespace
	if current == nil {
		_, err = upsertHelmAppRow(ctx, summary)
		return err
	}
	updated := mergeWorkloadFields(current, summary)
	return saveWorkloadRow(ctx, "workload_helm_apps", uint64(appID), updated)
}

func storedHelmReleaseSummary(rel *kubeclient.HelmRelease, repo string) map[string]any {
	if rel == nil {
		return map[string]any{}
	}
	updated := rel.Info.LastDeployed
	if updated == "" {
		updated = rel.Info.FirstDeployed
	}
	if parsed, err := time.Parse(time.RFC3339, updated); err == nil {
		updated = parsed.Local().Format("2006-01-02 15:04:05")
	}
	return map[string]any{
		"name":        rel.Name,
		"namespace":   rel.Namespace,
		"chart":       rel.Chart.Metadata.Name,
		"repo":        repo,
		"version":     rel.Chart.Metadata.Version,
		"appVersion":  rel.Chart.Metadata.AppVersion,
		"status":      strings.ToLower(rel.Info.Status),
		"revision":    rel.Version,
		"updated":     updated,
		"description": rel.Info.Description,
	}
}

func insertAndEnqueueHelmOperation(ctx context.Context, a *crud.ActionContext, op map[string]any) (map[string]any, error) {
	helmOperationInsertMu.Lock()
	defer helmOperationInsertMu.Unlock()
	if release := mapString(op, "release", ""); release != "" {
		active, err := hasActiveHelmOperation(ctx, mapString(op, "cluster", ""), mapString(op, "namespace", "default"), release)
		if err != nil {
			return nil, err
		}
		if active {
			return nil, fmt.Errorf("该 Release 已有进行中的 Helm 操作，请等待完成")
		}
	}
	id, err := a.Insert(ctx, "workload_helm_operations", "name", op)
	if err != nil {
		return nil, fmt.Errorf("创建 Helm 操作失败: %w", err)
	}
	op["_id"] = id
	bumpWorkloadCRUDCache("workload_helm_operations")
	if err := enqueueHelmOperationID(id); err != nil {
		_ = mutateHelmOperation(id, func(current map[string]any) error {
			current["status"] = "Failed"
			current["error"] = err.Error()
			current["finishedAt"] = crud.Now()
			return nil
		})
		return nil, err
	}
	return helmOperationPublicView(op), nil
}

func hasActiveHelmOperation(ctx context.Context, cluster, namespace, release string) (bool, error) {
	if workloadDB == nil {
		return false, fmt.Errorf("数据库不可用")
	}
	var count int
	err := workloadDB.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM `workload_helm_operations` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.namespace')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.release')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.status')) IN ('Pending','Running')",
		cluster, namespace, release).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func newHelmOperationBase(ctx context.Context, action, release, namespace, cluster, chart, version, repo string) map[string]any {
	op := map[string]any{
		"name":      fmt.Sprintf("helm-op-%d", time.Now().UnixNano()),
		"action":    action,
		"release":   release,
		"namespace": namespace,
		"cluster":   cluster,
		"chart":     chart,
		"version":   version,
		"repo":      repo,
		"status":    "Pending",
		"progress":  0,
		"createdAt": crud.Now(),
		"updatedAt": crud.Now(),
		"logs":      []string{"操作已进入 Helm 队列"},
	}
	applyHelmOperationIdentity(ctx, op)
	return op
}

func enqueueHelmAppOperation(ctx context.Context, a *crud.ActionContext, action string, body map[string]any) (map[string]any, error) {
	release := mapString(a.Current, "name", "")
	namespace := mapString(body, "namespace", mapString(a.Current, "namespace", "default"))
	if namespace == "" {
		namespace = "default"
	}
	cluster := mapString(a.Current, "cluster", "")
	chart := mapString(body, "chart", mapString(a.Current, "chart", ""))
	version := mapString(body, "version", mapString(a.Current, "version", ""))
	repo := mapString(body, "repo", mapString(a.Current, "repo", ""))
	op := newHelmOperationBase(ctx, action, release, namespace, cluster, chart, version, repo)
	payload := map[string]any{"appId": a.ID}
	switch action {
	case "upgrade":
		if err := validateHelmNamespace(namespace); err != nil {
			return nil, err
		}
		projectID, err := helmProjectIDFromBody(body)
		if err != nil {
			return nil, err
		}
		if projectID == 0 {
			projectID, _ = helmProjectIDFromBody(a.Current)
		}
		if err := helmValidateProjectForCluster(ctx, projectID, cluster); err != nil {
			return nil, err
		}
		if rawCharts, exists := body["charts"]; exists && rawCharts != nil {
			if list, ok := rawCharts.([]any); ok {
				for _, entry := range list {
					item, _ := entry.(map[string]any)
					if item == nil || strings.TrimSpace(mapString(item, "releaseName", mapString(item, "release", ""))) == "" {
						return nil, fmt.Errorf("升级操作每个 chart 都必须提供 releaseName")
					}
				}
			}
		}
		charts, err := helmChartsFromBody(body, release)
		if err != nil {
			return nil, err
		}
		for _, chartReq := range charts {
			if mapString(chartReq, "releaseName", "") == "" {
				return nil, fmt.Errorf("升级操作每个 chart 都必须提供 releaseName")
			}
			if err := validateHelmChartRequest(chartReq); err != nil {
				return nil, err
			}
			if _, err := helmChartValues(chartReq); err != nil {
				return nil, err
			}
		}
		options, err := helmInstallOptionsFromBody(body)
		if err != nil {
			return nil, err
		}
		force, err := helmBoolOption(body, "force", false)
		if err != nil {
			return nil, err
		}
		takeOwnership, err := helmBoolOption(body, "takeOwnership", false)
		if err != nil {
			return nil, err
		}
		cleanupOnFail, err := helmBoolOption(body, "cleanupOnFail", false)
		if err != nil {
			return nil, err
		}
		historyMax := 5
		if raw, exists := body["historyMax"]; exists && raw != nil {
			value, ok := crud.Int(body, "historyMax")
			if !ok || value < 0 {
				return nil, fmt.Errorf("historyMax 必须是非负整数")
			}
			if value > 0 {
				historyMax = value
			}
		}
		payload["charts"] = charts
		payload["timeout"] = options.Timeout.String()
		if raw, exists := body["timeout"]; exists && raw != nil {
			payload["timeout"] = raw
		}
		payload["wait"] = options.Wait
		payload["noHooks"] = options.NoHooks
		payload["disableOpenAPIValidation"] = options.DisableOpenAPIValidation
		payload["force"] = force
		payload["takeOwnership"] = takeOwnership
		payload["cleanupOnFail"] = cleanupOnFail
		payload["historyMax"] = historyMax
		payload["namespace"] = namespace
		if projectID > 0 {
			payload["projectId"] = projectID
		}
		first := charts[0]
		for _, key := range []string{"values", "repo", "chart", "version", "chartUrl", "chartSource", "chartName", "description", "resetValues", "labels"} {
			if key == "chart" {
				if value, exists := first["chartName"]; exists {
					payload[key] = value
				}
				continue
			}
			if value, exists := first[key]; exists {
				payload[key] = value
			}
		}
		op["chart"] = mapString(first, "chartName", chart)
		op["version"] = mapString(first, "version", version)
		op["repo"] = mapString(first, "repo", repo)
	case "rollback":
		revision, ok := crud.Int(body, "revision")
		if !ok || revision < 1 {
			return nil, fmt.Errorf("回滚需要正整数 revision")
		}
		payload["revision"] = revision
	case "uninstall":
		options, err := helmInstallOptionsFromBody(body)
		if err != nil {
			return nil, err
		}
		dryRun, err := helmBoolOption(body, "dryRun", false)
		if err != nil {
			return nil, err
		}
		keepHistory, err := helmBoolOption(body, "keepHistory", false)
		if err != nil {
			return nil, err
		}
		payload["timeout"] = options.Timeout.String()
		if raw, exists := body["timeout"]; exists && raw != nil {
			payload["timeout"] = raw
		}
		payload["dryRun"] = dryRun
		payload["keepHistory"] = keepHistory
		payload["noHooks"] = options.NoHooks
		payload["description"] = mapString(body, "description", "Uninstalled by Kcloude")
	default:
		return nil, fmt.Errorf("不支持的 Helm 应用操作 %s", action)
	}
	op["payload"] = payload
	return insertAndEnqueueHelmOperation(ctx, a, op)
}

func helmOperationLogsAction(_ context.Context, a *crud.ActionContext) (map[string]any, error) {
	lines := helmOperationLogLines(a.Current)
	if len(lines) == 0 {
		lines = []string{"暂无操作日志"}
	}
	return map[string]any{
		"name":   mapString(a.Current, "name", ""),
		"status": mapString(a.Current, "status", ""),
		"error":  mapString(a.Current, "error", ""),
		"lines":  lines,
		"result": a.Current["result"],
	}, nil
}

func helmOperationRetryAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	if mapString(a.Current, "status", "") != "Failed" {
		return nil, fmt.Errorf("只有失败的 Helm 操作可以重试")
	}
	payload, _ := a.Current["payload"].(map[string]any)
	if payload == nil {
		return nil, fmt.Errorf("原 Helm 操作缺少执行参数")
	}
	action := mapString(a.Current, "action", "")
	op := newHelmOperationBase(ctx, action,
		mapString(a.Current, "release", ""), mapString(a.Current, "namespace", "default"),
		mapString(a.Current, "cluster", ""), mapString(a.Current, "chart", ""),
		mapString(a.Current, "version", ""), mapString(a.Current, "repo", ""))
	op["payload"] = cloneMap(payload)
	op["retriedFrom"] = mapString(a.Current, "name", "")
	attempt, _ := crud.Int(a.Current, "attempt")
	op["attempt"] = attempt + 1
	return insertAndEnqueueHelmOperation(ctx, a, op)
}

func cloneMap(source map[string]any) map[string]any {
	raw, _ := json.Marshal(source)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out
}

func auditHelmOperation(actor, action, cluster, namespace, release, chart, version, result, detail string) {
	resource := "helm-apps"
	auditAction := "helm." + action
	if strings.HasPrefix(action, "cluster-tool-") {
		resource = "cluster-tools"
		auditAction = action
	}
	payload, _ := json.Marshal(map[string]any{
		"actor":    actor,
		"action":   auditAction,
		"resource": resource,
		"cluster":  cluster,
		"detail":   strings.TrimSpace(fmt.Sprintf("%s/%s chart=%s version=%s: %s", namespace, release, chart, version, detail)),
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
		logger.Printf("[workload] 写入 Helm 操作审计失败: %v", err)
		return
	}
	_ = resp.Body.Close()
}
