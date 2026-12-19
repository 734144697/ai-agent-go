package service

import (
	"testing"

	"ai-agent-go/server/internal/cryptox"
)

func newTestCipher(t *testing.T) (*cryptox.Cipher, error) {
	t.Helper()
	return cryptox.New("test-key")
}

// Skill frontmatter 解析（zip 上传预览依赖）
func TestParseFrontmatter(t *testing.T) {
	content := `---
name: 数据分析技能
description: 一个会分析数据的技能
---

# 使用说明
按步骤执行。`
	fm := ParseFrontmatter(content)
	if fm.Name != "数据分析技能" || fm.Description != "一个会分析数据的技能" {
		t.Fatalf("unexpected frontmatter: %+v", fm)
	}
}

func TestParseFrontmatter_NoBlock(t *testing.T) {
	if fm := ParseFrontmatter("没有 frontmatter"); fm.Name != "" || fm.Description != "" {
		t.Fatalf("should be empty: %+v", fm)
	}
}

func TestCryptoxRoundTrip(t *testing.T) {
	c, err := newTestCipher(t)
	if err != nil {
		t.Fatal(err)
	}
	plain := "sk-test-12345"
	enc, err := c.Encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	if enc == plain {
		t.Fatal("ciphertext must differ")
	}
	got, err := c.Decrypt(enc)
	if err != nil || got != plain {
		t.Fatalf("round trip failed: %q %v", got, err)
	}
}
