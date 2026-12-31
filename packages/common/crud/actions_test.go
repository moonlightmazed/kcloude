package crud

import "testing"

func TestBool(t *testing.T) {
	cases := []struct {
		name  string
		body  map[string]any
		key   string
		value bool
		ok    bool
	}{
		{"json 布尔 true", map[string]any{"x": true}, "x", true, true},
		{"json 布尔 false", map[string]any{"x": false}, "x", false, true},
		{"字符串 true", map[string]any{"x": "true"}, "x", true, true},
		{"字符串 TRUE 带空格", map[string]any{"x": " TRUE "}, "x", true, true},
		{"字符串 false", map[string]any{"x": "false"}, "x", false, true},
		{"字符串 1", map[string]any{"x": "1"}, "x", true, true},
		{"字符串 0", map[string]any{"x": "0"}, "x", false, true},
		{"中文 启用", map[string]any{"x": "启用"}, "x", true, true},
		{"中文 停用", map[string]any{"x": "停用"}, "x", false, true},
		{"字段缺失", map[string]any{"y": true}, "x", false, false},
		{"字段为 nil", map[string]any{"x": nil}, "x", false, false},
		{"空字符串无法识别", map[string]any{"x": ""}, "x", false, false},
		{"数字无法识别", map[string]any{"x": 1.0}, "x", false, false},
		{"乱码无法识别", map[string]any{"x": "yes please"}, "x", false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			value, ok := Bool(c.body, c.key)
			if value != c.value || ok != c.ok {
				t.Fatalf("Bool(%v, %q) = (%v, %v), 期望 (%v, %v)", c.body, c.key, value, ok, c.value, c.ok)
			}
		})
	}
}

func TestInt(t *testing.T) {
	if n, ok := Int(map[string]any{"n": 3.0}, "n"); !ok || n != 3 {
		t.Fatalf("JSON 数字应解析为 3，得到 (%v, %v)", n, ok)
	}
	if n, ok := Int(map[string]any{"n": "12"}, "n"); !ok || n != 12 {
		t.Fatalf("字符串数字应解析为 12，得到 (%v, %v)", n, ok)
	}
	if _, ok := Int(map[string]any{"n": "abc"}, "n"); ok {
		t.Fatal("非数字字符串不应被识别为整数")
	}
	if _, ok := Int(map[string]any{"m": 1}, "n"); ok {
		t.Fatal("缺失字段不应被识别为整数")
	}
}
