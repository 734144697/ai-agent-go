package service

import "testing"

func TestIsResetCommand(t *testing.T) {
	yes := []string{
		"清空上下文", " 清空上下文 ", "清空上下文。", "/清空上下文",
		"清除上下文", "重置对话", "重新开始", "新对话", "重置", "清空",
	}
	for _, s := range yes {
		if !IsResetCommand(s) {
			t.Errorf("IsResetCommand(%q) 应为 true", s)
		}
	}
	no := []string{
		"", "帮我清空上下文里的重复项", "怎么清空上下文啊？我想知道方法",
		"重置一下我的密码", "清空数据库表", "新对话功能怎么用",
		"请把我们刚才聊的内容总结一下",
	}
	for _, s := range no {
		if IsResetCommand(s) {
			t.Errorf("IsResetCommand(%q) 应为 false", s)
		}
	}
}
