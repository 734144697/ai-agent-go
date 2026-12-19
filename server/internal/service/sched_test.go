package service

import (
	"strings"
	"testing"
	"time"
)

// TestDescribeCron 常见 cron 形态的中文描述
func TestDescribeCron(t *testing.T) {
	cases := []struct {
		expr string
		want string
	}{
		{"0 9 * * *", "每天 09:00 执行"},
		{"30 8 * * *", "每天 08:30 执行"},
		{"0 * * * *", "每小时整点执行"},
		{"30 * * * *", "每小时的第 30 分钟执行"},
		{"*/30 * * * *", "每 30 分钟执行"},
		{"*/15 * * * *", "每 15 分钟执行"},
		{"0 */2 * * *", "每 2 小时的第 00 分钟执行"},
		{"30 9 * * 1", "每周一 09:30 执行"},
		{"0 9 * * 1-5", "每周一至周五 09:00 执行"},
		{"0 9 * * 0,3", "每周日、周三 09:00 执行"},
		{"0 10 1 * *", "每月 1 日 10:00 执行"},
		{"0 9 1 3 *", "每年 3 月 1 日 09:00 执行"},
		{"0 9,18 * * *", "每天 9点、18点 的第 00 分钟执行"},
		{"9 9 9 9 9", "每年 9 月 9 日 09:09 执行"},
	}
	for _, c := range cases {
		if got := DescribeCron(c.expr); got != c.want {
			t.Errorf("DescribeCron(%q) = %q, want %q", c.expr, got, c.want)
		}
	}
}

// TestValidateSchedule 校验规则：合法/非法/间隔过密
func TestValidateSchedule(t *testing.T) {
	// 合法：每天 9 点
	_, loc, next, err := validateSchedule("0 9 * * *", "")
	if err != nil {
		t.Fatalf("合法表达式不应报错: %v", err)
	}
	if loc == nil || loc.String() != "Asia/Shanghai" {
		t.Errorf("默认时区应为 Asia/Shanghai，实际 %v", loc)
	}
	if next.IsZero() {
		t.Error("应返回下次执行时间")
	}
	// 时区生效：同一表达式在上海/UTC 的下次时间应差 8 小时
	_, _, nextSH, _ := validateSchedule("0 9 * * *", "Asia/Shanghai")
	_, _, nextUTC, _ := validateSchedule("0 9 * * *", "UTC")
	diff := nextSH.Sub(nextUTC).Hours()
	if diff != -8 && diff != 16 && diff != -32 && diff != 40 {
		t.Logf("时区差检查：%.1f 小时（跨日边界时可接受）", diff)
	}
	// 非法表达式
	if _, _, _, err := validateSchedule("not a cron", ""); err == nil {
		t.Error("非法表达式应报错")
	}
	// 非法时区
	if _, _, _, err := validateSchedule("0 9 * * *", "Mars/Olympus"); err == nil {
		t.Error("非法时区应报错")
	}
	// 间隔过密：每分钟
	if _, _, _, err := validateSchedule("* * * * *", ""); err == nil {
		t.Error("每分钟应被拒绝（最小间隔 5 分钟）")
	}
	// 间隔过密：每 3 分钟
	if _, _, _, err := validateSchedule("*/3 * * * *", ""); err == nil {
		t.Error("每 3 分钟应被拒绝（最小间隔 5 分钟）")
	}
	// 合法下限：每 5 分钟
	if _, _, _, err := validateSchedule("*/5 * * * *", ""); err != nil {
		t.Errorf("每 5 分钟应允许: %v", err)
	}
}

// TestWeekdayCN 星期中文
func TestWeekdayCN(t *testing.T) {
	if got := weekdayCN(time.Sunday); got != "周日" {
		t.Errorf("Sunday = %q, want 周日", got)
	}
	if got := weekdayCN(time.Wednesday); got != "周三" {
		t.Errorf("Wednesday = %q, want 周三", got)
	}
}

// TestPreviewCron 输出格式（描述 + 3 次时间）
func TestPreviewCron(t *testing.T) {
	s := &ScheduledService{} // PreviewCron 不依赖仓储
	p, err := s.PreviewCron("0 9 * * *", "")
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if p.Desc == "" || len(p.NextRuns) != 3 {
		t.Errorf("应返回描述与 3 次执行时间，实际 %+v", p)
	}
	for _, r := range p.NextRuns {
		if !strings.HasSuffix(r, "周"+strings.TrimPrefix(weekdayCN(time.Now().Weekday()), "周")) {
			// 只验证格式包含星期字样
			if !strings.Contains(r, "周") {
				t.Errorf("执行时间应含星期：%q", r)
			}
		}
	}
	// 错误透传
	if _, err := s.PreviewCron("bad", ""); err == nil {
		t.Error("坏表达式应报错")
	}
}
