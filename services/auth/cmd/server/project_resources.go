package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"

	"kcloude/kcloude-auth/internal/rbac"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeutil "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/util/retry"
)

const (
	projectIDLabel      = "field.cattle.io/projectId"
	projectIDAnnotation = "field.cattle.io/projectId"
	quotaLabelProject   = "kcloude.io/project-id"
	quotaLabelScope     = "kcloude.io/quota-scope"
	quotaAnnotationKey  = "field.cattle.io/resourceQuota"
	containerLimitKey   = "field.cattle.io/containerDefaultResourceLimit"
)

var namespaceNamePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

func init() {
	// Attach Project materialization hooks to the existing tenants resource.
	for _, r := range resources {
		if r.Name != "tenants" {
			continue
		}
		r.ValidateCreate = validateTenant
		r.ValidateUpdate = validateTenantUpdate
		r.AfterCreate = func(ctx context.Context, conn *sql.DB, id uint64, body map[string]any) error {
			return materializeTenantProjects(ctx, conn, body)
		}
		r.AfterUpdate = func(ctx context.Context, conn *sql.DB, id uint64, current map[string]any) error {
			return materializeTenantProjects(ctx, conn, current)
		}
		r.BeforeDeleteDB = func(ctx context.Context, conn *sql.DB, id uint64, current map[string]any) error {
			return deleteTenantProjectMaterializations(ctx, conn, current)
		}
	}
	resources = append(resources, projectResources()...)
}

func projectResources() []*crud.Resource {
	return []*crud.Resource{
		projectResource(),
		projectNamespaceResource(),
		projectQuotaResource(),
	}
}

func validateTenant(ctx context.Context, conn *sql.DB, body map[string]any) error {
	if crud.TextField(body, "name") == "" {
		return fmt.Errorf("项目/租户名称不能为空")
	}
	code := crud.TextField(body, "code")
	if code == "" {
		return fmt.Errorf("项目/租户编码不能为空")
	}
	if code == "default" || code == "system" {
		return fmt.Errorf("项目/租户编码 %s 为平台保留名称", code)
	}
	if crud.TextField(body, "clusters") == "" {
		return fmt.Errorf("至少需要绑定一个集群")
	}
	if status := crud.TextField(body, "status"); status == "" {
		body["status"] = "Active"
	}
	return nil
}

func validateTenantUpdate(ctx context.Context, conn *sql.DB, id uint64, current, body map[string]any) error {
	if v, has := body["code"]; has && crud.TextField(map[string]any{"v": v}, "v") != crud.TextField(current, "code") {
		return fmt.Errorf("项目/租户编码创建后不可修改")
	}
	if v, has := body["clusters"]; has && crud.TextField(map[string]any{"v": v}, "v") == "" {
		return fmt.Errorf("至少需要绑定一个集群")
	}
	return nil
}

func projectResource() *crud.Resource {
	return &crud.Resource{
		Name:           "projects",
		Table:          "security_projects",
		NameField:      "name",
		Search:         []string{"name", "code", "cluster", "displayName", "description", "status"},
		Filter:         []string{"cluster", "status", "code"},
		Sort:           []string{"name", "cluster", "status", "displayName"},
		ClusterScoped:  true,
		ClusterField:   "cluster",
		ClusterCleanup: cleanupAuthCluster,
		IdentityFields: []string{"cluster", "name"},
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			cluster := crud.TextField(body, "cluster")
			if cluster == "" {
				return fmt.Errorf("Project 必须指定 cluster")
			}
			code := crud.TextField(body, "name")
			if code == "" {
				code = crud.TextField(body, "code")
			}
			if code == "" {
				return fmt.Errorf("Project 编码不能为空")
			}
			if code == "default" || code == "system" {
				return fmt.Errorf("Project 编码 %s 为平台保留名称", code)
			}
			body["name"] = code
			body["code"] = code
			if crud.TextField(body, "displayName") == "" {
				body["displayName"] = crud.TextField(body, "displayName")
			}
			if crud.TextField(body, "displayName") == "" {
				body["displayName"] = code
			}
			if crud.TextField(body, "status") == "" {
				body["status"] = "Active"
			}
			body["createdAt"] = crud.Now()
			return nil
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			if v, has := body["cluster"]; has && crud.TextField(map[string]any{"v": v}, "v") != crud.TextField(current, "cluster") {
				return fmt.Errorf("Project 所属集群创建后不可修改")
			}
			if v, has := body["name"]; has && crud.TextField(map[string]any{"v": v}, "v") != crud.TextField(current, "name") {
				return fmt.Errorf("Project 编码创建后不可修改")
			}
			body["updatedAt"] = crud.Now()
			return nil
		},
		AfterCreate: func(ctx context.Context, conn *sql.DB, id uint64, body map[string]any) error {
			owner := crud.TextField(body, "owner")
			if owner == "" {
				owner = middleware.ActorFromContext(ctx)
			}
			return ensureProjectOwnerBinding(ctx, conn, id, owner)
		},
		BeforeDelete: func(ctx context.Context, current map[string]any) error {
			if builtin, _ := current["builtin"].(bool); builtin {
				return fmt.Errorf("内置 Project 不允许删除")
			}
			return nil
		},
		BeforeDeleteDB: func(ctx context.Context, conn *sql.DB, id uint64, current map[string]any) error {
			namespaces, err := projectNamespaceRecords(ctx, conn, id)
			if err != nil {
				return err
			}
			for _, row := range namespaces {
				cluster := crud.TextField(row, "cluster")
				namespace := crud.TextField(row, "namespace")
				projectCode := crud.TextField(row, "projectCode")
				if projectCode == "" {
					projectCode = crud.TextField(current, "code")
				}
				if cluster != "" && namespace != "" {
					if err := deleteProjectRoleBindingsForNamespace(ctx, conn, id, cluster, namespace); err != nil {
						return err
					}
					if err := deleteProjectQuotasForNamespace(ctx, cluster, namespace, id); err != nil {
						return err
					}
					if err := detachProjectNamespace(ctx, cluster, namespace, projectCode); err != nil {
						return fmt.Errorf("解除命名空间 %s/%s 的 Project 归属失败: %w", cluster, namespace, err)
					}
				}
			}
			if _, err := conn.ExecContext(ctx, "DELETE FROM `security_project_namespaces` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ?", fmt.Sprint(id)); err != nil {
				return err
			}
			_, _ = conn.ExecContext(ctx, "DELETE FROM `security_project_role_template_bindings` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ?", fmt.Sprint(id))
			_, _ = conn.ExecContext(ctx, "DELETE FROM `security_project_quotas` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ?", fmt.Sprint(id))
			return nil
		},
	}
}

func projectNamespaceResource() *crud.Resource {
	return &crud.Resource{
		Name:           "project-namespaces",
		Table:          "security_project_namespaces",
		NameField:      "namespace",
		Search:         []string{"namespace", "cluster", "projectId", "projectCode", "status"},
		Filter:         []string{"cluster", "projectId", "status", "projectCode"},
		Sort:           []string{"namespace", "cluster", "status"},
		ClusterScoped:  true,
		ClusterField:   "cluster",
		IdentityFields: []string{"cluster", "namespace"},
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			cluster, projectID, project, err := resolveProjectForNamespaceBinding(ctx, body)
			if err != nil {
				return err
			}
			namespace := crud.TextField(body, "namespace")
			if err := validateNamespaceName(namespace); err != nil {
				return err
			}
			if existing, err := namespaceBindingByCluster(ctx, authDB, cluster, namespace); err == nil {
				if uint64ValueAny(existing["projectId"]) != projectID {
					return fmt.Errorf("命名空间 %s 已属于其他 Project", namespace)
				}
			}
			if err := ensureProjectNamespace(ctx, cluster, namespace, project); err != nil {
				return err
			}
			body["projectId"] = projectID
			body["projectCode"] = crud.TextField(project, "code")
			body["status"] = "Active"
			body["createdAt"] = crud.Now()
			return nil
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			for _, key := range []string{"cluster", "namespace", "projectId"} {
				if v, has := body[key]; has && fmt.Sprint(v) != fmt.Sprint(current[key]) {
					return fmt.Errorf("%s 创建后不可修改", key)
				}
			}
			return nil
		},
		BeforeDelete: func(ctx context.Context, current map[string]any) error {
			projectID := uint64ValueAny(current["projectId"])
			cluster := crud.TextField(current, "cluster")
			namespace := crud.TextField(current, "namespace")
			if err := deleteProjectRoleBindingsForNamespace(ctx, authDB, projectID, cluster, namespace); err != nil {
				return err
			}
			if err := deleteProjectQuotasForNamespace(ctx, cluster, namespace, projectID); err != nil {
				return err
			}
			return detachProjectNamespace(ctx, cluster, namespace, crud.TextField(current, "projectCode"))
		},
		BeforeDeleteDB: func(ctx context.Context, conn *sql.DB, id uint64, current map[string]any) error {
			projectID := uint64ValueAny(current["projectId"])
			namespace := crud.TextField(current, "namespace")
			_, err := conn.ExecContext(ctx,
				"DELETE FROM `security_project_quotas` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.scope')) = 'namespace' AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.namespace')) = ?",
				fmt.Sprint(projectID), namespace,
			)
			return err
		},
		AfterCreate: func(ctx context.Context, conn *sql.DB, id uint64, body map[string]any) error {
			projectID := uint64ValueAny(body["projectId"])
			cluster := crud.TextField(body, "cluster")
			namespace := crud.TextField(body, "namespace")
			if err := syncProjectRoleBindingsForNamespace(ctx, conn, projectID, namespace); err != nil {
				return err
			}
			if err := reconcileProjectQuotasForNamespace(ctx, conn, projectID, cluster, namespace); err != nil {
				return err
			}
			if project, projectErr := rbac.ProjectByID(ctx, conn, projectID); projectErr == nil {
				if policyErr := ensureProjectNetworkPolicy(ctx, cluster, namespace, project); policyErr != nil {
					logger.Printf("[auth] 同步 Project %d/%s 默认 NetworkPolicy 失败: %v", projectID, namespace, policyErr)
				}
			}
			return refreshProjectQuotaUsed(ctx, conn, projectID)
		},
		AfterDelete: func(ctx context.Context, conn *sql.DB, current map[string]any) error {
			return refreshProjectQuotaUsed(ctx, conn, uint64ValueAny(current["projectId"]))
		},
		Actions: map[string]crud.ActionFunc{
			"move": projectNamespaceMoveAction,
			"psa":  projectNamespacePSAAction,
		},
	}
}

