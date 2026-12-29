package crud

import (
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/middlewares/server/recovery"
	"github.com/cloudwego/hertz/pkg/app/server"

	"github.com/go-sql-driver/mysql"
	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/db"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

const cacheTTL = 15 * time.Second

var safeFieldPattern = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

// ListQuery 是列表请求的统一入参，与前端 DataTablePage.fetchData 对齐。
type ListQuery struct {
	Page      int
	PageSize  int
	Keyword   string
	SortField string
	SortOrder string
	Filters   map[string]string
	Start     string
	End       string
}

// ListResult 是列表结果。
type ListResult struct {
	Rows  []map[string]any `json:"rows"`
	Total int64            `json:"total"`
}

// ConflictError 表示资源状态冲突（例如被引用不可删除），HTTP 层映射为 409。
type ConflictError struct {
	Message string
}

func (e *ConflictError) Error() string { return e.Message }

// ForbiddenError 表示调用者无权执行该动作，HTTP 层映射为 403。
type ForbiddenError struct {
	Message string
}

func (e *ForbiddenError) Error() string { return e.Message }

// PreconditionFailedError 表示缺少前置依赖或前置条件不满足，HTTP 层映射为 412。
type PreconditionFailedError struct {
	Message string
}

func (e *PreconditionFailedError) Error() string { return e.Message }

// Resource 描述一个可做增删改查的资源（对应前端一张列表）。
type Resource struct {
	Name      string   // 路由名，例如 clusters
	Table     string   // 表名，默认等于 Name
	NameField string   // 写入 name 列使用的字段，默认 name
	Search    []string // 允许关键字搜索的字段
	Filter    []string // 允许精确筛选的字段
	Sort      []string // 允许排序的字段
	Numeric   []string // 其中按数值排序的字段
	Hidden    []string // 响应中必须隐藏的敏感字段
	// BeforeWrite 在创建/更新前处理请求体（例如把 password 变成 passwordHash）。
	BeforeWrite func(body map[string]any)
	// ValidateCreate 在写入数据库前做需要查库的校验（如唯一性、密码策略），参数为原始请求体。
	ValidateCreate func(ctx context.Context, conn *sql.DB, body map[string]any) error
	// ValidateUpdate 在更新前做需要查库的校验，body 为待合并的请求体，current 为库中现有数据。
	ValidateUpdate func(ctx context.Context, conn *sql.DB, id uint64, current, body map[string]any) error
	// BeforeCreate 在写入数据库前执行外部校验/真实资源创建。
	BeforeCreate func(ctx context.Context, body map[string]any) error
	// BeforeUpdate 在数据库合并前执行外部资源更新，body 为本次 PUT 请求体。
	BeforeUpdate func(ctx context.Context, id uint64, current, body map[string]any) error
	// BeforeDelete 在删除记录前执行外部资源清理（例如删除真实 Kubernetes 资源）。
	BeforeDelete func(ctx context.Context, current map[string]any) error
	// BeforeDeleteDB 在删除记录前执行同模块数据库清理（例如级联删除子表数据）。
	BeforeDeleteDB func(ctx context.Context, conn *sql.DB, id uint64, current map[string]any) error
	// AfterCreate 在数据库记录写入后执行同模块派生数据同步（例如租户物化 Project）。
	AfterCreate func(ctx context.Context, conn *sql.DB, id uint64, body map[string]any) error
	// AfterUpdate 在数据库记录合并写入后执行同模块派生数据同步。
	AfterUpdate func(ctx context.Context, conn *sql.DB, id uint64, current map[string]any) error
	// AfterDelete 在数据库记录删除后执行派生资源清理/重建。
	AfterDelete func(ctx context.Context, conn *sql.DB, current map[string]any) error
	// ExternalList 可用于外置检索（如 ES）；handled=false 时回退到 MySQL。
	ExternalList func(ctx context.Context, q ListQuery) (ListResult, bool, error)
	// ListWhere 在通用列表查询上追加条件（例如按 Project 命名空间过滤）。
	ListWhere func(ctx context.Context, c *app.RequestContext, q ListQuery) ([]string, []any, error)
	// InternalOnly 表示该资源只参与集群清理等内部钩子，不建表、不注册路由。
	InternalOnly bool
	// Actions 定义资源动作，路由为 POST /api/<module>/<resource>/:id/:action。
	Actions map[string]ActionFunc
	// ClusterScoped 表示资源记录归属于某个 Kubernetes 集群。
	ClusterScoped bool
	// ClusterField 是记录中集群字段名，默认 cluster；集群资源可用 name。
	ClusterField string
	// ClusterCleanup overrides generic cluster-row deletion for a resource and
	// runs before any generic cleanup so cross-table/downstream state can be
	// removed while credentials are still available.
	ClusterCleanup func(ctx context.Context, conn *sql.DB, cluster string) (int64, error)
	// IdentityFields 用于数据库级唯一约束；为空时按模块和集群作用域推断。
	IdentityFields []string
	// DefaultSort/DefaultOrder 是未指定排序时的默认排序（须在 Sort 中声明，或使用内置的 id）；默认按 id 升序。
	DefaultSort  string
	DefaultOrder string
	// TimeField 声明资源中可按 start/end 过滤的时间字段（例如日志的 time）。
	TimeField string
}

func (r *Resource) table() string {
	if r.Table != "" {
		return r.Table
	}
	return r.Name
}

func (r *Resource) nameOf(body map[string]any) string {
	field := r.NameField
	if field == "" {
		field = "name"
	}
	if v, ok := body[field]; ok && v != nil {
		switch t := v.(type) {
		case string:
			return t
		default:
			return fmt.Sprint(t)
		}
	}
	return ""
}

func contains(list []string, v string) bool {
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
}

// Registry 管理一个模块下的全部资源路由。
type Registry struct {
	module    string
	db        *sql.DB
	cache     *cache.Client
	resources map[string]*Resource
}

func NewRegistry(module string, conn *sql.DB, c *cache.Client, resources []*Resource) *Registry {
	m := make(map[string]*Resource, len(resources))
	for _, r := range resources {
		if len(r.IdentityFields) == 0 {
			r.IdentityFields = defaultIdentityFields(module, r)
		}
		m[r.Name] = r
	}
	return &Registry{module: module, db: conn, cache: c, resources: m}
}

// Serve 统一完成建表、注册路由、健康检查并启动 Hertz 服务。
func Serve(module, defaultAddr string, resources []*Resource, setup func(h *server.Hertz, reg *Registry, conn *sql.DB) error) error {
	if err := config.EnsureProductionSecrets(); err != nil {
		return err
	}
	conn, err := db.Open()
	if err != nil {
		return err
	}
	defer conn.Close()

	c := cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0)
	reg := NewRegistry(module, conn, c, resources)
	if err := reg.AutoMigrate(context.Background()); err != nil {
		return fmt.Errorf("auto migrate: %w", err)
	}

	addr := config.Get(strings.ToUpper(module)+"_LISTEN", defaultAddr)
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
	h.GET("/healthz", func(ctx context.Context, reqCtx *app.RequestContext) {
		// 数据库不可达时返回 503，避免编排层把“进程存活”误判为“可提供服务”。
		pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := conn.PingContext(pingCtx); err != nil {
			logger.Printf("[%s] 健康检查数据库不可达: %v", module, err)
			reqCtx.String(http.StatusServiceUnavailable, module+" db unavailable")
			return
		}
		reqCtx.String(http.StatusOK, module+" ok")
	})
	reg.Register(h)
	h.POST("/internal/cleanup-cluster", reg.cleanupCluster)
	if setup != nil {
		if err := setup(h, reg, conn); err != nil {
			return err
		}
	}
	logger.Printf("[%s] HTTP 服务启动: %s", module, addr)
	h.Spin()
	return nil
}

