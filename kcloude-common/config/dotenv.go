package config

import (
	"bufio"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// init 在任何服务读取配置之前加载 .env 文件。
// backend/.env.example 约定“复制为 backend/.env 并按需修改”，但服务此前只读进程环境变量，
// 照文档修改的 MYSQL_DSN / JWT_SECRET 会被静默忽略，服务继续以默认值运行。
//
// 规则：
//   - 已存在的环境变量（容器、systemd、启动脚本注入的）优先，.env 只补缺；
//   - 服务可能从模块目录、仓库根目录或 backend/ 目录启动，因此从当前目录逐级向上查找
//     <目录>/.env 与 <目录>/backend/.env，取第一个存在的文件；
//   - go test 的测试进程不加载，避免本地 .env 影响测试结果。
func init() {
	if strings.HasSuffix(filepath.Base(os.Args[0]), ".test") {
		return
	}
	path := ""
	for _, candidate := range dotEnvCandidates() {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			path = candidate
			break
		}
	}
	if path == "" {
		return
	}
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()
	entries, skipped := parseDotEnv(file)
	for _, line := range skipped {
		log.Printf("[config] %s:%d 无法解析，已忽略", path, line)
	}
	if applied := applyDotEnv(entries); len(applied) > 0 {
		// 只记录变量名，绝不输出取值（.env 里是密钥）。
		log.Printf("[config] 已从 %s 加载环境变量: %s（进程中已存在的变量优先）", path, strings.Join(applied, ", "))
	}
}

// applyDotEnv 把条目写入进程环境，返回实际写入的变量名；进程里已经存在的变量不被覆盖。
func applyDotEnv(entries []dotEnvEntry) []string {
	applied := make([]string, 0, len(entries))
	for _, e := range entries {
		if _, exists := os.LookupEnv(e.key); exists {
			continue
		}
		if err := os.Setenv(e.key, e.value); err == nil {
			applied = append(applied, e.key)
		}
	}
	return applied
}

// dotEnvCandidates 返回按优先级排列的 .env 候选路径：从当前目录逐级向上（最多 4 层），
// 每层先看 <目录>/.env，再看文档约定的 <目录>/backend/.env。
func dotEnvCandidates() []string {
	dir, err := os.Getwd()
	if err != nil {
		return nil
	}
	out := make([]string, 0, 8)
	for i := 0; i < 4; i++ {
		out = append(out, filepath.Join(dir, ".env"), filepath.Join(dir, "backend", ".env"))
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return out
}

type dotEnvEntry struct {
	key   string
	value string
}

// parseDotEnv 解析 KEY=VALUE 形式的 .env 文件，返回按文件顺序排列的条目以及无法解析的行号。
// 支持：空行、# 注释、行内注释、export 前缀、单引号（原样）与双引号（支持 \n \" \\ 转义）。
func parseDotEnv(r io.Reader) (entries []dotEnvEntry, skipped []int) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		key, value, state := parseDotEnvLine(scanner.Text())
		switch state {
		case dotEnvOK:
			entries = append(entries, dotEnvEntry{key: key, value: value})
		case dotEnvMalformed:
			skipped = append(skipped, lineNo)
		}
	}
	return entries, skipped
}

type dotEnvState int

const (
	dotEnvSkip      dotEnvState = iota // 空行或注释
	dotEnvMalformed                    // 不是合法的 KEY=VALUE
	dotEnvOK
)

// validEnvKey 校验变量名：字母或下划线开头，其余为字母、数字、下划线。
func validEnvKey(key string) bool {
	if key == "" {
		return false
	}
	for i, r := range key {
		isLetter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		switch {
		case isLetter || r == '_':
		case r >= '0' && r <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

func parseDotEnvLine(raw string) (string, string, dotEnvState) {
	line := strings.TrimSpace(raw)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", dotEnvSkip
	}
	// 兼容 shell 写法的 export KEY=VALUE
	if strings.HasPrefix(line, "export ") || strings.HasPrefix(line, "export\t") {
		line = strings.TrimSpace(line[len("export"):])
	}
	eq := strings.Index(line, "=")
	if eq < 0 {
		return "", "", dotEnvMalformed
	}
	key := strings.TrimSpace(line[:eq])
	if !validEnvKey(key) {
		return "", "", dotEnvMalformed
	}
	value := strings.TrimSpace(line[eq+1:])
	if value != "" {
		if quote := value[0]; quote == '"' || quote == '\'' {
			if end := findClosingQuote(value, rune(quote)); end > 0 {
				inner := value[1:end]
				if quote == '"' {
					inner = strings.NewReplacer(`\n`, "\n", `\r`, "\r", `\"`, `"`, `\\`, `\`).Replace(inner)
				}
				return key, inner, dotEnvOK
			}
			// 引号未闭合：按原文处理，交给下面的行内注释规则。
		}
	}
	// 不带引号时，“空白 + #”之后的内容是行内注释；紧贴取值的 #（如密码里）属于取值。
	if i := strings.Index(value, " #"); i >= 0 {
		value = strings.TrimSpace(value[:i])
	}
	if i := strings.Index(value, "\t#"); i >= 0 {
		value = strings.TrimSpace(value[:i])
	}
	return key, value, dotEnvOK
}

// findClosingQuote 返回与首字符配对的闭合引号下标（双引号内的 \" 不算闭合）；未找到返回 -1。
func findClosingQuote(value string, quote rune) int {
	escaped := quote == '"'
	for i := 1; i < len(value); i++ {
		if escaped && value[i] == '\\' {
			i++
			continue
		}
		if rune(value[i]) == quote {
			return i
		}
	}
	return -1
}
