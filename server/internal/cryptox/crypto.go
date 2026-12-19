package cryptox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
)

/*
 * cryptox：敏感字段加密（MCP 连接凭证、模型 api_key）。
 * AES-256-GCM；密钥由调用方注入（ENCRYPT_KEY，回退 JWT_SECRET，见 config），
 * 派生方式 sha256。密文格式 base64("v1:" + nonce(12B) + ciphertext)。
 * v1 前缀留作后续算法升级的版本标记。
 */

// Cipher AES-GCM 加解密器
type Cipher struct {
	aead cipher.AEAD
}

// New 按密钥字符串构造（任意长度，内部 sha256 派生 32 字节 AES-256 密钥）
func New(key string) (*Cipher, error) {
	sum := sha256.Sum256([]byte(key))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Cipher{aead: aead}, nil
}

// Encrypt 加密为 base64 密文；空串原样返回（未配置密钥的字段不加密存空）
func (c *Cipher) Encrypt(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("cryptox: 生成 nonce 失败: %w", err)
	}
	sealed := c.aead.Seal(nil, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(append([]byte("v1:"), append(nonce, sealed...)...)), nil
}

// Decrypt 解密；空串原样返回；非本格式/解密失败返回错误
func (c *Cipher) Decrypt(ciphertext string) (string, error) {
	if ciphertext == "" {
		return "", nil
	}
	raw, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		return "", fmt.Errorf("cryptox: 密文 base64 解码失败: %w", err)
	}
	if !strings.HasPrefix(string(raw), "v1:") {
		return "", errors.New("cryptox: 未知密文版本")
	}
	raw = raw[3:]
	ns := c.aead.NonceSize()
	if len(raw) < ns {
		return "", errors.New("cryptox: 密文长度不合法")
	}
	plain, err := c.aead.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", fmt.Errorf("cryptox: 解密失败: %w", err)
	}
	return string(plain), nil
}
