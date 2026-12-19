package task

import (
	"testing"

	"ai-agent-go/server/internal/model"
)

func TestSplitLastUser(t *testing.T) {
	msgs := []model.Message{
		{ID: 1, Role: model.RoleUser, Content: "q1"},
		{ID: 2, Role: model.RoleAssistant, Content: "a1"},
		{ID: 3, Role: model.RoleUser, Content: "q2"},
	}
	last, history := splitLastUser(msgs)
	if last == nil || last.ID != 3 || len(history) != 2 {
		t.Fatalf("splitLastUser basic: last=%v historyLen=%d", last, len(history))
	}

	// 无 user 消息
	nop, rest := splitLastUser([]model.Message{{ID: 1, Role: model.RoleAssistant}})
	if nop != nil || len(rest) != 1 {
		t.Errorf("no user msg: nop=%v rest=%d", nop, len(rest))
	}

	// 空列表
	if nop2, rest2 := splitLastUser(nil); nop2 != nil || rest2 != nil {
		t.Errorf("empty list should return nils")
	}
}

func TestIgnoreArtifactPath(t *testing.T) {
	ignored := []string{
		"/workspace/uploads/123/a.xlsx",
		"/workspace/.transcript.md",
		"/workspace/.hidden",
		"/workspace/report/.DS_Store",
	}
	for _, p := range ignored {
		if !ignoreArtifactPath(p) {
			t.Errorf("%s should be ignored", p)
		}
	}
	kept := []string{"/workspace/report.csv", "/workspace/out/chart.png"}
	for _, p := range kept {
		if ignoreArtifactPath(p) {
			t.Errorf("%s should NOT be ignored", p)
		}
	}
}

func TestGinH(t *testing.T) {
	h := ginH(model.MessageFileView{FileID: 42, Name: "a.csv", Size: 10, Mime: "text/csv"})
	if h["fileId"] != "42" || h["name"] != "a.csv" || h["size"] != int64(10) {
		t.Errorf("ginH = %+v", h)
	}
}

// 段聚合：思考在正文/工具后另起一段（Codex 式分段），工具结果回填最近同名未完成段
func TestSegAggregator(t *testing.T) {
	a := newSegAggregator()

	// 第一轮：思考 → 工具 → 工具完成
	a.addThinking("想一")
	a.addThinking("想二")
	a.addTool("execute", `{"command":"ls"}`)
	a.endTool("execute", "file1\nfile2")

	// 第二轮：新思考段（不并入第一段）→ 工具（未完成）
	a.addThinking("再想想")
	a.addTool("write_file", `{"file_path":"a.md"}`)
	a.endTool("read_file", "other result") // 无匹配 start：补完成态段

	segs := a.segs
	wantShape := []struct {
		typ, name, status string
	}{
		{segThinking, "", ""},
		{segTool, "execute", segStatusSuccess},
		{segThinking, "", ""},
		{segTool, "write_file", segStatusRunning},
		{segTool, "read_file", segStatusSuccess},
	}
	if len(segs) != len(wantShape) {
		t.Fatalf("segments = %+v", segs)
	}
	for i, w := range wantShape {
		if segs[i].Type != w.typ || (w.name != "" && segs[i].Name != w.name) || segs[i].Status != w.status {
			t.Errorf("seg[%d] = %+v, want type=%s name=%s status=%s", i, segs[i], w.typ, w.name, w.status)
		}
	}
	if segs[0].Content != "想一想二" || segs[2].Content != "再想想" {
		t.Errorf("thinking content = %+v", segs)
	}
	if segs[1].Result != "file1\nfile2" {
		t.Errorf("execute result = %q", segs[1].Result)
	}

	// 取消：仍在执行的段置 cancelled
	a.markCancelled()
	if a.segs[3].Status != segStatusCancelled {
		t.Errorf("write_file 应为 cancelled，got %s", a.segs[3].Status)
	}
	if a.segs[4].Status != segStatusSuccess {
		t.Errorf("read_file 不应被改动，got %s", a.segs[4].Status)
	}

	// 旧格式双写：只取 tool 段
	legacy := legacyToolRecords(a.segs)
	if len(legacy) != 3 || legacy[0].Name != "execute" || legacy[2].Result != "other result" {
		t.Errorf("legacyToolRecords = %+v", legacy)
	}
}
