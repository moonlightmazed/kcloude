package rbac

import (
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	tableRoleTemplates      = "security_role_templates"
	tableGlobalRoles        = "security_global_roles"
	tableGlobalRoleBindings = "security_global_role_bindings"
	tableClusterBindings    = "security_cluster_role_template_bindings"
	tableProjectBindings    = "security_project_role_template_bindings"
	tableProjects           = "security_projects"
	tableProjectNamespaces  = "security_project_namespaces"
	tableProjectQuotas      = "security_project_quotas"
)

// Install seeds Rancher-compatible builtin roles and migrates legacy users
// into global/cluster bindings. It is idempotent and safe on every startup.
func Install(ctx context.Context, conn *sql.DB) error {
	for _, role := range DefaultGlobalRoles() {
		raw, err := json.Marshal(role)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx,
			"INSERT INTO `"+tableGlobalRoles+"` (name, data) VALUES (?, ?) ON DUPLICATE KEY UPDATE data = VALUES(data)",
			role.Name, raw,
		); err != nil {
			return fmt.Errorf("seed global role %s: %w", role.Name, err)
		}
	}
	for _, role := range DefaultRoleTemplates() {
		raw, err := json.Marshal(role)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx,
			"INSERT INTO `"+tableRoleTemplates+"` (name, data) VALUES (?, ?) ON DUPLICATE KEY UPDATE data = VALUES(data)",
			role.Name, raw,
		); err != nil {
			return fmt.Errorf("seed role template %s: %w", role.Name, err)
		}
	}
	if err := retireLegacyRoles(ctx, conn); err != nil {
		return err
	}
	return migrateLegacyBindings(ctx, conn)
}

func retireLegacyRoles(ctx context.Context, conn *sql.DB) error {
	for _, role := range RetiredGlobalRoles {
		if _, err := conn.ExecContext(ctx, "DELETE FROM `"+tableGlobalRoles+"` WHERE name = ?", role); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, "DELETE FROM `security_roles` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.role')) = ?", role); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, "DELETE FROM `"+tableGlobalRoleBindings+"` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.globalRoleName')) = ?", role); err != nil {
			return err
		}
	}
	return nil
}

