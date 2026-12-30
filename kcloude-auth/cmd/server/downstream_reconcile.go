package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"kcloude/kcloude-common/crud"
	kubeutil "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
)

// startDownstreamReconcile brings previously created platform bindings and
// quotas into their imported Kubernetes clusters after process restarts. This
// makes RBAC/Quota resources repairable instead of depending only on the
// original create request.
func startDownstreamReconcile(conn *sql.DB) {
	go func() {
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			if err := reconcileDownstreamState(ctx, conn); err != nil {
				logger.Printf("[auth] 下游 RBAC/配额同步失败: %v", err)
			}
			cancel()
			time.Sleep(time.Minute)
		}
	}()
}

func reconcileDownstreamState(ctx context.Context, conn *sql.DB) error {
	if err := reconcileBindingCleanupTasks(ctx, conn); err != nil {
		return err
	}
	if err := reconcilePlatformAdminBindings(ctx, conn); err != nil {
		logger.Printf("[auth] 同步平台管理员下游绑定失败: %v", err)
	}
	if err := reconcileGuestBindings(ctx); err != nil {
		logger.Printf("[auth] 同步游客下游绑定失败: %v", err)
	}
	if err := reconcileDefaultProjects(ctx, conn); err != nil {
		return err
	}
	if err := reconcileBuiltinProjectNamespaces(ctx, conn); err != nil {
		return err
	}
	if err := reconcileClusterRoleTemplateBindings(ctx, conn); err != nil {
		return err
	}
	if err := reconcileProjectRoleTemplateBindings(ctx, conn); err != nil {
		return err
	}
	if err := reconcileProjectState(ctx, conn); err != nil {
		return err
	}
	return nil
}

type defaultProjectSpec struct {
	code        string
	displayName string
	description string
}

var defaultProjectSpecs = []defaultProjectSpec{
	{code: "default", displayName: "Default", description: "默认项目"},
	{code: "system", displayName: "System", description: "系统项目"},
}

// Rancher v2.11.0 pkg/settings/setting.go system-namespaces 默认值。
var rancherDefaultSystemNamespaces = []string{
	"kube-system",
	"kube-public",
	"cattle-system",
	"cattle-alerting",
	"cattle-logging",
	"cattle-prometheus",
	"ingress-nginx",
	"cattle-global-data",
	"cattle-istio",
	"kube-node-lease",
	"cert-manager",
	"cattle-global-nt",
	"security-scan",
	"cattle-fleet-system",
	"cattle-fleet-local-system",
	"calico-system",
	"tigera-operator",
	"cattle-impersonation-system",
	"rancher-operator-system",
	"cattle-csp-adapter-system",
	"calico-apiserver",
	"cattle-elemental-system",
}

func systemNamespacesOrDefault(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "<nil>" {
		return append([]string(nil), rancherDefaultSystemNamespaces...)
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；'
	})
	seen := map[string]bool{}
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		name := strings.TrimSpace(part)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	if len(out) == 0 {
		return append([]string(nil), rancherDefaultSystemNamespaces...)
	}
	return out
}

func initialProjectCodeForNamespace(namespace string, systemNamespaces []string) string {
	if namespace == "default" {
		return "default"
	}
	for _, name := range systemNamespaces {
		if namespace == name {
			return "system"
		}
	}
	return ""
}

func configuredSystemNamespaces(ctx context.Context) []string {
	raw, ok := fetchSystemSetting(ctx, "systemNamespaces")
	if !ok {
		raw = ""
	}
	return systemNamespacesOrDefault(raw)
}