func projectQuotaResource() *crud.Resource {
	return &crud.Resource{
		Name:           "project-quotas",
		Table:          "security_project_quotas",
		NameField:      "name",
		Search:         []string{"name", "cluster", "projectId", "scope", "namespace", "status"},
		Filter:         []string{"cluster", "projectId", "scope", "namespace"},
		Sort:           []string{"name", "cluster", "scope", "namespace"},
		ClusterScoped:  true,
		ClusterField:   "cluster",
		IdentityFields: []string{"cluster", "projectId", "scope", "namespace"},
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			cluster, projectID, project, err := resolveProjectForNamespaceBinding(ctx, body)
			if err != nil {
				return err
			}
			scope := strings.ToLower(crud.TextField(body, "scope"))
			if scope == "" {
				scope = "namespace"
			}
			if scope != "namespace" && scope != "project" {
				return fmt.Errorf("配额 scope 必须为 namespace 或 project")
			}
			namespace := crud.TextField(body, "namespace")
			if scope == "namespace" {
				if namespace == "" {
					return fmt.Errorf("命名空间配额必须指定 namespace")
				}
				if err := requireNamespaceBelongsToProject(ctx, authDB, projectID, cluster, namespace); err != nil {
					return err
				}
			}
			if err := normalizeQuotaHardField(body); err != nil {
				return err
			}
			if err := normalizeProjectQuotaOptionalFields(body); err != nil {
				return err
			}
			if _, ok := body["hard"].(map[string]any); !ok || len(body["hard"].(map[string]any)) == 0 {
				return fmt.Errorf("hard 不能为空，至少配置 cpu/memory/pods 等配额")
			}
			body["cluster"] = cluster
			body["projectId"] = projectID
			body["projectCode"] = crud.TextField(project, "code")
			body["scope"] = scope
			body["namespace"] = namespace
			if crud.TextField(body, "name") == "" {
				body["name"] = quotaName(projectID, scope, namespace)
			}
			if err := validateProjectQuotaWrite(ctx, authDB, body, 0); err != nil {
				return err
			}
			body["status"] = "Active"
			body["createdAt"] = crud.Now()
			return nil
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			for _, key := range []string{"cluster", "projectId", "scope", "namespace"} {
				if v, has := body[key]; has && fmt.Sprint(v) != fmt.Sprint(current[key]) {
					return fmt.Errorf("%s 创建后不可修改", key)
				}
			}
			merged := mergeMap(current, body)
			if err := normalizeQuotaHardField(merged); err != nil {
				return err
			}
			if err := normalizeProjectQuotaOptionalFields(merged); err != nil {
				return err
			}
			if _, ok := merged["hard"].(map[string]any); !ok {
				return fmt.Errorf("hard 必须是对象")
			}
			if err := validateProjectQuotaWrite(ctx, authDB, merged, id); err != nil {
				return err
			}
			body["updatedAt"] = crud.Now()
			return nil
		},
		AfterCreate: func(ctx context.Context, conn *sql.DB, id uint64, body map[string]any) error {
			projectID := uint64ValueAny(body["projectId"])
			if err := applyProjectQuota(ctx, conn, body, id); err != nil {
				return err
			}
			return refreshProjectQuotaUsed(ctx, conn, projectID)
		},
		AfterUpdate: func(ctx context.Context, conn *sql.DB, id uint64, current map[string]any) error {
			projectID := uint64ValueAny(current["projectId"])
			if err := applyProjectQuota(ctx, conn, current, id); err != nil {
				return err
			}
			return refreshProjectQuotaUsed(ctx, conn, projectID)
		},
		AfterDelete: func(ctx context.Context, conn *sql.DB, current map[string]any) error {
			projectID := uint64ValueAny(current["projectId"])
			if strings.EqualFold(crud.TextField(current, "scope"), "namespace") {
				if err := deleteKubernetesQuota(ctx, current); err != nil {
					return err
				}
			} else if err := deleteProjectTotalQuotaRecord(ctx, conn, projectID, crud.TextField(current, "cluster")); err != nil {
				return err
			}
			return refreshProjectQuotaUsed(ctx, conn, projectID)
		},
	}
}

func resolveProjectForNamespaceBinding(ctx context.Context, body map[string]any) (string, uint64, map[string]any, error) {
	projectID, _ := crud.Int(body, "projectId")
	if projectID <= 0 {
		return "", 0, nil, fmt.Errorf("缺少有效的 projectId")
	}
	project, err := rbac.ProjectByID(ctx, authDB, uint64(projectID))
	if err != nil {
		return "", 0, nil, fmt.Errorf("Project 不存在")
	}
	cluster := crud.TextField(project, "cluster")
	if cluster == "" {
		return "", 0, nil, fmt.Errorf("Project 缺少所属集群")
	}
	if requested := crud.TextField(body, "cluster"); requested != "" && requested != cluster {
		return "", 0, nil, fmt.Errorf("集群与 Project 所属集群不一致")
	}
	return cluster, uint64(projectID), project, nil
}

func validateNamespaceName(namespace string) error {
	if namespace == "" {
		return fmt.Errorf("命名空间不能为空")
	}
	if len(namespace) > 63 || !namespaceNamePattern.MatchString(namespace) {
		return fmt.Errorf("命名空间名称无效：必须是小写 DNS label（不超过 63 个字符）")
	}
	if strings.HasPrefix(namespace, "kube-") || namespace == "local-path-storage" {
		return fmt.Errorf("系统命名空间不能绑定到 Project")
	}
	return nil
}

func validateProjectNamespaceMove(source, target map[string]any, targetProjectID uint64) error {
	if targetProjectID == 0 {
		return nil
	}
	if target == nil {
		return fmt.Errorf("目标 Project 不存在")
	}
	sourceCluster := crud.TextField(source, "cluster")
	if targetCluster := crud.TextField(target, "cluster"); targetCluster == "" || targetCluster != sourceCluster {
		return fmt.Errorf("目标 Project 所属集群与命名空间不一致")
	}
	if quota, ok := target["resourceQuota"].(map[string]any); ok && len(quota) > 0 {
		displayName := crud.TextField(target, "displayName")
		if displayName == "" {
			displayName = crud.TextField(target, "code")
		}
		if displayName == "" {
			displayName = fmt.Sprint(target["_id"])
		}
		return fmt.Errorf("不能移动命名空间：Project %s 已设置资源配额", displayName)
	}
	return nil
}

func authorizeProjectNamespaceMove(ctx context.Context, id uint64, current map[string]any) error {
	identity := middleware.IdentityFromContext(ctx)
	if identity == nil || identity.Actor == "" || middleware.HasAdminRole(identity.Roles) {
		return nil
	}
	cluster := crud.TextField(current, "cluster")
	namespace := crud.TextField(current, "namespace")
	decision, err := rbac.Authorize(ctx, authDB, rbac.AuthorizeRequest{
		Actor:       identity.Actor,
		LegacyRoles: identity.Roles,
		Method:      http.MethodPost,
		Path:        fmt.Sprintf("/api/security/project-namespaces/%d/move", id),
		Cluster:     cluster,
		Namespace:   namespace,
		ProjectID:   uint64ValueAny(current["projectId"]),
	})
	if err != nil {
		return fmt.Errorf("校验命名空间移动权限失败: %w", err)
	}
	if !decision.Allowed {
		reason := decision.Reason
		if reason == "" {
			reason = "当前账号无权移动该命名空间"
		}
		return fmt.Errorf("%s", reason)
	}
	return nil
}

func authorizeProjectNamespaceTarget(ctx context.Context, id uint64, cluster string, targetID uint64) error {
	identity := middleware.IdentityFromContext(ctx)
	if identity == nil || identity.Actor == "" || middleware.HasAdminRole(identity.Roles) {
		return nil
	}
	decision, err := rbac.Authorize(ctx, authDB, rbac.AuthorizeRequest{
		Actor:       identity.Actor,
		LegacyRoles: identity.Roles,
		Method:      http.MethodPost,
		Path:        fmt.Sprintf("/api/security/project-namespaces/%d/move", id),
		Cluster:     cluster,
		ProjectID:   targetID,
	})
	if err != nil {
		return fmt.Errorf("校验目标 Project 访问权限失败: %w", err)
	}
	if !decision.Allowed {
		reason := decision.Reason
		if reason == "" {
			reason = "当前账号无权访问目标 Project"
		}
		return fmt.Errorf("%s", reason)
	}
	return nil
}

func projectNamespaceMoveAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	sourceID := uint64ValueAny(a.Current["projectId"])
	cluster := crud.TextField(a.Current, "cluster")
	namespace := crud.TextField(a.Current, "namespace")
	if sourceID == 0 || cluster == "" || namespace == "" {
		return nil, fmt.Errorf("命名空间绑定缺少必要字段")
	}
	if err := authorizeProjectNamespaceMove(ctx, a.ID, a.Current); err != nil {
		return nil, err
	}
	targetIDValue, _ := crud.Int(a.Body, "projectId")
	if targetIDValue < 0 {
		return nil, fmt.Errorf("无效的目标 projectId")
	}
	targetID := uint64(targetIDValue)
	var target map[string]any
	if targetID > 0 {
		project, err := rbac.ProjectByID(ctx, authDB, targetID)
		if err != nil {
			return nil, fmt.Errorf("目标 Project 不存在")
		}
		target = project
		if err := authorizeProjectNamespaceTarget(ctx, a.ID, cluster, targetID); err != nil {
			return nil, err
		}
	}
	if err := validateProjectNamespaceMove(a.Current, target, targetID); err != nil {
		return nil, err
	}
	if targetID == sourceID {
		if err := assignExistingProjectNamespace(ctx, cluster, namespace, target, true); err != nil {
			return nil, err
		}
		if err := syncProjectRoleBindingsForNamespace(ctx, authDB, targetID, namespace); err != nil {
			return nil, err
		}
		if err := reconcileProjectQuotasForNamespace(ctx, a.DB, targetID, cluster, namespace); err != nil {
			return nil, err
		}
		return a.Current, nil
	}
	if targetID == 0 {
		return detachProjectNamespaceBinding(ctx, a, sourceID)
	}
	return moveProjectNamespaceBinding(ctx, a, sourceID, targetID, target)
}

func detachProjectNamespaceBinding(ctx context.Context, a *crud.ActionContext, sourceID uint64) (map[string]any, error) {
	cluster := crud.TextField(a.Current, "cluster")
	namespace := crud.TextField(a.Current, "namespace")
	projectCode := crud.TextField(a.Current, "projectCode")
	if err := detachProjectNamespace(ctx, cluster, namespace, projectCode); err != nil {
		return nil, err
	}
	if err := deleteProjectRoleBindingsForNamespace(ctx, authDB, sourceID, cluster, namespace); err != nil {
		return nil, handleProjectNamespaceMutationFailure(ctx, a.DB, cluster, namespace, sourceID, err)
	}
	if err := deleteProjectQuotasForNamespace(ctx, cluster, namespace, sourceID); err != nil {
		return nil, handleProjectNamespaceMutationFailure(ctx, a.DB, cluster, namespace, sourceID, err)
	}
	if err := deleteProjectNamespaceBindingTx(ctx, a.DB, a.ID, sourceID, namespace); err != nil {
		return nil, handleProjectNamespaceMutationFailure(ctx, a.DB, cluster, namespace, sourceID, err)
	}
	_ = refreshProjectQuotaUsed(ctx, a.DB, sourceID)
	return map[string]any{
		"name":      namespace,
		"namespace": namespace,
		"projectId": 0,
		"detached":  true,
	}, nil
}

func moveProjectNamespaceBinding(ctx context.Context, a *crud.ActionContext, sourceID, targetID uint64, target map[string]any) (map[string]any, error) {
	cluster := crud.TextField(a.Current, "cluster")
	namespace := crud.TextField(a.Current, "namespace")
	targetCode := crud.TextField(target, "code")
	if targetCode == "" {
		return nil, fmt.Errorf("目标 Project 缺少编码")
	}
	if err := assignExistingProjectNamespace(ctx, cluster, namespace, target, true); err != nil {
		return nil, err
	}
	if err := deleteProjectRoleBindingsForNamespace(ctx, authDB, sourceID, cluster, namespace); err != nil {
		return nil, handleProjectNamespaceMutationFailure(ctx, a.DB, cluster, namespace, sourceID, err)
	}
	if err := deleteProjectQuotasForNamespace(ctx, cluster, namespace, sourceID); err != nil {
		return nil, handleProjectNamespaceMutationFailure(ctx, a.DB, cluster, namespace, sourceID, err)
	}
	saved, err := updateMovedProjectNamespaceBindingTx(ctx, a.DB, a.Current, a.ID, sourceID, targetID, targetCode, namespace)
	if err != nil {
		return nil, handleProjectNamespaceMutationFailure(ctx, a.DB, cluster, namespace, sourceID, err)
	}
	if err := syncProjectRoleBindingsForNamespace(ctx, authDB, targetID, namespace); err != nil {
		return nil, err
	}
	if err := reconcileProjectQuotasForNamespace(ctx, a.DB, targetID, cluster, namespace); err != nil {
		return nil, err
	}
	_ = refreshProjectQuotaUsed(ctx, a.DB, sourceID)
	_ = refreshProjectQuotaUsed(ctx, a.DB, targetID)
	saved["message"] = fmt.Sprintf("命名空间 %s 已移动到 Project %s", namespace, targetCode)
	return saved, nil
}

func updateMovedProjectNamespaceBindingTx(ctx context.Context, conn *sql.DB, current map[string]any, id, sourceID, targetID uint64, targetCode, namespace string) (map[string]any, error) {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM `security_project_quotas` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.scope')) = 'namespace' AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.namespace')) = ?",
		fmt.Sprint(sourceID), namespace,
	); err != nil {
		return nil, err
	}
	updated := mergeMap(current, map[string]any{
		"projectId":   targetID,
		"projectCode": targetCode,
		"updatedAt":   crud.Now(),
	})
	delete(updated, "_id")
	raw, err := json.Marshal(updated)
	if err != nil {
		return nil, err
	}
	result, err := tx.ExecContext(ctx,
		"UPDATE `security_project_namespaces` SET data = ? WHERE id = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ?",
		raw, id, fmt.Sprint(sourceID),
	)
	if err != nil {
		return nil, err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return nil, errProjectNamespaceBindingChanged
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	updated["_id"] = id
	return updated, nil
}

func deleteProjectNamespaceBindingTx(ctx context.Context, conn *sql.DB, id, sourceID uint64, namespace string) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM `security_project_quotas` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.scope')) = 'namespace' AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.namespace')) = ?",
		fmt.Sprint(sourceID), namespace,
	); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx,
		"DELETE FROM `security_project_namespaces` WHERE id = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ?",
		id, fmt.Sprint(sourceID),
	)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return errProjectNamespaceBindingChanged
	}
	return tx.Commit()
}

var errProjectNamespaceBindingChanged = errors.New("namespace project binding changed concurrently")

func handleProjectNamespaceMutationFailure(ctx context.Context, conn *sql.DB, cluster, namespace string, sourceID uint64, cause error) error {
	if !errors.Is(cause, errProjectNamespaceBindingChanged) {
		return compensateProjectNamespaceMove(ctx, conn, cluster, namespace, sourceID, cause)
	}
	if err := repairCurrentProjectNamespaceBinding(ctx, conn, cluster, namespace); err != nil {
		return fmt.Errorf("命名空间绑定发生并发变化，但恢复最新状态失败: %w", err)
	}
	return fmt.Errorf("命名空间绑定已被并发修改，已恢复最新归属，请刷新后重试: %w", cause)
}

func repairCurrentProjectNamespaceBinding(ctx context.Context, conn *sql.DB, cluster, namespace string) error {
	row, err := namespaceBindingByCluster(ctx, conn, cluster, namespace)
	if err == sql.ErrNoRows {
		return detachProjectNamespace(ctx, cluster, namespace, "")
	}
	if err != nil {
		return err
	}
	projectID := uint64ValueAny(row["projectId"])
	project, err := rbac.ProjectByID(ctx, conn, projectID)
	if err != nil {
		return err
	}
	if err := assignExistingProjectNamespace(ctx, cluster, namespace, project, true); err != nil {
		return err
	}
	if err := syncProjectRoleBindingsForNamespace(ctx, conn, projectID, namespace); err != nil {
		return err
	}
	return reconcileProjectQuotasForNamespace(ctx, conn, projectID, cluster, namespace)
}

func compensateProjectNamespaceMove(ctx context.Context, conn *sql.DB, cluster, namespace string, sourceID uint64, cause error) error {
	sourceProject, err := rbac.ProjectByID(ctx, conn, sourceID)
	if err != nil {
		return fmt.Errorf("%w；回滚源 Project 失败: %v", cause, err)
	}
	if err := assignExistingProjectNamespace(ctx, cluster, namespace, sourceProject, true); err != nil {
		return fmt.Errorf("%w；回滚源 Project 标签失败: %v", cause, err)
	}
	if err := syncProjectRoleBindingsForNamespace(ctx, conn, sourceID, namespace); err != nil {
		return fmt.Errorf("%w；回滚源 Project RBAC 失败: %v", cause, err)
	}
	if err := reconcileProjectQuotasForNamespace(ctx, conn, sourceID, cluster, namespace); err != nil {
		return fmt.Errorf("%w；回滚源 Project 配额失败: %v", cause, err)
	}
	return cause
}

func namespaceBindingByCluster(ctx context.Context, conn *sql.DB, cluster, namespace string) (map[string]any, error) {
	rows, err := queryDataRows(ctx, conn, "security_project_namespaces", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? AND name = ? LIMIT 1", cluster, namespace)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, sql.ErrNoRows
	}
	return rows[0], nil
}

