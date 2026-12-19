package channel

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
)

// fakeChannelRepo 最小实现（只关心 UpdateWxID 调用）
type fakeChannelRepo struct {
	mu     sync.Mutex
	wxByID map[model.ID]string
}

func (f *fakeChannelRepo) GetByUserType(ctx context.Context, userID model.ID, t string) (*model.AssistantChannel, error) {
	return nil, nil
}
func (f *fakeChannelRepo) ListByType(ctx context.Context, t string) ([]model.AssistantChannel, error) {
	return nil, nil
}
func (f *fakeChannelRepo) Upsert(ctx context.Context, row *model.AssistantChannel) error { return nil }
func (f *fakeChannelRepo) UpdateStatus(ctx context.Context, id model.ID, t, status, qr, errMsg string) error {
	return nil
}
func (f *fakeChannelRepo) UpdateWxID(ctx context.Context, userID model.ID, channelType, wxID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.wxByID == nil {
		f.wxByID = map[model.ID]string{}
	}
	f.wxByID[userID] = wxID
	return nil
}

func newTestManager(repo repository.AssistantChannelRepository) *WeChatManager {
	return &WeChatManager{
		Channels: repo,
		log:      slog.New(slog.NewTextHandler(&strings.Builder{}, nil)),
		bots:     map[model.ID]*runningBot{},
	}
}

// TestAcceptSender wxid 学习锁定：首条消息学习来源，此后仅放行同一来源
func TestAcceptSender(t *testing.T) {
	repo := &fakeChannelRepo{}
	m := newTestManager(repo)
	m.bots[1] = &runningBot{orgID: 1, phase: phaseRun}

	const self = "o9cq809Fxg_IoTbVE4MHXK7qvfcA@im.wechat"

	// 首条消息：学习 + 放行 + 落库
	if !m.acceptSender(1, self) {
		t.Fatal("首条消息应被放行")
	}
	if m.bots[1].wxID != self {
		t.Fatalf("应学习到 wxid，实际 %q", m.bots[1].wxID)
	}
	if repo.wxByID[1] != self {
		t.Fatalf("wxid 应落库，实际 %q", repo.wxByID[1])
	}
	// 同来源后续消息：放行，不重复落库路径（幂等）
	if !m.acceptSender(1, self) {
		t.Fatal("同来源消息应被放行")
	}
	// 其他来源：拒绝
	if m.acceptSender(1, "wxid_other@im.wechat") {
		t.Fatal("非绑定来源应被拒绝")
	}

	// bot 不存在（已断开）：拒绝
	delete(m.bots, 1)
	if m.acceptSender(1, self) {
		t.Fatal("bot 已停止应拒绝")
	}
}

// TestAcceptSenderRelearn 重新绑定后重新学习：wxid 变化也要放行（新生命周期）
func TestAcceptSenderRelearn(t *testing.T) {
	m := newTestManager(&fakeChannelRepo{})
	m.bots[1] = &runningBot{orgID: 1, phase: phaseRun}

	const (
		oldWx = "old@im.wechat"
		newWx = "new@im.wechat"
	)
	if !m.acceptSender(1, oldWx) {
		t.Fatal("首条消息应被放行")
	}
	// 断开重连（新生命周期，wxID 清零重新学习）
	m.bots[1] = &runningBot{orgID: 1, phase: phaseRun}
	if !m.acceptSender(1, newWx) {
		t.Fatal("重新绑定后新 wxid 应被放行")
	}
	if m.bots[1].wxID != newWx {
		t.Fatalf("应重新学习 wxid，实际 %q", m.bots[1].wxID)
	}
}

func TestSplitWeChatText(t *testing.T) {
	// 短文本不分段
	if got := SplitWeChatText("你好"); len(got) != 1 || got[0] != "你好" {
		t.Errorf("短文本应原样返回: %v", got)
	}
	// 空文本
	if got := SplitWeChatText("   "); got != nil {
		t.Errorf("空文本应返回 nil: %v", got)
	}
	// 超长文本：分段且每段不超上限
	long := strings.Repeat("字", 5000)
	got := SplitWeChatText(long)
	if len(got) != 3 {
		t.Errorf("5000 字应分 3 段，实际 %d 段", len(got))
	}
	for i, seg := range got {
		if len([]rune(seg)) > weChatSegmentRunes {
			t.Errorf("第 %d 段超长: %d 字符", i, len([]rune(seg)))
		}
	}
	if n := len([]rune(strings.Join(got, ""))); n != 5000 {
		t.Errorf("分段后总长度应不变，实际 %d", n)
	}
	// 换行处优先断开（每段结尾都是完整行，下一段从行首开始，不会把一行劈成两半）
	withLines := strings.Repeat("a\n", 1000) // 2000 字符，1000 行
	got = SplitWeChatText(withLines)
	for i := 1; i < len(got); i++ {
		if strings.HasPrefix(got[i], "\n") {
			t.Errorf("第 %d 段不应以换行开头（断点应落在行尾）", i)
		}
		if !strings.HasSuffix(got[i-1], "\n") && strings.Contains(got[i-1], "\n") {
			t.Errorf("第 %d 段结尾应在换行处断开", i-1)
		}
	}
	if joined := strings.Join(got, ""); joined != strings.TrimSpace(withLines) {
		t.Error("分段拼接后内容应与原文（去首尾空白）一致")
	}
}
