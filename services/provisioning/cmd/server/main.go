package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/middlewares/server/recovery"
	"github.com/cloudwego/hertz/pkg/app/server"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/db"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

func main() {
	if err := config.EnsureProductionSecrets(); err != nil {
		logger.Fatal(err)
	}
	conn, err := db.Open()
	if err != nil {
		logger.Fatal(err)
	}
	defer conn.Close()
	state := &provisioningApp{db: conn}
	if err := state.ensureSchema(context.Background()); err != nil {
		logger.Fatal(err)
	}
	if err := state.ensureBuiltinDrivers(context.Background()); err != nil {
		logger.Fatal(err)
	}
	if err := state.ensureBuiltinKontainerDrivers(context.Background()); err != nil {
		logger.Fatal(err)
	}
	addr := config.Get("PROVISIONING_LISTEN", "127.0.0.1:9013")
	h := server.Default(
		server.WithHostPorts(addr),
		server.WithReadTimeout(15*time.Second),
		server.WithWriteTimeout(30*time.Second),
		server.WithIdleTimeout(60*time.Second),
		server.WithMaxRequestBodySize(4<<20),
	)
	h.Use(recovery.Recovery())
	h.Use(middleware.InternalToken(config.InternalToken()))
	h.Use(middleware.IdentityGuard(config.JWTSecret(), func(c *app.RequestContext) string {
		return string(c.GetHeader(middleware.HeaderGatewayAuth))
	}))
	h.GET("/healthz", func(ctx context.Context, c *app.RequestContext) {
		pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := conn.PingContext(pingCtx); err != nil {
			c.String(http.StatusServiceUnavailable, "provisioning db unavailable")
			return
		}
		c.String(http.StatusOK, "provisioning ok")
	})
	state.registerRoutes(h)
	go state.runControllerLoop(context.Background())
	logger.Printf("[provisioning] HTTP 服务启动: %s", addr)
	h.Spin()
}

