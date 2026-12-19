package handler

import "testing"

// attach 回放与实时续传的去重依赖 seqOf 正确解析事件 JSON
func TestSeqOf(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{`{"event":"delta","content":"你","seq":7}`, 7},
		{`{"event":"thinking","seq":1}`, 1},
		{`{"event":"start","taskId":"123"}`, 0}, // api 合成事件无 seq：不去重
		{`{"seq":"3"}`, 0},                      // 字符串 seq 视为无
		{`not-json`, 0},                         // 解析失败：不去重（宁可重复不可丢失）
		{`{"seq":0}`, 0},
	}
	for _, c := range cases {
		if got := seqOf(c.in); got != c.want {
			t.Errorf("seqOf(%s) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestIsTerminalEvent(t *testing.T) {
	for _, ev := range []string{
		`{"event":"done","content":"x"}`,
		`{"event":"error","message":"x"}`,
		`{"event":"cancelled"}`,
	} {
		if !isTerminalEvent(ev) {
			t.Errorf("%s 应为终态事件", ev)
		}
	}
	for _, ev := range []string{
		`{"event":"delta","content":"x"}`,
		`{"event":"file","file":{}}`,
		`{"event":"start","taskId":"1"}`,
		`{}`,
	} {
		if isTerminalEvent(ev) {
			t.Errorf("%s 不应为终态事件", ev)
		}
	}
}
