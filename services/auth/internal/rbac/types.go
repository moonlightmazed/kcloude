package rbac

import (
	"context"
	"database/sql"
	"encoding/json"
)

const (
	ContextGlobal  = "global"
	ContextCluster = "cluster"
	ContextProject = "project"

	ScopeGlobal         = "global"
	ScopeCluster        = "cluster"
	ScopeProject        = "project"
	ScopeSelf           = "self"
	ScopeFleetWorkspace = "fleet-workspace"
	// ScopeUnknown 表示请求所属的 API 模块没有登记授权映射，授权时默认拒绝。
	ScopeUnknown = "unknown"
)

// Rule is a Kcloude/Rancher style RBAC rule.
// APIGroups is kept for compatibility with Rancher role templates even when
// Kcloude API authorization is evaluated by resource and verb.
type Rule struct {
	APIGroups     []string `json:"apiGroups,omitempty"`
	Resources     []string `json:"resources,omitempty"`
	ResourceNames []string `json:"resourceNames,omitempty"`
	Verbs         []string `json:"verbs,omitempty"`
}

type RoleTemplate struct {
	Name                  string            `json:"name"`
	DisplayName           string            `json:"displayName,omitempty"`
	Context               string            `json:"context"`
	Rules                 []Rule            `json:"rules,omitempty"`
	Inherited             []string          `json:"inheritedRoleTemplates,omitempty"`
	Builtin               bool              `json:"builtin,omitempty"`
	Locked                bool              `json:"locked,omitempty"`
	Description           string            `json:"description,omitempty"`
	Hidden                bool              `json:"hidden,omitempty"`
	Labels                map[string]string `json:"labels,omitempty"`
	ProjectCreatorDefault bool              `json:"projectCreatorDefault,omitempty"`
	ClusterCreatorDefault bool              `json:"clusterCreatorDefault,omitempty"`
}

type GlobalRole struct {
	Name                               string                    `json:"name"`
	DisplayName                        string                    `json:"displayName,omitempty"`
	Rules                              []Rule                    `json:"rules,omitempty"`
	InheritedClusterRoles              []string                  `json:"inheritedClusterRoles,omitempty"`
	InheritedFleetWorkspacePermissions *FleetWorkspacePermission `json:"inheritedFleetWorkspacePermissions,omitempty"`
	NewUserDefault                     bool                      `json:"newUserDefault,omitempty"`
	Builtin                            bool                      `json:"builtin,omitempty"`
	Description                        string                    `json:"description,omitempty"`
}

// FleetWorkspacePermission mirrors Rancher GlobalRole inherited Fleet
// workspace permissions. ResourceRules apply inside every non-local Fleet
// workspace namespace; WorkspaceVerbs apply to Fleet Workspace objects.
type FleetWorkspacePermission struct {
	ResourceRules  []Rule   `json:"resourceRules,omitempty"`
	WorkspaceVerbs []string `json:"workspaceVerbs,omitempty"`
}

type GlobalRoleBinding struct {
	Name               string `json:"name"`
	UserName           string `json:"userName,omitempty"`
	GroupPrincipalName string `json:"groupPrincipalName,omitempty"`
	GlobalRoleName     string `json:"globalRoleName"`
}

// FleetWorkspaceBinding is a GlobalRoleBinding joined with its GlobalRole
// definition for Fleet workspace RBAC reconciliation.
type FleetWorkspaceBinding struct {
	Name               string
	UserName           string
	GroupPrincipalName string
	GlobalRoleName     string
	Role               *GlobalRole
}

type ClusterRoleTemplateBinding struct {
	Name                    string `json:"name"`
	ClusterName             string `json:"clusterName"`
	RoleTemplateName        string `json:"roleTemplateName"`
	UserName                string `json:"userName,omitempty"`
	GroupPrincipalName      string `json:"groupPrincipalName,omitempty"`
	ServiceAccount          string `json:"serviceAccount,omitempty"`
	ServiceAccountName      string `json:"serviceAccountName,omitempty"`
	ServiceAccountNamespace string `json:"serviceAccountNamespace,omitempty"`
}

type ProjectRoleTemplateBinding struct {
	Name                    string `json:"name"`
	ProjectID               uint64 `json:"projectId"`
	ClusterName             string `json:"clusterName,omitempty"`
	RoleTemplateName        string `json:"roleTemplateName"`
	UserName                string `json:"userName,omitempty"`
	GroupPrincipalName      string `json:"groupPrincipalName,omitempty"`
	ServiceAccount          string `json:"serviceAccount,omitempty"`
	ServiceAccountName      string `json:"serviceAccountName,omitempty"`
	ServiceAccountNamespace string `json:"serviceAccountNamespace,omitempty"`
}

type AuthorizeRequest struct {
	Actor          string   `json:"actor"`
	LegacyRoles    []string `json:"legacyRoles,omitempty"`
	LegacyClusters string   `json:"legacyClusters,omitempty"`
	Method         string   `json:"method"`
	Path           string   `json:"path"`
	Cluster        string   `json:"cluster,omitempty"`
	Namespace      string   `json:"namespace,omitempty"`
	ProjectID      uint64   `json:"projectId,omitempty"`
	Workspace      string   `json:"workspace,omitempty"`
}

type Decision struct {
	Allowed       bool     `json:"allowed"`
	Admin         bool     `json:"admin"`
	AllClusters   bool     `json:"allClusters"`
	Clusters      []string `json:"clusters,omitempty"`
	AllNamespaces bool     `json:"allNamespaces"`
	Namespaces    []string `json:"namespaces,omitempty"`
	AllWorkspaces bool     `json:"allWorkspaces,omitempty"`
	Workspaces    []string `json:"workspaces,omitempty"`
	Groups        []string `json:"groups,omitempty"`
	Reason        string   `json:"reason,omitempty"`
}

type Identity struct {
	Roles    []string
	Clusters string
	Admin    bool
}

type permission struct {
	Resource       string
	Verb           string
	Scope          string
	SelfKubeconfig bool
}

type bindingSubject struct {
	UserName           string
	GroupPrincipalName string
	RoleName           string
	Context            string
	ClusterName        string
	ProjectID          uint64
}

func (p permission) IsEmpty() bool {
	return p.Resource == "" || p.Verb == ""
}

func mustJSONMap(raw []byte) map[string]any {
	out := map[string]any{}
	if len(raw) == 0 {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	return out
}

func loadData(conn *sql.DB, table, name string) (uint64, map[string]any, error) {
	var id uint64
	var raw []byte
	err := conn.QueryRow("SELECT id, data FROM `"+table+"` WHERE name = ? ORDER BY id LIMIT 1", name).Scan(&id, &raw)
	if err != nil {
		return 0, nil, err
	}
	return id, mustJSONMap(raw), nil
}

func loadDataByID(conn *sql.DB, table string, id uint64) (map[string]any, error) {
	var raw []byte
	if err := conn.QueryRow("SELECT data FROM `"+table+"` WHERE id = ?", id).Scan(&raw); err != nil {
		return nil, err
	}
	return mustJSONMap(raw), nil
}

func queryDataRows(ctx context.Context, conn *sql.DB, table, where string, args ...any) ([]map[string]any, error) {
	query := "SELECT data FROM `" + table + "`"
	if where != "" {
		query += " WHERE " + where
	}
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, mustJSONMap(raw))
	}
	return out, rows.Err()
}
