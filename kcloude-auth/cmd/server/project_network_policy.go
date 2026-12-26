package main

import (
	"context"
	"fmt"

	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"

	"kcloude/kcloude-common/crud"
	kubeutil "kcloude/kcloude-common/k8s"
)

const (
	projectDefaultPolicyName        = "np-default"
	systemProjectAllowAllPolicyName = "np-default-allow-all"
	rancherPolicyCreatorLabel       = "cattle.io/creator"
	rancherPolicyCreatorValue       = "norman"
)

func buildProjectDefaultNetworkPolicy(namespace, projectCode, systemProjectCode string) *networkingv1.NetworkPolicy {
	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      projectDefaultPolicyName,
			Namespace: namespace,
			Labels: map[string]string{
				projectIDLabel: projectCode, rancherPolicyCreatorLabel: rancherPolicyCreatorValue,
				"kcloude.io/managed": "true",
			},
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
			Ingress: []networkingv1.NetworkPolicyIngressRule{{
				From: []networkingv1.NetworkPolicyPeer{
					{NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{projectIDLabel: projectCode}}},
					{NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{projectIDLabel: systemProjectCode}}},
				},
			}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
		},
	}
}

func buildSystemProjectAllowAllNetworkPolicy(namespace, systemProjectCode string) *networkingv1.NetworkPolicy {
	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      systemProjectAllowAllPolicyName,
			Namespace: namespace,
			Labels: map[string]string{
				projectIDLabel: systemProjectCode, rancherPolicyCreatorLabel: rancherPolicyCreatorValue,
				"kcloude.io/managed": "true",
			},
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
			Ingress:     []networkingv1.NetworkPolicyIngressRule{{}},
			Egress:      []networkingv1.NetworkPolicyEgressRule{{}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
		},
	}
}

func ensureProjectNetworkPolicy(ctx context.Context, cluster, namespace string, project map[string]any) error {
	clients, err := kubeutil.ClientsForCluster(ctx, cluster)
	if err != nil {
		return fmt.Errorf("连接集群 %s 失败: %w", cluster, err)
	}
	projectCode := crud.TextField(project, "code")
	if projectCode == "" {
		projectCode = crud.TextField(project, "name")
	}
	if projectCode == "" {
		projectCode = crud.TextField(project, "id")
	}
	if projectCode == "" {
		return fmt.Errorf("Project 缺少编码，无法生成默认 NetworkPolicy")
	}
	systemProjectCode := "system"
	if projectCode == "system" {
		// System Project namespaces are allow-all only when the user has not
		// created any custom NetworkPolicy.
		policies, listErr := clients.Kube.NetworkingV1().NetworkPolicies(namespace).List(ctx, metav1.ListOptions{})
		if listErr != nil {
			return listErr
		}
		hasUserPolicy := false
		for _, policy := range policies.Items {
			if policy.Labels[rancherPolicyCreatorLabel] != rancherPolicyCreatorValue {
				hasUserPolicy = true
				break
			}
		}
		if hasUserPolicy {
			return deleteNetworkPolicyIfExists(ctx, clients, namespace, systemProjectAllowAllPolicyName)
		}
		return upsertNetworkPolicy(ctx, clients, buildSystemProjectAllowAllNetworkPolicy(namespace, systemProjectCode))
	}
	if err := deleteNetworkPolicyIfExists(ctx, clients, namespace, systemProjectAllowAllPolicyName); err != nil {
		return err
	}
	return upsertNetworkPolicy(ctx, clients, buildProjectDefaultNetworkPolicy(namespace, projectCode, systemProjectCode))
}

func upsertNetworkPolicy(ctx context.Context, clients *kubeutil.Clients, desired *networkingv1.NetworkPolicy) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		existing, err := clients.Kube.NetworkingV1().NetworkPolicies(desired.Namespace).Get(ctx, desired.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			_, err = clients.Kube.NetworkingV1().NetworkPolicies(desired.Namespace).Create(ctx, desired, metav1.CreateOptions{})
			return err
		}
		if err != nil {
			return err
		}
		existing.Labels = desired.Labels
		existing.Spec = desired.Spec
		_, err = clients.Kube.NetworkingV1().NetworkPolicies(desired.Namespace).Update(ctx, existing, metav1.UpdateOptions{})
		return err
	})
}

func deleteNetworkPolicyIfExists(ctx context.Context, clients *kubeutil.Clients, namespace, name string) error {
	err := clients.Kube.NetworkingV1().NetworkPolicies(namespace).Delete(ctx, name, metav1.DeleteOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

func removeProjectNetworkPolicies(ctx context.Context, cluster, namespace string) error {
	clients, err := kubeutil.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	for _, name := range []string{projectDefaultPolicyName, systemProjectAllowAllPolicyName} {
		if err := deleteNetworkPolicyIfExists(ctx, clients, namespace, name); err != nil {
			return err
		}
	}
	return nil
}
