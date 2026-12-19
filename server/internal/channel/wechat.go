package channel

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dobest1024/go-weixin-ilink"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
	"ai-agent-go/server/internal/safe"
	"ai-agent-go/server/internal/service"
)

/*
 * channel：助理的外部 IM 通道。第一个实现是微信（go-weixin-ilink，iLink 协议直连）。
 *
 * 形态：常驻 worker 进程 —— BotManager 管理每用户一个 bot（token 持久化，重启免扫码），
 * 消息经库内长轮询拉进来（无回调、无网关）。api 进程只读写 assistant_channels 的状态行
 * （connect=置 connecting；前端轮询 status 读二维码/结果），worker 对账循环（2s）驱動实际动作。
 *
 * 微信对话模式：扫码绑定的是用户本人的微信，对话入口是「文件传输助手」自聊会话。
 * 实测（2026-11 抓包）：该会话的消息 from_user_id 是绑定账号本人的 wxid
 * （形如 o9cq…@im.wechat，to 是 ilink_bot_id），并不是 "filehelper"——
 * 因此来源过滤按「首条消息学习 wxid、此后锁定同一来源」实现（acceptSender），
 * 回复也发回该 wxid（ctx token 由 SDK 按来源落盘，回发据此寻址）。
 * 好友/群消息走不到 bot 会话，锁定过滤是双保险。
 *
 * 将来企业微信/飞书/钉钉：实现同一个 Replier 接口 + 各自的连接管理，挂进对账循环即可。
 */

// Replier 通道回执接口（task 包 ChatHandler 依赖此窄接口，终态后回发结果）
type Replier interface {
	// Name 通道名（对应 queue.ChatPayload.ReplyChannel）
	Name() string
	// SendText 把文本发到该用户的外部会话（to=绑定的 wxid）；实现方负责分段与限速
	SendText(ctx context.Context, userID model.ID, to, text string) error
	// SendFile 把产物文件发到该用户的外部会话（AI 生成的文档等；不支持的通道返回错误即可）
	SendFile(ctx context.Context, userID model.ID, to, name string, data []byte) error
}

// WeChatConfig 微信通道配置
type WeChatConfig struct {
	TokenDir string // token/syncbuf/context-token 持久化目录（.env ILINK_TOKEN_DIR）
}

// 微信消息/回复的长度约束
const (
	weChatSegmentRunes = 1800 // 单条消息分段上限（微信文本安全长度）
	weChatSendInterval = 400 * time.Millisecond
	weChatLoginTimeout = 3 * time.Minute  // 扫码等待上限（过期自动失败，用户可重试）
	weChatRestoreWait  = 90 * time.Second // token 恢复等待上限
)

// botPhase bot 运行态所处阶段（对账循环区分「登录流程中」与「已在线」）
type botPhase int

const (
	phaseLogin botPhase = iota // 登录/恢复流程进行中（等扫码、校验 token）
	phaseRun                   // 已在线（消息轮询中）
)

// WeChatManager 微信通道管理器（worker 进程单例）
type WeChatManager struct {
	cfg       WeChatConfig
	Channels  repository.AssistantChannelRepository
	Assistant *service.AssistantService
	Chat      *service.ChatService
	log       *slog.Logger

	mgr *ilink.BotManager

	mu   sync.Mutex
	bots map[model.ID]*runningBot // userID → 运行态
}

// runningBot 一个用户的 bot 运行态
type runningBot struct {
	bot    *ilink.Bot
	orgID  model.ID
	phase  botPhase // login=登录流程中；run=已在线
	wxID   string   // 绑定微信的 wxid（首条消息学习；空=尚未学到）
	cancel context.CancelFunc
}

// NewWeChatManager 构造（Start 前不连任何东西）
func NewWeChatManager(cfg WeChatConfig, channels repository.AssistantChannelRepository,
	assistant *service.AssistantService, chat *service.ChatService, log *slog.Logger) *WeChatManager {
	return &WeChatManager{
		cfg:       cfg,
		Channels:  channels,
		Assistant: assistant,
		Chat:      chat,
		log:       log,
		mgr:       ilink.NewBotManager(),
		bots:      map[model.ID]*runningBot{},
	}
}

