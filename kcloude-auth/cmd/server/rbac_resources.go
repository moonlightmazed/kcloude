package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"kcloude/kcloude-auth/internal/rbac"
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/middleware"
)

// authDB is set by startRPC after crud.Serve has opened the database. Generic
// resource hooks use it for cross-resource validation and real Kubernetes
// side effects without accessing another service's tables directly.
var authDB *sql.DB

func init() {
	for _, r := range resources {
		if r.Name != "users" {
			continue
		}
		r.AfterCreate = func(ctx context.Context, conn *sql.DB, id uint64, body map[string]any) error {
			return syncUserRBACBindings(ctx, conn, body)
		}
		r.AfterUpdate = func(ctx context.Context, conn *sql.DB, id uint64, current map[string]any) error {
			return syncUserRBACBindings(ctx, conn, current)
		}
		legacyDelete := r.BeforeDeleteDB
		r.BeforeDeleteDB = func(ctx context.Context, conn *sql.DB, id uint64, current map[string]any) error {
			if legacyDelete != nil {
				if err := legacyDelete(ctx, conn, id, current); err != nil {
					return err
				}
			}
			return deleteUserRBAC(ctx, conn, current)
		}
	}
	resources = append(resources, rbacResources()...)
}

func syncUserRBACBindings(ctx context.Context, conn *sql.DB, user map[string]any) error {
	username := crud.TextField(user, "username")
	if username == "" {
		return nil
	}
	roles := roleNames(user["roles"])
	hasAdmin := false
	for _, role := range roles {
		switch strings.ToLower(strings.TrimSpace(role)) {
		case "admin", "platform-admin":
			hasAdmin = true
			if err := rbac.EnsureGlobalBinding(ctx, conn, "admin", username, ""); err != nil {
				return err
			}
		}
	}
	if !hasAdmin {
		if err := rbac.EnsureGlobalBinding(ctx, conn, "user", username, ""); err != nil {
			return err
		}
	}
	clusters := crud.TextField(user, "clusters")
	if clusters != "" && clusters != "-" && !strings.EqualFold(clusters, "全部") && !strings.EqualFold(clusters, "all") && clusters != "*" {
		for _, cluster := range middleware.SplitList(clusters) {
			if cluster != "" {
				if err := rbac.EnsureClusterBinding(ctx, conn, cluster, "cluster-member", username, ""); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func rbacResources() []*crud.Resource {
	return []*crud.Resource{
		roleTemplateResource(),
		globalRoleResource(),
		globalRoleBindingResource(),
		clusterRoleTemplateBindingResource(),
		projectRoleTemplateBindingResource(),
		principalResource(),
		groupResource(),
		groupMemberResource(),
	}
}

func validateRoleTemplateExtras(body map[string]any) error {
	if v, has := body["administrative"]; has {
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("administrative 必须是布尔值")
		}
	}
	for _, key := range []string{"hidden", "projectCreatorDefault", "clusterCreatorDefault"} {
		if v, has := body[key]; has {
			if _, ok := v.(bool); !ok {
				return fmt.Errorf("%s 必须是布尔值", key)
			}
		}
	}
	if v, has := body["labels"]; has && v != nil {
		m, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("labels 必须是字符串键值对象")
		}
		for k, val := range m {
			if strings.TrimSpace(k) == "" {
				return fmt.Errorf("labels 键不能为空")
			}
			if _, ok := val.(string); !ok {
				return fmt.Errorf("labels.%s 必须是字符串", k)
			}
		}
	}
	return nil
}

func roleTemplateInheritedReference(ctx context.Context, roleName string) (string, error) {
	if authDB == nil || strings.TrimSpace(roleName) == "" {
		return "", nil
	}
	rows, err := queryDataRows(ctx, authDB, "security_global_roles", "")
	if err != nil {
		return "", err
	}
	for _, row := range rows {
		for _, item := range toStringsAny(row["inheritedClusterRoles"]) {
			if item == roleName {
				return "GlobalRole/" + crud.TextField(row, "name"), nil
			}
		}
	}
	return "", nil
}

func validateRoleTemplateAdministrative(body map[string]any, contextName string) error {
	v, has := body["administrative"]
	if !has {
		return nil
	}
	flag, ok := v.(bool)
	if !ok {
		return fmt.Errorf("administrative 必须是布尔值")
	}
	if flag && strings.ToLower(contextName) != rbac.ContextCluster {
		return fmt.Errorf("administrative 仅允许 cluster context 角色模板")
	}
	return nil
}

func roleTemplateResource() *crud.Resource {
	return &crud.Resource{
		Name:           "role-templates",
		Table:          "security_role_templates",
		NameField:      "name",
		Search:         []string{"name", "displayName", "context", "description"},
		Filter:         []string{"context", "builtin", "locked"},
		Sort:           []string{"name", "displayName", "context"},
		IdentityFields: []string{"name"},
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			name := crud.TextField(body, "name")
			if name == "" {
				return fmt.Errorf("角色模板名称不能为空")
			}
			contextName := strings.ToLower(crud.TextField(body, "context"))
			if contextName != rbac.ContextCluster && contextName != rbac.ContextProject {
				return fmt.Errorf("角色模板 context 必须为 cluster 或 project")
			}
			body["context"] = contextName
			body["builtin"] = false
			body["locked"] = false
			if _, ok := body["rules"]; !ok {
				body["rules"] = []any{}
			} else if err := normalizeRuleField(body, "rules"); err != nil {
				return err
			}
			if err := validateRoleTemplateExtras(body); err != nil {
				return err
			}
			if err := validateRoleTemplateAdministrative(body, contextName); err != nil {
				return err
			}
			return nil
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			if builtin, _ := current["builtin"].(bool); builtin {
				return fmt.Errorf("内置角色模板不可修改")
			}
			if v, has := body["context"]; has && strings.ToLower(fmt.Sprint(v)) != fmt.Sprint(current["context"]) {
				return fmt.Errorf("角色模板 context 创建后不可修改")
			}
			if v, has := body["name"]; has && crud.TextField(map[string]any{"v": v}, "v") != fmt.Sprint(current["name"]) {
				return fmt.Errorf("角色模板名称创建后不可修改")
			}
			if _, has := body["rules"]; has {
				if err := normalizeRuleField(body, "rules"); err != nil {
					return err
				}
			}
			if err := validateRoleTemplateExtras(body); err != nil {
				return err
			}
			if err := validateRoleTemplateAdministrative(body, fmt.Sprint(current["context"])); err != nil {
				return err
			}
			return nil
		},
		BeforeDelete: func(ctx context.Context, current map[string]any) error {
			if builtin, _ := current["builtin"].(bool); builtin {
				return fmt.Errorf("内置角色模板不可删除")
			}
			if locked, _ := current["locked"].(bool); locked {
				return fmt.Errorf("锁定角色模板不可删除")
			}
			if ref, err := roleTemplateInheritedReference(ctx, crud.TextField(current, "name")); err != nil {
				return err
			} else if ref != "" {
				return fmt.Errorf("角色模板仍被 %s 继承引用，不能删除", ref)
			}
			return nil
		},
	}
}

func globalRoleResource() *crud.Resource {
	return &crud.Resource{
		Name:           "global-roles",
		Table:          "security_global_roles",
		NameField:      "name",
		Search:         []string{"name", "displayName", "description"},
		Filter:         []string{"builtin"},
		Sort:           []string{"name", "displayName"},
		IdentityFields: []string{"name"},
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			name := crud.TextField(body, "name")
			if name == "" {
				return fmt.Errorf("全局角色名称不能为空")
			}
			body["builtin"] = false
			if _, ok := body["rules"]; !ok {
				body["rules"] = []any{}
			} else if err := normalizeRuleField(body, "rules"); err != nil {
				return err
			}
			return nil
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			if builtin, _ := current["builtin"].(bool); builtin {
				return fmt.Errorf("内置全局角色不可修改")
			}
			if v, has := body["name"]; has && crud.TextField(map[string]any{"v": v}, "v") != fmt.Sprint(current["name"]) {
				return fmt.Errorf("全局角色名称创建后不可修改")
			}
			if _, has := body["rules"]; has {
				if err := normalizeRuleField(body, "rules"); err != nil {
					return err
				}
			}
			return nil
		},
		BeforeDelete: func(ctx context.Context, current map[string]any) error {
			if builtin, _ := current["builtin"].(bool); builtin {
				return fmt.Errorf("内置全局角色不可删除")
			}
			return nil
		},
	}
}