func projectNamespaceRecords(ctx context.Context, conn *sql.DB, projectID uint64) ([]map[string]any, error) {
	rows, err := queryDataRows(ctx, conn, "security_project_namespaces", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ?", fmt.Sprint(projectID))
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func requireNamespaceBelongsToProject(ctx context.Context, conn *sql.DB, projectID uint64, cluster, namespace string) error {
	row, err := namespaceBindingByCluster(ctx, conn, cluster, namespace)
	if err != nil {
		return fmt.Errorf("命名空间 %s 尚未绑定到 Project", namespace)
	}
	if uint64ValueAny(row["projectId"]) != projectID {
		return fmt.Errorf("命名空间 %s 不属于目标 Project", namespace)
	}
	return nil
}

func quotaName(projectID uint64, scope, namespace string) string {
	if scope == "project" {
		return fmt.Sprintf("quota-p%d-project", projectID)
	}
	return fmt.Sprintf("quota-p%d-ns-%s", projectID, namespace)
}

func kubeQuotaName(projectID uint64) string {
	return fmt.Sprintf("kcloude-project-%d", projectID)
}

func containerLimitRangeName(projectID uint64) string {
	return fmt.Sprintf("kcloude-container-default-%d", projectID)
}

func ensureProjectNamespace(ctx context.Context, cluster, namespace string, project map[string]any) error {
	return ensureProjectNamespaceAssignment(ctx, cluster, namespace, project, false)
}

func ensureProjectNamespaceAssignment(ctx context.Context, cluster, namespace string, project map[string]any, replace bool) error {
	return setProjectNamespaceAssignment(ctx, cluster, namespace, project, true, replace)
}

func assignExistingProjectNamespace(ctx context.Context, cluster, namespace string, project map[string]any, replace bool) error {
	return setProjectNamespaceAssignment(ctx, cluster, namespace, project, false, replace)
}

func setProjectNamespaceAssignment(ctx context.Context, cluster, namespace string, project map[string]any, allowCreate, replace bool) error {
	clients, err := kubeutil.ClientsForCluster(ctx, cluster)
	if err != nil {
		return fmt.Errorf("连接集群 %s 失败: %w", cluster, err)
	}
	code := crud.TextField(project, "code")
	projectID := fmt.Sprint(project["_id"])
	if projectID == "" || projectID == "<nil>" {
		if v, ok := project["id"]; ok {
			projectID = fmt.Sprint(v)
		}
	}
	desiredAnnotation := cluster + ":" + code
	var businessErr error
	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		ns, getErr := clients.Kube.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{})
		if apierrors.IsNotFound(getErr) {
			if !allowCreate {
				return getErr
			}
			ns = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
				Name: namespace,
				Labels: map[string]string{
					projectIDLabel: code,
				},
				Annotations: map[string]string{
					projectIDAnnotation: desiredAnnotation,
				},
			}}
			_, createErr := clients.Kube.CoreV1().Namespaces().Create(ctx, ns, metav1.CreateOptions{})
			if apierrors.IsAlreadyExists(createErr) {
				return apierrors.NewConflict(schema.GroupResource{Resource: "namespaces"}, namespace, createErr)
			}
			return createErr
		}
		if getErr != nil {
			return getErr
		}
		if ns.Labels == nil {
			ns.Labels = map[string]string{}
		}
		if ns.Annotations == nil {
			ns.Annotations = map[string]string{}
		}
		existing := strings.TrimSpace(ns.Labels[projectIDLabel])
		existingAnnotation := strings.TrimSpace(ns.Annotations[projectIDAnnotation])
		if !replace && existing != "" && existing != code {
			businessErr = fmt.Errorf("命名空间 %s 已归属 Project %s", namespace, existing)
			return businessErr
		}
		if !replace && existingAnnotation != "" && existingAnnotation != desiredAnnotation {
			businessErr = fmt.Errorf("命名空间 %s 已归属 Project %s", namespace, existingAnnotation)
			return businessErr
		}
		if existing == code && existingAnnotation == desiredAnnotation {
			return nil
		}
		ns.Labels[projectIDLabel] = code
		ns.Annotations[projectIDAnnotation] = desiredAnnotation
		_, updateErr := clients.Kube.CoreV1().Namespaces().Update(ctx, ns, metav1.UpdateOptions{})
		return updateErr
	})
	if businessErr != nil {
		return businessErr
	}
	if err != nil {
		return fmt.Errorf("同步命名空间 %s Project 归属失败: %w", namespace, err)
	}
	applyClusterPSADefaultBestEffort(ctx, cluster, namespace)
	return nil
}

func detachProjectNamespace(ctx context.Context, cluster, namespace, projectCode string) error {
	clients, err := kubeutil.ClientsForCluster(ctx, cluster)
	if err != nil {
		return fmt.Errorf("连接集群 %s 失败: %w", cluster, err)
	}
	var businessErr error
	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		ns, getErr := clients.Kube.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{})
		if apierrors.IsNotFound(getErr) {
			return nil
		}
		if getErr != nil {
			return getErr
		}
		if projectCode != "" && ns.Labels != nil && ns.Labels[projectIDLabel] != "" && ns.Labels[projectIDLabel] != projectCode {
			businessErr = fmt.Errorf("命名空间 %s 当前归属 Project %s，拒绝解除其他项目绑定", namespace, ns.Labels[projectIDLabel])
			return businessErr
		}
		delete(ns.Labels, projectIDLabel)
		delete(ns.Annotations, projectIDAnnotation)
		_, updateErr := clients.Kube.CoreV1().Namespaces().Update(ctx, ns, metav1.UpdateOptions{})
		return updateErr
	})
	if businessErr != nil {
		return businessErr
	}
	if err != nil {
		return fmt.Errorf("解除命名空间 %s Project 标签失败: %w", namespace, err)
	}
	if err := removeProjectNetworkPolicies(ctx, cluster, namespace); err != nil {
		logger.Printf("[auth] 清理命名空间 %s 默认 NetworkPolicy 失败: %v", namespace, err)
	}
	return nil
}

func validateProjectQuotaWrite(ctx context.Context, conn *sql.DB, quota map[string]any, excludeID uint64) error {
	cluster := crud.TextField(quota, "cluster")
	projectID := uint64ValueAny(quota["projectId"])
	hard, err := normalizeQuotaHard(quota["hard"])
	if err != nil {
		return err
	}
	if len(hard) == 0 {
		return fmt.Errorf("hard 不能为空")
	}
	if strings.EqualFold(crud.TextField(quota, "scope"), "namespace") {
		return validateNamespaceQuotaFitsProject(ctx, conn, projectID, hard, excludeID)
	}
	project, err := rbac.ProjectByID(ctx, conn, projectID)
	if err != nil {
		return fmt.Errorf("Project 不存在")
	}
	if crud.TextField(project, "cluster") != cluster {
		return fmt.Errorf("Project 所属集群与配额集群不一致")
	}
	return validateProjectTotalQuotaCoversNamespaces(ctx, conn, projectID, hard)
}

func applyProjectQuota(ctx context.Context, conn *sql.DB, quota map[string]any, excludeID uint64) error {
	cluster := crud.TextField(quota, "cluster")
	projectID := uint64ValueAny(quota["projectId"])
	hard, err := normalizeQuotaHard(quota["hard"])
	if err != nil {
		return err
	}
	if len(hard) == 0 {
		return fmt.Errorf("hard 不能为空")
	}
	if !strings.EqualFold(crud.TextField(quota, "scope"), "namespace") {
		return upsertProjectTotalQuota(ctx, conn, projectID, cluster, quota, hard)
	}
	if err := validateNamespaceQuotaFitsProject(ctx, conn, projectID, hard, excludeID); err != nil {
		return err
	}
	namespace := crud.TextField(quota, "namespace")
	if err := upsertKubernetesQuota(ctx, cluster, namespace, kubeQuotaName(projectID), "namespace", projectID, hard); err != nil {
		return fmt.Errorf("创建或更新 ResourceQuota 失败: %w", err)
	}
	return nil
}