func migrateLegacyBindings(ctx context.Context, conn *sql.DB) error {
	rows, err := conn.QueryContext(ctx, "SELECT data FROM `security_users`")
	if err != nil {
		return fmt.Errorf("load users for legacy RBAC migration: %w", err)
	}
	defer rows.Close()
	type userRec struct {
		username string
		roles    []string
		clusters string
	}
	users := make([]userRec, 0)
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		data := mustJSONMap(raw)
		username := text(data["username"])
		if username == "" {
			continue
		}
		users = append(users, userRec{
			username: username,
			roles:    stringList(data["roles"]),
			clusters: text(data["clusters"]),
		})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, u := range users {
		isAdmin := false
		for _, role := range u.roles {
			switch strings.ToLower(strings.TrimSpace(role)) {
			case "platform-admin", "admin":
				isAdmin = true
			}
		}
		if isAdmin {
			if err := upsertGlobalBinding(ctx, conn, "admin", u.username, ""); err != nil {
				return err
			}
			continue
		}
		if containsFold(u.roles, "guest") {
			if err := upsertGlobalBinding(ctx, conn, "guest", u.username, ""); err != nil {
				return err
			}
			continue
		}
		if err := upsertGlobalBinding(ctx, conn, "user", u.username, ""); err != nil {
			return err
		}
		// Preserve legacy per-user cluster whitelist as cluster-member bindings
		// when the list names concrete clusters.
		if u.clusters != "" && !isAllScope(u.clusters) && u.clusters != "-" {
			for _, cluster := range splitList(u.clusters) {
				if err := upsertClusterBinding(ctx, conn, cluster, "cluster-member", u.username, ""); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func upsertTenantProjectBinding(ctx context.Context, conn *sql.DB, tenantCode string) (uint64, error) {
	id, _, err := loadData(conn, tableProjects, tenantCode)
	return id, err
}

func upsertGlobalBinding(ctx context.Context, conn *sql.DB, role, user, group string) error {
	name := bindingName("grb", role, user, group)
	data := GlobalRoleBinding{
		Name:               name,
		UserName:           user,
		GroupPrincipalName: group,
		GlobalRoleName:     role,
	}
	raw, _ := json.Marshal(data)
	_, err := conn.ExecContext(ctx,
		"INSERT INTO `"+tableGlobalRoleBindings+"` (name, data) VALUES (?, ?) ON DUPLICATE KEY UPDATE data = VALUES(data)",
		name, raw,
	)
	return err
}

// EnsureGlobalBinding creates a deterministic global role binding if missing.
func EnsureGlobalBinding(ctx context.Context, conn *sql.DB, role, user, group string) error {
	if strings.TrimSpace(user) == "" && strings.TrimSpace(group) == "" {
		return nil
	}
	if role == "" {
		role = "user"
	}
	return upsertGlobalBinding(ctx, conn, role, user, group)
}

// ensureProviderGroupMember records a user in an external identity provider group without changing other fields.
func ensureProviderGroupMember(ctx context.Context, conn *sql.DB, provider, group, user string) error {
	return EnsureGroupMembership(ctx, conn, provider, group, user)
}

// EnsureGroupMembership records a user in an external identity provider group.
func EnsureGroupMembership(ctx context.Context, conn *sql.DB, provider, group, user string) error {
	if strings.TrimSpace(group) == "" || strings.TrimSpace(user) == "" {
		return nil
	}
	name := bindingName("gm", provider+":"+group, user, "")
	data := map[string]any{
		"name":               name,
		"provider":           provider,
		"groupName":          group,
		"groupPrincipalName": provider + ":" + group,
		"userName":           user,
		"createdAt":          nowString(),
	}
	raw, _ := json.Marshal(data)
	_, err := conn.ExecContext(ctx,
		"INSERT INTO `security_group_members` (name, data) VALUES (?, ?) ON DUPLICATE KEY UPDATE data = VALUES(data)",
		name, raw,
	)
	return err
}

func upsertClusterBinding(ctx context.Context, conn *sql.DB, cluster, role, user, group string) error {
	name := bindingName("crtb", cluster+":"+role, user, group)
	data := ClusterRoleTemplateBinding{
		Name:               name,
		ClusterName:        cluster,
		RoleTemplateName:   role,
		UserName:           user,
		GroupPrincipalName: group,
	}
	raw, _ := json.Marshal(data)
	_, err := conn.ExecContext(ctx,
		"INSERT INTO `"+tableClusterBindings+"` (name, data) VALUES (?, ?) ON DUPLICATE KEY UPDATE data = VALUES(data)",
		name, raw,
	)
	return err
}

// EnsureClusterBinding creates a deterministic cluster role template binding if missing.
func EnsureClusterBinding(ctx context.Context, conn *sql.DB, cluster, role, user, group string) error {
	if strings.TrimSpace(cluster) == "" || strings.TrimSpace(role) == "" {
		return nil
	}
	if strings.TrimSpace(user) == "" && strings.TrimSpace(group) == "" {
		return nil
	}
	return upsertClusterBinding(ctx, conn, cluster, role, user, group)
}

func bindingName(prefix, scope, user, group string) string {
	subject := strings.TrimSpace(user)
	if subject == "" {
		subject = "group-" + strings.TrimSpace(group)
	}
	sum := sha1.Sum([]byte(scope + "|" + subject))
	suffix := hex.EncodeToString(sum[:])[:12]
	base := sanitizeName(subject)
	if len(base) > 40 {
		base = base[:40]
	}
	return fmt.Sprintf("%s-%s-%s", prefix, base, suffix)
}

func sanitizeName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "subject"
	}
	return out
}

func subjectSet(ctx context.Context, conn *sql.DB, username string) (map[string]bool, error) {
	subjects := map[string]bool{strings.TrimSpace(username): true}
	rows, err := queryDataRows(ctx, conn, "security_group_members", "")
	if err != nil {
		if isMissingTable(err) {
			return subjects, nil
		}
		return nil, err
	}
	for _, row := range rows {
		if strings.TrimSpace(text(row["userName"])) != username {
			continue
		}
		if group := strings.TrimSpace(text(row["groupPrincipalName"])); group != "" {
			subjects["group:"+group] = true
		}
		if group := strings.TrimSpace(text(row["groupName"])); group != "" {
			subjects["group:"+group] = true
		}
	}
	return subjects, nil
}

func matchesSubject(row map[string]any, subjects map[string]bool) bool {
	if u := strings.TrimSpace(text(row["userName"])); u != "" && subjects[u] {
		return true
	}
	if g := strings.TrimSpace(text(row["groupPrincipalName"])); g != "" && subjects["group:"+g] {
		return true
	}
	return false
}

func loadGlobalBindings(ctx context.Context, conn *sql.DB, subjects map[string]bool) ([]GlobalRoleBinding, error) {
	rows, err := queryDataRows(ctx, conn, tableGlobalRoleBindings, "")
	if err != nil {
		return nil, err
	}
	out := make([]GlobalRoleBinding, 0)
	for _, row := range rows {
		if !matchesSubject(row, subjects) {
			continue
		}
		out = append(out, GlobalRoleBinding{
			Name:               text(row["name"]),
			UserName:           text(row["userName"]),
			GroupPrincipalName: text(row["groupPrincipalName"]),
			GlobalRoleName:     text(row["globalRoleName"]),
		})
	}
	return out, nil
}

func loadClusterBindings(ctx context.Context, conn *sql.DB, subjects map[string]bool) ([]ClusterRoleTemplateBinding, error) {
	rows, err := queryDataRows(ctx, conn, tableClusterBindings, "")
	if err != nil {
		return nil, err
	}
	out := make([]ClusterRoleTemplateBinding, 0)
	for _, row := range rows {
		if !matchesSubject(row, subjects) {
			continue
		}
		out = append(out, ClusterRoleTemplateBinding{
			Name:               text(row["name"]),
			ClusterName:        text(row["clusterName"]),
			RoleTemplateName:   text(row["roleTemplateName"]),
			UserName:           text(row["userName"]),
			GroupPrincipalName: text(row["groupPrincipalName"]),
		})
	}
	return out, nil
}

func loadProjectBindings(ctx context.Context, conn *sql.DB, subjects map[string]bool) ([]ProjectRoleTemplateBinding, error) {
	rows, err := queryDataRows(ctx, conn, tableProjectBindings, "")
	if err != nil {
		return nil, err
	}
	out := make([]ProjectRoleTemplateBinding, 0)
	for _, row := range rows {
		if !matchesSubject(row, subjects) {
			continue
		}
		out = append(out, ProjectRoleTemplateBinding{
			Name:               text(row["name"]),
			ProjectID:          uint64Value(row["projectId"]),
			ClusterName:        text(row["clusterName"]),
			RoleTemplateName:   text(row["roleTemplateName"]),
			UserName:           text(row["userName"]),
			GroupPrincipalName: text(row["groupPrincipalName"]),
		})
	}
	return out, nil
}

func loadRoleTemplate(ctx context.Context, conn *sql.DB, name string) (*RoleTemplate, error) {
	_, data, err := loadData(conn, tableRoleTemplates, name)
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(data)
	var out RoleTemplate
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out.Name == "" {
		out.Name = name
	}
	return &out, nil
}

// RoleTemplateByName exposes role template lookup for validation hooks.
func RoleTemplateByName(ctx context.Context, conn *sql.DB, name string) (*RoleTemplate, error) {
	return loadRoleTemplate(ctx, conn, name)
}

func loadGlobalRole(ctx context.Context, conn *sql.DB, name string) (*GlobalRole, error) {
	_, data, err := loadData(conn, tableGlobalRoles, name)
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(data)
	var out GlobalRole
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out.Name == "" {
		out.Name = name
	}
	return &out, nil
}

// GlobalRoleByName exposes global role lookup for validation hooks.
func GlobalRoleByName(ctx context.Context, conn *sql.DB, name string) (*GlobalRole, error) {
	return loadGlobalRole(ctx, conn, name)
}

// FleetWorkspaceBindings returns all global role bindings with their role
// definitions so the auth service can reconcile Fleet workspace RoleBindings.
func FleetWorkspaceBindings(ctx context.Context, conn *sql.DB) ([]FleetWorkspaceBinding, error) {
	if conn == nil {
		return nil, fmt.Errorf("数据库不可用")
	}
	rows, err := queryDataRows(ctx, conn, tableGlobalRoleBindings, "")
	if err != nil {
		if isMissingTable(err) {
			return []FleetWorkspaceBinding{}, nil
		}
		return nil, err
	}
	roleCache := map[string]*GlobalRole{}
	out := make([]FleetWorkspaceBinding, 0, len(rows))
	for _, row := range rows {
		roleName := text(row["globalRoleName"])
		if roleName == "" {
			continue
		}
		role, loaded := roleCache[roleName]
		if !loaded {
			role, err = loadGlobalRole(ctx, conn, roleName)
			if err != nil {
				if isNoRows(err) {
					continue
				}
				return nil, err
			}
			roleCache[roleName] = role
		}
		out = append(out, FleetWorkspaceBinding{
			Name:               text(row["name"]),
			UserName:           text(row["userName"]),
			GroupPrincipalName: text(row["groupPrincipalName"]),
			GlobalRoleName:     roleName,
			Role:               role,
		})
	}
	return out, nil
}

// ProjectByID exposes materialized project lookup for validation and K8s hooks.
func ProjectByID(ctx context.Context, conn *sql.DB, id uint64) (map[string]any, error) {
	if id == 0 {
		return nil, sql.ErrNoRows
	}
	return loadDataByID(conn, tableProjects, id)
}

func collectRules(ctx context.Context, conn *sql.DB, roleName string, contextName string, seen map[string]bool) ([]Rule, error) {
	if roleName == "" || seen[roleName] {
		return nil, nil
	}
	seen[roleName] = true
	if contextName == ContextGlobal {
		role, err := loadGlobalRole(ctx, conn, roleName)
		if err != nil {
			return nil, err
		}
		return role.Rules, nil
	}
	role, err := loadRoleTemplate(ctx, conn, roleName)
	if err != nil {
		return nil, err
	}
	rules := append([]Rule{}, role.Rules...)
	for _, inherited := range role.Inherited {
		sub, err := collectRules(ctx, conn, inherited, contextName, seen)
		if err != nil {
			return nil, err
		}
		rules = append(rules, sub...)
	}
	return rules, nil
}

// EffectiveIdentity returns role names and cluster scope used by the existing
// gateway/services. The authoritative resource authorization remains Authorize.
func EffectiveIdentity(ctx context.Context, conn *sql.DB, username string, legacyRoles []string, legacyClusters string) (Identity, error) {
	result := Identity{Roles: dedupe(legacyRoles)}
	subjects, err := subjectSet(ctx, conn, username)
	if err != nil {
		return result, err
	}
	globalBindings, err := loadGlobalBindings(ctx, conn, subjects)
	if err != nil {
		return result, err
	}
	clusterBindings, err := loadClusterBindings(ctx, conn, subjects)
	if err != nil {
		return result, err
	}
	projectBindings, err := loadProjectBindings(ctx, conn, subjects)
	if err != nil {
		return result, err
	}
	clusters := map[string]bool{}
	for _, b := range globalBindings {
		result.Roles = append(result.Roles, b.GlobalRoleName)
		switch strings.ToLower(b.GlobalRoleName) {
		case "admin":
			result.Admin = true
		}
	}
	for _, b := range clusterBindings {
		result.Roles = append(result.Roles, b.RoleTemplateName)
		if b.ClusterName != "" {
			clusters[b.ClusterName] = true
		}
	}
	for _, b := range projectBindings {
		result.Roles = append(result.Roles, b.RoleTemplateName)
		project, err := loadDataByID(conn, tableProjects, b.ProjectID)
		if err == nil {
			if clusterName := text(project["cluster"]); clusterName != "" {
				clusters[clusterName] = true
			}
		}
	}
	result.Roles = dedupe(result.Roles)
	guestRole := false
	for _, role := range result.Roles {
		if strings.EqualFold(role, "guest") {
			guestRole = true
			break
		}
	}
	if result.Admin || guestRole {
		result.Clusters = "全部"
	} else if len(clusters) == 0 {
		result.Clusters = "-"
	} else {
		list := make([]string, 0, len(clusters))
		for c := range clusters {
			list = append(list, c)
		}
		sort.Strings(list)
		result.Clusters = strings.Join(list, ",")
	}
	return result, nil
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, item := range in {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		key := strings.ToLower(item)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, item)
	}
	sort.Strings(out)
	return out
}

func isAllScope(raw string) bool {
	raw = strings.TrimSpace(raw)
	return raw == "" || raw == "*" || raw == "全部" || strings.EqualFold(raw, "all")
}

func splitList(raw string) []string {
	parts := strings.FieldsFunc(strings.TrimSpace(raw), func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func stringList(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s := text(item); s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		return splitList(t)
	default:
		return nil
	}
}

func text(v any) string {
	if v == nil {
		return ""
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	if s == "<nil>" {
		return ""
	}
	return s
}

func uint64Value(v any) uint64 {
	switch n := v.(type) {
	case float64:
		if n > 0 {
			return uint64(n)
		}
	case int:
		if n > 0 {
			return uint64(n)
		}
	case int64:
		if n > 0 {
			return uint64(n)
		}
	case json.Number:
		var u uint64
		_, _ = fmt.Sscan(n.String(), &u)
		return u
	case string:
		var u uint64
		_, _ = fmt.Sscan(strings.TrimSpace(n), &u)
		return u
	}
	return 0
}

func isMissingTable(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "doesn't exist") || strings.Contains(msg, "does not exist") || strings.Contains(msg, "unknown table")
}

func nowString() string {
	return time.Now().Format("2006-01-02 15:04:05")
}

func isNoRows(err error) bool {
	return errors.Is(err, sql.ErrNoRows)
}
