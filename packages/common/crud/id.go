package crud

import (
	"crypto/rand"
	"fmt"
	"strings"
	"time"
)

// GenerateID 为只追加的台账类记录（工单、账单、运维记录等）生成可读且唯一的编号，
// 形如 TK-20261221-043500-7f3a9c1e：前缀 + 生成时刻 + 随机后缀。
//
// 这类记录的唯一键建立在编号上（NameField = id），而创建入口并不要求用户填写编号。
// 编号缺失时所有记录的 name 列都是空串，第二条记录就会触发唯一键冲突。
// 随机后缀取 32 位：同一秒内生成 2000 个编号时发生碰撞的期望约为 0.0005
// （16 位时期望约 30 次，批量写入会撞唯一键）。编号按字典序排列即按秒级时间排列，
// 可以直接用作默认排序字段；同一秒内的先后顺序不保证。
func GenerateID(prefix string) string {
	suffix := make([]byte, 4)
	if _, err := rand.Read(suffix); err != nil {
		// 随机源不可用：退化为纳秒时间戳的低 32 位，同一进程内仍然不会重复。
		n := uint32(time.Now().UnixNano())
		suffix[0], suffix[1], suffix[2], suffix[3] = byte(n>>24), byte(n>>16), byte(n>>8), byte(n)
	}
	return fmt.Sprintf("%s-%s-%x", prefix, time.Now().Format("20060102-150405"), suffix)
}

// TextField 返回记录/请求体中某个字段的文本值；nil、空串与 “<nil>” 一律视为未填写。
func TextField(body map[string]any, key string) string {
	v, ok := body[key]
	if !ok || v == nil {
		return ""
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	if s == "<nil>" {
		return ""
	}
	return s
}
