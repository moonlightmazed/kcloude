package main

import (
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
)

// 配置模块：ConfigMap、Secret、HPA。默认端口 9005。
var resources = []*crud.Resource{
	{
		Name:      "configmaps",
		Table:     "config_configmaps",
		NameField: "name",
		Search:    []string{"name", "namespace", "cluster", "usedBy"},
		Filter:    []string{"namespace", "cluster"},
		Sort:      []string{"name", "updated", "namespace"},
	},
	{
		Name:      "secrets",
		Table:     "config_secrets",
		NameField: "name",
		Search:    []string{"name", "namespace", "cluster", "type"},
		Filter:    []string{"namespace", "cluster", "type"},
		Sort:      []string{"name", "updated", "namespace"},
	},
	{
		Name:      "hpas",
		Table:     "config_hpas",
		NameField: "name",
		Search:    []string{"name", "namespace", "cluster", "target", "status"},
		Filter:    []string{"namespace", "cluster", "status"},
		Sort:      []string{"name", "current", "min", "max", "namespace"},
		Numeric:   []string{"current", "min", "max"},
	},
}

func main() {
	if err := crud.Serve("config", "127.0.0.1:9005", resources, nil); err != nil {
		logger.Fatal(err)
	}
}