func globalRoleBindingResource() *crud.Resource {
	return &crud.Resource{
		Name:           "global-role-bindings",
		Table:          "security_global_role_bindings",
		NameField:      "name",
		Search:         []string{"name", "userName", "groupPrincipalName", "globalRoleName"},
		Filter:         []string{"globalRoleName", "userName", "groupPrincipalName"},
		Sort:           []string{"name", "globalRoleName", "userName"},
		IdentityFields: []string{"globalRoleName", "userName", "groupPrincipalName"},
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			roleName := crud.TextField(body, "globalRoleName")
			if roleName == "" {
				return fmt.Errorf("缺少 globalRoleName")
			}
			if err := requireGlobalRole(ctx, roleName); err != nil {
				return err
			}
			user := crud.TextField(body, "userName")
			group := crud.TextField(body, "groupPrincipalName")
			if user == "" && group == "" {
				return fmt.Errorf("userName 和 groupPrincipalName 至少填写一个")
			}
			if crud.TextField(body, "name") == "" {
				subject := user
				if subject == "" {
					subject = "group-" + group
				}
				body["name"] = crud.GenerateID("grb-" + subject)
			}
			body["status"] = "Active"
			return nil
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			for _, key := range []string{"globalRoleName", "userName", "groupPrincipalName"} {
				if v, has := body[key]; has && fmt.Sprint(v) != fmt.Sprint(current[key]) {
					return fmt.Errorf("%s 创建后不可修改，请删除后重新绑定", key)
				}
			}
			return nil
		},
	}
}

