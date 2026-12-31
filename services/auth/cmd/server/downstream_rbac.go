package main

import (
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"

	"kcloude/kcloude-auth/internal/rbac"
	"kcloude/kcloude-common/crud"
	kubeutil "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
)

const (
	downstreamManagedLabel          = "kcloude.io/managed"
	downstreamBindingLabel          = "kcloude.io/binding-hash"
	downstreamProjectLabel          = "kcloude.io/project-id"
	nodesManageClusterRole          = "kcloude-nodes-manage"
	nodesViewClusterRole            = "kcloude-nodes-view"
	clusterMemberLoggingClusterRole = "kcloude-cluster-member-logging"
	guestClusterRole                = "kcloude-guest"
)

func customClusterRoleRules(roleName string) ([]rbacv1.PolicyRule, bool) {
	switch roleName {
	case nodesManageClusterRole:
		return []rbacv1.PolicyRule{
			{
				APIGroups: []string{""},
				Resources: []string{"nodes"},
				Verbs:     []string{"get", "list", "watch", "update", "patch"},
			},
			{
				APIGroups: []string{""},
				Resources: []string{"pods"},
				Verbs:     []string{"get", "list", "watch"},
			},
			{
				APIGroups: []string{""},
				Resources: []string{"pods/eviction"},
				Verbs:     []string{"create"},
			},
		}, true
	case nodesViewClusterRole:
		return []rbacv1.PolicyRule{
			{
				APIGroups: []string{""},
				Resources: []string{"nodes"},
				Verbs:     []string{"get", "list", "watch"},
			},
		}, true
	case clusterMemberLoggingClusterRole:
		return []rbacv1.PolicyRule{
			{
				APIGroups: []string{"logging.banzaicloud.io"},
				Resources: []string{"loggings", "flows", "outputs", "clusterflows", "clusteroutputs"},
				Verbs:     []string{"get", "list", "watch"},
			},
		}, true
	case guestClusterRole:
		return []rbacv1.PolicyRule{
			{APIGroups: []string{"*"}, Resources: []string{"*"}, Verbs: []string{"get", "list", "watch"}},
			{APIGroups: []string{""}, Resources: []string{"pods", "services", "configmaps", "secrets", "persistentvolumeclaims", "serviceaccounts", "resourcequotas", "namespaces"}, Verbs: []string{"create"}},
			{APIGroups: []string{"apps"}, Resources: []string{"deployments", "statefulsets", "daemonsets", "replicasets"}, Verbs: []string{"create"}},
			{APIGroups: []string{"batch"}, Resources: []string{"jobs", "cronjobs"}, Verbs: []string{"create"}},
			{APIGroups: []string{"networking.k8s.io"}, Resources: []string{"ingresses", "networkpolicies"}, Verbs: []string{"create"}},
			{APIGroups: []string{"autoscaling"}, Resources: []string{"horizontalpodautoscalers"}, Verbs: []string{"create"}},
			{APIGroups: []string{"storage.k8s.io"}, Resources: []string{"storageclasses"}, Verbs: []string{"create"}},
			{APIGroups: []string{"snapshot.storage.k8s.io"}, Resources: []string{"volumesnapshots", "volumesnapshotclasses"}, Verbs: []string{"create"}},
			{APIGroups: []string{"monitoring.coreos.com"}, Resources: []string{"servicemonitors", "podmonitors", "prometheusrules", "alertmanagerconfigs", "alertmanagersilences"}, Verbs: []string{"create"}},
			{APIGroups: []string{"networking.istio.io"}, Resources: []string{"virtualservices", "destinationrules"}, Verbs: []string{"create"}},
			{APIGroups: []string{"logging.banzaicloud.io"}, Resources: []string{"flows", "outputs", "clusterflows", "clusteroutputs"}, Verbs: []string{"create"}},
			{APIGroups: []string{"templates.gatekeeper.sh"}, Resources: []string{"constrainttemplates"}, Verbs: []string{"create"}},
			{APIGroups: []string{"constraints.gatekeeper.sh"}, Resources: []string{"*"}, Verbs: []string{"create"}},
		}, true
	default:
		return nil, false
	}
}

