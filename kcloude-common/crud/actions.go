package crud

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

// ActionFunc 是资源动作的处理函数，例如扩缩容、重启、回滚、立即备份。
// 处理函数修改 a.Current 后调用 a.Save 写回；需要删除时调用 a.Delete。
type ActionFunc func(ctx context.Context, a *ActionContext) (map[string]any, error)

// ActionContext 提供动作执行时的当前记录、请求参数与同模块数据库访问。
type ActionContext struct {
	DB         *sql.DB
	Module     string
	Resource   string
	Table      string
	NameField  string
	ID         uint64
	Body       map[string]any
	Current    map[string]any
	Invalidate func(ctx context.Context, table string)
	// Request 是原始请求上下文，供动作读取网关签名头（如 X-Auth-Roles）。
	Request *app.RequestContext
}

// Save 把修改后的 Current 写回当前记录并返回它。
func (a *ActionContext) Save(ctx context.Context) (map[string]any, error) {
	raw, err := json.Marshal(a.Current)
	if err != nil {
		return nil, err
	}
	nameField := a.NameField
	if nameField == "" {
		nameField = "name"
	}
	name := ""
	if v, ok := a.Current[nameField]; ok && v != nil {
		name = fmt.Sprint(v)
	}
	if _, err := a.DB.ExecContext(ctx, fmt.Sprintf("UPDATE `%s` SET name = ?, data = ? WHERE id = ?", a.Table), name, raw, a.ID); err != nil {
		return nil, err
	}
	a.Current["_id"] = a.ID
	return a.Current, nil
}

// Delete 删除当前记录；系统命名空间组件禁止删除。
func (a *ActionContext) Delete(ctx context.Context) error {
	if isSystemNamespace(a.Current["namespace"]) {
		return fmt.Errorf("系统组件不允许删除")
	}
	_, err := a.DB.ExecContext(ctx, fmt.Sprintf("DELETE FROM `%s` WHERE id = ?", a.Table), a.ID)
	return err
}

func isSystemNamespace(v any) bool {
	if v == nil {
		return false
	}
	ns := strings.TrimSpace(fmt.Sprint(v))
	if ns == "" || ns == "<nil>" {
		return false
	}
	return ns == "local-path-storage" || strings.HasPrefix(ns, "kube-")
}

func isProtectedRow(raw []byte) bool {
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return false
	}
	return isSystemNamespace(data["namespace"])
}

// Insert 向同模块的其他表插入一条记录（name, data），返回新记录 id。
func (a *ActionContext) Insert(ctx context.Context, table, nameField string, body map[string]any) (uint64, error) {
	if nameField == "" {
		nameField = "name"
	}
	name := ""
	if v, ok := body[nameField]; ok && v != nil {
		name = fmt.Sprint(v)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	res, err := a.DB.ExecContext(ctx, fmt.Sprintf("INSERT INTO `%s` (name, data) VALUES (?, ?)", table), name, raw)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	return uint64(id), nil
}

// Now 返回统一格式的当前时间字符串。
func Now() string {
	return time.Now().Format("2006-01-02 15:04:05")
}

// Int 从请求体中读取整数参数。
func Int(body map[string]any, key string) (int, bool) {
	v, ok := body[key]
	if !ok {
		return 0, false
	}
	switch t := v.(type) {
	case float64:
		return int(t), true
	case int:
		return t, true
	case string:
		n, err := strconv.Atoi(t)
		if err != nil {
			return 0, false
		}
		return n, true
	}
	return 0, false
}

// Bool 从请求体中读取布尔参数。
// JSON 布尔值直接返回；字符串 "true"/"false"（及常见同义写法）也会被识别——
// 用 .(bool) 直接断言时，字符串 "true" 会被当成 false，开关类字段会被悄悄关掉。
// 字段缺失、为空或无法识别时返回 ok=false，由调用方决定默认值或报错。
func Bool(body map[string]any, key string) (bool, bool) {
	v, has := body[key]
	if !has || v == nil {
		return false, false
	}
	switch t := v.(type) {
	case bool:
		return t, true
	case string:
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "true", "1", "yes", "on", "是", "启用", "开启":
			return true, true
		case "false", "0", "no", "off", "否", "停用", "关闭":
			return false, true
		}
	}
	return false, false
}

func decodeOptionalBody(c *app.RequestContext) (map[string]any, error) {
	raw, err := c.Body()
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return map[string]any{}, nil
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		return nil, errors.New("请求体必须是 JSON 对象")
	}
	return body, nil
}

// readOnlyActions 是不修改资源状态的只读动作，系统命名空间组件允许调用。
var readOnlyActions = map[string]bool{
	"yaml":         true,
	"logs":         true,
	"events":       true,
	"terminal":     true,
	"diff":         true,
	"history":      true,
	"test":         true,
	"report":       true,
	"related-logs": true,
	"tls":          true,
	"selfcheck":    true,
	"data":         true,
	"info":         true,
}

// Action 执行资源动作：POST /api/<module>/<resource>/:id/:action。
func (rg *Registry) Action(ctx context.Context, c *app.RequestContext) {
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
	action := string(c.Param("action"))
	fn := r.Actions[action]
	if fn == nil && action == "yaml" {
		fn = yamlAction(rg.module, r.Name, r.Hidden)
	}
	if fn == nil {
		response.Fail(c, http.StatusNotFound, "不支持的操作: "+action)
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
	body, err := decodeOptionalBody(c)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	current := map[string]any{}
	if err := json.Unmarshal(raw, &current); err != nil {
		response.Fail(c, http.StatusInternalServerError, "数据格式错误")
		return
	}
	if r.ClusterScoped {
		field := clusterField(r)
		clusterValue := valueString(current[field])
		if field == "name" {
			clusterValue = valueString(current["name"])
		}
		if err := requireClusterAccess(c, r, map[string]string{field: clusterValue}, current, false); err != nil {
			response.Fail(c, http.StatusForbidden, err.Error())
			return
		}
	}
	if isSystemNamespace(current["namespace"]) && !readOnlyActions[action] {
		response.Fail(c, http.StatusForbidden, "系统组件只允许只读访问")
		return
	}
	actx := &ActionContext{
		DB:         rg.db,
		Module:     rg.module,
		Resource:   r.Name,
		Table:      r.table(),
		NameField:  r.NameField,
		ID:         id,
		Body:       body,
		Current:    current,
		Invalidate: rg.invalidate,
		Request:    c,
	}
	ctx = middleware.WithIdentityGroups(ctx, string(c.GetHeader(middleware.HeaderAuthUser)), middleware.RolesFromRequest(c), middleware.GroupsFromRequest(c))
	out, err := fn(ctx, actx)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "不可用") || strings.Contains(err.Error(), "暂不可用") {
			status = http.StatusServiceUnavailable
		}
		if _, ok := err.(*ForbiddenError); ok {
			status = http.StatusForbidden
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
	// 只读动作不改变数据，无需让列表缓存失效；selfcheck 会写回集群状态，仍需失效。
	if !readOnlyActions[action] || action == "selfcheck" {
		rg.invalidate(ctx, r.table())
	}
	if out == nil {
		out = map[string]any{"ok": true}
	}
	if hidden := stripHidden(out, r.Hidden); hidden != nil {
		out = hidden
	}
	response.OK(c, out)
}
