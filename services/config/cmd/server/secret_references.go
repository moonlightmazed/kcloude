package main

import (
	"context"
	"fmt"
	"sort"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
)

func secretPodSpecUsage(spec corev1.PodSpec, secretName string) []string {
	usages := map[string]bool{}
	for _, ref := range spec.ImagePullSecrets {
		if ref.Name == secretName {
			usages["imagePullSecrets"] = true
		}
	}
	for _, volume := range spec.Volumes {
		if volume.Secret != nil && volume.Secret.SecretName == secretName {
			usages["volume"] = true
		}
		if volume.Projected != nil {
			for _, source := range volume.Projected.Sources {
				if source.Secret != nil && source.Secret.Name == secretName {
					usages["projected volume"] = true
				}
			}
		}
		if volume.CSI != nil && volume.CSI.NodePublishSecretRef != nil && volume.CSI.NodePublishSecretRef.Name == secretName {
			usages["CSI volume"] = true
		}
		if volume.AzureFile != nil && volume.AzureFile.SecretName == secretName {
			usages["azureFile volume"] = true
		}
		if volume.CephFS != nil && volume.CephFS.SecretRef != nil && volume.CephFS.SecretRef.Name == secretName {
			usages["cephFS volume"] = true
		}
		if volume.FlexVolume != nil && volume.FlexVolume.SecretRef != nil && volume.FlexVolume.SecretRef.Name == secretName {
			usages["flexVolume"] = true
		}
		if volume.RBD != nil && volume.RBD.SecretRef != nil && volume.RBD.SecretRef.Name == secretName {
			usages["rbd volume"] = true
		}
		if volume.ISCSI != nil && volume.ISCSI.SecretRef != nil && volume.ISCSI.SecretRef.Name == secretName {
			usages["iscsi volume"] = true
		}
	}
	scanContainer := func(prefix string, env []corev1.EnvVar, envFrom []corev1.EnvFromSource) {
		for _, source := range envFrom {
			if source.SecretRef != nil && source.SecretRef.Name == secretName {
				usages[prefix+" envFrom"] = true
			}
		}
		for _, item := range env {
			if item.ValueFrom == nil || item.ValueFrom.SecretKeyRef == nil {
				continue
			}
			if item.ValueFrom.SecretKeyRef.Name == secretName {
				usages[prefix+" env"] = true
			}
		}
	}
	for _, container := range spec.Containers {
		scanContainer("container", container.Env, container.EnvFrom)
	}
	for _, container := range spec.InitContainers {
		scanContainer("initContainer", container.Env, container.EnvFrom)
	}
	for _, container := range spec.EphemeralContainers {
		scanContainer("ephemeralContainer", container.Env, container.EnvFrom)
	}
	out := make([]string, 0, len(usages))
	for usage := range usages {
		out = append(out, usage)
	}
	sort.Strings(out)
	return out
}

func secretReferencesAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name := fieldText(a.Current, "name", "")
	namespace := fieldText(a.Current, "namespace", "default")
	cluster := fieldText(a.Current, "cluster", "")
	if name == "" || namespace == "" || cluster == "" {
		return nil, fmt.Errorf("缺少 Secret 名称、Namespace 或集群")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	refs := map[string]bool{}
	addUsage := func(kind, resourceName, usage string) {
		line := fmt.Sprintf("%s %s/%s (%s)", kind, namespace, resourceName, usage)
		refs[line] = true
	}

	pods, err := clients.Kube.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 Pod 引用失败: %v", err)
	}
	for i := range pods.Items {
		for _, usage := range secretPodSpecUsage(pods.Items[i].Spec, name) {
			addUsage("Pod", pods.Items[i].Name, usage)
		}
	}

	deployments, err := clients.Kube.AppsV1().Deployments(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 Deployment 引用失败: %v", err)
	}
	for i := range deployments.Items {
		for _, usage := range secretPodSpecUsage(deployments.Items[i].Spec.Template.Spec, name) {
			addUsage("Deployment", deployments.Items[i].Name, usage)
		}
	}
	statefulSets, err := clients.Kube.AppsV1().StatefulSets(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 StatefulSet 引用失败: %v", err)
	}
	for i := range statefulSets.Items {
		for _, usage := range secretPodSpecUsage(statefulSets.Items[i].Spec.Template.Spec, name) {
			addUsage("StatefulSet", statefulSets.Items[i].Name, usage)
		}
	}
	daemonSets, err := clients.Kube.AppsV1().DaemonSets(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 DaemonSet 引用失败: %v", err)
	}
	for i := range daemonSets.Items {
		for _, usage := range secretPodSpecUsage(daemonSets.Items[i].Spec.Template.Spec, name) {
			addUsage("DaemonSet", daemonSets.Items[i].Name, usage)
		}
	}
	jobs, err := clients.Kube.BatchV1().Jobs(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 Job 引用失败: %v", err)
	}
	for i := range jobs.Items {
		for _, usage := range secretPodSpecUsage(jobs.Items[i].Spec.Template.Spec, name) {
			addUsage("Job", jobs.Items[i].Name, usage)
		}
	}
	cronJobs, err := clients.Kube.BatchV1().CronJobs(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 CronJob 引用失败: %v", err)
	}
	for i := range cronJobs.Items {
		for _, usage := range secretPodSpecUsage(cronJobs.Items[i].Spec.JobTemplate.Spec.Template.Spec, name) {
			addUsage("CronJob", cronJobs.Items[i].Name, usage)
		}
	}

	serviceAccounts, err := clients.Kube.CoreV1().ServiceAccounts(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 ServiceAccount 引用失败: %v", err)
	}
	for i := range serviceAccounts.Items {
		sa := &serviceAccounts.Items[i]
		for _, item := range sa.Secrets {
			if item.Name == name {
				addUsage("ServiceAccount", sa.Name, "secrets")
			}
		}
		for _, item := range sa.ImagePullSecrets {
			if item.Name == name {
				addUsage("ServiceAccount", sa.Name, "imagePullSecrets")
			}
		}
	}

	ingresses, err := clients.Kube.NetworkingV1().Ingresses(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 Ingress 引用失败: %v", err)
	}
	for i := range ingresses.Items {
		ing := &ingresses.Items[i]
		for _, tls := range ing.Spec.TLS {
			if tls.SecretName == name {
				addUsage("Ingress", ing.Name, "TLS")
			}
		}
	}

	references := make([]string, 0, len(refs))
	for ref := range refs {
		references = append(references, ref)
	}
	sort.Strings(references)
	lines := make([]string, 0, len(references)+1)
	lines = append(lines, fmt.Sprintf("Secret %s/%s 被 %d 处引用", namespace, name, len(references)))
	lines = append(lines, references...)
	if len(references) == 0 {
		lines = append(lines, "未发现 Pod/Workload/ServiceAccount/Ingress 引用")
	}
	return map[string]any{
		"name": name, "namespace": namespace, "cluster": cluster,
		"count": len(references), "references": references, "lines": lines,
	}, nil
}
