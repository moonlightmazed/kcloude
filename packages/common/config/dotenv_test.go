package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseDotEnv(t *testing.T) {
	cases := []struct {
		name    string
		text    string
		want    map[string]string
		skipped []int
	}{
		{
			name: "基本形式与注释",
			text: "# 注释\nMYSQL_DSN=root:root@tcp(127.0.0.1:13306)/kcloudde?parseTime=true\n\nAPP_ENV=dev\n",
			want: map[string]string{
				"MYSQL_DSN": "root:root@tcp(127.0.0.1:13306)/kcloudde?parseTime=true",
				"APP_ENV":   "dev",
			},
		},
		{
			name: "export 前缀与行内注释",
			text: "export SVC_CLUSTER=http://127.0.0.1:9001   # 集群服务\nGATEWAY_LISTEN=0.0.0.0:8080\t# 监听地址\n",
			want: map[string]string{
				"SVC_CLUSTER":    "http://127.0.0.1:9001",
				"GATEWAY_LISTEN": "0.0.0.0:8080",
			},
		},
		{
			name: "引号：双引号处理转义，单引号原样保留",
			text: `SMTP_PASSWORD="p@ss#w0rd \"quoted\" \\ end"` + "\nLITERAL='a  b  #c'\n",
			want: map[string]string{
				"SMTP_PASSWORD": `p@ss#w0rd "quoted" \ end`,
				"LITERAL":       `a  b  #c`,
			},
		},
		{
			name: "取值里紧贴的 # 不当作注释，引号后可以跟行内注释",
			text: "PASSWORD=abc#def\nTOKEN=\"x y\" # 说明\n",
			want: map[string]string{
				"PASSWORD": "abc#def",
				"TOKEN":    "x y",
			},
		},
		{
			name:    "非法行被跳过并报告行号",
			text:    "THIS_IS_NOT_A_PAIR\n1BAD=x\nGOOD=1\n=key\n",
			want:    map[string]string{"GOOD": "1"},
			skipped: []int{1, 2, 4},
		},
		{
			name: "空取值是合法条目",
			text: "EMPTY=\n",
			want: map[string]string{"EMPTY": ""},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			entries, skipped := parseDotEnv(strings.NewReader(c.text))
			got := map[string]string{}
			for _, e := range entries {
				got[e.key] = e.value
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("解析结果 = %v, 期望 %v", got, c.want)
			}
			if !reflect.DeepEqual(skipped, c.skipped) {
				t.Fatalf("跳过的行号 = %v, 期望 %v", skipped, c.skipped)
			}
		})
	}
}

func TestParseDotEnvKeepsFileOrder(t *testing.T) {
	entries, _ := parseDotEnv(strings.NewReader("B=2\nA=1\nC=3\n"))
	keys := make([]string, 0, len(entries))
	for _, e := range entries {
		keys = append(keys, e.key)
	}
	if want := []string{"B", "A", "C"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("条目顺序 = %v, 期望按文件顺序 %v", keys, want)
	}
}

func TestApplyDotEnvDoesNotOverrideExisting(t *testing.T) {
	t.Setenv("KCLOUDE_TEST_DOTENV_EXISTING", "from-process")
	t.Cleanup(func() { _ = os.Unsetenv("KCLOUDE_TEST_DOTENV_NEW") })

	applied := applyDotEnv([]dotEnvEntry{
		{"KCLOUDE_TEST_DOTENV_EXISTING", "from-file"},
		{"KCLOUDE_TEST_DOTENV_NEW", "from-file"},
	})

	if want := []string{"KCLOUDE_TEST_DOTENV_NEW"}; !reflect.DeepEqual(applied, want) {
		t.Fatalf("实际写入的变量 = %v, 期望 %v", applied, want)
	}
	if v := os.Getenv("KCLOUDE_TEST_DOTENV_EXISTING"); v != "from-process" {
		t.Fatalf("进程中已存在的变量被覆盖成了 %q", v)
	}
	if v := os.Getenv("KCLOUDE_TEST_DOTENV_NEW"); v != "from-file" {
		t.Fatalf("新变量应来自文件，得到 %q", v)
	}
}

func TestDotEnvCandidates(t *testing.T) {
	root := t.TempDir()
	moduleDir := filepath.Join(root, "services", "demo")
	if err := os.MkdirAll(filepath.Join(root, "deploy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(moduleDir, 0o755); err != nil {
		t.Fatal(err)
	}

	t.Run("从模块目录启动", func(t *testing.T) {
		t.Chdir(moduleDir)
		got := dotEnvCandidates()
		want := []string{
			filepath.Join(moduleDir, ".env"),
			filepath.Join(moduleDir, "deploy", ".env"),
			filepath.Join(root, "services", ".env"),
			filepath.Join(root, "services", "deploy", ".env"),
			filepath.Join(root, ".env"),
			filepath.Join(root, "deploy", ".env"),
		}
		if !reflect.DeepEqual(got[:6], want) {
			t.Fatalf("候选路径前 6 项 = %v, 期望 %v", got[:6], want)
		}
	})

	t.Run("从仓库根目录启动", func(t *testing.T) {
		t.Chdir(root)
		got := dotEnvCandidates()
		want := []string{filepath.Join(root, ".env"), filepath.Join(root, "deploy", ".env")}
		if !reflect.DeepEqual(got[:2], want) {
			t.Fatalf("候选路径前 2 项 = %v, 期望 %v", got[:2], want)
		}
	})
}
