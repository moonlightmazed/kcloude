package main

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
)

func workloadPublicEndpoints(ctx context.Context, cluster, namespace, name string, podLabels map[string]string) ([]map[string]any, error) {
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	labelSet := labels.Set(podLabels)
	serviceNames := map[string]bool{}
	endpoints := make([]map[string]any, 0)

	nodes, _ := clients.Kube.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	nodeAddress := ""
	for _, node := range nodes.Items {
		for _, addr := range node.Status.Addresses {
			if addr.Type == corev1.NodeInternalIP || addr.Type == corev1.NodeExternalIP {
				if nodeAddress == "" || addr.Type == corev1.NodeExternalIP {
					nodeAddress = addr.Address
				}
			}
		}
	}
	services, err := clients.Kube.CoreV1().Services(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 Service 失败: %v", err)
	}
	for _, svc := range services.Items {
		if len(svc.Spec.Selector) == 0 || !labels.SelectorFromSet(svc.Spec.Selector).Matches(labelSet) {
			continue
		}
		serviceNames[svc.Name] = true
		switch svc.Spec.Type {
		case corev1.ServiceTypeNodePort:
			for _, port := range svc.Spec.Ports {
				if port.NodePort == 0 {
					continue
				}
				host := nodeAddress
				if host == "" {
					host = "<node-ip>"
				}
				endpoints = append(endpoints, map[string]any{
					"type": "NodePort", "service": svc.Name, "port": port.Port, "nodePort": port.NodePort,
					"url": fmt.Sprintf("%s://%s:%d", strings.ToLower(string(port.Protocol)), host, port.NodePort),
				})
			}
		case corev1.ServiceTypeLoadBalancer:
			hosts := make([]string, 0)
			for _, ingress := range svc.Status.LoadBalancer.Ingress {
				if ingress.IP != "" {
					hosts = append(hosts, ingress.IP)
				} else if ingress.Hostname != "" {
					hosts = append(hosts, ingress.Hostname)
				}
			}
			if len(hosts) == 0 {
				endpoints = append(endpoints, map[string]any{
					"type": "LoadBalancer", "service": svc.Name, "port": svc.Spec.Ports[0].Port,
					"status": "Pending", "url": "<pending>",
				})
				continue
			}
			for _, host := range hosts {
				for _, port := range svc.Spec.Ports {
					endpoints = append(endpoints, map[string]any{
						"type": "LoadBalancer", "service": svc.Name, "port": port.Port,
						"url": fmt.Sprintf("%s://%s:%d", strings.ToLower(string(port.Protocol)), host, port.Port),
					})
				}
			}
		}
	}

	pods, err := clients.Kube.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: labels.SelectorFromSet(labelSet).String()})
	if err == nil {
		for _, pod := range pods.Items {
			for _, container := range pod.Spec.Containers {
				for _, port := range container.Ports {
					if port.HostPort > 0 {
						host := nodeAddress
						if host == "" {
							host = "<node-ip>"
						}
						endpoints = append(endpoints, map[string]any{
							"type": "hostPort", "pod": pod.Name, "container": container.Name,
							"port": port.ContainerPort, "hostPort": port.HostPort,
							"url": fmt.Sprintf("%s://%s:%d", strings.ToLower(string(port.Protocol)), host, port.HostPort),
						})
					}
				}
			}
		}
	}

	ingresses, err := clients.Kube.NetworkingV1().Ingresses(namespace).List(ctx, metav1.ListOptions{})
	if err == nil {
		for _, ingress := range ingresses.Items {
			matches := false
			hosts := []string{}
			for _, rule := range ingress.Spec.Rules {
				if rule.Host != "" {
					hosts = append(hosts, rule.Host)
				}
				if rule.HTTP == nil {
					continue
				}
				for _, path := range rule.HTTP.Paths {
					if path.Backend.Service != nil && serviceNames[path.Backend.Service.Name] {
						matches = true
					}
				}
			}
			if !matches && len(serviceNames) > 0 {
				for _, rule := range ingress.Spec.Rules {
					if rule.HTTP == nil {
						continue
					}
					for _, path := range rule.HTTP.Paths {
						if path.Backend.Service != nil && serviceNames[path.Backend.Service.Name] {
							matches = true
						}
					}
				}
			}
			if !matches {
				continue
			}
			for _, host := range hosts {
				endpoints = append(endpoints, map[string]any{
					"type": "Ingress", "ingress": ingress.Name, "host": host, "url": "http://" + host,
				})
			}
			if len(hosts) == 0 {
				endpoints = append(endpoints, map[string]any{
					"type": "Ingress", "ingress": ingress.Name, "host": "*", "url": "http://" + ingress.Name + "." + namespace,
				})
			}
		}
	}
	_ = networkingv1.Ingress{}
	return endpoints, nil
}

func workloadEndpointsAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name, namespace, cluster := actionScope(a)
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	podLabels := map[string]string{"app": name}
	if pod, err := clients.Kube.CoreV1().Pods(namespace).Get(ctx, name, metav1.GetOptions{}); err == nil && len(pod.Labels) > 0 {
		podLabels = pod.Labels
	}
	endpoints, err := workloadPublicEndpoints(ctx, cluster, namespace, name, podLabels)
	if err != nil {
		return nil, err
	}
	return map[string]any{"name": name, "namespace": namespace, "cluster": cluster, "endpoints": endpoints}, nil
}