// Name 实现 Replier
func (m *WeChatManager) Name() string { return model.ChannelTypeWeChat }

// Start 启动对账循环（worker main 调用）：DB 状态行 ↔ bot 运行态保持一致
func (m *WeChatManager) Start(ctx context.Context) {
	safe.Go(m.log, "channel.wechat.reconcile", func() {
		m.reconcileOnce(ctx)
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				m.reconcileOnce(ctx)
			}
		}
	})
}

// reconcileOnce 对账：connecting→发起扫码；connected→无 bot 则恢复（token 免扫码）；
// disconnected→有 bot 则停 + 清 token。
// 竞态兜底：断开→重连间隔小于一个对账周期（2s）时，disconnected 窗口会被整个错过，
// 留下「connecting + bot 已在线」的死锁态（二维码永远不来）——此时补停并清 token，
// 下一轮重新走扫码（用户最后意图是重新绑定）。
func (m *WeChatManager) reconcileOnce(ctx context.Context) {
	rows, err := m.Channels.ListByType(ctx, model.ChannelTypeWeChat)
	if err != nil {
		m.log.Warn("微信通道对账查询失败", "err", err)
		return
	}
	for _, row := range rows {
		m.mu.Lock()
		rb := m.bots[row.UserID]
		m.mu.Unlock()

		switch row.Status {
		case model.ChannelConnecting:
			switch {
			case rb == nil:
				m.startLogin(row.OrgID, row.UserID)
			case rb.phase == phaseRun:
				m.log.Warn("微信通道对账发现 connecting 但 bot 已在线（断开窗口被错过），补停重新扫码",
					"userId", row.UserID)
				m.stopBot(row.UserID, true)
			}
			// phaseLogin：登录流程进行中，等待终态
		case model.ChannelConnected:
			if rb == nil {
				m.restore(row.OrgID, row.UserID)
			}
		case model.ChannelDisconnected:
			if rb != nil {
				m.stopBot(row.UserID, true)
			}
		}
	}
	// DB 里没有行但 bot 还在跑（数据被清理）：兜底停止
	m.mu.Lock()
	known := map[model.ID]bool{}
	for _, row := range rows {
		known[row.UserID] = true
	}
	var orphans []model.ID
	for uid := range m.bots {
		if !known[uid] {
			orphans = append(orphans, uid)
		}
	}
	m.mu.Unlock()
	for _, uid := range orphans {
		m.stopBot(uid, true)
	}
}

// startLogin 发起扫码登录（对账发现 connecting 且无运行态时调用）
func (m *WeChatManager) startLogin(orgID, userID model.ID) {
	bot, err := m.newBot(userID)
	if err != nil {
		m.log.Error("微信 bot 创建失败", "userId", userID, "err", err)
		_ = m.Channels.UpdateStatus(context.Background(), userID, model.ChannelTypeWeChat,
			model.ChannelDisconnected, "", "初始化失败："+err.Error())
		return
	}
	runCtx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	m.bots[userID] = &runningBot{bot: bot, orgID: orgID, phase: phaseLogin, cancel: cancel}
	m.mu.Unlock()

	safe.Go(m.log, "channel.wechat.login", func() {
		defer func() {
			if r := recover(); r != nil {
				m.log.Error("微信登录流程 panic", "userId", userID, "panic", r)
			}
		}()
		m.runLoginFlow(runCtx, orgID, userID, bot, weChatLoginTimeout, false)
	})
}

// restore 恢复已连接用户的 bot（worker 重启后；token 有效则免扫码）
func (m *WeChatManager) restore(orgID, userID model.ID) {
	bot, err := m.newBot(userID)
	if err != nil {
		m.log.Error("微信 bot 恢复失败", "userId", userID, "err", err)
		return
	}
	runCtx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	m.bots[userID] = &runningBot{bot: bot, orgID: orgID, phase: phaseLogin, cancel: cancel}
	m.mu.Unlock()

	safe.Go(m.log, "channel.wechat.restore", func() {
		m.runLoginFlow(runCtx, orgID, userID, bot, weChatRestoreWait, true)
	})
}