func (a *provisioningApp) registerRoutes(h *server.Hertz) {
	h.GET("/api/provisioning/cloud-credentials", a.listCloudCredentials)
	h.POST("/api/provisioning/cloud-credentials", a.createCloudCredential)
	h.GET("/api/provisioning/cloud-credentials/:id", a.getCloudCredential)
	h.PUT("/api/provisioning/cloud-credentials/:id", a.updateCloudCredential)
	h.DELETE("/api/provisioning/cloud-credentials/:id", a.deleteCloudCredential)

	h.GET("/api/provisioning/node-drivers", a.listNodeDrivers)
	h.POST("/api/provisioning/node-drivers", a.createNodeDriver)
	h.DELETE("/api/provisioning/node-drivers/:id", a.deleteNodeDriver)
	h.POST("/api/provisioning/node-drivers/:id/:action", a.nodeDriverAction)

	h.GET("/api/provisioning/kontainer-drivers", a.listKontainerDrivers)
	h.POST("/api/provisioning/kontainer-drivers", a.createKontainerDriver)
	h.DELETE("/api/provisioning/kontainer-drivers/:id", a.deleteKontainerDriver)
	h.POST("/api/provisioning/kontainer-drivers/:id/:action", a.kontainerDriverAction)

	h.GET("/api/provisioning/kdm/versions", a.kdmVersions)
	h.GET("/api/provisioning/kdm/driver-schema", a.kdmDriverSchema)
	h.POST("/api/provisioning/kdm/refresh", a.kdmRefresh)

	h.GET("/api/provisioning/machine-configs/:provider", a.listMachineConfigs)
	h.POST("/api/provisioning/machine-configs/:provider", a.createMachineConfig)
	h.GET("/api/provisioning/machine-configs/:provider/:id", a.getMachineConfig)
	h.PUT("/api/provisioning/machine-configs/:provider/:id", a.updateMachineConfig)
	h.DELETE("/api/provisioning/machine-configs/:provider/:id", a.deleteMachineConfig)

	h.GET("/api/provisioning/clusters", a.listClusters)
	h.POST("/api/provisioning/clusters", a.createCluster)
	h.POST("/api/provisioning/clusters/fromTemplate", a.createClusterFromTemplate)
	h.POST("/api/provisioning/clusters/importYaml", a.importClusterYAML)
	h.GET("/api/provisioning/clusters/:id", a.getCluster)
	h.PUT("/api/provisioning/clusters/:id", a.updateCluster)
	h.DELETE("/api/provisioning/clusters/:id", a.deleteCluster)
	h.POST("/api/provisioning/clusters/:id/pause", a.pauseCluster)
	h.POST("/api/provisioning/clusters/:id/resume", a.resumeCluster)
	h.POST("/api/provisioning/clusters/:id/sync", a.syncCluster)
	h.POST("/api/provisioning/clusters/:id/refresh", a.refreshHostedCluster)
	h.GET("/api/provisioning/clusters/:id/logs", a.clusterLogs)
	h.GET("/api/provisioning/clusters/:id/exportYaml", a.exportClusterYAML)
	h.POST("/api/provisioning/clusters/:id/importYaml", a.importExistingClusterYAML)
	h.GET("/api/provisioning/clusters/:id/registration", a.clusterRegistration)
	h.POST("/api/provisioning/clusters/:id/registration/reset", a.resetClusterRegistration)
	h.GET("/api/provisioning/clusters/:id/etcd-snapshots", a.listEtcdSnapshots)
	h.POST("/api/provisioning/clusters/:id/etcd-snapshots", a.createEtcdSnapshot)
	h.DELETE("/api/provisioning/clusters/:id/etcd-snapshots/:name", a.deleteEtcdSnapshot)
	h.POST("/api/provisioning/clusters/:id/restore", a.restoreCluster)
	h.POST("/api/provisioning/clusters/:id/rotateCertificates", a.rotateCertificates)
	h.POST("/api/provisioning/clusters/:id/rotateEncryptionKeys", a.rotateEncryptionKeys)

	h.GET("/api/provisioning/machines", a.listMachines)
	h.POST("/api/provisioning/machines", a.registerUnmanagedMachine)
	h.POST("/api/provisioning/machines/:id/:action", a.machineAction)
	h.GET("/api/provisioning/machines/:id/sshkeys", a.machineSSHKeys)

	h.GET("/api/provisioning/cluster-templates", a.listClusterTemplates)
	h.POST("/api/provisioning/cluster-templates", a.createClusterTemplate)
	h.GET("/api/provisioning/cluster-templates/:id", a.getClusterTemplate)
	h.PUT("/api/provisioning/cluster-templates/:id", a.updateClusterTemplate)
	h.DELETE("/api/provisioning/cluster-templates/:id", a.deleteClusterTemplate)
	h.GET("/api/provisioning/cluster-template-revisions", a.listTemplateRevisions)
	h.POST("/api/provisioning/cluster-template-revisions", a.createTemplateRevision)
	h.GET("/api/provisioning/cluster-template-revisions/:id", a.getTemplateRevision)
	h.PUT("/api/provisioning/cluster-template-revisions/:id", a.updateTemplateRevision)
	h.DELETE("/api/provisioning/cluster-template-revisions/:id", a.deleteTemplateRevision)
	h.POST("/api/provisioning/cluster-template-revisions/:id/listquestions", a.listTemplateQuestions)

	h.GET("/v1/provisioning/bootstrap.sh", a.bootstrapScriptHandler)
	h.GET("/v1/provisioning/bootstrap.ps1", a.windowsBootstrapHandler)
	h.POST("/v1/provisioning/register", a.nodeRegister)
	h.GET("/v1/provisioning/plan", a.nodePlan)
	h.POST("/v1/provisioning/plan/status", a.nodePlanStatus)
	h.POST("/v1/provisioning/nodes/:id/report", a.nodeReport)

	h.POST("/internal/cleanup-cluster", a.cleanupCluster)
}

func writeError(c *app.RequestContext, err error) {
	if typed, ok := err.(*apiError); ok {
		response.Fail(c, typed.status, typed.msg)
		return
	}
	if strings.Contains(err.Error(), "已存在") || strings.Contains(err.Error(), "重复") {
		response.Fail(c, http.StatusConflict, err.Error())
		return
	}
	if strings.Contains(err.Error(), "不存在") {
		response.Fail(c, http.StatusNotFound, err.Error())
		return
	}
	response.Fail(c, http.StatusBadRequest, err.Error())
}