// reconcileProjectQuotasForNamespace applies the explicit namespace quota, or
// the project default quota when no explicit quota exists.
func reconcileProjectQuotasForNamespace(ctx context.Context, conn *sql.DB, projectID uint64, cluster, namespace string) error {
	rows, err := queryDataRows(ctx, conn, "security_project_quotas", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ?", fmt.Sprint(projectID))
	if err != nil {
		return err
	}
	var explicit, defaultQuota corev1.ResourceList
	var containerRaw map[string]any
	for _, quota := range rows {
		switch strings.ToLower(crud.TextField(quota, "scope")) {
		case "namespace":
			if crud.TextField(quota, "namespace") != namespace {
				continue
			}
			explicit, err = normalizeQuotaHard(quota["hard"])
			if err != nil {
				return err
			}
		case "project":
			if raw, ok := quota["namespaceDefaultHard"].(map[string]any); ok && len(raw) > 0 {
				defaultQuota, err = normalizeQuotaHard(raw)
				if err != nil {
					return fmt.Errorf("Project 默认命名空间配额无效: %w", err)
				}
			}
			if raw, ok := quota["containerDefault"].(map[string]any); ok && len(raw) > 0 {
				containerRaw = raw
			}
		}
	}
	effective := explicit
	if len(effective) == 0 {
		effective = defaultQuota
	}
	if len(effective) > 0 {
		if err := upsertKubernetesQuota(ctx, cluster, namespace, kubeQuotaName(projectID), "namespace", projectID, effective); err != nil {
			return err
		}
	} else if err := deleteNamespaceQuotaByName(ctx, cluster, namespace, kubeQuotaName(projectID)); err != nil {
		return err
	}
	if err := applyContainerLimitRange(ctx, cluster, namespace, projectID, containerRaw); err != nil {
		return err
	}
	return refreshProjectQuotaUsed(ctx, conn, projectID)
}

func reconcileProjectQuotaDefaultsForProject(ctx context.Context, conn *sql.DB, projectID uint64, cluster string) error {
	project, err := rbac.ProjectByID(ctx, conn, projectID)
	if err != nil {
		return err
	}
	defaultQuota, _ := project["namespaceDefaultResourceQuota"].(map[string]any)
	defaultHardRaw, _ := defaultQuota["limit"].(map[string]any)
	containerRaw, _ := project["containerDefaultResourceLimit"].(map[string]any)
	namespaces, err := projectNamespaceRecords(ctx, conn, projectID)
	if err != nil {
		return err
	}
	for _, row := range namespaces {
		namespace := crud.TextField(row, "namespace")
		if namespace == "" {
			continue
		}
		hasExplicit, err := namespaceHasExplicitQuota(ctx, conn, projectID, namespace)
		if err != nil {
			return err
		}
		if !hasExplicit {
			if len(defaultHardRaw) > 0 {
				hard, err := normalizeQuotaHard(defaultHardRaw)
				if err != nil {
					return err
				}
				if err := upsertKubernetesQuota(ctx, cluster, namespace, kubeQuotaName(projectID), "namespace", projectID, hard); err != nil {
					return err
				}
			} else if err := deleteNamespaceQuotaByName(ctx, cluster, namespace, kubeQuotaName(projectID)); err != nil {
				return err
			}
		}
		if err := applyContainerLimitRange(ctx, cluster, namespace, projectID, containerRaw); err != nil {
			return err
		}
	}
	return refreshProjectQuotaUsed(ctx, conn, projectID)
}

func namespaceHasExplicitQuota(ctx context.Context, conn *sql.DB, projectID uint64, namespace string) (bool, error) {
	rows, err := queryDataRows(ctx, conn, "security_project_quotas",
		"JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.scope')) = 'namespace' AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.namespace')) = ? LIMIT 1",
		fmt.Sprint(projectID), namespace,
	)
	if err != nil {
		return false, err
	}
	return len(rows) > 0, nil
}

func removeProjectQuotaDefaultsForProject(ctx context.Context, conn *sql.DB, projectID uint64, cluster string) error {
	namespaces, err := projectNamespaceRecords(ctx, conn, projectID)
	if err != nil {
		return err
	}
	for _, row := range namespaces {
		namespace := crud.TextField(row, "namespace")
		if namespace == "" {
			continue
		}
		hasExplicit, err := namespaceHasExplicitQuota(ctx, conn, projectID, namespace)
		if err != nil {
			return err
		}
		if !hasExplicit {
			if err := deleteNamespaceQuotaByName(ctx, cluster, namespace, kubeQuotaName(projectID)); err != nil {
				return err
			}
			if err := deleteNamespaceQuotaByName(ctx, cluster, namespace, projectTotalQuotaName(projectID)); err != nil {
				return err
			}
		}
		if err := deleteContainerLimitRange(ctx, cluster, namespace, projectID); err != nil {
			return err
		}
	}
	return nil
}

// deleteProjectQuotasForNamespace removes every K8s quota owned by the Project
// in one namespace before the namespace is detached.
func deleteProjectQuotasForNamespace(ctx context.Context, cluster, namespace string, projectID uint64) error {
	if projectID == 0 {
		return nil
	}
	clients, err := kubeutil.ClientsForCluster(ctx, cluster)
	if err != nil {
		return fmt.Errorf("连接集群 %s 失败: %w", cluster, err)
	}
	for _, name := range []string{kubeQuotaName(projectID), projectTotalQuotaName(projectID)} {
		if err := clients.Kube.CoreV1().ResourceQuotas(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("删除命名空间配额 %s 失败: %w", name, err)
		}
	}
	return deleteContainerLimitRange(ctx, cluster, namespace, projectID)
}

// validateNamespaceQuotaFitsProject mirrors Rancher's ProjectResourceQuota
// validation: the sum of all namespace quotas cannot exceed the Project total.
func validateNamespaceQuotaFitsProject(ctx context.Context, conn *sql.DB, projectID uint64, requested corev1.ResourceList, excludeID uint64) error {
	project, err := rbac.ProjectByID(ctx, conn, projectID)
	if err != nil {
		return fmt.Errorf("Project 不存在")
	}
	totalCfg, _ := project["resourceQuota"].(map[string]any)
	if totalCfg == nil {
		return nil
	}
	total, err := normalizeQuotaHard(totalCfg["limit"])
	if err != nil {
		return fmt.Errorf("Project 总配额无效: %w", err)
	}
	rows, err := queryDataRows(ctx, conn, "security_project_quotas", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.scope')) = 'namespace'", fmt.Sprint(projectID))
	if err != nil {
		return err
	}
	sum := corev1.ResourceList{}
	for _, row := range rows {
		if excludeID != 0 && uint64ValueAny(row["_id"]) == excludeID {
			continue
		}
		hard, err := normalizeQuotaHard(row["hard"])
		if err != nil {
			continue
		}
		for key, quantity := range hard {
			existing, ok := sum[key]
			if !ok {
				existing = quantity.DeepCopy()
			} else {
				existing.Add(quantity)
			}
			sum[key] = existing
		}
	}
	for key, requestedQty := range requested {
		existing, ok := sum[key]
		if !ok {
			existing = requestedQty.DeepCopy()
		} else {
			existing.Add(requestedQty)
		}
		sum[key] = existing
	}
	exceeded := []string{}
	for key, used := range sum {
		limit, ok := total[key]
		if !ok {
			exceeded = append(exceeded, string(key)+": 资源未包含在 Project 总配额中")
			continue
		}
		if used.Cmp(limit) > 0 {
			exceeded = append(exceeded, string(key)+": "+used.String()+" > "+limit.String())
		}
	}
	if len(exceeded) > 0 {
		return fmt.Errorf("Project 总配额不足：%s", strings.Join(exceeded, "; "))
	}
	return nil
}

func validateProjectTotalQuotaCoversNamespaces(ctx context.Context, conn *sql.DB, projectID uint64, hard corev1.ResourceList) error {
	rows, err := queryDataRows(ctx, conn, "security_project_quotas", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.scope')) = 'namespace'", fmt.Sprint(projectID))
	if err != nil {
		return err
	}
	allocated := corev1.ResourceList{}
	for _, row := range rows {
		nsHard, err := normalizeQuotaHard(row["hard"])
		if err != nil {
			continue
		}
		for key, quantity := range nsHard {
			existing, ok := allocated[key]
			if !ok {
				existing = quantity.DeepCopy()
			} else {
				existing.Add(quantity)
			}
			allocated[key] = existing
		}
	}
	for key, used := range allocated {
		limit, ok := hard[key]
		if !ok {
			return fmt.Errorf("Project 总配额缺少资源 %s，但命名空间配额已使用该资源", key)
		}
		if used.Cmp(limit) > 0 {
			return fmt.Errorf("Project 总配额不足：%s %s > %s", key, used.String(), limit.String())
		}
	}
	return nil
}

func applyProjectTotalQuotaMetadata(project, quota map[string]any, hard corev1.ResourceList) (bool, error) {
	if quota == nil {
		changed := false
		for _, key := range []string{"resourceQuota", "namespaceDefaultResourceQuota", "containerDefaultResourceLimit"} {
			if _, ok := project[key]; ok {
				delete(project, key)
				changed = true
			}
		}
		return changed, nil
	}
	desired := map[string]any{
		"resourceQuota": map[string]any{
			"limit": quotaResourceListMap(hard),
			"scope": "project",
		},
	}
	if rawDefault, ok := quota["namespaceDefaultHard"].(map[string]any); ok && len(rawDefault) > 0 {
		defaultHard, err := normalizeQuotaHard(rawDefault)
		if err != nil {
			return false, fmt.Errorf("namespaceDefaultHard 格式无效: %w", err)
		}
		desired["namespaceDefaultResourceQuota"] = map[string]any{
			"limit": quotaResourceListMap(defaultHard),
		}
	}
	if rawContainer, ok := quota["containerDefault"].(map[string]any); ok && len(rawContainer) > 0 {
		desired["containerDefaultResourceLimit"] = rawContainer
	}
	changed := false
	for _, key := range []string{"resourceQuota", "namespaceDefaultResourceQuota", "containerDefaultResourceLimit"} {
		next, exists := desired[key]
		if !exists {
			if _, had := project[key]; had {
				delete(project, key)
				changed = true
			}
			continue
		}
		if !equality.Semantic.DeepEqual(project[key], next) {
			project[key] = next
			changed = true
		}
	}
	return changed, nil
}

func writeProjectTotalQuotaMetadata(ctx context.Context, conn *sql.DB, projectID uint64, cluster string, quota map[string]any, hard corev1.ResourceList) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw []byte
	if err := tx.QueryRowContext(ctx, "SELECT data FROM `security_projects` WHERE id = ? FOR UPDATE", projectID).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("Project 不存在")
		}
		return err
	}
	project := map[string]any{}
	if err := json.Unmarshal(raw, &project); err != nil {
		return err
	}
	if crud.TextField(project, "cluster") != cluster {
		return fmt.Errorf("Project 所属集群与配额集群不一致")
	}
	changed, err := applyProjectTotalQuotaMetadata(project, quota, hard)
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}
	project["updatedAt"] = crud.Now()
	updated, err := json.Marshal(project)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE `security_projects` SET data = ? WHERE id = ?", updated, projectID); err != nil {
		return err
	}
	return tx.Commit()
}

func reconcileProjectQuotaMetadata(ctx context.Context, conn *sql.DB, projectID uint64, cluster string) error {
	rows, err := queryDataRows(ctx, conn, "security_project_quotas",
		"JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.scope')) = 'project' LIMIT 1",
		fmt.Sprint(projectID),
	)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		if err := writeProjectTotalQuotaMetadata(ctx, conn, projectID, cluster, nil, nil); err != nil {
			return err
		}
		return reconcileProjectQuotaDefaultsForProject(ctx, conn, projectID, cluster)
	}
	quota := rows[0]
	hard, err := normalizeQuotaHard(quota["hard"])
	if err != nil {
		return err
	}
	if err := writeProjectTotalQuotaMetadata(ctx, conn, projectID, cluster, quota, hard); err != nil {
		return err
	}
	return reconcileProjectQuotaDefaultsForProject(ctx, conn, projectID, cluster)
}

