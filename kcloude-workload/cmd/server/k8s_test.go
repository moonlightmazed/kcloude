package main

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
)

// 列表里的 replicas 是“就绪/期望”这样的展示字符串；只有显式给出的单个数字才是扩缩容指令。
func TestRequestedReplicas(t *testing.T) {
	cases := []struct {
		name  string
		body  map[string]any
		value int
		ok    bool
	}{
		{"未提供", map[string]any{}, 0, false},
		{"为 nil", map[string]any{"replicas": nil}, 0, false},
		{"JSON 数字", map[string]any{"replicas": float64(3)}, 3, true},
		{"int", map[string]any{"replicas": 5}, 5, true},
		{"数字字符串", map[string]any{"replicas": "4"}, 4, true},
		{"带空白的数字字符串", map[string]any{"replicas": " 6 "}, 6, true},
		{"就绪/期望展示值", map[string]any{"replicas": "2/3"}, 0, false},
		{"带空格的展示值", map[string]any{"replicas": "2 / 3"}, 0, false},
		{"空字符串", map[string]any{"replicas": ""}, 0, false},
		{"非数字", map[string]any{"replicas": "abc"}, 0, false},
		{"布尔值", map[string]any{"replicas": true}, 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			value, ok := requestedReplicas(c.body)
			if value != c.value || ok != c.ok {
				t.Fatalf("requestedReplicas(%v) = (%d, %v), 期望 (%d, %v)", c.body["replicas"], value, ok, c.value, c.ok)
			}
		})
	}
}

func TestWorkloadParamsValidatesReplicas(t *testing.T) {
	base := map[string]any{"name": "web", "image": "nginx:1"}
	for _, bad := range []any{float64(-1), "1001", "-3"} {
		body := map[string]any{"name": "web", "image": "nginx:1", "replicas": bad}
		if _, _, _, _, _, err := workloadParams(body); err == nil {
			t.Errorf("副本数 %v 超出 0 ~ 1000 时应拒绝", bad)
		}
	}
	if _, _, _, _, replicas, err := workloadParams(map[string]any{"name": "web", "image": "nginx:1", "replicas": float64(0)}); err != nil || replicas != 0 {
		t.Fatalf("副本数 0（缩容到零）应被接受，得到 (%d, %v)", replicas, err)
	}
	if _, _, _, _, replicas, err := workloadParams(base); err != nil || replicas != 1 {
		t.Fatalf("未指定副本数时默认为 1，得到 (%d, %v)", replicas, err)
	}
	if _, _, _, _, _, err := workloadParams(map[string]any{"image": "nginx:1"}); err == nil {
		t.Error("缺少名称时应报错")
	}
}

// 不带 command 的 Job 直接运行镜像的入口；带了 command 则通过 sh -c 执行整条命令，
// 否则 “echo hello && date” 会被当成一个可执行文件名而失败。
func TestBuildJobSpecCommand(t *testing.T) {
	spec := buildJobSpec("demo", "busybox:1", "echo hello && date")
	container := spec.Template.Spec.Containers[0]
	want := []string{"sh", "-c", "echo hello && date"}
	if len(container.Command) != len(want) {
		t.Fatalf("命令应为 %v，得到 %v", want, container.Command)
	}
	for i := range want {
		if container.Command[i] != want[i] {
			t.Fatalf("命令应为 %v，得到 %v", want, container.Command)
		}
	}
	if spec.Template.Spec.RestartPolicy != corev1.RestartPolicyNever {
		t.Fatalf("一次性任务应使用 Never 重启策略，得到 %q", spec.Template.Spec.RestartPolicy)
	}
	if spec.Template.Labels["app"] != "demo" {
		t.Fatalf("Pod 模板应带 app=demo 标签，得到 %v", spec.Template.Labels)
	}

	plain := buildJobSpec("demo", "busybox:1", "   ")
	if len(plain.Template.Spec.Containers[0].Command) != 0 {
		t.Fatalf("未填写命令时不应覆盖镜像入口，得到 %v", plain.Template.Spec.Containers[0].Command)
	}
}

func TestWorkloadYAMLGuardRejectsControllerManagedProjectPolicies(t *testing.T) {
	managedQuota := map[string]any{"metadata": map[string]any{
		"name":   "team-quota",
		"labels": map[string]any{"kcloude.io/project-id": "9"},
	}}
	if err := workloadProjectPolicyGuard("ResourceQuota", "team-quota", managedQuota); err == nil {
		t.Fatal("workload YAML 入口必须拒绝修改 Project 托管 ResourceQuota")
	}
	reserved := map[string]any{"metadata": map[string]any{"name": "kcloude-container-default-9"}}
	if err := workloadProjectPolicyGuard("LimitRange", "kcloude-container-default-9", reserved); err == nil {
		t.Fatal("workload YAML 入口必须拒绝修改保留名称的托管 LimitRange")
	}
	custom := map[string]any{"metadata": map[string]any{"name": "team-limits"}}
	if err := workloadProjectPolicyGuard("LimitRange", "team-limits", custom); err != nil {
		t.Fatalf("用户自定义 LimitRange 应允许导入: %v", err)
	}
	if err := workloadProjectPolicyGuard("ConfigMap", "team-limits", custom); err != nil {
		t.Fatalf("非策略资源不应被此规则拦截: %v", err)
	}
}
