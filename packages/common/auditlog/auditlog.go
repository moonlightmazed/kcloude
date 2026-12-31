package auditlog

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var sensitiveKeys = map[string]bool{
	"credentials": true, "password": true, "token": true, "secret": true,
	"privatekey": true, "certificate": true, "spkey": true, "spcert": true,
	"oauthcredential": true, "serviceaccountcredential": true, "applicationsecret": true,
	"authorization": true, "cookie": true, "set-cookie": true, "x-internal-token": true,
	"x-gateway-auth": true, "passwordenc": true, "mfasecretenc": true, "secretdata": true,
}

func IsSensitiveKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	if sensitiveKeys[lower] {
		return true
	}
	if strings.HasPrefix(lower, "x-api-") || strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") {
		return true
	}
	return false
}

// RedactValue recursively replaces values whose key is sensitive.
func RedactValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if IsSensitiveKey(key) {
				out[key] = "***"
				continue
			}
			out[key] = RedactValue(item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = RedactValue(item)
		}
		return out
	default:
		return value
	}
}

// RedactBody parses a JSON body and redacts sensitive fields. Non-JSON bodies
// are returned as-is (possibly truncated by the caller).
func RedactBody(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return string(raw)
	}
	return RedactValue(decoded)
}

// RedactHeaders returns a redacted copy of HTTP headers.
func RedactHeaders(headers http.Header) map[string]string {
	out := map[string]string{}
	for key, values := range headers {
		if IsSensitiveKey(key) {
			out[key] = "***"
			continue
		}
		out[key] = strings.Join(values, ", ")
	}
	return out
}

// SanitizeEntry redacts a complete audit event before persistence/forwarding.
func SanitizeEntry(entry map[string]any) map[string]any {
	if entry == nil {
		return map[string]any{}
	}
	redacted := RedactValue(entry).(map[string]any)
	if raw, ok := entry["requestBody"]; ok {
		if text, isString := raw.(string); isString {
			redacted["requestBody"] = RedactBody([]byte(text))
		}
	}
	if raw, ok := entry["responseBody"]; ok {
		if text, isString := raw.(string); isString {
			redacted["responseBody"] = RedactBody([]byte(text))
		}
	}
	return redacted
}

// WriteRotatingFile appends a line to path, rotating when the file exceeds
// maxSizeBytes and cleaning backups older than maxAgeDays or beyond maxBackups.
func WriteRotatingFile(path string, line []byte, maxSizeBytes int64, maxBackups, maxAgeDays int) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if maxSizeBytes <= 0 {
		maxSizeBytes = 100 * 1024 * 1024
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if info, err := os.Stat(path); err == nil && info.Size()+int64(len(line)) > maxSizeBytes {
		if err := rotateAuditFile(path, maxBackups, maxAgeDays); err != nil {
			return err
		}
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.Write(line); err != nil {
		return err
	}
	if len(line) == 0 || line[len(line)-1] != '\n' {
		_, err = file.Write([]byte("\n"))
	}
	cleanupOldAuditFiles(path, maxBackups, maxAgeDays)
	return err
}

func rotateAuditFile(path string, maxBackups, maxAgeDays int) error {
	if maxBackups <= 0 {
		maxBackups = 10
	}
	// Shift .N backups up, dropping the oldest.
	for i := maxBackups; i >= 1; i-- {
		src := fmt.Sprintf("%s.%d", path, i-1)
		if i == 1 {
			src = path
		}
		dst := fmt.Sprintf("%s.%d", path, i)
		if i == maxBackups {
			_ = os.Remove(dst)
		}
		if _, err := os.Stat(src); err == nil {
			_ = os.Rename(src, dst)
		}
	}
	cleanupOldAuditFiles(path, maxBackups, maxAgeDays)
	return nil
}

func cleanupOldAuditFiles(path string, maxBackups, maxAgeDays int) {
	matches, _ := filepath.Glob(path + ".*")
	if len(matches) == 0 {
		return
	}
	type fileInfo struct {
		path    string
		modTime time.Time
		index   int
	}
	files := make([]fileInfo, 0, len(matches))
	for _, match := range matches {
		info, err := os.Stat(match)
		if err != nil {
			continue
		}
		index := 0
		_, _ = fmt.Sscanf(strings.TrimPrefix(match, path+"."), "%d", &index)
		files = append(files, fileInfo{path: match, modTime: info.ModTime(), index: index})
	}
	cutoff := time.Now().AddDate(0, 0, -maxAgeDays)
	for _, file := range files {
		if maxAgeDays > 0 && file.modTime.Before(cutoff) {
			_ = os.Remove(file.path)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].modTime.After(files[j].modTime) })
	kept := 0
	for _, file := range files {
		if _, err := os.Stat(file.path); err != nil {
			continue
		}
		kept++
		if maxBackups > 0 && kept > maxBackups {
			_ = os.Remove(file.path)
		}
	}
}