// upsertProjectTotalQuota keeps the Rancher ProjectResourceQuota total on the
// Project row and writes usedLimit from each namespace's requested quota.
func upsertProjectTotalQuota(ctx context.Context, conn *sql.DB, projectID uint64, cluster string, quota map[string]any, hard corev1.ResourceList) error {
	if err := validateProjectTotalQuotaCoversNamespaces(ctx, conn, projectID, hard); err != nil {
		return err
	}
	if err := writeProjectTotalQuotaMetadata(ctx, conn, projectID, cluster, quota, hard); err != nil {
		return err
	}
	if err := reconcileProjectQuotaDefaultsForProject(ctx, conn, projectID, cluster); err != nil {
		return err
	}
	return refreshProjectQuotaUsed(ctx, conn, projectID)
}

// deleteProjectTotalQuotaRecord removes the Project total quota metadata and
// reconciles member namespaces if a legacy total quota was ever applied.
func deleteProjectTotalQuotaRecord(ctx context.Context, conn *sql.DB, projectID uint64, cluster string) error {
	if err := writeProjectTotalQuotaMetadata(ctx, conn, projectID, cluster, nil, nil); err != nil {
		return err
	}
	return removeProjectQuotaDefaultsForProject(ctx, conn, projectID, cluster)
}

func deleteNamespaceQuotaByName(ctx context.Context, cluster, namespace, name string) error {
	clients, err := kubeutil.ClientsForCluster(ctx, cluster)
	if err != nil {
		return fmt.Errorf("连接集群 %s 失败: %w", cluster, err)
	}
	err = clients.Kube.CoreV1().ResourceQuotas(namespace).Delete(ctx, name, metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 ResourceQuota %s 失败: %w", name, err)
	}
	return nil
}

func clearNamespaceQuotaAnnotation(ctx context.Context, cluster, namespace, quotaName string) error {
	clients, err := kubeutil.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	quota, err := clients.Kube.CoreV1().ResourceQuotas(namespace).Get(ctx, quotaName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	delete(quota.Annotations, quotaAnnotationKey)
	_, err = clients.Kube.CoreV1().ResourceQuotas(namespace).Update(ctx, quota, metav1.UpdateOptions{})
	return err
}

// refreshProjectQuotaUsed recalculates ProjectResourceQuota.usedLimit by
// summing all namespace quotas belonging to the Project.
func refreshProjectQuotaUsed(ctx context.Context, conn *sql.DB, projectID uint64) error {
	if projectID == 0 {
		return nil
	}
	project, err := rbac.ProjectByID(ctx, conn, projectID)
	if err != nil {
		return err
	}
	totalCfg, _ := project["resourceQuota"].(map[string]any)
	if totalCfg == nil {
		return nil
	}
	nsRows, err := queryDataRows(ctx, conn, "security_project_quotas", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.scope')) = 'namespace'", fmt.Sprint(projectID))
	if err != nil {
		return err
	}
	explicitByNS := map[string]corev1.ResourceList{}
	for _, row := range nsRows {
		ns := crud.TextField(row, "namespace")
		hard, err := normalizeQuotaHard(row["hard"])
		if err != nil || ns == "" {
			continue
		}
		explicitByNS[ns] = hard
	}
	var defaultHard corev1.ResourceList
	if defaultCfg, ok := project["namespaceDefaultResourceQuota"].(map[string]any); ok {
		defaultHard, _ = normalizeQuotaHard(defaultCfg["limit"])
	}
	namespaces, err := projectNamespaceRecords(ctx, conn, projectID)
	if err != nil {
		return err
	}
	used := corev1.ResourceList{}
	for _, row := range namespaces {
		ns := crud.TextField(row, "namespace")
		if ns == "" {
			continue
		}
		hard := explicitByNS[ns]
		if len(hard) == 0 {
			hard = defaultHard
		}
		for key, quantity := range hard {
			existing, ok := used[key]
			if ok {
				existing.Add(quantity)
				used[key] = existing
			} else {
				used[key] = quantity.DeepCopy()
			}
		}
	}
	totalCfg["usedLimit"] = quotaResourceListMap(used)
	project["resourceQuota"] = totalCfg
	project["updatedAt"] = crud.Now()
	raw, err := json.Marshal(project)
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, "UPDATE `security_projects` SET data = ? WHERE id = ?", raw, projectID)
	return err
}

func projectTotalQuotaName(projectID uint64) string {
	return fmt.Sprintf("kcloude-project-total-%d", projectID)
}

func quotaResourceListMap(hard corev1.ResourceList) map[string]any {
	out := map[string]any{}
	for key, quantity := range hard {
		switch string(key) {
		case string(corev1.ResourceRequestsCPU):
			out["cpu"] = quantity.String()
		case string(corev1.ResourceRequestsMemory):
			out["memory"] = quantity.String()
		case string(corev1.ResourceRequestsStorage):
			out["storage"] = quantity.String()
		default:
			out[string(key)] = quantity.String()
		}
	}
	return out
}

func mustJSONBytes(value any) []byte {
	raw, _ := json.Marshal(value)
	return raw
}

func upsertKubernetesQuota(ctx context.Context, cluster, namespace, name, scope string, projectID uint64, hard corev1.ResourceList) error {
	clients, err := kubeutil.ClientsForCluster(ctx, cluster)
	if err != nil {
		return fmt.Errorf("连接集群 %s 失败: %w", cluster, err)
	}
	desired := &corev1.ResourceQuota{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels: map[string]string{
				quotaLabelProject: fmt.Sprint(projectID),
				quotaLabelScope:   scope,
			},
			Annotations: map[string]string{
				quotaAnnotationKey: string(mustJSONBytes(hard)),
			},
		},
		Spec: corev1.ResourceQuotaSpec{Hard: hard},
	}
	existing, err := clients.Kube.CoreV1().ResourceQuotas(namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = clients.Kube.CoreV1().ResourceQuotas(namespace).Create(ctx, desired, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	if equality.Semantic.DeepEqual(existing.Spec.Hard, hard) &&
		existing.Labels[quotaLabelProject] == fmt.Sprint(projectID) &&
		existing.Labels[quotaLabelScope] == scope &&
		existing.Annotations[quotaAnnotationKey] == string(mustJSONBytes(hard)) {
		return nil
	}
	existing.Spec.Hard = hard
	if existing.Labels == nil {
		existing.Labels = map[string]string{}
	}
	existing.Labels[quotaLabelProject] = fmt.Sprint(projectID)
	existing.Labels[quotaLabelScope] = scope
	if existing.Annotations == nil {
		existing.Annotations = map[string]string{}
	}
	existing.Annotations[quotaAnnotationKey] = string(mustJSONBytes(hard))
	_, err = clients.Kube.CoreV1().ResourceQuotas(namespace).Update(ctx, existing, metav1.UpdateOptions{})
	return err
}

func deleteKubernetesQuota(ctx context.Context, quota map[string]any) error {
	cluster := crud.TextField(quota, "cluster")
	namespace := crud.TextField(quota, "namespace")
	projectID := uint64ValueAny(quota["projectId"])
	if cluster == "" || namespace == "" || projectID == 0 {
		return nil
	}
	clients, err := kubeutil.ClientsForCluster(ctx, cluster)
	if err != nil {
		return fmt.Errorf("连接集群 %s 失败: %w", cluster, err)
	}
	err = clients.Kube.CoreV1().ResourceQuotas(namespace).Delete(ctx, kubeQuotaName(projectID), metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 ResourceQuota 失败: %w", err)
	}
	return nil
}

func applyContainerLimitRange(ctx context.Context, cluster, namespace string, projectID uint64, raw map[string]any) error {
	if len(raw) == 0 {
		return deleteContainerLimitRange(ctx, cluster, namespace, projectID)
	}
	requests, limits, err := normalizeContainerLimit(raw)
	if err != nil {
		return err
	}
	if len(requests) == 0 && len(limits) == 0 {
		return deleteContainerLimitRange(ctx, cluster, namespace, projectID)
	}
	clients, err := kubeutil.ClientsForCluster(ctx, cluster)
	if err != nil {
		return fmt.Errorf("连接集群 %s 失败: %w", cluster, err)
	}
	name := containerLimitRangeName(projectID)
	desired := &corev1.LimitRange{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels: map[string]string{
				quotaLabelProject: fmt.Sprint(projectID),
				quotaLabelScope:   "container-default",
			},
			Annotations: map[string]string{
				containerLimitKey: string(mustJSONBytes(raw)),
			},
		},
		Spec: corev1.LimitRangeSpec{
			Limits: []corev1.LimitRangeItem{{
				Type:           corev1.LimitTypeContainer,
				Default:        limits,
				DefaultRequest: requests,
			}},
		},
	}
	existing, err := clients.Kube.CoreV1().LimitRanges(namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = clients.Kube.CoreV1().LimitRanges(namespace).Create(ctx, desired, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	if equality.Semantic.DeepEqual(existing.Spec, desired.Spec) &&
		existing.Labels[quotaLabelProject] == fmt.Sprint(projectID) &&
		existing.Labels[quotaLabelScope] == "container-default" &&
		existing.Annotations[containerLimitKey] == string(mustJSONBytes(raw)) {
		return nil
	}
	existing.Spec = desired.Spec
	if existing.Labels == nil {
		existing.Labels = map[string]string{}
	}
	for key, value := range desired.Labels {
		existing.Labels[key] = value
	}
	if existing.Annotations == nil {
		existing.Annotations = map[string]string{}
	}
	existing.Annotations[containerLimitKey] = string(mustJSONBytes(raw))
	_, err = clients.Kube.CoreV1().LimitRanges(namespace).Update(ctx, existing, metav1.UpdateOptions{})
	return err
}

func deleteContainerLimitRange(ctx context.Context, cluster, namespace string, projectID uint64) error {
	if projectID == 0 {
		return nil
	}
	clients, err := kubeutil.ClientsForCluster(ctx, cluster)
	if err != nil {
		return fmt.Errorf("连接集群 %s 失败: %w", cluster, err)
	}
	err = clients.Kube.CoreV1().LimitRanges(namespace).Delete(ctx, containerLimitRangeName(projectID), metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 LimitRange 失败: %w", err)
	}
	return nil
}

func normalizeContainerLimit(raw any) (requests corev1.ResourceList, limits corev1.ResourceList, err error) {
	values, ok := raw.(map[string]any)
	if !ok {
		return nil, nil, fmt.Errorf("containerDefault 必须是对象，例如 {\"requestsCpu\":\"100m\",\"limitsCpu\":\"500m\"}")
	}
	requests = corev1.ResourceList{}
	limits = corev1.ResourceList{}
	for key, value := range values {
		text := strings.TrimSpace(fmt.Sprint(value))
		if text == "" || text == "<nil>" {
			continue
		}
		normalized := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(key), "_", ""))
		var target corev1.ResourceList
		var resourceName corev1.ResourceName
		switch normalized {
		case "requestscpu", "requests.cpu":
			target, resourceName = requests, corev1.ResourceCPU
		case "requestsmemory", "requests.memory":
			target, resourceName = requests, corev1.ResourceMemory
		case "limitscpu", "limits.cpu":
			target, resourceName = limits, corev1.ResourceCPU
		case "limitsmemory", "limits.memory":
			target, resourceName = limits, corev1.ResourceMemory
		default:
			return nil, nil, fmt.Errorf("containerDefault 不支持字段 %s", key)
		}
		quantity, err := resource.ParseQuantity(text)
		if err != nil {
			return nil, nil, fmt.Errorf("containerDefault %s=%s 格式无效: %w", key, text, err)
		}
		target[resourceName] = quantity
	}
	return requests, limits, nil
}

func normalizeQuotaHard(raw any) (corev1.ResourceList, error) {
	values, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("hard 必须是对象，例如 {\"cpu\":\"4\",\"memory\":\"8Gi\",\"pods\":\"20\"}")
	}
	out := corev1.ResourceList{}
	for key, value := range values {
		text := strings.TrimSpace(fmt.Sprint(value))
		if text == "" || text == "<nil>" {
			continue
		}
		resourceName := strings.TrimSpace(key)
		switch resourceName {
		case "cpu":
			resourceName = string(corev1.ResourceRequestsCPU)
		case "memory":
			resourceName = string(corev1.ResourceRequestsMemory)
		case "storage":
			resourceName = string(corev1.ResourceRequestsStorage)
		}
		q, err := resource.ParseQuantity(text)
		if err != nil {
			return nil, fmt.Errorf("配额 %s=%s 格式无效: %w", key, text, err)
		}
		out[corev1.ResourceName(resourceName)] = q
	}
	return out, nil
}

