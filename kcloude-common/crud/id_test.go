package crud

import (
	"regexp"
	"testing"
)

func TestGenerateID(t *testing.T) {
	pattern := regexp.MustCompile(`^[A-Z]+-[0-9]{8}-[0-9]{6}-[0-9a-f]{8}$`)
	seen := map[string]bool{}
	for i := 0; i < 5000; i++ {
		id := GenerateID("TK")
		if !pattern.MatchString(id) {
			t.Fatalf("编号 %q 不符合 前缀-日期-时间-随机后缀 的格式", id)
		}
		if seen[id] {
			t.Fatalf("编号 %q 重复生成", id)
		}
		seen[id] = true
	}
	if got := GenerateID("OPS"); got[:4] != "OPS-" {
		t.Fatalf("编号应以“OPS-”开头，得到 %q", got)
	}
}

func TestGenerateIDOrdersBySecond(t *testing.T) {
	// 同一秒内的先后由随机后缀决定，不保证有序；这里只验证“日期-时间”前缀不会倒退。
	prev := ""
	for i := 0; i < 5000; i++ {
		stamp := GenerateID("INV")[4:19]
		if stamp < prev {
			t.Fatalf("时间前缀倒退：%q 早于 %q", stamp, prev)
		}
		prev = stamp
	}
}

func TestTextField(t *testing.T) {
	body := map[string]any{
		"name":    "  web  ",
		"count":   3,
		"nil":     nil,
		"blank":   "   ",
		"strnil":  "<nil>",
		"missing": nil,
	}
	cases := map[string]string{
		"name": "web", "count": "3", "nil": "", "blank": "", "strnil": "", "absent": "",
	}
	for key, want := range cases {
		if got := TextField(body, key); got != want {
			t.Errorf("TextField(%q) = %q, 期望 %q", key, got, want)
		}
	}
}
