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
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"

	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/db"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/response"
)

const cacheTTL = 15 * time.Second

// ListQuery 是列表请求的统一入参，与前端 DataTablePage.fetchData 对齐。
type ListQuery struct {
	Page      int
	PageSize  int
	Keyword   string
	SortField string
	SortOrder string
	Filters   map[string]string
}

// ListResult 是列表结果。
type ListResult struct {
	Rows  []map[string]any `json:"rows"`
	Total int64            `json:"total"`
}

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
	// ExternalList 可用于外置检索（如 ES）；handled=false 时回退到 MySQL。
	ExternalList func(ctx context.Context, q ListQuery) (ListResult, bool, error)
	// Actions 定义资源动作，路由为 POST /api/<module>/<resource>/:id/:action。
	Actions map[string]ActionFunc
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
		m[r.Name] = r
	}
	return &Registry{module: module, db: conn, cache: c, resources: m}
}

// Serve 统一完成建表、注册路由、健康检查并启动 Hertz 服务。
func Serve(module, defaultAddr string, resources []*Resource, setup func(h *server.Hertz, reg *Registry, conn *sql.DB) error) error {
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
	h := server.Default(server.WithHostPorts(addr))
	h.GET("/healthz", func(ctx context.Context, reqCtx *app.RequestContext) {
		reqCtx.String(http.StatusOK, module+" ok")
	})
	reg.Register(h)
	if setup != nil {
		if err := setup(h, reg, conn); err != nil {
			return err
		}
	}
	logger.Printf("[%s] HTTP 服务启动: %s", module, addr)
	h.Spin()
	return nil
}

// AutoMigrate 为每个资源建表（幂等）。
func (rg *Registry) AutoMigrate(ctx context.Context) error {
	for _, r := range rg.resources {
		ddl := fmt.Sprintf("CREATE TABLE IF NOT EXISTS `%s` ("+
			"id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,"+
			"name VARCHAR(255) NOT NULL DEFAULT '',"+
			"data JSON NOT NULL,"+
			"created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,"+
			"updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,"+
			"PRIMARY KEY (id),"+
			"KEY idx_name (name)"+
			") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci", r.table())
		if _, err := rg.db.ExecContext(ctx, ddl); err != nil {
			return fmt.Errorf("create table %s: %w", r.table(), err)
		}
	}
	return nil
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
	if !ok {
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
	}
	if !contains(r.Sort, q.SortField) {
		q.SortField = ""
	}
	if q.SortOrder != "ascend" && q.SortOrder != "descend" {
		q.SortOrder = ""
	}
	for _, f := range r.Filter {
		if v := strings.TrimSpace(string(c.Query(f))); v != "" {
			q.Filters[f] = v
		}
	}
	return q
}

func cacheVersionKey(table string) string { return "kcloudde:crud:" + table + ":ver" }

func listCacheKey(table string, version int64, q ListQuery) string {
	raw, _ := json.Marshal(q)
	sum := sha1.Sum(raw)
	return fmt.Sprintf("kcloudde:crud:%s:v%d:%s", table, version, hex.EncodeToString(sum[:]))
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

	if r.ExternalList != nil {
		res, handled, err := r.ExternalList(ctx, q)
		if err != nil {
			logger.Printf("[%s] 外置检索失败，回退 MySQL: %v", rg.module, err)
		} else if handled {
			response.List(c, res.Rows, res.Total, q.Page, q.PageSize)
			return
		}
	}

	var cacheKey string
	if rg.cache != nil {
		ver := rg.cache.Version(ctx, cacheVersionKey(r.table()))
		cacheKey = listCacheKey(r.table(), ver, q)
		if raw, ok := rg.cache.Get(ctx, cacheKey); ok {
			var cached ListResult
			if err := json.Unmarshal([]byte(raw), &cached); err == nil {
				response.List(c, cached.Rows, cached.Total, q.Page, q.PageSize)
				return
			}
		}
	}

	where := []string{"1=1"}
	args := make([]any, 0, 4)
	if q.Keyword != "" {
		like := "%" + escapeLike(q.Keyword) + "%"
		where = append(where, "(name LIKE ? OR CAST(data AS CHAR CHARACTER SET utf8mb4) LIKE ?)")
		args = append(args, like, like)
	}
	for _, f := range r.Filter {
		if v := q.Filters[f]; v != "" {
			where = append(where, fmt.Sprintf("JSON_UNQUOTE(JSON_EXTRACT(data, '$.%s')) = ?", f))
			args = append(args, v)
		}
	}
	whereSQL := strings.Join(where, " AND ")

	var total int64
	if err := rg.db.QueryRowContext(ctx, fmt.Sprintf("SELECT COUNT(*) FROM `%s` WHERE %s", r.table(), whereSQL), args...).Scan(&total); err != nil {
		response.Fail(c, http.StatusInternalServerError, "查询总数失败")
		logger.Printf("[%s] count %s: %v", rg.module, r.table(), err)
		return
	}

	orderSQL := "id ASC"
	if q.SortField != "" && q.SortOrder != "" {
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
	response.List(c, rows, total, q.Page, q.PageSize)
}

func (rg *Registry) Get(ctx context.Context, c *app.RequestContext) {
	r := rg.resourceOf(c)
	if r == nil {
		response.Fail(c, http.StatusNotFound, "资源不存在")
		return
	}
	id, ok := parseID(c)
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
	if r.BeforeWrite != nil {
		r.BeforeWrite(body)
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
		response.Fail(c, http.StatusInternalServerError, "创建失败")
		logger.Printf("[%s] create %s: %v", rg.module, r.table(), err)
		return
	}
	id, _ := res.LastInsertId()
	rg.invalidate(ctx, r.table())
	body["_id"] = id
	response.Created(c, stripHidden(body, r.Hidden))
}

func (rg *Registry) Update(ctx context.Context, c *app.RequestContext) {
	r := rg.resourceOf(c)
	if r == nil {
		response.Fail(c, http.StatusNotFound, "资源不存在")
		return
	}
	id, ok := parseID(c)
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
	if r.BeforeWrite != nil {
		r.BeforeWrite(body)
	}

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
		response.Fail(c, http.StatusInternalServerError, "更新失败")
		logger.Printf("[%s] update %s: %v", rg.module, r.table(), err)
		return
	}
	rg.invalidate(ctx, r.table())
	current["_id"] = id
	response.OK(c, stripHidden(current, r.Hidden))
}

func (rg *Registry) Delete(ctx context.Context, c *app.RequestContext) {
	r := rg.resourceOf(c)
	if r == nil {
		response.Fail(c, http.StatusNotFound, "资源不存在")
		return
	}
	id, ok := parseID(c)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "无效的 ID")
		return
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
	response.OK(c, map[string]any{"deleted": true, "_id": id})
}

func parseID(c *app.RequestContext) (uint64, bool) {
	id, err := strconv.ParseUint(string(c.Param("id")), 10, 64)
	return id, err == nil && id > 0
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
