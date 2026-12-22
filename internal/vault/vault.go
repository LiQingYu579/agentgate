// Package vault 负责加密保存在数据库里的 SSH 密码和私钥。
//
// 做法：AES-256-GCM。主密钥来自环境变量，不进数据库，所以只拿到数据库文件
// 的人解不开凭据。每次加密用新的随机 nonce，并且把"这条密文属于哪一行"作为
// 附加数据（AAD）一起认证：把 A 主机的密文复制到 B 主机那一行，解密会直接失败。
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// KeySize 是主密钥长度（AES-256 需要 32 字节）。
const KeySize = 32

// HostAAD 把密文绑定到主机所在的行。
func HostAAD(id int64) []byte { return []byte(fmt.Sprintf("agentgate:host-secret:%d", id)) }

const PushKeyAAD = "agentgate:vapid-private"

type Vault struct {
	aead cipher.AEAD
}

// New 用 32 字节主密钥创建 Vault。
func New(key []byte) (*Vault, error) {
	if len(key) != KeySize {
		return nil, errors.New("vault: 主密钥必须是 32 字节")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Vault{aead: aead}, nil
}

// Seal 加密 plaintext，返回 nonce||密文。aad 不加密，但被认证。
func (v *Vault) Seal(plaintext, aad []byte) ([]byte, error) {
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return v.aead.Seal(nonce, nonce, plaintext, aad), nil
}

// Open 解密 Seal 的结果；密钥不对、数据被改、aad 不匹配都会失败。
func (v *Vault) Open(sealed, aad []byte) ([]byte, error) {
	n := v.aead.NonceSize()
	if len(sealed) < n+v.aead.Overhead() {
		return nil, errors.New("vault: 密文太短")
	}
	pt, err := v.aead.Open(nil, sealed[:n], sealed[n:], aad)
	if err != nil {
		return nil, errors.New("vault: 无法解密（主密钥不对或数据被篡改）")
	}
	return pt, nil
}

// GenerateKey 生成一个新的主密钥，以 base64 文本返回，方便放进环境变量。
func GenerateKey() (string, error) {
	k := make([]byte, KeySize)
	if _, err := rand.Read(k); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(k), nil
}

// ParseKey 解析 GenerateKey 生成的文本。
func ParseKey(s string) ([]byte, error) {
	k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil, errors.New("vault: 主密钥不是合法的 base64")
	}
	if len(k) != KeySize {
		return nil, errors.New("vault: 主密钥解码后必须是 32 字节")
	}
	return k, nil
}