// cleanupCluster removes only the rows owned by this module for one Kubernetes cluster.
// It is called from the cluster service through the internal service contract so that
// individual modules never write another module's tables directly.
func (rg *Registry) cleanupCluster(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	if cluster == "" {
		body, err := decodeOptionalBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		cluster = valueString(body["cluster"])
	}
	if cluster == "" {
		response.Fail(c, http.StatusBadRequest, "缺少集群名称")
		return
	}
	deleted := int64(0)
	customCleaned := false
	// Run custom cleanup hooks first. Some hooks need to read rows that a
	// generic cleanup pass would otherwise delete, and need the cluster
	// credentials to still exist while removing downstream resources.
	for _, r := range rg.resources {
		if !r.ClusterScoped || r.ClusterCleanup == nil {
			continue
		}
		n, err := r.ClusterCleanup(ctx, rg.db, cluster)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "清理模块集群数据失败")
			logger.Printf("[%s] cleanup cluster %s resource %s: %v", rg.module, cluster, r.Name, err)
			return
		}
		deleted += n
		if n > 0 {
			customCleaned = true
			rg.invalidate(ctx, r.table())
		}
	}
	for _, r := range rg.resources {
		if !r.ClusterScoped || r.ClusterCleanup != nil || (rg.module == "cluster" && r.Name == "clusters") {
			continue
		}
		field := clusterField(r)
		var query string
		if field == "name" {
			query = fmt.Sprintf("DELETE FROM `%s` WHERE name = ?", r.table())
		} else {
			if !safeFieldPattern.MatchString(field) {
				continue
			}
			query = fmt.Sprintf("DELETE FROM `%s` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.%s')) = ?", r.table(), field)
		}
		res, err := rg.db.ExecContext(ctx, query, cluster)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "清理模块集群数据失败")
			logger.Printf("[%s] cleanup cluster %s table %s: %v", rg.module, cluster, r.table(), err)
			return
		}
		if n, _ := res.RowsAffected(); n > 0 {
			deleted += n
			rg.invalidate(ctx, r.table())
		}
	}
	if customCleaned {
		for _, r := range rg.resources {
			if r.ClusterScoped {
				rg.invalidate(ctx, r.table())
			}
		}
	}
	response.OK(c, map[string]any{"cluster": cluster, "deleted": deleted})
}

// AutoMigrate 为每个资源建表（幂等）。
func (rg *Registry) AutoMigrate(ctx context.Context) error {
	for _, r := range rg.resources {
		if r.InternalOnly {
			continue
		}
		identityDDL, identityIndexDDL := identitySchema(r)
		ddl := fmt.Sprintf("CREATE TABLE IF NOT EXISTS `%s` ("+
			"id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,"+
			"name VARCHAR(255) NOT NULL DEFAULT '',"+
			"data JSON NOT NULL,"+
			"created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,"+
			"updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,"+
			"%s"+
			"PRIMARY KEY (id),"+
			"KEY idx_name (name)%s"+
			") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci", r.table(), identityDDL, identityIndexDDL)
		if _, err := rg.db.ExecContext(ctx, ddl); err != nil {
			return fmt.Errorf("create table %s: %w", r.table(), err)
		}
		// 旧表补列要用裸表达式；identitySchema 的第二个返回值是唯一索引的 DDL 片段。
		if err := ensureIdentityColumn(ctx, rg.db, r, identityExpression(r)); err != nil {
			return fmt.Errorf("migrate identity %s: %w", r.table(), err)
		}
	}
	return nil
}

