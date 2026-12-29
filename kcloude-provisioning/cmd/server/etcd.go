package main

import (
	"context"
	"fmt"
	"strings"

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
	generation := mapInt(cluster, "snapshotGeneration", 0) + 1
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