// runLoginFlow 登录状态机：LoginAsync → 轮询二维码/状态落库 → 成功后启动消息轮询。
// restoring=true 时二维码不落库（静默恢复），超时/失败把状态打回 disconnected。
func (m *WeChatManager) runLoginFlow(ctx context.Context, orgID, userID model.ID, bot *ilink.Bot, timeout time.Duration, restoring bool) {
	session, err := bot.LoginAsync(ctx)
	if err != nil {
		m.failLogin(userID, restoring, "发起扫码失败："+err.Error())
		return
	}

	// 轮询：二维码刷新写库；终态（成功/失败/超时）退出
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	timeoutAt := time.After(timeout)
	lastQR := ""
	for {
		select {
		case <-ctx.Done(): // 对账把状态改为 disconnected（用户取消）：静默退出
			return
		case <-timeoutAt:
			m.failLogin(userID, restoring, "扫码超时，请重新发起连接")
			return
		case <-session.Done():
		case <-ticker.C:
		}
		switch session.Status() {
		case ilink.LoginStatusPending:
			qr := session.QRImage()
			if qr == "" {
				qr = session.QRImageURL() // 兜底：某些返回形态只有托管 URL
			}
			if qr != "" && qr != lastQR && !restoring {
				lastQR = qr
				_ = m.Channels.UpdateStatus(context.Background(), userID, model.ChannelTypeWeChat,
					model.ChannelConnecting, qr, "")
			}
		case ilink.LoginStatusConfirmed, ilink.LoginStatusAlreadyBound:
			// 登录成功（AlreadyBound=token 复用）：落库 + 启动消息轮询
			if err := session.Wait(ctx); err != nil {
				m.failLogin(userID, restoring, "登录收尾失败："+err.Error())
				return
			}
			_ = m.Channels.UpdateStatus(context.Background(), userID, model.ChannelTypeWeChat,
				model.ChannelConnected, "", "")
			m.log.Info("微信通道已连接", "userId", userID, "restored", restoring)
			if err := m.mgr.Start(context.Background(), fmt.Sprintf("u%d", userID)); err != nil {
				m.failLogin(userID, restoring, "启动消息轮询失败："+err.Error())
				return
			}
			m.mu.Lock()
			if rb := m.bots[userID]; rb != nil {
				rb.phase = phaseRun
			}
			m.mu.Unlock()
			return
		case ilink.LoginStatusExpired, ilink.LoginStatusError:
			err := session.Err()
			msg := "二维码已过期，请重新发起连接"
			if err != nil {
				msg = err.Error()
			}
			m.failLogin(userID, restoring, msg)
			return
		}
	}
}

// failLogin 登录失败：停 bot + 状态打回（restoring 时静默降级，不打扰用户）
func (m *WeChatManager) failLogin(userID model.ID, restoring bool, msg string) {
	m.stopBot(userID, false)
	if restoring {
		// 恢复失败（token 失效）：状态降级，等用户重新扫码
		m.log.Warn("微信通道恢复失败（token 失效）", "userId", userID, "err", msg)
		_ = m.Channels.UpdateStatus(context.Background(), userID, model.ChannelTypeWeChat,
			model.ChannelDisconnected, "", "连接已失效，请重新扫码绑定")
		return
	}
	m.log.Warn("微信通道登录失败", "userId", userID, "err", msg)
	_ = m.Channels.UpdateStatus(context.Background(), userID, model.ChannelTypeWeChat,
		model.ChannelDisconnected, "", msg)
}

// stopBot 停止并移除 bot 运行态；wipe=true 时连 token 一起清（用户主动断开）
func (m *WeChatManager) stopBot(userID model.ID, wipe bool) {
	m.mu.Lock()
	rb := m.bots[userID]
	delete(m.bots, userID)
	m.mu.Unlock()
	if rb == nil {
		return
	}
	rb.cancel()
	id := fmt.Sprintf("u%d", userID)
	if bot := m.mgr.Get(id); bot != nil {
		bot.Stop()
	}
	_ = m.mgr.Remove(id)
	if wipe {
		m.removeTokens(userID)
	}
}