func clusterRoleTemplateBindingResource() *crud.Resource {
	return &crud.Resource{
		Name:           "cluster-role-template-bindings",
		Table:          "security_cluster_role_template_bindings",
		NameField:      "name",
		Search:         []string{"name", "clusterName", "roleTemplateName", "userName", "groupPrincipalName", "serviceAccount"},
		Filter:         []string{"clusterName", "roleTemplateName", "userName", "groupPrincipalName", "serviceAccount"},
		Sort:           []string{"name", "clusterName", "roleTemplateName", "userName"},
		IdentityFields: []string{"clusterName", "roleTemplateName", "userName", "groupPrincipalName", "serviceAccount"},
		ClusterScoped:  true,
		ClusterField:   "clusterName",
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			cluster := crud.TextField(body, "clusterName")
			if cluster == "" {
				return fmt.Errorf("缺少 clusterName")
			}
			roleName := crud.TextField(body, "roleTemplateName")
			if err := requireRoleTemplate(ctx, roleName, rbac.ContextCluster); err != nil {
				return err
			}
			user := crud.TextField(body, "userName")
			group := crud.TextField(body, "groupPrincipalName")
			serviceAccount := crud.TextField(body, "serviceAccount")
			if user == "" && group == "" && serviceAccount == "" && crud.TextField(body, "serviceAccountName") == "" {
				return fmt.Errorf("userName、groupPrincipalName、serviceAccount 至少填写一个")
			}
			if crud.TextField(body, "name") == "" {
				subject := user
				if subject == "" {
					subject = "group-" + group
				}
				if serviceAccount != "" {
					subject = "sa-" + serviceAccount
				}
				body["name"] = crud.GenerateID("crtb-" + subject)
			}
			body["status"] = "Active"
			return nil
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			for _, key := range []string{"clusterName", "roleTemplateName", "userName", "groupPrincipalName", "serviceAccount", "serviceAccountName", "serviceAccountNamespace"} {
				if v, has := body[key]; has && fmt.Sprint(v) != fmt.Sprint(current[key]) {
					return fmt.Errorf("%s 创建后不可修改，请删除后重新绑定", key)
				}
			}
			return nil
		},
		AfterCreate: func(ctx context.Context, conn *sql.DB, id uint64, body map[string]any) error {
			return syncClusterRoleTemplateBindingDeferred(ctx, conn, id, body)
		},
		AfterDelete: func(ctx context.Context, conn *sql.DB, current map[string]any) error {
			return queueClusterRoleTemplateBindingCleanup(ctx, conn, current)
		},
	}
}

func projectRoleTemplateBindingResource() *crud.Resource {
	return &crud.Resource{
		Name:           "project-role-template-bindings",
		Table:          "security_project_role_template_bindings",
		NameField:      "name",
		Search:         []string{"name", "projectId", "clusterName", "roleTemplateName", "userName", "groupPrincipalName", "serviceAccount"},
		Filter:         []string{"projectId", "clusterName", "roleTemplateName", "userName", "groupPrincipalName", "serviceAccount"},
		Sort:           []string{"name", "projectId", "roleTemplateName", "userName"},
		IdentityFields: []string{"projectId", "roleTemplateName", "userName", "groupPrincipalName", "serviceAccount"},
		ClusterScoped:  true,
		ClusterField:   "clusterName",
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			projectID, _ := crud.Int(body, "projectId")
			if projectID <= 0 {
				return fmt.Errorf("缺少有效的 projectId")
			}
			project, err := rbac.ProjectByID(ctx, authDB, uint64(projectID))
			if err != nil {
				return fmt.Errorf("Project 不存在")
			}
			cluster := crud.TextField(body, "clusterName")
			if cluster != "" && cluster != crud.TextField(project, "cluster") {
				return fmt.Errorf("clusterName 与 Project 所属集群不一致")
			}
			body["clusterName"] = crud.TextField(project, "cluster")
			roleName := crud.TextField(body, "roleTemplateName")
			if err := requireRoleTemplate(ctx, roleName, rbac.ContextProject); err != nil {
				return err
			}
			user := crud.TextField(body, "userName")
			group := crud.TextField(body, "groupPrincipalName")
			serviceAccount := crud.TextField(body, "serviceAccount")
			if user == "" && group == "" && serviceAccount == "" && crud.TextField(body, "serviceAccountName") == "" {
				return fmt.Errorf("userName、groupPrincipalName、serviceAccount 至少填写一个")
			}
			if crud.TextField(body, "name") == "" {
				subject := user
				if subject == "" {
					subject = "group-" + group
				}
				if serviceAccount != "" {
					subject = "sa-" + serviceAccount
				}
				body["name"] = crud.GenerateID("prtb-" + subject)
			}
			body["status"] = "Active"
			return nil
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			for _, key := range []string{"projectId", "clusterName", "roleTemplateName", "userName", "groupPrincipalName", "serviceAccount", "serviceAccountName", "serviceAccountNamespace"} {
				if v, has := body[key]; has && fmt.Sprint(v) != fmt.Sprint(current[key]) {
					return fmt.Errorf("%s 创建后不可修改，请删除后重新绑定", key)
				}
			}
			return nil
		},
		AfterCreate: func(ctx context.Context, conn *sql.DB, id uint64, body map[string]any) error {
			return syncProjectRoleTemplateBindingDeferred(ctx, conn, id, body)
		},
		AfterDelete: func(ctx context.Context, conn *sql.DB, current map[string]any) error {
			return queueProjectRoleTemplateBindingCleanup(ctx, conn, current)
		},
	}
}