// reconcileDefaultProjects ensures each imported cluster has the two
// Rancher-compatible built-in projects. Namespace assignment is managed by
// explicit project namespace bindings; this pass only creates the project
// records and never deletes user-created projects.
func reconcileDefaultProjects(ctx context.Context, conn *sql.DB) error {
	clusters, err := fetchClusterNames(ctx)
	if err != nil {
		return err
	}
	now := crud.Now()
	for _, cluster := range clusters {
		for _, spec := range defaultProjectSpecs {
			rows, err := queryDataRows(ctx, conn, "security_projects",
				"name = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? LIMIT 1",
				spec.code, cluster,
			)
			if err != nil {
				return err
			}
			if len(rows) > 0 {
				continue
			}
			data := map[string]any{
				"name":        spec.code,
				"code":        spec.code,
				"cluster":     cluster,
				"displayName": spec.displayName,
				"description": spec.description,
				"status":      "Active",
				"builtin":     true,
				"kind":        spec.code,
				"createdAt":   now,
				"updatedAt":   now,
			}
			raw, err := json.Marshal(data)
			if err != nil {
				return err
			}
			if _, err := conn.ExecContext(ctx,
				"INSERT INTO `security_projects` (name, data) VALUES (?, ?) ON DUPLICATE KEY UPDATE data = VALUES(data)",
				spec.code, raw,
			); err != nil {
				return fmt.Errorf("创建集群 %s 内置 Project %s 失败: %w", cluster, spec.code, err)
			}
		}
	}
	return nil
}

// reconcileBuiltinProjectNamespaces mirrors Rancher's initial namespace
// assignment: "default" belongs to Default and system-namespaces belong to
// System only when they have no explicit project assignment.
func reconcileBuiltinProjectNamespaces(ctx context.Context, conn *sql.DB) error {
	clusters, err := fetchClusterNames(ctx)
	if err != nil {
		return err
	}
	systemNamespaces := configuredSystemNamespaces(ctx)
	for _, cluster := range clusters {
		projects := map[string]map[string]any{}
		for _, spec := range defaultProjectSpecs {
			rows, err := queryDataRows(ctx, conn, "security_projects",
				"name = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? LIMIT 1",
				spec.code, cluster,
			)
			if err != nil {
				return err
			}
			if len(rows) == 0 {
				continue
			}
			if code := crud.TextField(rows[0], "code"); code == "" {
				rows[0]["code"] = spec.code
			}
			projects[spec.code] = rows[0]
		}
		if len(projects) == 0 {
			continue
		}
		failures := map[string][]string{}
		setAssignmentCondition := func(code, status, reason, message string) {
			project := projects[code]
			if project == nil {
				return
			}
			projectID := uint64ValueAny(project["_id"])
			if _, err := saveProjectConditions(ctx, conn, projectID, projectConditionValue{
				Type:    projectConditionTypeForBuiltin(code),
				Status:  status,
				Reason:  reason,
				Message: message,
			}); err != nil {
				logger.Printf("[auth] 更新集群 %s 内置 Project %s 条件失败: %v", cluster, code, err)
			}
		}
		clients, err := kubeutil.ClientsForCluster(ctx, cluster)
		if err != nil {
			logger.Printf("[auth] 连接集群 %s 以归属内置 Project 命名空间失败: %v", cluster, err)
			for _, spec := range defaultProjectSpecs {
				setAssignmentCondition(spec.code, string(corev1.ConditionFalse), "ClusterUnavailable", err.Error())
			}
			continue
		}
		namespaces, err := clients.Kube.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
		if err != nil {
			logger.Printf("[auth] 读取集群 %s 命名空间以归属内置 Project 失败: %v", cluster, err)
			for _, spec := range defaultProjectSpecs {
				setAssignmentCondition(spec.code, string(corev1.ConditionFalse), "NamespaceListFailed", err.Error())
			}
			continue
		}
		for i := range namespaces.Items {
			namespace := &namespaces.Items[i]
			code := initialProjectCodeForNamespace(namespace.Name, systemNamespaces)
			project := projects[code]
			if code == "" || project == nil {
				continue
			}
			if err := reconcileBuiltinProjectNamespace(ctx, conn, cluster, project, namespace); err != nil {
				logger.Printf("[auth] 归属内置 Project 命名空间 %s/%s 失败: %v", cluster, namespace.Name, err)
				failures[code] = append(failures[code], namespace.Name+": "+err.Error())
			}
		}
		for _, spec := range defaultProjectSpecs {
			if len(failures[spec.code]) > 0 {
				setAssignmentCondition(spec.code, string(corev1.ConditionFalse), "NamespaceAssignmentFailed", strings.Join(failures[spec.code], "; "))
				continue
			}
			setAssignmentCondition(spec.code, string(corev1.ConditionTrue), "NamespacesAssigned", spec.displayName+" Project 初始命名空间已完成归属")
		}
	}
	return nil
}

