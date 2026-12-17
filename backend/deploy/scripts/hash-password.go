// 生成 bcrypt 密码哈希，供 gen-seed.mjs 的 ADMIN_PASSWORD_HASH 使用。
// 用法：cd backend && go run deploy/scripts/hash-password.go 新密码
//go:build ignore

package main

import (
	"fmt"
	"os"

	"golang.org/x/crypto/bcrypt"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("用法: go run deploy/scripts/hash-password.go <password>")
		os.Exit(1)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(os.Args[1]), bcrypt.DefaultCost)
	if err != nil {
		panic(err)
	}
	fmt.Println(string(hash))
}
