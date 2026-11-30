// Package auth 处理登录密码和登录限速。
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// argon2id 参数：64 MiB 内存、3 轮、2 线程。故意让一次计算花几十毫秒，
// 这样数据库泄露后，攻击者暴力猜密码的成本很高。
const (
	argonTime    = 3
	argonMemory  = 64 * 1024
	argonThreads = 2
	argonKeyLen  = 32
	saltLen      = 16
)

var b64 = base64.RawStdEncoding

// HashPassword 返回自描述格式的哈希：$argon2id$v=19$m=..,t=..,p=..$盐$哈希
// 把参数写进结果里，将来调大参数时，旧哈希仍然能校验。
func HashPassword(password string) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	h := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads, b64.EncodeToString(salt), b64.EncodeToString(h)), nil
}

// CheckPassword 用恒定时间比较，避免通过响应时间猜出哈希。
func CheckPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var mem, iters uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &iters, &threads); err != nil {
		return false
	}
	// 防止被篡改的数据库让我们分配巨量内存。
	if mem == 0 || mem > 1<<20 || iters == 0 || iters > 20 || threads == 0 {
		return false
	}
	salt, err := b64.DecodeString(parts[4])
	if err != nil {
		return false
	}
	want, err := b64.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, iters, mem, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// dummyHash 用于"用户名不存在"时也算一次哈希，让两种失败耗时相同，
// 防止攻击者通过响应快慢判断某个用户名是否存在。
var dummyHash, _ = HashPassword("agentgate-dummy-password")

// CheckDummy 做一次和真实校验一样耗时的计算，结果总是 false。
func CheckDummy(password string) bool {
	CheckPassword(password, dummyHash)
	return false
}
