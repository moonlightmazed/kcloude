package main

import (
	"log"

	"kcloudde/common/crud"
)

// 系统模块：平台设置项。默认端口 9011。
var resources = []*crud.Resource{
	{
		Name:      "settings",
		Table:     "system_settings",
		NameField: "key",
		Search:    []string{"key", "value", "category"},
		Filter:    []string{"category"},
		Sort:      []string{"key", "category"},
	},
}

func main() {
	if err := crud.Serve("system", "127.0.0.1:9011", resources, nil); err != nil {
		log.Fatal(err)
	}
}