func ensureIdentityColumn(ctx context.Context, conn *sql.DB, r *Resource, identityExpr string) error {
	if identityExpr == "" {
		return nil
	}
	var count int
	if err := conn.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = 'identity_key'", r.table(),
	).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	if strings.TrimSpace(identityExpr) == "" {
		return nil
	}
	expr := identityExpr
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("ALTER TABLE `%s` ADD COLUMN identity_key VARCHAR(768) GENERATED ALWAYS AS (%s) STORED", r.table(), expr)); err != nil {
		logger.Printf("[crud] 兼容旧表 %s 添加 identity_key 失败，保留应用层唯一性校验: %v", r.table(), err)
		return nil
	}
	var indexCount int
	if err := conn.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND INDEX_NAME = 'uniq_identity'", r.table(),
	).Scan(&indexCount); err != nil {
		return err
	}
	if indexCount == 0 {
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("ALTER TABLE `%s` ADD UNIQUE KEY uniq_identity (identity_key)", r.table())); err != nil {
			logger.Printf("[crud] 兼容旧表 %s 创建唯一索引失败，保留应用层唯一性校验: %v", r.table(), err)
		}
	}
	return nil
}

func defaultIdentityFields(module string, r *Resource) []string {
	if r.ClusterScoped {
		field := clusterField(r)
		if field == "name" {
			return []string{"name"}
		}
		if field != "cluster" {
			return []string{field, "name"}
		}
		return []string{"cluster", "namespace", "name"}
	}
	switch module + "/" + r.Name {
	case "security/users":
		return []string{"username"}
	case "security/roles":
		return []string{"role"}
	case "security/tenants":
		return []string{"code"}
	case "security/audit-logs":
		return []string{"id"}
	case "security/checks":
		return []string{"target", "item"}
	case "operation/invoices", "operation/tickets":
		return []string{"id"}
	case "observability/alert-events":
		return []string{"id"}
	case "observability/logs":
		return []string{"id"}
	case "system/settings":
		return []string{"key"}
	}
	return nil
}

func identitySchema(r *Resource) (string, string) {
	expr := identityExpression(r)
	if expr == "" {
		return "", ""
	}
	return fmt.Sprintf("identity_key VARCHAR(768) GENERATED ALWAYS AS (%s) STORED,", expr),
		",\n  UNIQUE KEY uniq_identity (identity_key)"
}

// IdentityExpression 按与建表相同的规则生成唯一键表达式，供需要调整唯一键的迁移脚本复用。
func IdentityExpression(fields []string) string {
	return identityExpression(&Resource{IdentityFields: fields})
}

func identityExpression(r *Resource) string {
	if len(r.IdentityFields) == 0 {
		return ""
	}
	parts := make([]string, 0, len(r.IdentityFields))
	for _, field := range r.IdentityFields {
		if field == "name" {
			parts = append(parts, "name")
			continue
		}
		if field == "id" {
			parts = append(parts, "name")
			continue
		}
		if !safeFieldPattern.MatchString(field) {
			continue
		}
		parts = append(parts, fmt.Sprintf("COALESCE(JSON_UNQUOTE(JSON_EXTRACT(data, '$.%s')), '')", field))
	}
	if len(parts) == 0 {
		return ""
	}
	return "CONCAT_WS('/', " + strings.Join(parts, ", ") + ")"
}

// Register 注册 /api/<module>/<resource> 系列路由。
func (rg *Registry) Register(h *server.Hertz) {
	base := "/api/" + rg.module + "/:resource"
	h.GET(base, rg.List)
	h.POST(base, rg.Create)
	h.GET(base+"/:id", rg.Get)
	h.PUT(base+"/:id", rg.Update)
	h.DELETE(base+"/:id", rg.Delete)
	h.POST(base+"/:id/:action", rg.Action)
}

func (rg *Registry) resourceOf(c *app.RequestContext) *Resource {
	r, ok := rg.resources[string(c.Param("resource"))]
	if !ok || r.InternalOnly {
		return nil
	}
	return r
}

func parseListQuery(c *app.RequestContext, r *Resource) ListQuery {
	page, _ := strconv.Atoi(string(c.Query("page")))
	if page < 1 {
		page = 1
	}
	pageSize, _ := strconv.Atoi(string(c.Query("pageSize")))
	if pageSize < 1 {
		pageSize = 10
	}
	if pageSize > 100 {
		pageSize = 100
	}
	q := ListQuery{
		Page:      page,
		PageSize:  pageSize,
		Keyword:   strings.TrimSpace(string(c.Query("keyword"))),
		SortField: string(c.Query("sortField")),
		SortOrder: strings.ToLower(string(c.Query("sortOrder"))),
		Filters:   map[string]string{},
		Start:     strings.TrimSpace(string(c.Query("start"))),
		End:       strings.TrimSpace(string(c.Query("end"))),
	}
	// id 是内置排序字段（按数据库主键），其余排序字段必须在资源中声明。
	if !contains(r.Sort, q.SortField) && q.SortField != "id" {
		q.SortField = ""
	}
	if q.SortOrder != "ascend" && q.SortOrder != "descend" {
		q.SortOrder = ""
	}
	if q.SortField == "" && r.DefaultSort != "" && (contains(r.Sort, r.DefaultSort) || r.DefaultSort == "id") {
		q.SortField = r.DefaultSort
		q.SortOrder = r.DefaultOrder
		if q.SortOrder != "ascend" && q.SortOrder != "descend" {
			q.SortOrder = "descend"
		}
	}
	for _, f := range r.Filter {
		if v := strings.TrimSpace(string(c.Query(f))); v != "" {
			q.Filters[f] = v
		}
	}
	if r.ClusterScoped {
		if v := strings.TrimSpace(string(c.Query("cluster"))); v != "" {
			q.Filters[clusterField(r)] = v
		}
	}
	return q
}