func reconcileBuiltinProjectNamespace(ctx context.Context, conn *sql.DB, cluster string, project map[string]any, namespace *corev1.Namespace) error {
	projectID := uint64ValueAny(project["_id"])
	code := crud.TextField(project, "code")
	if projectID == 0 || code == "" {
		return fmt.Errorf("内置 Project 缺少 ID 或编码")
	}
	expected := cluster + ":" + code
	annotation := strings.TrimSpace(namespace.Annotations[projectIDAnnotation])
	binding, err := namespaceBindingByCluster(ctx, conn, cluster, namespace.Name)
	if err == nil {
		if uint64ValueAny(binding["projectId"]) != projectID {
			return nil
		}
		if annotation != "" && annotation != expected {
			return nil
		}
		return ensureProjectNamespaceAssignment(ctx, cluster, namespace.Name, project, false)
	}
	if err != sql.ErrNoRows {
		return err
	}
	if annotation != "" && annotation != expected {
		return nil
	}
	if err := ensureProjectNamespaceAssignment(ctx, cluster, namespace.Name, project, false); err != nil {
		return err
	}
	data := map[string]any{
		"name":        namespace.Name,
		"namespace":   namespace.Name,
		"cluster":     cluster,
		"projectId":   projectID,
		"projectCode": code,
		"status":      "Active",
		"source":      "rancher-builtin",
		"createdAt":   crud.Now(),
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx,
		"INSERT INTO `security_project_namespaces` (name, data) VALUES (?, ?)",
		namespace.Name, raw,
	); err != nil {
		return fmt.Errorf("写入内置 Project 命名空间绑定失败: %w", err)
	}
	if err := ensureProjectNetworkPolicy(ctx, cluster, namespace.Name, project); err != nil {
		logger.Printf("[auth] 同步内置 Project %s/%s 默认 NetworkPolicy 失败: %v", cluster, namespace.Name, err)
	}
	return nil
}

func reconcileClusterRoleTemplateBindings(ctx context.Context, conn *sql.DB) error {
	rows, err := queryDataRows(ctx, conn, "security_cluster_role_template_bindings", "")
	if err != nil {
		return err
	}
	for _, binding := range rows {
		syncErr := syncClusterRoleTemplateBinding(ctx, conn, binding)
		_ = markBindingSync(ctx, conn, "security_cluster_role_template_bindings", uint64ValueAny(binding["_id"]), syncErr)
		if syncErr != nil {
			logger.Printf("[auth] 同步集群角色绑定 %s 失败: %v", crud.TextField(binding, "name"), syncErr)
		}
	}
	return nil
}

func reconcileProjectRoleTemplateBindings(ctx context.Context, conn *sql.DB) error {
	rows, err := queryDataRows(ctx, conn, "security_project_role_template_bindings", "")
	if err != nil {
		return err
	}
	for _, binding := range rows {
		syncErr := syncProjectRoleTemplateBinding(ctx, conn, binding)
		_ = markBindingSync(ctx, conn, "security_project_role_template_bindings", uint64ValueAny(binding["_id"]), syncErr)
		if syncErr != nil {
			logger.Printf("[auth] 同步 Project 角色绑定 %s 失败: %v", crud.TextField(binding, "name"), syncErr)
		}
	}
	return nil
}