// kubernetesRoleForTemplate maps the Rancher-compatible built-in role templates
// to Kubernetes built-in roles. Custom RoleTemplates are intentionally rejected
// here until their Kubernetes rules can be generated safely.
func kubernetesRoleForTemplate(name string) (string, error) {
	switch name {
	case "cluster-owner", "cluster-admin":
		return "cluster-admin", nil
	case "project-owner":
		return "admin", nil
	case "project-member", "workloads-manage":
		return "edit", nil
	case "read-only", "cluster-member", "monitoring-ui-view":
		return "view", nil
	case "nodes-manage":
		return nodesManageClusterRole, nil
	case "nodes-view":
		return nodesViewClusterRole, nil
	default:
		return "", fmt.Errorf("角色模板 %s 尚未配置下游 Kubernetes RBAC 映射", name)
	}
}

func downstreamBindingName(kind, sourceName string) string {
	sum := sha1.Sum([]byte(kind + ":" + sourceName))
	prefix := "kcloude-prtb-"
	if kind == "cluster" {
		prefix = "kcloude-crtb-"
	}
	return prefix + hex.EncodeToString(sum[:])[:16]
}

func bindingSyncState(err error) (status, message string) {
	if err != nil {
		return "Pending", err.Error()
	}
	return "Active", ""
}

func markBindingSync(ctx context.Context, conn *sql.DB, table string, id uint64, syncErr error) error {
	if id == 0 || conn == nil {
		return nil
	}
	status, message := bindingSyncState(syncErr)
	if syncErr == nil {
		_, err := conn.ExecContext(ctx,
			"UPDATE `"+table+"` SET data = JSON_SET(data, '$.status', ?, '$.lastSyncAt', ?, '$.syncError', NULL) WHERE id = ?",
			status, crud.Now(), id,
		)
		return err
	}
	_, err := conn.ExecContext(ctx,
		"UPDATE `"+table+"` SET data = JSON_SET(data, '$.status', ?, '$.lastSyncAt', ?, '$.syncError', ?) WHERE id = ?",
		status, crud.Now(), message, id,
	)
	return err
}

func syncClusterRoleTemplateBindingDeferred(ctx context.Context, conn *sql.DB, id uint64, body map[string]any) error {
	syncErr := syncClusterRoleTemplateBinding(ctx, conn, body)
	if err := markBindingSync(ctx, conn, "security_cluster_role_template_bindings", id, syncErr); err != nil {
		logger.Printf("[auth] 更新集群角色绑定 %d 同步状态失败: %v", id, err)
	}
	if syncErr != nil {
		logger.Printf("[auth] 集群角色绑定 %s 暂未下发，已保留 Pending 并在集群恢复后重试: %v", crud.TextField(body, "name"), syncErr)
	}
	return nil
}

func syncProjectRoleTemplateBindingDeferred(ctx context.Context, conn *sql.DB, id uint64, body map[string]any) error {
	syncErr := syncProjectRoleTemplateBinding(ctx, conn, body)
	if err := markBindingSync(ctx, conn, "security_project_role_template_bindings", id, syncErr); err != nil {
		logger.Printf("[auth] 更新 Project 角色绑定 %d 同步状态失败: %v", id, err)
	}
	if syncErr != nil {
		logger.Printf("[auth] Project 角色绑定 %s 暂未下发，已保留 Pending 并在集群恢复后重试: %v", crud.TextField(body, "name"), syncErr)
	}
	return nil
}

func downstreamManagedLabels(kind, sourceName string, projectID uint64) map[string]string {
	out := map[string]string{
		downstreamManagedLabel: "true",
		downstreamBindingLabel: downstreamBindingHash(kind, sourceName),
	}
	if projectID > 0 {
		out[downstreamProjectLabel] = fmt.Sprint(projectID)
	}
	return out
}

func downstreamBindingHash(kind, sourceName string) string {
	sum := sha1.Sum([]byte(kind + ":" + sourceName))
	return hex.EncodeToString(sum[:])[:16]
}