func appendListTimeRangeConditions(where []string, args []any, r *Resource, q ListQuery) ([]string, []any) {
	if r == nil || !safeFieldPattern.MatchString(r.TimeField) {
		return where, args
	}
	timeExpr := fmt.Sprintf("JSON_UNQUOTE(JSON_EXTRACT(data, '$.%s'))", r.TimeField)
	if start := strings.TrimSpace(q.Start); start != "" {
		where = append(where, timeExpr+" >= ?")
		args = append(args, start)
	}
	if end := strings.TrimSpace(q.End); end != "" {
		where = append(where, timeExpr+" <= ?")
		args = append(args, end)
	}
	return where, args
}

func cacheVersionKey(table string) string { return "kcloudde:crud:" + table + ":ver" }

// listCacheKey 生成列表缓存键；scope 是集群白名单签名，避免受限用户命中他人范围的缓存页。
func listCacheKey(table string, version int64, q ListQuery, scope string) string {
	raw, _ := json.Marshal(struct {
		Query ListQuery
		Scope string
	}{Query: q, Scope: scope})
	sum := sha1.Sum(raw)
	return fmt.Sprintf("kcloudde:crud:%s:v%d:%s", table, version, hex.EncodeToString(sum[:]))
}

// clusterScopeKey 把集群白名单序列化为稳定的缓存键片段；非受限用户返回空串。
func clusterScopeKey(allowed map[string]bool, restricted bool) string {
	if !restricted || len(allowed) == 0 {
		return ""
	}
	names := make([]string, 0, len(allowed))
	for name := range allowed {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, "\x00")
}

func namespaceScopeKey(allowed map[string]bool) string {
	if len(allowed) == 0 {
		return "-"
	}
	names := make([]string, 0, len(allowed))
	for name := range allowed {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, "\x00")
}

// resourceNamespaced 判断资源是否按 Kubernetes namespace 归属。
func resourceNamespaced(r *Resource) bool {
	if !r.ClusterScoped {
		return false
	}
	if contains(r.Filter, "namespace") || contains(r.Search, "namespace") {
		return true
	}
	switch r.Name {
	case "deployments", "pods", "statefulsets", "daemonsets", "jobs", "cronjobs",
		"helm-apps", "services", "ingresses", "policies", "volumes", "snapshots",
		"configmaps", "secrets", "hpas", "backups", "releases",
		"alert-events", "logs", "cost-rows":
		return true
	default:
		return false
	}
}

func externalListFallback(err error) string {
	if err != nil {
		return "mysql"
	}
	return ""
}

func (rg *Registry) invalidate(ctx context.Context, table string) {
	rg.cache.Bump(ctx, cacheVersionKey(table))
}