func reconcileProjectState(ctx context.Context, conn *sql.DB) error {
	projects, err := queryDataRows(ctx, conn, "security_projects", "")
	if err != nil {
		return err
	}
	for _, project := range projects {
		projectID := uint64ValueAny(project["_id"])
		cluster := crud.TextField(project, "cluster")
		if projectID == 0 || cluster == "" {
			continue
		}
		if owner := crud.TextField(project, "owner"); owner != "" {
			if err := ensureProjectOwnerBinding(ctx, conn, projectID, owner); err != nil {
				logger.Printf("[auth] 补建 Project %d 创建者绑定失败: %v", projectID, err)
			}
		}
		if err := reconcileProjectQuotaMetadata(ctx, conn, projectID, cluster); err != nil {
			logger.Printf("[auth] 同步 Project %d 配额元数据失败: %v", projectID, err)
		}
		namespaces, err := projectNamespaceRecords(ctx, conn, projectID)
		if err != nil {
			logger.Printf("[auth] 读取 Project %d 命名空间失败: %v", projectID, err)
			continue
		}
		for _, row := range namespaces {
			namespace := crud.TextField(row, "namespace")
			if namespace == "" {
				continue
			}
			if err := assignExistingProjectNamespace(ctx, cluster, namespace, project, true); err != nil {
				logger.Printf("[auth] 修复 Project %d/%s 命名空间归属失败: %v", projectID, namespace, err)
			}
			if err := syncProjectRoleBindingsForNamespace(ctx, conn, projectID, namespace); err != nil {
				logger.Printf("[auth] 同步 Project %d/%s 角色绑定失败: %v", projectID, namespace, err)
			}
			if err := reconcileProjectQuotasForNamespace(ctx, conn, projectID, cluster, namespace); err != nil {
				logger.Printf("[auth] 同步 Project %d/%s 配额失败: %v", projectID, namespace, err)
			}
			if err := ensureProjectNetworkPolicy(ctx, cluster, namespace, project); err != nil {
				logger.Printf("[auth] 同步 Project %d/%s 默认 NetworkPolicy 失败: %v", projectID, namespace, err)
			}
			if err := cleanupLegacyProjectQuotas(ctx, conn, projectID, cluster, namespace); err != nil {
				logger.Printf("[auth] 清理 Project %d/%s 旧配额失败: %v", projectID, namespace, err)
			}
		}
		if err := refreshProjectQuotaUsed(ctx, conn, projectID); err != nil {
			logger.Printf("[auth] 刷新 Project %d 已用配额失败: %v", projectID, err)
		}
	}
	return nil
}

