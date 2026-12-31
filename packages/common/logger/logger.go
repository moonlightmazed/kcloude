// Package logger 提供统一的日志入口，行为与标准库 log 保持一致。
package logger

import "log"

// Printf 输出普通日志。
func Printf(format string, args ...any) { log.Printf(format, args...) }

// Infof 输出信息日志。
func Infof(format string, args ...any) { log.Printf(format, args...) }

// Warnf 输出警告日志。
func Warnf(format string, args ...any) { log.Printf(format, args...) }

// Errorf 输出错误日志。
func Errorf(format string, args ...any) { log.Printf(format, args...) }

// Fatalf 输出错误日志并退出进程。
func Fatalf(format string, args ...any) { log.Fatalf(format, args...) }

// Fatal 输出错误日志并退出进程。
func Fatal(v ...any) { log.Fatal(v...) }