func (rg *Registry) List(ctx context.Context, c *app.RequestContext) {
	r := rg.resourceOf(c)
	if r == nil {
		response.Fail(c, http.StatusNotFound, "资源不存在")
		return
	}
	q := parseListQuery(c, r)
	allowed, restrictedCluster := middleware.ClusterScopeFromRequest(c)
	allowedNamespaces, restrictedNamespace := middleware.NamespaceScopeFromRequest(c)
	if r.ClusterScoped && restrictedCluster {
		if cluster := q.Filters[clusterField(r)]; cluster != "" && !allowed[cluster] {
			response.Fail(c, http.StatusForbidden, "当前账号无权访问集群 "+cluster)
			return
		}
	}

	fallback := ""
	if r.ExternalList != nil {
		res, handled, err := r.ExternalList(ctx, q)
		if err != nil {
			fallback = externalListFallback(err)
			logger.Printf("[%s] 外置检索失败，回退 MySQL: %v", rg.module, err)
		} else if handled {
			res.Rows, res.Total = filterScopedRows(r, allowed, restrictedCluster, allowedNamespaces, restrictedNamespace, res.Rows, res.Total)
			response.List(c, res.Rows, res.Total, q.Page, q.PageSize)
			return
		}
	}

	var cacheKey string
	if rg.cache != nil {
		ver := rg.cache.Version(ctx, cacheVersionKey(r.table()))
		scope := clusterScopeKey(allowed, restrictedCluster)
		if restrictedNamespace {
			scope += "|ns|" + namespaceScopeKey(allowedNamespaces)
		}
		cacheKey = listCacheKey(r.table(), ver, q, scope)
		if raw, ok := rg.cache.Get(ctx, cacheKey); ok {
			var cached ListResult
			if err := json.Unmarshal([]byte(raw), &cached); err == nil {
				cached.Rows, cached.Total = filterScopedRows(r, allowed, restrictedCluster, allowedNamespaces, restrictedNamespace, cached.Rows, cached.Total)
				response.ListWithFallback(c, cached.Rows, cached.Total, q.Page, q.PageSize, fallback)
				return
			}
		}
	}
	where := []string{"1=1"}
	args := make([]any, 0, 4)
	if r.ClusterScoped && restrictedCluster && len(allowed) > 0 {
		allowedList := make([]string, 0, len(allowed))
		for name := range allowed {
			allowedList = append(allowedList, name)
		}
		sort.Strings(allowedList)
		placeholders := make([]string, 0, len(allowedList))
		for _, name := range allowedList {
			placeholders = append(placeholders, "?")
			args = append(args, name)
		}
		if clusterField(r) == "name" {
			where = append(where, "name IN ("+strings.Join(placeholders, ",")+")")
		} else {
			where = append(where, "JSON_UNQUOTE(JSON_EXTRACT(data, '$."+clusterField(r)+"')) IN ("+strings.Join(placeholders, ",")+")")
		}
	}
	if restrictedNamespace && resourceNamespaced(r) {
		allowedList := make([]string, 0, len(allowedNamespaces))
		for name := range allowedNamespaces {
			allowedList = append(allowedList, name)
		}
		sort.Strings(allowedList)
		if len(allowedList) == 0 {
			where = append(where, "1=0")
		} else {
			placeholders := make([]string, 0, len(allowedList))
			for _, name := range allowedList {
				placeholders = append(placeholders, "?")
				args = append(args, name)
			}
			where = append(where, "JSON_UNQUOTE(JSON_EXTRACT(data, '$.namespace')) IN ("+strings.Join(placeholders, ",")+")")
		}
	}
	if q.Keyword != "" {
		like := "%" + escapeLike(q.Keyword) + "%"
		conditions := []string{"name LIKE ?"}
		args = append(args, like)
		seen := map[string]bool{"name": true}
		for _, field := range r.Search {
			if seen[field] || !safeFieldPattern.MatchString(field) || contains(r.Hidden, field) {
				continue
			}
			seen[field] = true
			conditions = append(conditions, fmt.Sprintf("JSON_UNQUOTE(JSON_EXTRACT(data, '$.%s')) LIKE ?", field))
			args = append(args, like)
		}
		where = append(where, "("+strings.Join(conditions, " OR ")+")")
	}
	for _, f := range r.Filter {
		if !safeFieldPattern.MatchString(f) {
			continue
		}
		if v := q.Filters[f]; v != "" {
			where = append(where, fmt.Sprintf("JSON_UNQUOTE(JSON_EXTRACT(data, '$.%s')) = ?", f))
			args = append(args, v)
		}
	}
	if r.ListWhere != nil {
		extraWhere, extraArgs, err := r.ListWhere(ctx, c, q)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		where = append(where, extraWhere...)
		args = append(args, extraArgs...)
	}
	where, args = appendListTimeRangeConditions(where, args, r, q)
	whereSQL := strings.Join(where, " AND ")

	var total int64
	if err := rg.db.QueryRowContext(ctx, fmt.Sprintf("SELECT COUNT(*) FROM `%s` WHERE %s", r.table(), whereSQL), args...).Scan(&total); err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询总数失败")
		logger.Printf("[%s] count %s: %v", rg.module, r.table(), err)
		return
	}

	orderSQL := "id ASC"
	if q.SortField == "id" {
		orderSQL = "id ASC"
		if q.SortOrder == "descend" {
			orderSQL = "id DESC"
		}
	} else if q.SortField != "" && q.SortOrder != "" && safeFieldPattern.MatchString(q.SortField) {
		expr := fmt.Sprintf("JSON_UNQUOTE(JSON_EXTRACT(data, '$.%s'))", q.SortField)
		if contains(r.Numeric, q.SortField) {
			expr = fmt.Sprintf("CAST(%s AS DECIMAL(20,4))", expr)
		}
		dir := "ASC"
		if q.SortOrder == "descend" {
			dir = "DESC"
		}
		orderSQL = expr + " " + dir + ", id ASC"
	}

	querySQL := fmt.Sprintf("SELECT id, data FROM `%s` WHERE %s ORDER BY %s LIMIT ? OFFSET ?", r.table(), whereSQL, orderSQL)
	queryArgs := append(append([]any{}, args...), q.PageSize, (q.Page-1)*q.PageSize)
	sqlRows, err := rg.db.QueryContext(ctx, querySQL, queryArgs...)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询失败")
		logger.Printf("[%s] list %s: %v", rg.module, r.table(), err)
		return
	}
	defer sqlRows.Close()

	rows := make([]map[string]any, 0, q.PageSize)
	for sqlRows.Next() {
		var id uint64
		var raw []byte
		if err := sqlRows.Scan(&id, &raw); err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取数据失败")
			logger.Printf("[%s] scan %s: %v", rg.module, r.table(), err)
			return
		}
		item, err := decodeRow(id, raw, r.Hidden)
		if err != nil {
			continue
		}
		rows = append(rows, item)
	}
	if err := sqlRows.Err(); err != nil {
		response.Fail(c, http.StatusInternalServerError, "读取数据失败")
		logger.Printf("[%s] rows %s: %v", rg.module, r.table(), err)
		return
	}

	if rg.cache != nil {
		if raw, err := json.Marshal(ListResult{Rows: rows, Total: total}); err == nil {
			rg.cache.Set(ctx, cacheKey, string(raw), cacheTTL)
		}
	}
	rows, total = filterScopedRows(r, allowed, restrictedCluster, allowedNamespaces, restrictedNamespace, rows, total)
	response.ListWithFallback(c, rows, total, q.Page, q.PageSize, fallback)
}