// cleanupLegacyProjectQuotas removes ResourceQuotas created by the interim
// "divide the Project quota across namespaces" implementation. Rancher treats
// ProjectResourceQuota as a platform allocation limit; only explicit namespace
// quotas remain in Kubernetes.
func cleanupLegacyProjectQuotas(ctx context.Context, conn *sql.DB, projectID uint64, cluster, namespace string) error {
	clients, err := kubeutil.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	selector := labels.SelectorFromSet(labels.Set{
		quotaLabelProject: fmt.Sprint(projectID),
		quotaLabelScope:   "project",
	})
	items, err := clients.Kube.CoreV1().ResourceQuotas(namespace).List(ctx, metav1.ListOptions{LabelSelector: selector.String()})
	if err != nil {
		return err
	}
	for _, item := range items.Items {
		if err := clients.Kube.CoreV1().ResourceQuotas(namespace).Delete(ctx, item.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	}
	return nil
}

func platformAdminUsernames(ctx context.Context, conn *sql.DB) ([]string, error) {
	seen := map[string]bool{}
	rows, err := conn.QueryContext(ctx, "SELECT data FROM `security_global_role_bindings` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.globalRoleName')) = 'admin'")
	if err == nil {
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				continue
			}
			data := map[string]any{}
			if json.Unmarshal(raw, &data) == nil {
				if u := crud.TextField(data, "userName"); u != "" {
					seen[u] = true
				}
			}
		}
		_ = rows.Close()
	}
	users, err := queryDataRows(ctx, conn, "security_users", "")
	if err == nil {
		for _, user := range users {
			if crud.TextField(user, "status") != "Active" {
				continue
			}
			roles := user["roles"]
			items, _ := roles.([]any)
			for _, item := range items {
				if s := strings.ToLower(strings.TrimSpace(fmt.Sprint(item))); s == "admin" || s == "platform-admin" {
					if u := crud.TextField(user, "username"); u != "" {
						seen[u] = true
					}
				}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for u := range seen {
		out = append(out, u)
	}
	return out, nil
}

func reconcileGuestBindings(ctx context.Context) error {
	clusters, err := fetchClusterNames(ctx)
	if err != nil {
		return err
	}
	subject := rbacv1.Subject{Kind: rbacv1.UserKind, APIGroup: rbacv1.GroupName, Name: "guest"}
	for _, cluster := range clusters {
		clients, err := kubeutil.ClientsForCluster(ctx, cluster)
		if err != nil {
			continue
		}
		if err := ensureClusterRole(ctx, clients.Kube, guestClusterRole); err != nil {
			logger.Printf("[auth] 准备集群 %s 游客 ClusterRole 失败: %v", cluster, err)
			continue
		}
		existing, err := clients.Kube.RbacV1().ClusterRoleBindings().Get(ctx, "kcloude-guest", metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			binding := &rbacv1.ClusterRoleBinding{
				ObjectMeta: metav1.ObjectMeta{Name: "kcloude-guest", Labels: map[string]string{downstreamManagedLabel: "true"}},
				RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: guestClusterRole},
				Subjects:   []rbacv1.Subject{subject},
			}
			if _, err := clients.Kube.RbacV1().ClusterRoleBindings().Create(ctx, binding, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
				logger.Printf("[auth] 创建集群 %s 游客绑定失败: %v", cluster, err)
			}
			continue
		}
		if err != nil {
			continue
		}
		if len(existing.Subjects) == 1 && existing.Subjects[0] == subject && existing.RoleRef.Name == guestClusterRole {
			continue
		}
		existing.Subjects = []rbacv1.Subject{subject}
		existing.RoleRef = rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: guestClusterRole}
		if _, err := clients.Kube.RbacV1().ClusterRoleBindings().Update(ctx, existing, metav1.UpdateOptions{}); err != nil {
			logger.Printf("[auth] 更新集群 %s 游客绑定失败: %v", cluster, err)
		}
	}
	return nil
}

func reconcilePlatformAdminBindings(ctx context.Context, conn *sql.DB) error {
	clusters, err := fetchClusterNames(ctx)
	if err != nil {
		return err
	}
	admins, err := platformAdminUsernames(ctx, conn)
	if err != nil {
		return err
	}
	subjects := make([]rbacv1.Subject, 0, len(admins))
	for _, admin := range admins {
		subjects = append(subjects, rbacv1.Subject{Kind: rbacv1.UserKind, APIGroup: rbacv1.GroupName, Name: admin})
	}
	for _, cluster := range clusters {
		clients, err := kubeutil.ClientsForCluster(ctx, cluster)
		if err != nil {
			continue
		}
		existing, err := clients.Kube.RbacV1().ClusterRoleBindings().Get(ctx, "kcloude-platform-admin", metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			binding := &rbacv1.ClusterRoleBinding{
				ObjectMeta: metav1.ObjectMeta{Name: "kcloude-platform-admin", Labels: map[string]string{downstreamManagedLabel: "true"}},
				RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "cluster-admin"},
				Subjects:   subjects,
			}
			if _, err := clients.Kube.RbacV1().ClusterRoleBindings().Create(ctx, binding, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
				logger.Printf("[auth] 创建集群 %s 平台管理员绑定失败: %v", cluster, err)
			}
			continue
		}
		if err != nil {
			continue
		}
		if len(existing.Subjects) == len(subjects) {
			same := true
			for i := range subjects {
				if existing.Subjects[i] != subjects[i] {
					same = false
					break
				}
			}
			if same {
				continue
			}
		}
		existing.Subjects = subjects
		if _, err := clients.Kube.RbacV1().ClusterRoleBindings().Update(ctx, existing, metav1.UpdateOptions{}); err != nil {
			logger.Printf("[auth] 更新集群 %s 平台管理员绑定失败: %v", cluster, err)
		}
	}
	return nil
}
