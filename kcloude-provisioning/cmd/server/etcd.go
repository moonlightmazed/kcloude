package main

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/response"
)

func (a *provisioningApp) listEtcdSnapshots(ctx context.Context, c *app.RequestContext) {
	_, cluster, err := a.findProvisionedCluster(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if !clusterAllowedForRequest(c, text(cluster["name"])) {
		writeError(c, errForbidden("当前账号无权访问集群 %s", text(cluster["name"])))
		return
	}
	rows, err := a.listClusterRows(ctx, "provisioning_etcd_snapshots", text(cluster["name"]))
	if err != nil {
		writeError(c, err)
		return
	}
	response.List(c, rows, int64(len(rows)), 1, max(1, len(rows)))
}

func (a *provisioningApp) createEtcdSnapshot(ctx context.Context, c *app.RequestContext) {
	id, cluster, err := a.findProvisionedCluster(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if !clusterAllowedForRequest(c, text(cluster["name"])) {
		writeError(c, errForbidden("当前账号无权访问集群 %s", text(cluster["name"])))
		return
	}
	if err := requireClusterOwner(ctx, a, c, cluster); err != nil {
		writeError(c, err)
		return
	}
	body, err := decodeBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	name := strings.TrimSpace(text(body["name"]))
	if name == "" {
		name = strings.TrimSpace(text(body["snapshotName"]))
	}
	if name == "" {
		name = fmt.Sprintf("on-demand-%d", mapInt(cluster, "snapshotGeneration", 0)+1)
	}
	existing, _ := a.listRows(ctx, "provisioning_etcd_snapshots", "name = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ?", name, text(cluster["name"]))
	if len(existing) > 0 {
		writeError(c, errConflict("快照 %s 已存在", name))
		return
	}
	generation := a.nextSnapshotGeneration(ctx, cluster)
	cluster["snapshotGeneration"] = generation
	cluster["etcdSnapshotCreate"] = map[string]any{
		"generation": generation, "snapshotName": name, "requestedAt": nowRFC(), "status": "Pending",
	}
	cluster["conditions"] = setCondition(clusterConditions(cluster), "ETCD", "False", "SnapshotCreating", "等待节点执行 etcd 快照")
	cluster["updatedAt"] = nowRFC()
	if err := a.saveCluster(ctx, id, text(cluster["name"]), cluster); err != nil {
		writeError(c, err)
		return
	}
	record := map[string]any{
		"cluster": text(cluster["name"]), "name": name, "snapshotName": name,
		"generation": generation, "status": "Pending", "createdAt": nowRFC(),
		"createdBy": requestActor(c), "s3": mapMap(mapMap(cluster, "rkeConfig"), "etcd")["s3"],
	}
	recordID, err := a.insert(ctx, "provisioning_etcd_snapshots", name, record)
	if err != nil {
		writeError(c, err)
		return
	}
	record["_id"] = recordID
	a.logCluster(ctx, text(cluster["name"]), "info", fmt.Sprintf("创建 etcd 快照意图 %s（generation=%d）", name, generation), mapInt(cluster, "generation", 1))
	_ = a.reconcileCluster(ctx, id)
	response.Created(c, record)
}

func (a *provisioningApp) deleteEtcdSnapshot(ctx context.Context, c *app.RequestContext) {
	_, cluster, err := a.findProvisionedCluster(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if !clusterAllowedForRequest(c, text(cluster["name"])) {
		writeError(c, errForbidden("当前账号无权访问集群 %s", text(cluster["name"])))
		return
	}
	if err := requireClusterOwner(ctx, a, c, cluster); err != nil {
		writeError(c, err)
		return
	}
	name := strings.TrimSpace(string(c.Param("name")))
	rows, _ := a.listRows(ctx, "provisioning_etcd_snapshots", "name = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ?", name, text(cluster["name"]))
	if len(rows) == 0 {
		writeError(c, errNotFound("快照不存在"))
		return
	}
	if err := a.deleteRow(ctx, "provisioning_etcd_snapshots", asUint64(rows[0]["_id"])); err != nil {
		writeError(c, err)
		return
	}
	response.OK(c, map[string]any{"deleted": true, "name": name})
}

func (a *provisioningApp) restoreCluster(ctx context.Context, c *app.RequestContext) {
	id, cluster, err := a.findProvisionedCluster(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if !clusterAllowedForRequest(c, text(cluster["name"])) {
		writeError(c, errForbidden("当前账号无权访问集群 %s", text(cluster["name"])))
		return
	}
	if err := requireClusterOwner(ctx, a, c, cluster); err != nil {
		writeError(c, err)
		return
	}
	body, err := decodeBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	snapshotName := strings.TrimSpace(text(body["snapshotName"]))
	if snapshotName == "" {
		writeError(c, errUnprocessable("缺少 snapshotName"))
		return
	}
	rows, _ := a.listRows(ctx, "provisioning_etcd_snapshots", "name = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ?", snapshotName, text(cluster["name"]))
	if len(rows) == 0 {
		writeError(c, errNotFound("快照 %s 不存在", snapshotName))
		return
	}
	generation := mapInt(cluster, "restoreGeneration", 0) + 1
	restore := map[string]any{
		"generation": generation, "snapshotName": snapshotName,
		"restoreRKE2NodeConfig": mapBool(body, "restoreRKE2NodeConfig", true),
		"status":                "Pending", "requestedAt": nowRFC(), "requestedBy": requestActor(c),
	}
	cluster["restoreGeneration"] = generation
	cluster["etcdSnapshotRestore"] = restore
	cluster["conditions"] = setCondition(clusterConditions(cluster), "ETCD", "False", "Restoring", "等待节点执行 etcd 恢复")
	cluster["updatedAt"] = nowRFC()
	if err := a.saveCluster(ctx, id, text(cluster["name"]), cluster); err != nil {
		writeError(c, err)
		return
	}
	a.logCluster(ctx, text(cluster["name"]), "warning", fmt.Sprintf("请求从快照 %s 恢复（generation=%d）", snapshotName, generation), mapInt(cluster, "generation", 1))
	_ = a.reconcileCluster(ctx, id)
	response.OK(c, map[string]any{"cluster": text(cluster["name"]), "restore": restore})
}

func (a *provisioningApp) rotateCertificates(ctx context.Context, c *app.RequestContext) {
	id, cluster, err := a.findProvisionedCluster(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if !clusterAllowedForRequest(c, text(cluster["name"])) {
		writeError(c, errForbidden("当前账号无权访问集群 %s", text(cluster["name"])))
		return
	}
	if err := requireClusterOwner(ctx, a, c, cluster); err != nil {
		writeError(c, err)
		return
	}
	body, err := decodeBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	services := asStringList(body["services"])
	if len(services) == 0 {
		writeError(c, errUnprocessable("services 不能为空"))
		return
	}
	generation := mapInt(cluster, "certificateRotationGeneration", 0) + 1
	rotation := map[string]any{
		"generation": generation, "services": services, "status": "Pending",
		"requestedAt": nowRFC(), "requestedBy": requestActor(c),
	}
	cluster["certificateRotationGeneration"] = generation
	cluster["rotateCertificates"] = rotation
	cluster["conditions"] = setCondition(clusterConditions(cluster), "CertsGenerated", "False", "Rotating", "等待节点轮换证书")
	cluster["updatedAt"] = nowRFC()
	if err := a.saveCluster(ctx, id, text(cluster["name"]), cluster); err != nil {
		writeError(c, err)
		return
	}
	a.logCluster(ctx, text(cluster["name"]), "info", fmt.Sprintf("请求轮换证书服务 %s（generation=%d）", strings.Join(services, ","), generation), mapInt(cluster, "generation", 1))
	_ = a.reconcileCluster(ctx, id)
	response.OK(c, map[string]any{"cluster": text(cluster["name"]), "rotateCertificates": rotation})
}

func (a *provisioningApp) rotateEncryptionKeys(ctx context.Context, c *app.RequestContext) {
	id, cluster, err := a.findProvisionedCluster(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if !clusterAllowedForRequest(c, text(cluster["name"])) {
		writeError(c, errForbidden("当前账号无权访问集群 %s", text(cluster["name"])))
		return
	}
	if err := requireClusterOwner(ctx, a, c, cluster); err != nil {
		writeError(c, err)
		return
	}
	generation := mapInt(cluster, "encryptionKeyRotationGeneration", 0) + 1
	rotation := map[string]any{
		"generation": generation, "status": "Pending", "requestedAt": nowRFC(), "requestedBy": requestActor(c),
	}
	cluster["encryptionKeyRotationGeneration"] = generation
	cluster["rotateEncryptionKeys"] = rotation
	cluster["conditions"] = setCondition(clusterConditions(cluster), "EncryptSecrets", "False", "Rotating", "等待节点轮换加密密钥")
	cluster["updatedAt"] = nowRFC()
	if err := a.saveCluster(ctx, id, text(cluster["name"]), cluster); err != nil {
		writeError(c, err)
		return
	}
	a.logCluster(ctx, text(cluster["name"]), "info", fmt.Sprintf("请求轮换加密密钥（generation=%d）", generation), mapInt(cluster, "generation", 1))
	_ = a.reconcileCluster(ctx, id)
	response.OK(c, map[string]any{"cluster": text(cluster["name"]), "rotateEncryptionKeys": rotation})
}

func (a *provisioningApp) nextSnapshotGeneration(ctx context.Context, cluster map[string]any) int {
	generation := mapInt(cluster, "snapshotGeneration", 0)
	if current := mapInt(mapMap(cluster, "etcdSnapshotCreate"), "generation", 0); current > generation {
		generation = current
	}
	if rows, err := a.listClusterRows(ctx, "provisioning_etcd_snapshots", text(cluster["name"])); err == nil {
		for _, row := range rows {
			if g := mapInt(row, "generation", 0); g > generation {
				generation = g
			}
		}
	}
	return generation + 1
}

func cronFieldMatch(field string, value, minValue, maxValue int) bool {
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		step := 1
		base := part
		if strings.Contains(part, "/") {
			pieces := strings.SplitN(part, "/", 2)
			base = pieces[0]
			parsedStep, err := strconv.Atoi(pieces[1])
			if err != nil || parsedStep <= 0 {
				return false
			}
			step = parsedStep
		}
		start, end := minValue, maxValue
		if base != "*" {
			if strings.Contains(base, "-") {
				pieces := strings.SplitN(base, "-", 2)
				parsedStart, err1 := strconv.Atoi(pieces[0])
				parsedEnd, err2 := strconv.Atoi(pieces[1])
				if err1 != nil || err2 != nil {
					return false
				}
				start, end = parsedStart, parsedEnd
			} else {
				parsed, err := strconv.Atoi(base)
				if err != nil {
					return false
				}
				start, end = parsed, parsed
			}
		}
		for v := start; v <= end; v += step {
			if v == value {
				return true
			}
		}
	}
	return false
}

func cronMatches(expr string, t time.Time) bool {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return false
	}
	return cronFieldMatch(fields[0], t.Minute(), 0, 59) &&
		cronFieldMatch(fields[1], t.Hour(), 0, 23) &&
		cronFieldMatch(fields[2], t.Day(), 1, 31) &&
		cronFieldMatch(fields[3], int(t.Month()), 1, 12) &&
		cronFieldMatch(fields[4], int(t.Weekday()), 0, 7)
}

func (a *provisioningApp) maybeScheduleEtcdSnapshot(ctx context.Context, cluster map[string]any) {
	etcd := mapMap(mapMap(cluster, "rkeConfig"), "etcd")
	if mapBool(etcd, "disableSnapshots", false) {
		return
	}
	expr := strings.TrimSpace(text(etcd["snapshotScheduleCron"]))
	if expr == "" {
		return
	}
	if current := mapMap(cluster, "etcdSnapshotCreate"); len(current) > 0 && text(current["status"]) != "Completed" {
		return
	}
	now := time.Now()
	if !cronMatches(expr, now) {
		return
	}
	marker := now.Format("2006-01-02T15:04")
	if text(cluster["lastScheduledSnapshotMinute"]) == marker {
		return
	}
	clusterName := text(cluster["name"])
	name := "scheduled-" + now.Format("200601021504")
	cluster["lastScheduledSnapshotMinute"] = marker
	if existing, _ := a.listRows(ctx, "provisioning_etcd_snapshots", "name = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ?", name, clusterName); len(existing) > 0 {
		return
	}
	generation := a.nextSnapshotGeneration(ctx, cluster)
	record := map[string]any{
		"cluster": clusterName, "name": name, "snapshotName": name,
		"generation": generation, "status": "Pending", "createdAt": nowRFC(), "scheduled": true,
		"s3": mapMap(etcd, "s3"),
	}
	if _, err := a.insert(ctx, "provisioning_etcd_snapshots", name, record); err != nil {
		a.logCluster(ctx, clusterName, "warning", "创建周期 etcd 快照记录失败: "+err.Error(), mapInt(cluster, "generation", 1))
		return
	}
	cluster["snapshotGeneration"] = generation
	cluster["etcdSnapshotCreate"] = map[string]any{
		"generation": generation, "snapshotName": name, "requestedAt": nowRFC(), "status": "Pending", "scheduled": true,
	}
	cluster["conditions"] = setCondition(clusterConditions(cluster), "ETCD", "False", "SnapshotCreating", "等待节点执行周期 etcd 快照")
	cluster["updatedAt"] = nowRFC()
	a.logCluster(ctx, clusterName, "info", fmt.Sprintf("按计划 %s 创建 etcd 快照意图 %s", expr, name), mapInt(cluster, "generation", 1))
}

func (a *provisioningApp) pruneEtcdSnapshots(ctx context.Context, cluster map[string]any) {
	retention := mapInt(mapMap(mapMap(cluster, "rkeConfig"), "etcd"), "snapshotRetention", 0)
	if retention <= 0 {
		return
	}
	rows, err := a.listClusterRows(ctx, "provisioning_etcd_snapshots", text(cluster["name"]))
	if err != nil || len(rows) <= retention {
		return
	}
	sort.SliceStable(rows, func(i, j int) bool {
		gi, gj := mapInt(rows[i], "generation", 0), mapInt(rows[j], "generation", 0)
		if gi != gj {
			return gi > gj
		}
		return text(rows[i]["createdAt"]) > text(rows[j]["createdAt"])
	})
	for _, row := range rows[retention:] {
		if text(row["status"]) != "Completed" {
			continue
		}
		_ = a.deleteRow(ctx, "provisioning_etcd_snapshots", asUint64(row["_id"]))
	}
}