func downstreamSubject(user, group string) (rbacv1.Subject, error) {
	if user != "" {
		return rbacv1.Subject{Kind: "User", APIGroup: "rbac.authorization.k8s.io", Name: user}, nil
	}
	if group != "" {
		return rbacv1.Subject{Kind: "Group", APIGroup: "rbac.authorization.k8s.io", Name: group}, nil
	}
	return rbacv1.Subject{}, fmt.Errorf("绑定缺少用户或用户组")
}

func downstreamServiceAccount(binding map[string]any) (rbacv1.Subject, bool, error) {
	raw := strings.TrimSpace(crud.TextField(binding, "serviceAccount"))
	name := strings.TrimSpace(crud.TextField(binding, "serviceAccountName"))
	namespace := strings.TrimSpace(crud.TextField(binding, "serviceAccountNamespace"))
	if raw != "" {
		if i := strings.IndexAny(raw, ":/"); i > 0 {
			if namespace == "" {
				namespace = strings.TrimSpace(raw[:i])
			}
			if name == "" {
				name = strings.TrimSpace(raw[i+1:])
			}
		} else if name == "" {
			name = raw
		}
	}
	if name == "" && raw == "" {
		return rbacv1.Subject{}, false, nil
	}
	if name == "" || namespace == "" {
		return rbacv1.Subject{}, true, fmt.Errorf("serviceAccount 需要 namespace 与 name（格式 namespace/name 或填写 serviceAccountNamespace）")
	}
	return rbacv1.Subject{Kind: "ServiceAccount", Name: name, Namespace: namespace}, true, nil
}

func downstreamSubjectForBinding(binding map[string]any) (rbacv1.Subject, error) {
	if subject, ok, err := downstreamServiceAccount(binding); ok || err != nil {
		return subject, err
	}
	return downstreamSubject(crud.TextField(binding, "userName"), crud.TextField(binding, "groupPrincipalName"))
}

func ensureClusterRole(ctx context.Context, client kubernetes.Interface, roleName string) error {
	rules, ok := customClusterRoleRules(roleName)
	if !ok {
		return fmt.Errorf("ClusterRole %s 不是由 Kcloude 管理", roleName)
	}
	desired := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{
			Name:   roleName,
			Labels: map[string]string{downstreamManagedLabel: "true"},
		},
		Rules: rules,
	}
	existing, err := client.RbacV1().ClusterRoles().Get(ctx, roleName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = client.RbacV1().ClusterRoles().Create(ctx, desired, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	existing.Labels = desired.Labels
	existing.Rules = desired.Rules
	_, err = client.RbacV1().ClusterRoles().Update(ctx, existing, metav1.UpdateOptions{})
	return err
}

func ensureReferencedClusterRole(ctx context.Context, client kubernetes.Interface, roleName string) error {
	if _, ok := customClusterRoleRules(roleName); !ok {
		return nil
	}
	if err := ensureClusterRole(ctx, client, roleName); err != nil {
		return fmt.Errorf("准备下游 ClusterRole %s 失败: %w", roleName, err)
	}
	return nil
}

func aggregatedRoleTemplateClusterRoleName(roleTemplate string) string {
	sum := sha1.Sum([]byte("role-template:" + roleTemplate))
	return "kcloude-rt-" + hex.EncodeToString(sum[:])[:12]
}

func ensureAggregatedRoleTemplateRole(ctx context.Context, conn *sql.DB, cluster, roleTemplateName string) (string, error) {
	roleTemplate, err := rbac.RoleTemplateByName(ctx, conn, roleTemplateName)
	if err != nil {
		return "", fmt.Errorf("角色模板 %s 不存在: %w", roleTemplateName, err)
	}
	if roleTemplate.Context != rbac.ContextCluster && roleTemplate.Context != rbac.ContextProject {
		return "", fmt.Errorf("角色模板 %s context 无效", roleTemplateName)
	}
	clients, err := kubeutil.ClientsForCluster(ctx, cluster)
	if err != nil {
		return "", fmt.Errorf("连接集群 %s 失败: %w", cluster, err)
	}
	roleName := aggregatedRoleTemplateClusterRoleName(roleTemplateName)
	labelKey := "kcloude.io/aggregate-to-" + roleTemplateName
	desired := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{
			Name: roleName,
			Labels: map[string]string{
				downstreamManagedLabel:     "true",
				"kcloude.io/role-template": roleTemplateName,
			},
		},
		AggregationRule: &rbacv1.AggregationRule{
			ClusterRoleSelectors: []metav1.LabelSelector{{MatchLabels: map[string]string{labelKey: "true"}}},
		},
	}
	existing, err := clients.Kube.RbacV1().ClusterRoles().Get(ctx, roleName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = clients.Kube.RbacV1().ClusterRoles().Create(ctx, desired, metav1.CreateOptions{})
		return roleName, err
	}
	if err != nil {
		return "", err
	}
	existing.Labels = desired.Labels
	existing.AggregationRule = desired.AggregationRule
	_, err = clients.Kube.RbacV1().ClusterRoles().Update(ctx, existing, metav1.UpdateOptions{})
	if err != nil {
		return "", err
	}
	return roleName, nil
}