func (rg *Registry) Get(ctx context.Context, c *app.RequestContext) {
	r := rg.resourceOf(c)
	if r == nil {
		response.Fail(c, http.StatusNotFound, "资源不存在")
		return
	}
	id, ok := rg.resolveID(ctx, c, r)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "无效的 ID")
		return
	}
	var raw []byte
	err := rg.db.QueryRowContext(ctx, fmt.Sprintf("SELECT data FROM `%s` WHERE id = ?", r.table()), id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		response.Fail(c, http.StatusNotFound, "记录不存在")
		return
	}
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询失败")
		logger.Printf("[%s] get %s: %v", rg.module, r.table(), err)
		return
	}
	item, err := decodeRow(id, raw, r.Hidden)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "数据格式错误")
		return
	}
	if r.ClusterScoped {
		if err := requireClusterAccess(c, r, nil, item, false); err != nil {
			response.Fail(c, http.StatusForbidden, err.Error())
			return
		}
	}
	response.OK(c, item)
}

func (rg *Registry) Create(ctx context.Context, c *app.RequestContext) {
	r := rg.resourceOf(c)
	if r == nil {
		response.Fail(c, http.StatusNotFound, "资源不存在")
		return
	}
	body, err := decodeBody(c)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
		return
	}
	delete(body, "_id")
	// 把网关转发的操作人/角色透传给钩子，便于记录操作者或按身份限制行为。
	ctx = middleware.WithIdentityGroups(ctx, string(c.GetHeader(middleware.HeaderAuthUser)), middleware.RolesFromRequest(c), middleware.GroupsFromRequest(c))
	if r.ClusterScoped {
		field := clusterField(r)
		if cluster := strings.TrimSpace(string(c.Query("cluster"))); cluster != "" && valueString(body[field]) == "" {
			body[field] = cluster
		}
	}
	if ns, ok := body["namespace"]; ok && isSystemNamespace(ns) {
		response.Fail(c, http.StatusForbidden, "系统命名空间组件不允许通过接口创建")
		return
	}
	// 集群范围校验必须先于任何钩子执行：BeforeCreate 可能已经在真实集群中创建资源。
	if r.ClusterScoped {
		if err := requireClusterAccess(c, r, map[string]string{clusterField(r): valueString(body[clusterField(r)])}, body, false); err != nil {
			response.Fail(c, http.StatusForbidden, err.Error())
			return
		}
	}
	if r.ValidateCreate != nil {
		if err := r.ValidateCreate(ctx, rg.db, body); err != nil {
			status := http.StatusBadRequest
			if _, ok := err.(*ConflictError); ok {
				status = http.StatusConflict
			}
			if _, ok := err.(*PreconditionFailedError); ok {
				status = http.StatusPreconditionFailed
			}
			response.Fail(c, status, err.Error())
			return
		}
	}
	if r.BeforeWrite != nil {
		r.BeforeWrite(body)
	}
	if r.BeforeCreate != nil {
		if err := r.BeforeCreate(ctx, body); err != nil {
			status := http.StatusBadRequest
			if strings.Contains(err.Error(), "暂不可用") {
				status = http.StatusServiceUnavailable
			}
			if _, ok := err.(*ConflictError); ok {
				status = http.StatusConflict
			}
			if _, ok := err.(*PreconditionFailedError); ok {
				status = http.StatusPreconditionFailed
			}
			response.Fail(c, status, err.Error())
			return
		}
	}
	name := r.nameOf(body)
	if name == "" && r.NameField == "id" {
		// 工单、账单等资源允许不传 id，由服务端生成。
		name = fmt.Sprintf("%s-%d", strings.TrimSuffix(r.Name, "s"), time.Now().UnixNano())
		body["id"] = name
	}
	if name == "" {
		response.Fail(c, http.StatusBadRequest, "缺少名称字段")
		return
	}
	raw, err := json.Marshal(body)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, "请求体无法序列化")
		return
	}
	res, err := rg.db.ExecContext(ctx, fmt.Sprintf("INSERT INTO `%s` (name, data) VALUES (?, ?)", r.table()), name, raw)
	if err != nil {
		if IsDuplicateKeyError(err) {
			response.Fail(c, http.StatusConflict, "同类资源已存在，请勿重复创建")
			return
		}
		response.Fail(c, http.StatusInternalServerError, "创建失败")
		logger.Printf("[%s] create %s: %v", rg.module, r.table(), err)
		return
	}
	id, _ := res.LastInsertId()
	rg.invalidate(ctx, r.table())
	body["_id"] = id
	if r.AfterCreate != nil {
		if err := r.AfterCreate(ctx, rg.db, uint64(id), body); err != nil {
			_, _ = rg.db.ExecContext(ctx, fmt.Sprintf("DELETE FROM `%s` WHERE id = ?", r.table()), id)
			rg.invalidate(ctx, r.table())
			response.Fail(c, http.StatusInternalServerError, "同步关联数据失败: "+err.Error())
			logger.Printf("[%s] after create %s: %v", rg.module, r.table(), err)
			return
		}
	}
	response.Created(c, stripHidden(body, r.Hidden))
}