// ensureProjectOwnerBinding implements Rancher's project creator ownership
// behavior. The owner may be the tenant owner or the authenticated creator.
func ensureProjectOwnerBinding(ctx context.Context, conn *sql.DB, projectID uint64, owners string) error {
	if projectID == 0 || strings.TrimSpace(owners) == "" {
		return nil
	}
	project, err := rbac.ProjectByID(ctx, conn, projectID)
	if err != nil {
		return err
	}
	cluster := crud.TextField(project, "cluster")
	boundOwner := false
	for _, owner := range splitTenantList(owners) {
		owner = strings.TrimSpace(owner)
		if owner == "" {
			continue
		}
		boundOwner = true
		rows, err := queryDataRows(ctx, conn, "security_project_role_template_bindings",
			"JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.roleTemplateName')) = 'project-owner' AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.userName')) = ? LIMIT 1",
			fmt.Sprint(projectID), owner,
		)
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			continue
		}
		binding := map[string]any{
			"name":             crud.GenerateID("prtb-owner-" + owner),
			"projectId":        projectID,
			"clusterName":      cluster,
			"roleTemplateName": "project-owner",
			"userName":         owner,
			"status":           "Active",
			"source":           "project-creator",
			"createdAt":        crud.Now(),
		}
		raw, _ := json.Marshal(binding)
		if _, err := conn.ExecContext(ctx,
			"INSERT INTO `security_project_role_template_bindings` (name, data) VALUES (?, ?) ON DUPLICATE KEY UPDATE data = VALUES(data)",
			crud.TextField(binding, "name"), raw,
		); err != nil {
			return err
		}
		if err := syncProjectRoleTemplateBinding(ctx, conn, binding); err != nil {
			logger.Printf("[auth] 同步 Project 创建者角色绑定失败 %s: %v", owner, err)
		}
	}
	if boundOwner {
		if err := markProjectInitialRoles(ctx, conn, projectID); err != nil {
			return fmt.Errorf("记录 Project 初始角色条件失败: %w", err)
		}
	}
	return nil
}