// removeTokens 清理该用户的 token/syncbuf/context 文件（解绑=下次全新扫码）
func (m *WeChatManager) removeTokens(userID model.ID) {
	if m.cfg.TokenDir == "" {
		return
	}
	suffix := fmt.Sprintf("u%d", userID)
	for _, pattern := range []string{suffix + ".token.json", suffix + ".syncbuf"} {
		_ = os.Remove(filepath.Join(m.cfg.TokenDir, pattern))
	}
	_ = os.RemoveAll(filepath.Join(m.cfg.TokenDir, suffix+".ctx"))
}

// newBot 构造该用户的 bot（handler/hooks 全部挂好）。
// 注意：不能用 WithAllowFrom("filehelper")——实测文件传输助手自聊消息的
// from_user_id 是绑定账号本人的 wxid（形如 o9cq…@im.wechat），"filehelper"
// 白名单会把所有消息静默丢弃（2026-11-15 排查确认）。来源过滤在 handler 内做。
func (m *WeChatManager) newBot(userID model.ID) (*ilink.Bot, error) {
	dir := m.cfg.TokenDir
	if dir == "" {
		return nil, fmt.Errorf("未配置 ILINK_TOKEN_DIR")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	suffix := fmt.Sprintf("u%d", userID)
	bot, err := m.mgr.Add(suffix,
		ilink.WithTokenFile(filepath.Join(dir, suffix+".token.json")),
		ilink.WithContextTokenDir(filepath.Join(dir, suffix+".ctx")),
		ilink.WithSyncBufFile(filepath.Join(dir, suffix+".syncbuf")),
		ilink.WithHooks(ilink.Hooks{
			OnSessionExpired: func() {
				m.log.Warn("微信会话过期，SDK 自动暂停重试", "userId", userID)
			},
			OnSessionRecovered: func() {
				m.log.Info("微信会话已恢复", "userId", userID)
			},
			OnError: func(err error) {
				m.log.Warn("微信轮询错误", "userId", userID, "err", err)
			},
			OnHandlerPanic: func(recovered any, _ *ilink.Message) {
				m.log.Error("微信消息处理 panic", "userId", userID, "panic", recovered)
			},
		}),
	)
	if err != nil {
		return nil, err
	}
	// 助理消息入口：文件传输助手自聊消息 → 助理会话（catch-all，来源校验在 handler 内，
	// 见 acceptSender——需要登录后才能学到的 wxid，静态白名单做不到）
	bot.On(func(*ilink.Message) bool { return true }, func(c *ilink.Context) {
		m.handleAssistantMessage(c, userID)
	})
	return bot, nil
}

// acceptSender 来源过滤：首条消息学习绑定 wxid（文件传输助手自聊的 from 即本人），
// 此后锁定同一来源。学习结果 best-effort 落库（assistant_channels.wx_id，前端展示用）。
// 每个生命周期重新学习一次（重新扫码绑定后 wxid 可能变化）。
func (m *WeChatManager) acceptSender(userID model.ID, from string) bool {
	m.mu.Lock()
	rb := m.bots[userID]
	if rb == nil {
		m.mu.Unlock()
		return false
	}
	learned := rb.wxID
	justLearned := false
	if learned == "" {
		rb.wxID = from
		learned, justLearned = from, true
	}
	m.mu.Unlock()

	if learned != from {
		m.log.Warn("微信消息来源与绑定的 wxid 不符，已忽略", "userId", userID, "from", from)
		return false
	}
	if justLearned {
		m.log.Info("微信通道学习到绑定 wxid", "userId", userID, "wxId", from)
		if err := m.Channels.UpdateWxID(context.Background(), userID, model.ChannelTypeWeChat, from); err != nil {
			m.log.Warn("微信通道 wxid 落库失败", "userId", userID, "err", err)
		}
	}
	return true
}

// handleAssistantMessage 微信消息 → 助理：清空指令直接处理，普通消息入队聊天任务
func (m *WeChatManager) handleAssistantMessage(c *ilink.Context, userID model.ID) {
	from := c.UserID()
	if from == "" || !m.acceptSender(userID, from) {
		return
	}

	m.mu.Lock()
	rb := m.bots[userID]
	orgID := model.ID(0)
	if rb != nil {
		orgID = rb.orgID
	}
	m.mu.Unlock()
	if rb == nil { // 与断开并发：bot 已被停掉，丢弃
		m.log.Warn("微信消息到达但 bot 已停止", "userId", userID)
		return
	}

	text := strings.TrimSpace(c.Body())
	if text == "" { // 图片/文件等无正文消息：给个明确反馈，不沉默
		_ = c.ReplyText("暂时只支持文字消息哦，发文字给我吧～")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// 清空上下文指令：立即执行并回执，不走生成
	if service.IsResetCommand(text) {
		if err := m.Assistant.Reset(ctx, userID); err != nil {
			m.log.Warn("微信清空上下文失败", "userId", userID, "err", err)
			_ = c.ReplyText("清空失败了，请稍后再试")
			return
		}
		_ = c.ReplyText("已清空当前上下文，我们重新开始 ✅")
		return
	}

	// 普通消息：进助理会话走生成（同会话互斥：上一条没完成会 409）
	conv, err := m.Assistant.EnsureConversation(ctx, orgID, userID)
	if err != nil {
		m.log.Warn("微信消息进助理会话失败", "userId", userID, "err", err)
		_ = c.ReplyText("助理暂时不可用，请稍后再试")
		return
	}
	taskID, err := m.Chat.PrepareChat(ctx, orgID, userID, conv.ID, text, nil)
	if err != nil {
		if err == repository.ErrActiveTaskExists {
			_ = c.ReplyText("上一条还在处理中，请稍候～")
			return
		}
		m.log.Warn("微信消息入队失败", "userId", userID, "err", err)
		_ = c.ReplyText("消息发送失败，请稍后再试")
		return
	}
	// 回发目标 = 消息来源 wxid（生成结果由 worker 终态回发，ctx token 已按来源落盘）
	if err := m.Chat.DispatchChatReply(ctx, taskID, model.ChannelTypeWeChat, from); err != nil {
		m.log.Error("微信消息任务派发失败", "userId", userID, "taskId", taskID, "err", err)
		m.Chat.FailTask(ctx, taskID, "任务入队失败: "+err.Error())
		_ = c.ReplyText("消息发送失败，请稍后再试")
		return
	}
	// 生成结果由 worker 终态回发（chat_task.replyToChannel）
}

// SendText 实现 Replier：把文本分段发到该用户的外部会话（to=绑定的 wxid）
func (m *WeChatManager) SendText(ctx context.Context, userID model.ID, to, text string) error {
	m.mu.Lock()
	rb := m.bots[userID]
	m.mu.Unlock()
	if rb == nil {
		return errs.BadRequest("微信通道未连接")
	}
	if to == "" {
		to = rb.wxID // 兜底：回发目标缺省为绑定的 wxid
	}
	for _, seg := range SplitWeChatText(text) {
		if err := rb.bot.SendText(ctx, to, seg); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(weChatSendInterval):
		}
	}
	return nil
}

// SendFile 实现 Replier：产物文件发到外部会话（上传 CDN + 文件消息）。
// 大小上限由 task 侧（replyArtifactsToChannel）把关。
func (m *WeChatManager) SendFile(ctx context.Context, userID model.ID, to, name string, data []byte) error {
	m.mu.Lock()
	rb := m.bots[userID]
	m.mu.Unlock()
	if rb == nil {
		return errs.BadRequest("微信通道未连接")
	}
	if to == "" {
		to = rb.wxID
	}
	res, err := rb.bot.Upload(ctx, data, to, "file")
	if err != nil {
		return err
	}
	return rb.bot.SendItems(ctx, to, []ilink.MessageItem{ilink.BuildFileItem(res, name)})
}

// SplitWeChatText 微信文本分段（按 1800 字符；优先在空行/换行处断开）
func SplitWeChatText(text string) []string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) == 0 {
		return nil
	}
	const max = weChatSegmentRunes
	if len(runes) <= max {
		return []string{string(runes)}
	}
	var out []string
	for len(runes) > 0 {
		end := max
		if end > len(runes) {
			end = len(runes)
		}
		// 在切断点附近找换行，避免把一行劈成两半
		if end < len(runes) {
			for i := end - 1; i > end-max/4 && i > 0; i-- {
				if runes[i] == '\n' {
					end = i + 1
					break
				}
			}
		}
		out = append(out, string(runes[:end]))
		runes = runes[end:]
	}
	return out
}