func (rg *Registry) Update(ctx context.Context, c *app.RequestContext) {
	r := rg.resourceOf(c)
	if r == nil {
		response.Fail(c, http.StatusNotFound, "资源不存在")
		return
	}
	id, ok := rg.resolveID(ctx, c, r)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "无效的 ID")
		return
	}
	body, err := decodeBody(c)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
		return
	}
	delete(body, "_id")

	var oldRaw []byte
	err = rg.db.QueryRowContext(ctx, fmt.Sprintf("SELECT data FROM `%s` WHERE id = ?", r.table()), id).Scan(&oldRaw)
	if errors.Is(err, sql.ErrNoRows) {
		response.Fail(c, http.StatusNotFound, "记录不存在")
		return
	}
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询失败")
		return
	}
	current := map[string]any{}
	_ = json.Unmarshal(oldRaw, &current)
	if isSystemNamespace(current["namespace"]) ||
		(func() bool {
			ns, ok := body["namespace"]
			return ok && isSystemNamespace(ns)
		})() {
		response.Fail(c, http.StatusForbidden, "系统组件只允许只读访问")
		return
	}
	// 集群范围与标识校验必须先于任何钩子执行：BeforeUpdate 会直接修改真实 Kubernetes 资源，
	// 若在其后才拒绝，受限用户已经完成了跨集群写操作。
	if r.ClusterScoped {
		if err := requireClusterAccess(c, r, nil, current, false); err != nil {
			response.Fail(c, http.StatusForbidden, err.Error())
			return
		}
		if field := clusterField(r); valueString(body[field]) != "" && valueString(body[field]) != valueString(current[field]) {
			if field == "name" {
				response.Fail(c, http.StatusBadRequest, "资源名称创建后不可修改")
			} else {
				response.Fail(c, http.StatusBadRequest, "不允许修改记录所属集群")
			}
			return
		}
	}
	ctx = middleware.WithIdentityGroups(ctx, string(c.GetHeader(middleware.HeaderAuthUser)), middleware.RolesFromRequest(c), middleware.GroupsFromRequest(c))
	if r.ValidateUpdate != nil {
		if err := r.ValidateUpdate(ctx, rg.db, id, current, body); err != nil {
			status := http.StatusBadRequest
			if _, ok := err.(*ConflictError); ok {
				status = http.StatusConflict
			}
			if _, ok := err.(*PreconditionFailedError); ok {
				status = http.StatusPreconditionFailed
			}
			response.Fail(c, status, err.Error())
			return
		}
	}
	if r.BeforeWrite != nil {
		r.BeforeWrite(body)
	}
	if r.BeforeUpdate != nil {
		if err := r.BeforeUpdate(ctx, id, current, body); err != nil {
			status := http.StatusBadRequest
			if strings.Contains(err.Error(), "暂不可用") {
				status = http.StatusServiceUnavailable
			}
			if _, ok := err.(*ConflictError); ok {
				status = http.StatusConflict
			}
			if _, ok := err.(*PreconditionFailedError); ok {
				status = http.StatusPreconditionFailed
			}
			response.Fail(c, status, err.Error())
			return
		}
	}
	for k, v := range body {
		if v == nil {
			delete(current, k)
		} else {
			current[k] = v
		}
	}
	name := r.nameOf(current)
	if name == "" {
		name = r.nameOf(body)
	}
	merged, err := json.Marshal(current)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, "请求体无法序列化")
		return
	}
	if _, err := rg.db.ExecContext(ctx, fmt.Sprintf("UPDATE `%s` SET name = ?, data = ? WHERE id = ?", r.table()), name, merged, id); err != nil {
		if IsDuplicateKeyError(err) {
			response.Fail(c, http.StatusConflict, "更新后会与现有资源标识重复")
			return
		}
		response.Fail(c, http.StatusInternalServerError, "更新失败")
		logger.Printf("[%s] update %s: %v", rg.module, r.table(), err)
		return
	}
	rg.invalidate(ctx, r.table())
	current["_id"] = id
	if r.AfterUpdate != nil {
		if err := r.AfterUpdate(ctx, rg.db, id, current); err != nil {
			response.Fail(c, http.StatusInternalServerError, "同步关联数据失败: "+err.Error())
			logger.Printf("[%s] after update %s: %v", rg.module, r.table(), err)
			return
		}
	}
	response.OK(c, stripHidden(current, r.Hidden))
}

func (rg *Registry) Delete(ctx context.Context, c *app.RequestContext) {
	r := rg.resourceOf(c)
	if r == nil {
		response.Fail(c, http.StatusNotFound, "资源不存在")
		return
	}
	id, ok := rg.resolveID(ctx, c, r)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "无效的 ID")
		return
	}
	var raw []byte
	err := rg.db.QueryRowContext(ctx, fmt.Sprintf("SELECT data FROM `%s` WHERE id = ?", r.table()), id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		response.Fail(c, http.StatusNotFound, "记录不存在")
		return
	}
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询失败")
		return
	}
	if isProtectedRow(raw) {
		response.Fail(c, http.StatusForbidden, "系统组件不允许删除")
		return
	}
	ctx = middleware.WithIdentityGroups(ctx, string(c.GetHeader(middleware.HeaderAuthUser)), middleware.RolesFromRequest(c), middleware.GroupsFromRequest(c))
	if r.ClusterScoped {
		current := map[string]any{}
		_ = json.Unmarshal(raw, &current)
		if err := requireClusterAccess(c, r, nil, current, false); err != nil {
			response.Fail(c, http.StatusForbidden, err.Error())
			return
		}
	}
	if r.BeforeDelete != nil || r.BeforeDeleteDB != nil {
		current := map[string]any{}
		if json.Unmarshal(raw, &current) == nil {
			if r.BeforeDelete != nil {
				if err := r.BeforeDelete(ctx, current); err != nil {
					status := http.StatusBadRequest
					if strings.Contains(err.Error(), "暂不可用") {
						status = http.StatusServiceUnavailable
					}
					if _, ok := err.(*ConflictError); ok {
						status = http.StatusConflict
					}
					response.Fail(c, status, err.Error())
					return
				}
			}
			if r.BeforeDeleteDB != nil {
				if err := r.BeforeDeleteDB(ctx, rg.db, id, current); err != nil {
					logger.Printf("[%s] delete db cleanup %s: %v", rg.module, r.table(), err)
					response.Fail(c, http.StatusInternalServerError, "清理关联数据失败")
					return
				}
			}
		}
	}
	res, err := rg.db.ExecContext(ctx, fmt.Sprintf("DELETE FROM `%s` WHERE id = ?", r.table()), id)
	if err != nil {
		response.Fail(c, http.StatusInternalServerError, "删除失败")
		logger.Printf("[%s] delete %s: %v", rg.module, r.table(), err)
		return
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		response.Fail(c, http.StatusNotFound, "记录不存在")
		return
	}
	rg.invalidate(ctx, r.table())
	if r.AfterDelete != nil {
		current := map[string]any{}
		if json.Unmarshal(raw, &current) == nil {
			if err := r.AfterDelete(ctx, rg.db, current); err != nil {
				logger.Printf("[%s] after delete %s: %v", rg.module, r.table(), err)
			}
		}
	}
	response.OK(c, map[string]any{"deleted": true, "_id": id})
}

