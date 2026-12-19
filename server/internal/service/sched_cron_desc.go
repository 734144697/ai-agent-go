package service

import (
	"fmt"
	"strings"
)

/*
 * DescribeCron：cron 表达式 → 中文描述（防误配：确认/预览时人能读懂）。
 * 覆盖常见形态，未覆盖的兜底返回原表达式。
 * 仅 5 字段标准格式（分 时 日 月 周），与 cronParser 一致。
 */

var weekdayNames = []string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}

// DescribeCron 生成 cron 的中文描述
func DescribeCron(expr string) string {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return expr
	}
	minute, hour, dom, month, dow := fields[0], fields[1], fields[2], fields[3], fields[4]

	// 每分钟 / 每 N 分钟
	if isAll(hour) && isAll(dom) && isAll(month) && isAll(dow) {
		if isAll(minute) {
			return "每分钟执行"
		}
		if n, ok := stepOf(minute); ok {
			return fmt.Sprintf("每 %d 分钟执行", n)
		}
	}
	// 每小时（整点/每 N 小时）
	if isAll(dom) && isAll(month) && isAll(dow) {
		if !isAll(minute) && !isAll(hour) {
			if n, ok := stepOf(hour); ok {
				return fmt.Sprintf("每 %d 小时的第 %s 分钟执行", n, pad2(minute))
			}
			if isSingle(hour) {
				return fmt.Sprintf("每天 %s:%s 执行", pad2(hour), pad2(minute))
			}
			if isList(hour) {
				return fmt.Sprintf("每天 %s 的第 %s 分钟执行", joinHours(hour), pad2(minute))
			}
		}
		if isAll(minute) && isAll(hour) {
			return "每小时执行"
		}
		// 每小时的固定分钟（hour=*，minute 单值）
		if isAll(hour) && isSingle(minute) {
			if minute == "0" {
				return "每小时整点执行"
			}
			return fmt.Sprintf("每小时的第 %s 分钟执行", pad2(minute))
		}
	}
	// 每周（dow 非空）
	if !isAll(dow) && isAll(dom) && isAll(month) {
		if isSingle(minute) || isAll(minute) {
			days := joinDays(dow)
			if isSingle(hour) || isAll(hour) {
				return fmt.Sprintf("每%s %s:%s 执行", days, pad2(hour), pad2(minute))
			}
			return fmt.Sprintf("每%s执行", days)
		}
	}
	// 每月（dom 非空）
	if !isAll(dom) && isAll(month) && isAll(dow) && isSingle(minute) && isSingle(hour) {
		return fmt.Sprintf("每月 %s 日 %s:%s 执行", dom, pad2(hour), pad2(minute))
	}
	// 每年（month 非空）
	if !isAll(month) && isSingle(minute) && isSingle(hour) {
		return fmt.Sprintf("每年 %s 月 %s 日 %s:%s 执行", month, dom, pad2(hour), pad2(minute))
	}
	// 每天兜底
	if isAll(dom) && isAll(month) && isAll(dow) && isSingle(minute) && isSingle(hour) {
		return fmt.Sprintf("每天 %s:%s 执行", pad2(hour), pad2(minute))
	}
	return expr
}

// isAll "*"
func isAll(f string) bool { return f == "*" }

// isSingle 单值（数字）
func isSingle(f string) bool {
	for _, c := range f {
		if c < '0' || c > '9' {
			return false
		}
	}
	return f != ""
}

// isList 逗号列表
func isList(f string) bool { return strings.Contains(f, ",") }

// stepOf "*/n" → n
func stepOf(f string) (int, bool) {
	if !strings.HasPrefix(f, "*/") {
		return 0, false
	}
	n := 0
	for _, c := range f[2:] {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, n > 0
}

// pad2 补零到两位（"9" → "09"）
func pad2(s string) string {
	if len(s) == 1 {
		return "0" + s
	}
	return s
}

// joinDays dow 列表/区间 → "周一、周三" / "周一至周五"
func joinDays(dow string) string {
	// 区间（1-5）
	if i := strings.IndexByte(dow, '-'); i > 0 {
		var from, to int
		if _, err1 := fmt.Sscanf(dow[:i], "%d", &from); err1 == nil {
			if _, err2 := fmt.Sscanf(dow[i+1:], "%d", &to); err2 == nil {
				if from >= 0 && from <= 7 && to >= 0 && to <= 7 && from < to {
					if from == 7 {
						from = 0
					}
					if to == 7 {
						to = 0
					}
					return weekdayNames[from] + "至" + weekdayNames[to]
				}
			}
		}
	}
	parts := strings.Split(dow, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "*" {
			out = append(out, "天")
			continue
		}
		var n int
		if _, err := fmt.Sscanf(p, "%d", &n); err == nil && n >= 0 && n <= 7 {
			if n == 7 {
				n = 0 // 0 和 7 都是周日
			}
			out = append(out, weekdayNames[n])
		} else {
			out = append(out, p)
		}
	}
	return strings.Join(out, "、")
}

// joinHours 小时列表 → "9点、18点"
func joinHours(hours string) string {
	parts := strings.Split(hours, ",")
	for i := range parts {
		parts[i] = parts[i] + "点"
	}
	return strings.Join(parts, "、")
}
