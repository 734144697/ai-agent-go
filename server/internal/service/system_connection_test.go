package service

import (
	"strings"
	"testing"

	"ai-agent-go/server/internal/model"
)

/*
 * 系统连接服务测试：入参校验 + DTO 密码脱敏（纯函数，不依赖 DB）。
 */

func TestValidateConnReq(t *testing.T) {
	s := &SystemConnectionService{}
	cases := []struct {
		name     string
		req      ConnReq
		creating bool
		wantErr  string
	}{
		{"创建-完整", ConnReq{Name: "OA", URL: "https://oa.example.com", Username: "u", Password: "p"}, true, ""},
		{"创建-无密码", ConnReq{Name: "OA", URL: "https://oa.example.com", Username: "u"}, true, "请填写登录密码"},
		{"更新-密码留空合法", ConnReq{Name: "OA", URL: "https://oa.example.com", Username: "u"}, false, ""},
		{"无名称", ConnReq{URL: "https://x.com", Username: "u", Password: "p"}, true, "请填写系统名称"},
		{"无账号", ConnReq{Name: "OA", URL: "https://x.com", Password: "p"}, true, "请填写登录账号"},
		{"非http协议", ConnReq{Name: "OA", URL: "ftp://x.com", Username: "u", Password: "p"}, true, "必须以 http"},
		{"file协议拒绝", ConnReq{Name: "OA", URL: "file:///etc/passwd", Username: "u", Password: "p"}, true, "必须以 http"},
		{"登录页非http", ConnReq{Name: "OA", URL: "https://x.com", LoginURL: "javascript:alert(1)", Username: "u", Password: "p"}, true, "必须以 http"},
		{"名称前后空白", ConnReq{Name: "  ", URL: "https://x.com", Username: "u", Password: "p"}, true, "请填写系统名称"},
	}
	for _, c := range cases {
		err := s.validateReq(c.req, c.creating)
		if c.wantErr == "" {
			if err != nil {
				t.Errorf("%s: 不应报错，得到 %v", c.name, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.wantErr) {
			t.Errorf("%s: 应报错含 %q，得到 %v", c.name, c.wantErr, err)
		}
	}
}

func TestFillConnHasPassword(t *testing.T) {
	list := []model.SystemConnection{
		{PasswordEnc: "v1:xxx"},
		{PasswordEnc: ""},
	}
	fillConnHasPassword(list)
	if !list[0].HasPassword || list[1].HasPassword {
		t.Errorf("HasPassword 填充不正确: %v %v", list[0].HasPassword, list[1].HasPassword)
	}
	// PasswordEnc 永不出库由 json:"-" 保证；此处验证结构体序列化不含密文值
	raw := string(mustJSON(list[0]))
	if strings.Contains(raw, "v1:xxx") || strings.Contains(raw, "PasswordEnc") {
		t.Errorf("JSON 序列化泄漏了密码字段: %s", raw)
	}
}
