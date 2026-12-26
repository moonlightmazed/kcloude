package main

import (
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"kcloude/kcloude-auth/internal/rbac"
	"kcloude/kcloude-common/config"
	kubeutil "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
)

const (
	fleetWorkspaceNamespaceLabel = "kcloude.io/fleet-workspace"
	fleetWorkspaceBindingLabel   = "kcloude.io/fleet-workspace-binding"
	fleetWorkspaceRoleLabel      = "kcloude.io/fleet-workspace-role"
)

func fleetWorkspaceRules(role *rbac.GlobalRole) []rbacv1.PolicyRule {
	if role == nil || role.InheritedFleetWorkspacePermissions == nil {
		return nil
	}
	out := make([]rbacv1.PolicyRule, 0, len(role.InheritedFleetWorkspacePermissions.ResourceRules))
	for _, rule := range role.InheritedFleetWorkspacePermissions.ResourceRules {
		if len(rule.Resources) == 0 || len(rule.Verbs) == 0 {
			continue
		}
		apiGroups := append([]string{}, rule.APIGroups...)
		if len(apiGroups) == 0 {
			apiGroups = []string{""}
		}
		out = append(out, rbacv1.PolicyRule{
			APIGroups:     apiGroups,
			Resources:     append([]string{}, rule.Resources...),
			ResourceNames: append([]string{}, rule.ResourceNames...),
			Verbs:         append([]string{}, rule.Verbs...),
		})
	}
	return out
}

func fleetWorkspaceRoleName(globalRoleName string) string {
	sum := sha1.Sum([]byte(strings.TrimSpace(globalRoleName)))
	return "kcloude-fleet-ws-" + hex.EncodeToString(sum[:])[:16]
}

func fleetWorkspaceBindingName(binding rbac.FleetWorkspaceBinding) string {
	subject := strings.TrimSpace(binding.UserName)
	if subject == "" {
		subject = "group:" + strings.TrimSpace(binding.GroupPrincipalName)
	}
	sum := sha1.Sum([]byte(binding.GlobalRoleName + "|" + subject))
	return "kcloude-fleet-rb-" + hex.EncodeToString(sum[:])[:16]
}

func fleetManagementCluster(ctx context.Context, conn *sql.DB) string {
	if configured := strings.TrimSpace(config.Get("FLEET_MANAGEMENT_CLUSTER", "")); configured != "" {
		return configured
	}
	if conn == nil {
		return ""
	}
	var cluster string
	if err := conn.QueryRowContext(ctx,
		"SELECT JSON_UNQUOTE(JSON_EXTRACT(data, '$.managementCluster')) FROM `fleet_settings` WHERE name = 'default' LIMIT 1",
	).Scan(&cluster); err != nil {
		return ""
	}
	return strings.TrimSpace(cluster)
}

func reconcileFleetWorkspaceBindings(ctx context.Context, conn *sql.DB, managementCluster string) error {
	managementCluster = strings.TrimSpace(managementCluster)
	if managementCluster == "" {
		return nil
	}
	if conn == nil {
		return fmt.Errorf("Fleet Workspace RBAC 数据库不可用")
	}
	bindings, err := rbac.FleetWorkspaceBindings(ctx, conn)
	if err != nil {
		return err
	}
	eligible := make([]rbac.FleetWorkspaceBinding, 0, len(bindings))
	for _, binding := range bindings {
		if len(fleetWorkspaceRules(binding.Role)) > 0 {
			eligible = append(eligible, binding)
		}
	}
	clients, err := kubeutil.ClientsForCluster(ctx, managementCluster)
	if err != nil {
		return fmt.Errorf("连接 Fleet 管理集群 %s 失败: %w", managementCluster, err)
	}
	namespaces, err := clients.Kube.CoreV1().Namespaces().List(ctx, metav1.ListOptions{
		LabelSelector: fleetWorkspaceNamespaceLabel + "=true",
	})
	if err != nil {
		return fmt.Errorf("读取 Fleet Workspace Namespace 失败: %w", err)
	}
	return reconcileFleetWorkspaceBindingsForClient(ctx, clients.Kube, namespaces.Items, eligible)
}