func materializeTenantProjects(ctx context.Context, conn *sql.DB, tenant map[string]any) error {
	code := strings.TrimSpace(crud.TextField(tenant, "code"))
	if code == "" {
		return fmt.Errorf("租户缺少 code，无法映射为 Project")
	}
	clusters, err := tenantClusterList(ctx, tenant["clusters"])
	if err != nil {
		return err
	}
	if len(clusters) == 0 {
		return fmt.Errorf("租户没有可用集群，无法创建 Project")
	}
	desired := map[string]bool{}
	for _, cluster := range clusters {
		desired[cluster] = true
		data := map[string]any{
			"name":         code,
			"code":         code,
			"cluster":      cluster,
			"displayName":  crud.TextField(tenant, "name"),
			"description":  crud.TextField(tenant, "description"),
			"owner":        crud.TextField(tenant, "owner"),
			"status":       crud.TextField(tenant, "status"),
			"sourceTenant": crud.TextField(tenant, "name"),
			"cpuQuota":     tenant["cpuQuota"],
			"memQuota":     tenant["memQuota"],
			"createdAt":    crud.Now(),
			"updatedAt":    crud.Now(),
		}
		if data["displayName"] == "" {
			data["displayName"] = code
		}
		if data["status"] == "" {
			data["status"] = "Active"
		}
		raw, _ := json.Marshal(data)
		if _, err := conn.ExecContext(ctx,
			"INSERT INTO `security_projects` (name, data) VALUES (?, ?) ON DUPLICATE KEY UPDATE data = VALUES(data)",
			code, raw,
		); err != nil {
			return fmt.Errorf("物化集群 %s 的 Project 失败: %w", cluster, err)
		}
		var projectID uint64
		if err := conn.QueryRowContext(ctx,
			"SELECT id FROM `security_projects` WHERE name = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? LIMIT 1",
			code, cluster,
		).Scan(&projectID); err != nil {
			return fmt.Errorf("查询物化 Project %s/%s 失败: %w", cluster, code, err)
		}
		owner := crud.TextField(tenant, "owner")
		if owner == "" {
			owner = middleware.ActorFromContext(ctx)
		}
		if err := ensureProjectOwnerBinding(ctx, conn, projectID, owner); err != nil {
			return fmt.Errorf("为 Project %s/%s 绑定创建者失败: %w", cluster, code, err)
		}
	}
	// Remove materialized projects for clusters no longer bound to the tenant.
	rows, err := queryDataRows(ctx, conn, "security_projects", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.sourceTenant')) = ? AND name = ?", crud.TextField(tenant, "name"), code)
	if err != nil {
		return err
	}
	for _, project := range rows {
		cluster := crud.TextField(project, "cluster")
		if desired[cluster] {
			continue
		}
		projectID := uint64ValueAny(project["_id"])
		if projectID == 0 {
			// queryDataRows does not decode _id; find by cluster+code.
			var id uint64
			_ = conn.QueryRowContext(ctx,
				"SELECT id FROM `security_projects` WHERE name = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? LIMIT 1",
				code, cluster,
			).Scan(&id)
			projectID = id
		}
		if projectID > 0 {
			_ = deleteProjectMaterialization(ctx, conn, projectID, project)
		}
	}
	return nil
}

func deleteTenantProjectMaterializations(ctx context.Context, conn *sql.DB, tenant map[string]any) error {
	code := crud.TextField(tenant, "code")
	if code == "" {
		return nil
	}
	ids, err := queryProjectIDsByName(ctx, conn, code)
	if err != nil {
		return err
	}
	for _, id := range ids {
		project, err := rbac.ProjectByID(ctx, conn, id)
		if err != nil {
			continue
		}
		if err := deleteProjectMaterialization(ctx, conn, id, project); err != nil {
			return err
		}
	}
	return nil
}

func deleteProjectMaterialization(ctx context.Context, conn *sql.DB, projectID uint64, project map[string]any) error {
	nsRows, err := projectNamespaceRecords(ctx, conn, projectID)
	if err != nil {
		return err
	}
	cluster := crud.TextField(project, "cluster")
	code := crud.TextField(project, "code")
	for _, row := range nsRows {
		ns := crud.TextField(row, "namespace")
		if ns != "" {
			if err := deleteProjectRoleBindingsForNamespace(ctx, conn, projectID, cluster, ns); err != nil {
				logger.Printf("[auth] 删除 Project 时清理命名空间角色绑定失败 %s/%s: %v", cluster, ns, err)
			}
			if err := deleteProjectQuotasForNamespace(ctx, cluster, ns, projectID); err != nil {
				logger.Printf("[auth] 删除 Project 时清理命名空间配额失败 %s/%s: %v", cluster, ns, err)
			}
			if err := detachProjectNamespace(ctx, cluster, ns, code); err != nil {
				logger.Printf("[auth] 删除 Project 时解除命名空间标签失败 %s/%s: %v", cluster, ns, err)
			}
		}
	}
	_, _ = conn.ExecContext(ctx, "DELETE FROM `security_project_namespaces` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ?", fmt.Sprint(projectID))
	_, _ = conn.ExecContext(ctx, "DELETE FROM `security_project_quotas` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ?", fmt.Sprint(projectID))
	_, _ = conn.ExecContext(ctx, "DELETE FROM `security_project_role_template_bindings` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ?", fmt.Sprint(projectID))
	_, _ = conn.ExecContext(ctx, "DELETE FROM `security_projects` WHERE id = ?", projectID)
	return nil
}

func queryProjectIDsByName(ctx context.Context, conn *sql.DB, code string) ([]uint64, error) {
	rows, err := conn.QueryContext(ctx, "SELECT id FROM `security_projects` WHERE name = ?", code)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []uint64
	for rows.Next() {
		var id uint64
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

func tenantClusterList(ctx context.Context, raw any) ([]string, error) {
	switch value := raw.(type) {
	case []string:
		return cleanClusterList(value), nil
	case []any:
		out := make([]string, 0, len(value))
		for _, item := range value {
			out = append(out, fmt.Sprint(item))
		}
		return cleanClusterList(out), nil
	case string:
		trimmed := strings.TrimSpace(value)
		if trimmed == "-" {
			return []string{}, nil
		}
		if trimmed == "" || trimmed == "全部" || trimmed == "*" || strings.EqualFold(trimmed, "all") {
			return fetchClusterNames(ctx)
		}
		return cleanClusterList(splitTenantList(trimmed)), nil
	default:
		return fetchClusterNames(ctx)
	}
}

func removeClusterFromTenantClusters(raw any, cluster string) (any, bool) {
	cluster = strings.TrimSpace(cluster)
	if cluster == "" {
		return raw, false
	}
	var list []string
	switch value := raw.(type) {
	case string:
		trimmed := strings.TrimSpace(value)
		if trimmed == "" || trimmed == "-" || trimmed == "全部" || trimmed == "*" || strings.EqualFold(trimmed, "all") {
			return raw, false
		}
		list = splitTenantList(trimmed)
	case []string:
		list = append([]string(nil), value...)
	case []any:
		list = make([]string, 0, len(value))
		for _, item := range value {
			list = append(list, fmt.Sprint(item))
		}
	default:
		return raw, false
	}
	found := false
	remaining := make([]string, 0, len(list))
	for _, item := range list {
		item = strings.TrimSpace(item)
		if item == cluster {
			found = true
			continue
		}
		if item != "" {
			remaining = append(remaining, item)
		}
	}
	if !found {
		return raw, false
	}
	remaining = cleanClusterList(remaining)
	if len(remaining) == 0 {
		return "-", true
	}
	return strings.Join(remaining, ","), true
}

func splitTenantList(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；'
	})
	return parts
}

func cleanClusterList(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, item := range in {
		item = strings.TrimSpace(item)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	sort.Strings(out)
	return out
}

func fetchClusterNames(ctx context.Context) ([]string, error) {
	target := strings.TrimRight(config.Get("SVC_CLUSTER", "http://127.0.0.1:9001"), "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target+"/api/cluster/clusters?page=1&pageSize=100", nil)
	if err != nil {
		return nil, err
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 4 * time.Second}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("读取集群列表失败: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("读取集群列表失败: HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Code int              `json:"code"`
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("解析集群列表失败: %w", err)
	}
	out := make([]string, 0, len(parsed.Data))
	for _, row := range parsed.Data {
		if name := crud.TextField(row, "name"); name != "" {
			out = append(out, name)
		}
	}
	return cleanClusterList(out), nil
}

func mergeMap(base, patch map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(patch))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range patch {
		if v == nil {
			delete(out, k)
		} else {
			out[k] = v
		}
	}
	return out
}

func normalizeQuotaHardField(body map[string]any) error {
	raw, has := body["hard"]
	if !has || raw == nil {
		return fmt.Errorf("hard 不能为空")
	}
	switch value := raw.(type) {
	case map[string]any:
		return nil
	case string:
		parsed := map[string]any{}
		if err := json.Unmarshal([]byte(strings.TrimSpace(value)), &parsed); err != nil {
			return fmt.Errorf("hard 必须是 JSON 对象: %v", err)
		}
		body["hard"] = parsed
		return nil
	default:
		return fmt.Errorf("hard 必须是对象")
	}
}

func normalizeProjectQuotaOptionalFields(body map[string]any) error {
	scope := strings.ToLower(crud.TextField(body, "scope"))
	for _, key := range []string{"namespaceDefaultHard", "containerDefault"} {
		raw, has := body[key]
		if !has || raw == nil {
			continue
		}
		if text, ok := raw.(string); ok && strings.TrimSpace(text) == "" {
			delete(body, key)
			continue
		}
		if scope != "project" {
			return fmt.Errorf("%s 仅支持 Project 作用域配额", key)
		}
		switch value := raw.(type) {
		case map[string]any:
			continue
		case string:
			parsed := map[string]any{}
			if err := json.Unmarshal([]byte(value), &parsed); err != nil {
				return fmt.Errorf("%s 必须是 JSON 对象: %v", key, err)
			}
			body[key] = parsed
		default:
			return fmt.Errorf("%s 必须是对象", key)
		}
	}
	if raw, ok := body["namespaceDefaultHard"].(map[string]any); ok && len(raw) > 0 {
		if _, err := normalizeQuotaHard(raw); err != nil {
			return fmt.Errorf("namespaceDefaultHard 格式无效: %w", err)
		}
	}
	if raw, ok := body["containerDefault"].(map[string]any); ok && len(raw) > 0 {
		if _, _, err := normalizeContainerLimit(raw); err != nil {
			return err
		}
	}
	return nil
}

func uint64ValueAny(v any) uint64 {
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
	case uint64:
		return n
	case uint:
		return uint64(n)
	case int32:
		if n > 0 {
			return uint64(n)
		}
	case string:
		var out uint64
		_, _ = fmt.Sscan(strings.TrimSpace(n), &out)
		return out
	}
	return 0
}

func queryDataRows(ctx context.Context, conn *sql.DB, table, where string, args ...any) ([]map[string]any, error) {
	query := "SELECT id, data FROM `" + table + "`"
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
		var id uint64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		data := map[string]any{}
		if err := json.Unmarshal(raw, &data); err != nil {
			continue
		}
		data["_id"] = id
		out = append(out, data)
	}
	return out, rows.Err()
}

func startRBACHTTP(h *server.Hertz, conn *sql.DB) {
	h.POST("/internal/rbac/authorize", func(ctx context.Context, c *app.RequestContext) {
		raw, err := c.Body()
		if err != nil {
			response.Fail(c, http.StatusBadRequest, "读取请求体失败")
			return
		}
		var req rbac.AuthorizeRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			response.Fail(c, http.StatusBadRequest, "请求体格式错误")
			return
		}
		if strings.TrimSpace(req.Actor) == "" {
			response.Fail(c, http.StatusBadRequest, "缺少 actor")
			return
		}
		decision, err := cachedRBACAuthorize(ctx, req)
		if err != nil {
			logger.Printf("[auth] RBAC 授权评估失败: %v", err)
			response.Fail(c, http.StatusInternalServerError, "权限评估失败")
			return
		}
		if !decision.Allowed && rbac.IsSystemAccount(req.Actor) {
			detail := fmt.Sprintf("%s %s 被拒绝: %s", req.Method, req.Path, decision.Reason)
			insertSystemAccountAudit(ctx, conn, req.Actor, "rbac-authorize", req.Cluster, detail, "denied")
		}
		response.OK(c, decision)
	})
	h.GET("/internal/rbac/effective", func(ctx context.Context, c *app.RequestContext) {
		username := strings.TrimSpace(string(c.Query("username")))
		if username == "" {
			response.Fail(c, http.StatusBadRequest, "缺少 username")
			return
		}
		rows, err := queryDataRows(ctx, connOrNil(authDB), "security_users", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.username')) = ? LIMIT 1", username)
		if err != nil || len(rows) == 0 {
			response.Fail(c, http.StatusNotFound, "用户不存在")
			return
		}
		identity, err := rbac.EffectiveIdentity(ctx, authDB, username, toStringsAny(rows[0]["roles"]), crud.TextField(rows[0], "clusters"))
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "计算用户权限失败")
			return
		}
		response.OK(c, identity)
	})
	h.GET("/internal/rbac/catalog", func(ctx context.Context, c *app.RequestContext) {
		response.OK(c, map[string]any{
			"globalRoles":   rbac.DefaultGlobalRoles(),
			"roleTemplates": rbac.DefaultRoleTemplates(),
		})
	})
}

func toStringsAny(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s := strings.TrimSpace(fmt.Sprint(item)); s != "" && s != "<nil>" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func connOrNil(conn *sql.DB) *sql.DB {
	return conn
}

// Keep url imported for future internal query helpers and to make intended
// URL escaping explicit in this file's callers.
var _ = url.QueryEscape