func parseID(c *app.RequestContext) (uint64, bool) {
	id, err := strconv.ParseUint(string(c.Param("id")), 10, 64)
	return id, err == nil && id > 0
}

// resolveID 优先按数字主键解析；设置类资源允许使用业务键（如 settings/:key）。
func (rg *Registry) resolveID(ctx context.Context, c *app.RequestContext, r *Resource) (uint64, bool) {
	if id, ok := parseID(c); ok {
		return id, true
	}
	key := strings.TrimSpace(string(c.Param("id")))
	if key == "" || r.NameField == "" || r.NameField == "name" || !safeFieldPattern.MatchString(r.NameField) {
		return 0, false
	}
	var id uint64
	query := fmt.Sprintf("SELECT id FROM `%s` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.%s')) = ? OR name = ? ORDER BY id LIMIT 1", r.table(), r.NameField)
	if err := rg.db.QueryRowContext(ctx, query, key, key).Scan(&id); err != nil {
		return 0, false
	}
	return id, true
}

func decodeBody(c *app.RequestContext) (map[string]any, error) {
	raw, err := c.Body()
	if err != nil {
		return nil, err
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		return nil, errors.New("invalid json body")
	}
	return body, nil
}

func decodeRow(id uint64, raw []byte, hidden []string) (map[string]any, error) {
	item := map[string]any{}
	if err := json.Unmarshal(raw, &item); err != nil {
		return nil, err
	}
	item["_id"] = id
	return stripHidden(item, hidden), nil
}

func stripHidden(item map[string]any, hidden []string) map[string]any {
	for _, h := range hidden {
		delete(item, h)
	}
	return item
}

func escapeLike(s string) string {
	return strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(s)
}

func IsDuplicateKeyError(err error) bool {
	if err == nil {
		return false
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "duplicate entry") || strings.Contains(msg, "error 1062")
}

func clusterField(r *Resource) string {
	if strings.TrimSpace(r.ClusterField) != "" {
		return strings.TrimSpace(r.ClusterField)
	}
	return "cluster"
}

func valueString(v any) string {
	if v == nil {
		return ""
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	if s == "<nil>" {
		return ""
	}
	return s
}

// requireClusterAccess 对签名身份中的集群白名单做服务端兜底校验。
// 网关已经做一次校验，这里仍然校验数据库中的记录所属集群，避免通过记录 ID 越权。
func requireClusterAccess(c *app.RequestContext, r *Resource, filters map[string]string, record map[string]any, isUpdate bool) error {
	allowed, restricted := middleware.ClusterScopeFromRequest(c)
	if restricted {
		field := clusterField(r)
		cluster := ""
		if filters != nil {
			cluster = valueString(filters[field])
		}
		if cluster == "" && record != nil {
			cluster = valueString(record[field])
		}
		if cluster == "" {
			return fmt.Errorf("当前账号为集群受限账号，无法确定目标集群")
		}
		if !allowed[cluster] {
			return fmt.Errorf("当前账号无权访问集群 %s", cluster)
		}
	}
	allowedNamespaces, restrictedNamespace := middleware.NamespaceScopeFromRequest(c)
	if restrictedNamespace && resourceNamespaced(r) {
		ns := ""
		if filters != nil {
			ns = valueString(filters["namespace"])
		}
		if ns == "" && record != nil {
			ns = valueString(record["namespace"])
		}
		if ns == "" {
			return fmt.Errorf("当前账号为 Project 受限账号，无法确定目标命名空间")
		}
		if !allowedNamespaces[ns] {
			return fmt.Errorf("当前账号无权访问命名空间 %s", ns)
		}
	}
	return nil
}

func filterScopedRows(r *Resource, allowedClusters map[string]bool, restrictedCluster bool, allowedNamespaces map[string]bool, restrictedNamespace bool, rows []map[string]any, total int64) ([]map[string]any, int64) {
	if !r.ClusterScoped || (!restrictedCluster && !restrictedNamespace) {
		return rows, total
	}
	field := clusterField(r)
	namespaced := resourceNamespaced(r)
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if restrictedCluster && !allowedClusters[valueString(row[field])] {
			continue
		}
		if restrictedNamespace && namespaced && !allowedNamespaces[valueString(row["namespace"])] {
			continue
		}
		out = append(out, row)
	}
	if len(out) == len(rows) {
		return out, total
	}
	return out, int64(len(out))
}