func (a *provisioningApp) cleanupCluster(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	if cluster == "" {
		body, _ := decodeBody(c)
		cluster = text(body["cluster"])
	}
	if cluster == "" {
		response.Fail(c, http.StatusBadRequest, "缺少集群名称")
		return
	}
	deleted := int64(0)
	tables := []string{
		"provisioning_cluster_logs", "provisioning_registration_tokens",
		"provisioning_machines", "provisioning_node_plans", "provisioning_etcd_snapshots",
	}
	for _, table := range tables {
		field := "cluster"
		if table == "provisioning_registration_tokens" {
			field = "clusterName"
		}
		res, err := a.db.ExecContext(ctx,
			fmt.Sprintf("DELETE FROM `%s` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.%s')) = ?", table, field), cluster)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "清理供给集群数据失败")
			return
		}
		n, _ := res.RowsAffected()
		deleted += n
	}
	res, err := a.db.ExecContext(ctx, "DELETE FROM `provisioning_clusters` WHERE name = ?", cluster)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "清理供给集群失败")
		return
	}
	n, _ := res.RowsAffected()
	deleted += n
	response.OK(c, map[string]any{"cluster": cluster, "deleted": deleted})
}

func decodeBody(c *app.RequestContext) (map[string]any, error) {
	raw, err := c.Body()
	if err != nil {
		return nil, errBadRequest("读取请求体失败")
	}
	if len(raw) == 0 {
		return map[string]any{}, nil
	}
	body := map[string]any{}
	if err := jsonUnmarshal(raw, &body); err != nil || body == nil {
		return nil, errBadRequest("请求体必须是 JSON 对象")
	}
	return body, nil
}

func jsonUnmarshal(raw []byte, out any) error {
	return json.Unmarshal(raw, out)
}

func requestActor(c *app.RequestContext) string {
	return strings.TrimSpace(string(c.GetHeader(middleware.HeaderAuthUser)))
}

func requestIsAdmin(c *app.RequestContext) bool {
	return middleware.IsAdminRequest(c)
}

func requireAdminOrCreator(c *app.RequestContext, record map[string]any) error {
	if requestIsAdmin(c) {
		return nil
	}
	actor := requestActor(c)
	if actor == "" {
		return errForbidden("缺少调用者身份")
	}
	if text(record["creator"]) == actor {
		return nil
	}
	for _, owner := range asStringList(record["owners"]) {
		if owner == actor {
			return nil
		}
	}
	return errForbidden("仅创建者或管理员可访问")
}

func requireClusterOwner(ctx context.Context, a *provisioningApp, c *app.RequestContext, cluster map[string]any) error {
	if requestIsAdmin(c) {
		return nil
	}
	actor := requestActor(c)
	if actor == "" {
		return errForbidden("缺少调用者身份")
	}
	if text(cluster["creator"]) == actor {
		return nil
	}
	for _, owner := range asStringList(cluster["owners"]) {
		if owner == actor {
			return nil
		}
	}
	if a.hasClusterOwnerBinding(ctx, text(cluster["name"]), actor) {
		return nil
	}
	return errForbidden("仅集群所有者可执行该操作")
}

func clusterAllowedForRequest(c *app.RequestContext, clusterName string) bool {
	allowed, restricted := middleware.ClusterScopeFromRequest(c)
	if !restricted {
		return true
	}
	return allowed[clusterName]
}

func (a *provisioningApp) writeAudit(ctx context.Context, c *app.RequestContext, action, resource, cluster, detail string) {
	actor := requestActor(c)
	if actor == "" {
		actor = "system"
	}
	payload := map[string]any{
		"actor": actor, "action": action, "resource": resource,
		"detail": detail, "result": "成功", "cluster": cluster,
	}
	_ = callServiceInternal(ctx, "SVC_SECURITY", "http://127.0.0.1:9006", http.MethodPost, "/internal/audit", payload, nil)
}