func principalResource() *crud.Resource {
	return &crud.Resource{
		Name:           "principals",
		Table:          "security_principals",
		NameField:      "principalId",
		Search:         []string{"principalId", "provider", "loginName", "displayName", "email", "principalType"},
		Filter:         []string{"provider", "principalType", "status"},
		Sort:           []string{"principalId", "displayName", "provider", "loginName"},
		IdentityFields: []string{"principalId"},
	}
}

func groupResource() *crud.Resource {
	return &crud.Resource{
		Name:           "groups",
		Table:          "security_groups",
		NameField:      "name",
		Search:         []string{"name", "displayName", "provider", "principalId"},
		Filter:         []string{"provider"},
		Sort:           []string{"name", "displayName", "provider"},
		IdentityFields: []string{"provider", "name"},
	}
}

func groupMemberResource() *crud.Resource {
	return &crud.Resource{
		Name:           "group-members",
		Table:          "security_group_members",
		NameField:      "name",
		Search:         []string{"name", "groupName", "groupPrincipalName", "userName"},
		Filter:         []string{"groupName", "groupPrincipalName", "userName"},
		Sort:           []string{"name", "groupName", "userName"},
		IdentityFields: []string{"groupName", "groupPrincipalName", "userName"},
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			if crud.TextField(body, "userName") == "" {
				return fmt.Errorf("userName 不能为空")
			}
			if crud.TextField(body, "groupName") == "" && crud.TextField(body, "groupPrincipalName") == "" {
				return fmt.Errorf("groupName 和 groupPrincipalName 至少填写一个")
			}
			if crud.TextField(body, "name") == "" {
				body["name"] = crud.GenerateID("gm")
			}
			body["createdAt"] = crud.Now()
			return nil
		},
	}
}

func requireGlobalRole(ctx context.Context, name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("缺少全局角色名称")
	}
	if _, err := rbac.GlobalRoleByName(ctx, authDB, name); err != nil {
		return fmt.Errorf("全局角色 %s 不存在", name)
	}
	return nil
}

func requireRoleTemplate(ctx context.Context, name, contextName string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("缺少角色模板名称")
	}
	role, err := rbac.RoleTemplateByName(ctx, authDB, name)
	if err != nil {
		return fmt.Errorf("角色模板 %s 不存在", name)
	}
	if role.Context != contextName {
		return fmt.Errorf("角色模板 %s 的 context 是 %s，不能用于 %s 绑定", name, role.Context, contextName)
	}
	return nil
}

func normalizeRuleField(body map[string]any, key string) error {
	raw, has := body[key]
	if !has || raw == nil {
		body[key] = []any{}
		return nil
	}
	switch value := raw.(type) {
	case []any, []map[string]any:
		return nil
	case string:
		if strings.TrimSpace(value) == "" {
			body[key] = []any{}
			return nil
		}
		var parsed any
		if err := json.Unmarshal([]byte(value), &parsed); err != nil {
			return fmt.Errorf("%s 必须是 JSON 数组: %v", key, err)
		}
		if _, ok := parsed.([]any); !ok {
			return fmt.Errorf("%s 必须是 JSON 数组", key)
		}
		body[key] = parsed
		return nil
	default:
		return fmt.Errorf("%s 必须是数组", key)
	}
}
