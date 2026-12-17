package main

import (
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
)

// 网络模块：Service、Ingress、NetworkPolicy。默认端口 9003。
var resources = []*crud.Resource{
	{
		Name:      "services",
		Table:     "network_services",
		NameField: "name",
		Search:    []string{"name", "namespace", "cluster", "type", "clusterIP", "selector"},
		Filter:    []string{"namespace", "cluster", "type"},
		Sort:      []string{"name", "namespace", "cluster"},
	},
	{
		Name:      "ingresses",
		Table:     "network_ingresses",
		NameField: "name",
		Search:    []string{"name", "namespace", "cluster", "hosts", "class", "backend"},
		Filter:    []string{"namespace", "cluster", "class"},
		Sort:      []string{"name", "namespace", "cluster"},
	},
	{
		Name:      "policies",
		Table:     "network_policies",
		NameField: "name",
		Search:    []string{"name", "namespace", "cluster", "podSelector", "policyTypes"},
		Filter:    []string{"namespace", "cluster"},
		Sort:      []string{"name", "namespace", "cluster"},
	},
}

func main() {
	if err := crud.Serve("network", "127.0.0.1:9003", resources, nil); err != nil {
		logger.Fatal(err)
	}
}