func resolveDownstreamRole(ctx context.Context, conn *sql.DB, cluster, roleTemplateName string) (string, error) {
	role, err := kubernetesRoleForTemplate(roleTemplateName)
	if err == nil {
		return role, nil
	}
	if featureEnabled(ctx, "aggregatedroletemplates") {
		return ensureAggregatedRoleTemplateRole(ctx, conn, cluster, roleTemplateName)
	}
	return "", err
}

func ensureClusterRoleBinding(ctx context.Context, cluster, bindingName, roleName string, subject rbacv1.Subject, sourceName string, projectID uint64) error {
	clients, err := kubeutil.ClientsForCluster(ctx, cluster)
	if err != nil {
		return fmt.Errorf("连接集群 %s 失败: %w", cluster, err)
	}
	if err := ensureReferencedClusterRole(ctx, clients.Kube, roleName); err != nil {
		return err
	}
	desired := &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:   bindingName,
			Labels: downstreamManagedLabels("cluster", sourceName, projectID),
		},
		RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: roleName},
		Subjects: []rbacv1.Subject{subject},
	}
	existing, err := clients.Kube.RbacV1().ClusterRoleBindings().Get(ctx, bindingName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = clients.Kube.RbacV1().ClusterRoleBindings().Create(ctx, desired, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	if existing.RoleRef != desired.RoleRef {
		return fmt.Errorf("下游 ClusterRoleBinding %s 已存在且 RoleRef 冲突", bindingName)
	}
	existing.Labels = desired.Labels
	existing.Subjects = desired.Subjects
	_, err = clients.Kube.RbacV1().ClusterRoleBindings().Update(ctx, existing, metav1.UpdateOptions{})
	return err
}

func ensureRoleBinding(ctx context.Context, cluster, namespace, bindingName, roleName string, subject rbacv1.Subject, sourceName string, projectID uint64) error {
	clients, err := kubeutil.ClientsForCluster(ctx, cluster)
	if err != nil {
		return fmt.Errorf("连接集群 %s 失败: %w", cluster, err)
	}
	if err := ensureReferencedClusterRole(ctx, clients.Kube, roleName); err != nil {
		return err
	}
	desired := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      bindingName,
			Namespace: namespace,
			Labels:    downstreamManagedLabels("project", sourceName, projectID),
		},
		RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: roleName},
		Subjects: []rbacv1.Subject{subject},
	}
	existing, err := clients.Kube.RbacV1().RoleBindings(namespace).Get(ctx, bindingName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = clients.Kube.RbacV1().RoleBindings(namespace).Create(ctx, desired, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	if existing.RoleRef != desired.RoleRef {
		return fmt.Errorf("下游 RoleBinding %s/%s 已存在且 RoleRef 冲突", namespace, bindingName)
	}
	existing.Labels = desired.Labels
	existing.Subjects = desired.Subjects
	_, err = clients.Kube.RbacV1().RoleBindings(namespace).Update(ctx, existing, metav1.UpdateOptions{})
	return err
}

func deleteClusterRoleBinding(ctx context.Context, cluster, bindingName, sourceName string) error {
	clients, err := kubeutil.ClientsForCluster(ctx, cluster)
	if err != nil {
		return fmt.Errorf("连接集群 %s 失败: %w", cluster, err)
	}
	err = clients.Kube.RbacV1().ClusterRoleBindings().Delete(ctx, bindingName, metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 ClusterRoleBinding %s 失败: %w", bindingName, err)
	}
	return nil
}

func deleteRoleBinding(ctx context.Context, cluster, namespace, bindingName, sourceName string) error {
	clients, err := kubeutil.ClientsForCluster(ctx, cluster)
	if err != nil {
		return fmt.Errorf("连接集群 %s 失败: %w", cluster, err)
	}
	err = clients.Kube.RbacV1().RoleBindings(namespace).Delete(ctx, bindingName, metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 RoleBinding %s/%s 失败: %w", namespace, bindingName, err)
	}
	return nil
}

// syncClusterRoleTemplateBinding creates or updates one downstream
// ClusterRoleBinding for a ClusterRoleTemplateBinding.
func syncClusterRoleTemplateBinding(ctx context.Context, conn *sql.DB, binding map[string]any) error {
	cluster := crud.TextField(binding, "clusterName")
	roleTemplate := crud.TextField(binding, "roleTemplateName")
	sourceName := crud.TextField(binding, "name")
	if cluster == "" || roleTemplate == "" || sourceName == "" {
		return fmt.Errorf("集群角色绑定缺少必要字段")
	}
	role, err := resolveDownstreamRole(ctx, conn, cluster, roleTemplate)
	if err != nil {
		return err
	}
	subject, err := downstreamSubjectForBinding(binding)
	if err != nil {
		return err
	}
	if err := ensureClusterRoleBinding(ctx, cluster, downstreamBindingName("cluster", sourceName), role, subject, sourceName, 0); err != nil {
		return err
	}
	if roleTemplate == "cluster-member" {
		loggingSource := sourceName + ":logging"
		return ensureClusterRoleBinding(ctx, cluster, downstreamBindingName("cluster", loggingSource), clusterMemberLoggingClusterRole, subject, loggingSource, 0)
	}
	return nil
}

func deleteClusterRoleTemplateBinding(ctx context.Context, binding map[string]any) error {
	cluster := crud.TextField(binding, "clusterName")
	sourceName := crud.TextField(binding, "name")
	if cluster == "" || sourceName == "" {
		return nil
	}
	if err := deleteClusterRoleBinding(ctx, cluster, downstreamBindingName("cluster", sourceName), sourceName); err != nil {
		return err
	}
	loggingSource := sourceName + ":logging"
	return deleteClusterRoleBinding(ctx, cluster, downstreamBindingName("cluster", loggingSource), loggingSource)
}

// syncProjectRoleTemplateBinding creates the downstream RoleBinding in every
// namespace currently assigned to the Project.
func syncProjectRoleTemplateBinding(ctx context.Context, conn *sql.DB, binding map[string]any) error {
	projectID := uint64ValueAny(binding["projectId"])
	roleTemplate := crud.TextField(binding, "roleTemplateName")
	sourceName := crud.TextField(binding, "name")
	if projectID == 0 || roleTemplate == "" || sourceName == "" {
		return fmt.Errorf("项目角色绑定缺少必要字段")
	}
	subject, err := downstreamSubjectForBinding(binding)
	if err != nil {
		return err
	}
	project, err := rbac.ProjectByID(ctx, conn, projectID)
	if err != nil {
		return fmt.Errorf("Project 不存在")
	}
	cluster := crud.TextField(project, "cluster")
	role, err := resolveDownstreamRole(ctx, conn, cluster, roleTemplate)
	if err != nil {
		return err
	}
	namespaces, err := projectNamespaceRecords(ctx, conn, projectID)
	if err != nil {
		return err
	}
	for _, row := range namespaces {
		namespace := crud.TextField(row, "namespace")
		if namespace == "" {
			continue
		}
		if err := ensureRoleBinding(ctx, cluster, namespace, downstreamBindingName("project", sourceName), role, subject, sourceName, projectID); err != nil {
			return err
		}
	}
	return nil
}

func deleteProjectRoleTemplateBinding(ctx context.Context, conn *sql.DB, binding map[string]any) error {
	projectID := uint64ValueAny(binding["projectId"])
	sourceName := crud.TextField(binding, "name")
	if projectID == 0 || sourceName == "" {
		return nil
	}
	project, err := rbac.ProjectByID(ctx, conn, projectID)
	if err != nil {
		return nil
	}
	cluster := crud.TextField(project, "cluster")
	namespaces, err := projectNamespaceRecords(ctx, conn, projectID)
	if err != nil {
		return err
	}
	for _, row := range namespaces {
		namespace := crud.TextField(row, "namespace")
		if namespace == "" {
			continue
		}
		if err := deleteRoleBinding(ctx, cluster, namespace, downstreamBindingName("project", sourceName), sourceName); err != nil {
			return err
		}
	}
	return nil
}

// syncProjectRoleBindingsForNamespace applies every ProjectRoleTemplateBinding
// to one newly bound namespace.
func syncProjectRoleBindingsForNamespace(ctx context.Context, conn *sql.DB, projectID uint64, namespace string) error {
	rows, err := queryDataRows(ctx, conn, "security_project_role_template_bindings", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ?", fmt.Sprint(projectID))
	if err != nil {
		return err
	}
	var firstErr error
	for _, binding := range rows {
		binding["projectId"] = projectID
		syncErr := syncProjectRoleTemplateBinding(ctx, conn, binding)
		_ = markBindingSync(ctx, conn, "security_project_role_template_bindings", uint64ValueAny(binding["_id"]), syncErr)
		if syncErr != nil && firstErr == nil {
			firstErr = syncErr
		}
	}
	return firstErr
}

// deleteProjectRoleBindingsForNamespace removes managed RoleBindings from a
// namespace before it is detached from a Project.
func deleteProjectRoleBindingsForNamespace(ctx context.Context, conn *sql.DB, projectID uint64, cluster, namespace string) error {
	rows, err := queryDataRows(ctx, conn, "security_project_role_template_bindings", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.projectId')) = ?", fmt.Sprint(projectID))
	if err != nil {
		return err
	}
	for _, binding := range rows {
		sourceName := crud.TextField(binding, "name")
		if sourceName == "" {
			continue
		}
		if err := deleteRoleBinding(ctx, cluster, namespace, downstreamBindingName("project", sourceName), sourceName); err != nil {
			return err
		}
	}
	return nil
}

func deleteManagedRoleBindingsByLabels(ctx context.Context, cluster, namespace string, projectID uint64) error {
	clients, err := kubeutil.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	selector := labels.SelectorFromSet(labels.Set{
		downstreamManagedLabel: "true",
		downstreamProjectLabel: fmt.Sprint(projectID),
	})
	items, err := clients.Kube.RbacV1().RoleBindings(namespace).List(ctx, metav1.ListOptions{LabelSelector: selector.String()})
	if err != nil {
		return err
	}
	for _, item := range items.Items {
		if err := clients.Kube.RbacV1().RoleBindings(namespace).Delete(ctx, item.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	}
	return nil
}

// deleteUserRBAC removes database bindings and downstream Kubernetes bindings
// when a platform user is deleted. Project bindings are included because they
// directly reference the deleted user subject.
func deleteUserRBAC(ctx context.Context, conn *sql.DB, user map[string]any) error {
	username := crud.TextField(user, "username")
	if username == "" {
		return nil
	}
	_, err := queryDataRows(ctx, conn, "security_global_role_bindings", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.userName')) = ?", username)
	if err != nil {
		return err
	}
	clusterRows, err := queryDataRows(ctx, conn, "security_cluster_role_template_bindings", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.userName')) = ?", username)
	if err != nil {
		return err
	}
	projectRows, err := queryDataRows(ctx, conn, "security_project_role_template_bindings", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.userName')) = ?", username)
	if err != nil {
		return err
	}
	for _, binding := range clusterRows {
		if err := queueClusterRoleTemplateBindingCleanup(ctx, conn, binding); err != nil {
			return err
		}
	}
	for _, binding := range projectRows {
		if err := queueProjectRoleTemplateBindingCleanup(ctx, conn, binding); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM `security_global_role_bindings` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.userName')) = ?", username); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM `security_cluster_role_template_bindings` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.userName')) = ?", username); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM `security_project_role_template_bindings` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.userName')) = ?", username); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM `security_group_members` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.userName')) = ?", username); err != nil {
		return err
	}
	return nil
}
