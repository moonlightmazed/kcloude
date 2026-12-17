package crud

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/response"
)

// ActionFunc 是资源动作的处理函数，例如扩缩容、重启、回滚、立即备份。
// 处理函数修改 a.Current 后调用 a.Save 写回；需要删除时调用 a.Delete。
type ActionFunc func(ctx context.Context, a *ActionContext) (map[string]any, error)

// ActionContext 提供动作执行时的当前记录、请求参数与同模块数据库访问。
type ActionContext struct {
	DB        *sql.DB
	Module    string
	Resource  string
	Table     string
	NameField string
	ID        uint64
	Body      map[string]any
	Current   map[string]any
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

// Delete 删除当前记录。
func (a *ActionContext) Delete(ctx context.Context) error {
	_, err := a.DB.ExecContext(ctx, fmt.Sprintf("DELETE FROM `%s` WHERE id = ?", a.Table), a.ID)
	return err
}

// Insert 向同模块的其他表插入一条记录（name, data），返回新记录 id。
func (a *ActionContext) Insert(ctx context.Context, table, nameField string, body map[string]any) (uint64, error) {
	nameField = nameField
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
	actx := &ActionContext{
		DB:        rg.db,
		Module:    rg.module,
		Resource:  r.Name,
		Table:     r.table(),
		NameField: r.NameField,
		ID:        id,
		Body:      body,
		Current:   current,
	}
	out, err := fn(ctx, actx)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	rg.invalidate(ctx, r.table())
	if out == nil {
		out = map[string]any{"ok": true}
	}
	if hidden := stripHidden(out, r.Hidden); hidden != nil {
		out = hidden
	}
	response.OK(c, out)
}