func reconcileFleetWorkspaceBindingsForClient(ctx context.Context, client kubernetes.Interface, workspaces []corev1.Namespace, bindings []rbac.FleetWorkspaceBinding) error {
	if client == nil {
		return fmt.Errorf("Kubernetes 客户端不可用")
	}
	eligibleWorkspaces := make([]string, 0, len(workspaces))
	for _, workspace := range workspaces {
		if workspace.Labels[fleetWorkspaceNamespaceLabel] != "true" || workspace.Name == "fleet-local" {
			continue
		}
		eligibleWorkspaces = append(eligibleWorkspaces, workspace.Name)
	}
	sort.Strings(eligibleWorkspaces)

	desiredRoles := map[string][]rbacv1.PolicyRule{}
	desiredBindings := map[string]map[string]*rbacv1.RoleBinding{}
	for _, binding := range bindings {
		rules := fleetWorkspaceRules(binding.Role)
		if len(rules) == 0 {
			continue
		}
		roleName := fleetWorkspaceRoleName(binding.GlobalRoleName)
		desiredRoles[roleName] = rules
		subject, err := downstreamSubject(binding.UserName, binding.GroupPrincipalName)
		if err != nil {
			return err
		}
		bindingName := fleetWorkspaceBindingName(binding)
		if desiredBindings[bindingName] == nil {
			desiredBindings[bindingName] = map[string]*rbacv1.RoleBinding{}
		}
		for _, workspace := range eligibleWorkspaces {
			labels := map[string]string{
				downstreamManagedLabel:     "true",
				fleetWorkspaceBindingLabel: "true",
			}
			desiredBindings[bindingName][workspace] = &rbacv1.RoleBinding{
				ObjectMeta: metav1.ObjectMeta{
					Name:      bindingName,
					Namespace: workspace,
					Labels:    labels,
					Annotations: map[string]string{
						"kcloude.io/global-role-binding": binding.Name,
						"kcloude.io/global-role":         binding.GlobalRoleName,
					},
				},
				RoleRef: rbacv1.RoleRef{
					APIGroup: "rbac.authorization.k8s.io",
					Kind:     "ClusterRole",
					Name:     roleName,
				},
				Subjects: []rbacv1.Subject{subject},
			}
		}
	}

	for roleName, rules := range desiredRoles {
		desired := &rbacv1.ClusterRole{
			ObjectMeta: metav1.ObjectMeta{
				Name: roleName,
				Labels: map[string]string{
					downstreamManagedLabel:  "true",
					fleetWorkspaceRoleLabel: "true",
				},
			},
			Rules: rules,
		}
		existing, err := client.RbacV1().ClusterRoles().Get(ctx, roleName, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			if _, err := client.RbacV1().ClusterRoles().Create(ctx, desired, metav1.CreateOptions{}); err != nil {
				return fmt.Errorf("创建 Fleet Workspace ClusterRole %s 失败: %w", roleName, err)
			}
			continue
		}
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(existing.Rules, desired.Rules) || !reflect.DeepEqual(existing.Labels, desired.Labels) {
			existing.Rules = append([]rbacv1.PolicyRule{}, desired.Rules...)
			existing.Labels = desired.Labels
			if _, err := client.RbacV1().ClusterRoles().Update(ctx, existing, metav1.UpdateOptions{}); err != nil {
				return err
			}
		}
	}

	managedSelector := downstreamManagedLabel + "=true," + fleetWorkspaceBindingLabel + "=true"
	desiredByNamespace := map[string]map[string]*rbacv1.RoleBinding{}
	for name, perWorkspace := range desiredBindings {
		_ = name
		for workspace, binding := range perWorkspace {
			if desiredByNamespace[workspace] == nil {
				desiredByNamespace[workspace] = map[string]*rbacv1.RoleBinding{}
			}
			desiredByNamespace[workspace][binding.Name] = binding
		}
	}
	for _, workspace := range eligibleWorkspaces {
		existingList, err := client.RbacV1().RoleBindings(workspace).List(ctx, metav1.ListOptions{LabelSelector: managedSelector})
		if err != nil {
			return err
		}
		existingByName := map[string]*rbacv1.RoleBinding{}
		for i := range existingList.Items {
			item := &existingList.Items[i]
			existingByName[item.Name] = item
		}
		for name, desired := range desiredByNamespace[workspace] {
			existing := existingByName[name]
			if existing == nil {
				if _, err := client.RbacV1().RoleBindings(workspace).Create(ctx, desired, metav1.CreateOptions{}); err != nil {
					return err
				}
				continue
			}
			if !reflect.DeepEqual(existing.RoleRef, desired.RoleRef) {
				if err := client.RbacV1().RoleBindings(workspace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
					return err
				}
				if _, err := client.RbacV1().RoleBindings(workspace).Create(ctx, desired, metav1.CreateOptions{}); err != nil {
					return err
				}
				continue
			}
			if reflect.DeepEqual(existing.RoleRef, desired.RoleRef) && reflect.DeepEqual(existing.Subjects, desired.Subjects) &&
				reflect.DeepEqual(existing.Labels, desired.Labels) && reflect.DeepEqual(existing.Annotations, desired.Annotations) {
				continue
			}
			existing.RoleRef = desired.RoleRef
			existing.Subjects = append([]rbacv1.Subject{}, desired.Subjects...)
			existing.Labels = desired.Labels
			existing.Annotations = desired.Annotations
			if _, err := client.RbacV1().RoleBindings(workspace).Update(ctx, existing, metav1.UpdateOptions{}); err != nil {
				return err
			}
		}
		for name := range existingByName {
			if _, keep := desiredByNamespace[workspace][name]; keep {
				continue
			}
			if err := client.RbacV1().RoleBindings(workspace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
				return err
			}
		}
	}

	roleSelector := downstreamManagedLabel + "=true," + fleetWorkspaceRoleLabel + "=true"
	existingRoles, err := client.RbacV1().ClusterRoles().List(ctx, metav1.ListOptions{LabelSelector: roleSelector})
	if err != nil {
		return err
	}
	for i := range existingRoles.Items {
		name := existingRoles.Items[i].Name
		if _, keep := desiredRoles[name]; keep {
			continue
		}
		if err := client.RbacV1().ClusterRoles().Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	}
	return nil
}

func startFleetWorkspaceRBACSync(conn *sql.DB) {
	interval := 30 * time.Second
	if raw := strings.TrimSpace(config.Get("FLEET_RBAC_SYNC_INTERVAL", "")); raw != "" {
		if raw == "0" {
			logger.Printf("[auth] Fleet Workspace RBAC 同步已关闭")
			return
		}
		if parsed, err := time.ParseDuration(raw); err == nil && parsed >= time.Second {
			interval = parsed
		}
	}
	go func() {
		time.Sleep(5 * time.Second)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			cluster := fleetManagementCluster(ctx, conn)
			if cluster != "" {
				if err := reconcileFleetWorkspaceBindings(ctx, conn, cluster); err != nil {
					logger.Printf("[auth] Fleet Workspace RBAC 同步失败: %v", err)
				}
			}
			cancel()
		}
	}()
	logger.Printf("[auth] Fleet Workspace RBAC 同步已启动，间隔 %s", interval)
}
