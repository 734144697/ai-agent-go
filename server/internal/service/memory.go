package service

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"ai-agent-go/server/internal/aiclient"
	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/logger"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
	"ai-agent-go/server/internal/safe"
	"ai-agent-go/server/internal/vector"
)

/*
 * 个人记忆服务：每用户一份 markdown 记忆文档。
 *
 *   - 用户侧（api）：GetDoc / SaveDoc（编辑）/ SetEnabled（自动记忆开关）
 *   - 沉淀侧（worker）：Extract —— 对话结束后让 LLM 判断有无值得长期记住的新信息，
 *     有则追加到文档（进程内 per-user 串行化，防止并发对话交叉写坏文档）
 *   - 检索侧（worker）：Retrieve —— 向量检索命中条目，注入 agent 上下文
 *
 * 向量：collection "memories"，metadata {orgId, userId} 强制个人隔离；
 * 保存/沉淀后整体重建（记忆文档体量小，全量重灌比增量维护简单可靠）。
 */

// memoriesCollection 个人记忆向量集合（全局一个，metadata 隔离）
const memoriesCollection = "memories"

// 记忆提取/向量化的规模约束
const (
	memoryExtractTimeout = 30 * time.Second // 单次提取超时
	memoryMinEntryRunes  = 4                // 短于此的条目视为无效（截断误判）
	memoryMaxEntries     = 500              // 条目数上限（防御异常输出撑爆向量库）
	memoryRetrieveTopK   = 8                // 注入上下文时的命中条数
)

// MemoryService 个人记忆服务
type MemoryService struct {
	MemoryDocs repository.MemoryDocRepository
	Providers  repository.ModelProviderRepository
	Models     *ModelProviderService
	Vector     vector.VectorStore
}

// extractLocks per-user 提取串行化（进程内；worker 单进程语义足够）
var extractLocks sync.Map // model.ID -> *sync.Mutex

func lockUser(userID model.ID) *sync.Mutex {
	mu, _ := extractLocks.LoadOrStore(userID, &sync.Mutex{})
	return mu.(*sync.Mutex)
}

// MemoryDocView 用户侧视图
type MemoryDocView struct {
	Enabled bool   `json:"enabled"`
	Content string `json:"content"`
}

// GetDoc 取记忆文档（无则返回默认空文档视图，不落库——首次保存时才建行）
func (s *MemoryService) GetDoc(ctx context.Context, userID model.ID) (*MemoryDocView, error) {
	doc, err := s.MemoryDocs.GetByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if doc == nil {
		return &MemoryDocView{Enabled: true, Content: ""}, nil
	}
	return &MemoryDocView{Enabled: doc.Enabled, Content: doc.Content}, nil
}

// SaveDoc 用户编辑保存（全量覆盖内容，保留开关），保存后重建向量
func (s *MemoryService) SaveDoc(ctx context.Context, orgID, userID model.ID, content string) error {
	doc, err := s.MemoryDocs.GetByUser(ctx, userID)
	if err != nil {
		return err
	}
	if doc == nil {
		doc = &model.MemoryDoc{OrgID: orgID, UserID: userID, Enabled: true}
	}
	doc.Content = content
	if err := s.MemoryDocs.Upsert(ctx, doc); err != nil {
		return err
	}
	s.reindexAsync(ctx, doc)
	return nil
}

// SetEnabled 切换自动记忆开关
func (s *MemoryService) SetEnabled(ctx context.Context, orgID, userID model.ID, enabled bool) error {
	doc, err := s.MemoryDocs.GetByUser(ctx, userID)
	if err != nil {
		return err
	}
	if doc == nil {
		doc = &model.MemoryDoc{OrgID: orgID, UserID: userID, Content: ""}
	}
	doc.Enabled = enabled
	return s.MemoryDocs.Upsert(ctx, doc)
}

// Extract 对话后沉淀（worker 调用）：LLM 判断本轮对话有无值得长期记住的新信息，
// 有则以 markdown 列表条目追加。开关关闭时 no-op；从未动过开关视为开启（懒建行）。
// 返回是否追加了新记忆（观测日志用）。
func (s *MemoryService) Extract(ctx context.Context, orgID, userID model.ID, roundText string) (bool, error) {
	doc, err := s.MemoryDocs.GetByUser(ctx, userID)
	if err != nil {
		return false, err
	}
	if doc == nil {
		// 从未动过开关：默认开启（与 GET /memories 的缺省视图一致），首次提取时懒建行
		doc = &model.MemoryDoc{OrgID: orgID, UserID: userID, Enabled: true}
	} else if !doc.Enabled {
		return false, nil
	}

	// per-user 串行：并发对话的两轮提取不交叉写坏文档
	mu := lockUser(userID)
	mu.Lock()
	defer mu.Unlock()

	// 拿锁后重读（前面读的可能已被并发提取更新）
	doc, err = s.MemoryDocs.GetByUser(ctx, userID)
	if err != nil {
		return false, err
	}
	if doc == nil {
		doc = &model.MemoryDoc{OrgID: orgID, UserID: userID, Enabled: true}
	} else if !doc.Enabled {
		return false, nil
	}

	client, err := s.chatClient(ctx, orgID)
	if err != nil {
		return false, err
	}
	cctx, cancel := context.WithTimeout(ctx, memoryExtractTimeout)
	defer cancel()
	reply, err := client.Chat(cctx, []aiclient.Message{
		aiclient.TextMessage("system", memoryExtractPrompt),
		aiclient.TextMessage("user", "【现有长期记忆】\n"+strings.TrimSpace(doc.Content)+
			"\n\n【本轮对话】\n"+roundText),
	}, 0.1)
	if err != nil {
		return false, err
	}

	entries := validMemoryEntries(reply)
	if len(entries) == 0 {
		return false, nil
	}
	doc.Content = appendMemoryEntries(doc.Content, entries)
	if err := s.MemoryDocs.Upsert(ctx, doc); err != nil {
		return false, err
	}
	s.reindexAsync(ctx, doc)
	return true, nil
}

// Retrieve 向量检索命中记忆条目（agent 上下文注入用）
func (s *MemoryService) Retrieve(ctx context.Context, orgID, userID model.ID, query string) []string {
	if strings.TrimSpace(query) == "" {
		return nil
	}
	client, err := s.embedClient(ctx, orgID)
	if err != nil {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	vecs, err := client.Embed(cctx, []string{query})
	if err != nil || len(vecs) == 0 || len(vecs[0]) == 0 {
		return nil
	}
	hits, err := s.Vector.Search(cctx, memoriesCollection, vecs[0], memoryRetrieveTopK, map[string]string{
		"orgId":  strconv.FormatInt(orgID, 10),
		"userId": strconv.FormatInt(userID, 10),
	})
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(hits))
	for _, h := range hits {
		if strings.TrimSpace(h.Content) != "" {
			out = append(out, strings.TrimSpace(h.Content))
		}
	}
	return out
}

// ---------- 内部 ----------

const memoryExtractPrompt = `你负责从对话中提取值得跨会话长期记住的用户信息（事实/偏好/背景/约定），
比如：用户的姓名称呼、技术栈偏好、工作职责、常用工具、明确表达过的要求和习惯。

规则：
1. 只提取"关于用户的、以后对话还用得上"的信息；不要提取本轮任务本身的细节。
2. 与【现有长期记忆】重复或相近的信息不要再次输出。
3. 没有值得记住的就只输出"无"，不要编造。
4. 输出格式：每条一行，以"- "开头，简洁陈述（一条不超过 40 字）。`

// validMemoryEntries 清洗提取输出：优先取 "- " 列表项；模型没按格式输出时回退取
// 非空行（跳过"以下是…"之类的引导语）。去重、截断、限量。
func validMemoryEntries(reply string) []string {
	reply = strings.TrimSpace(reply)
	if reply == "" {
		return nil
	}
	if strings.Contains(reply, "无") && len([]rune(reply)) <= 2 {
		return nil // 模型答复"无"
	}
	cleanLine := func(line string) (string, bool) {
		line = strings.TrimSpace(line)
		for _, prefix := range []string{"-", "•", "*"} {
			line = strings.TrimPrefix(line, prefix)
		}
		line = strings.TrimSpace(line)
		line = strings.Trim(line, "\"'“”")
		if line == "无" || line == "无." || line == "无。" || line == "没有" {
			return "", false
		}
		// 跳过引导语（"以下是提取的长期记忆："之类）
		if strings.HasPrefix(line, "以下") || strings.HasSuffix(line, "：") || strings.HasSuffix(line, ":") {
			return "", false
		}
		if len([]rune(line)) < memoryMinEntryRunes {
			return "", false
		}
		if len([]rune(line)) > 60 {
			line = string([]rune(line)[:60])
		}
		return line, true
	}

	seen := map[string]bool{}
	var bullets, plain []string
	add := func(list *[]string, line string) {
		if seen[line] {
			return
		}
		seen[line] = true
		*list = append(*list, line)
	}
	for _, line := range strings.Split(reply, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		isBullet := strings.HasPrefix(trimmed, "-") || strings.HasPrefix(trimmed, "•") || strings.HasPrefix(trimmed, "*")
		if v, ok := cleanLine(line); ok {
			if isBullet {
				add(&bullets, v)
			} else {
				add(&plain, v)
			}
		}
	}
	entries := bullets
	if len(entries) == 0 {
		entries = plain
	}
	if len(entries) > memoryMaxEntries {
		entries = entries[:memoryMaxEntries]
	}
	return entries
}

// appendMemoryEntries 追加条目到文档（保持既有内容，新条目接在末尾）
func appendMemoryEntries(content string, entries []string) string {
	var b strings.Builder
	b.WriteString(strings.TrimRight(content, "\n"))
	for _, e := range entries {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("- " + e)
	}
	return b.String()
}

// memoryEntries 切片：非空行即一个条目（保存/沉淀后的重建都走这里）
func memoryEntries(content string) []string {
	var out []string
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && line != "#" {
			out = append(out, line)
		}
		if len(out) >= memoryMaxEntries*2 { // 硬上限防御
			break
		}
	}
	return out
}

// reindexAsync 后台重建该用户的记忆向量（保存/沉淀后调用，失败仅记日志）。
// WithoutCancel 派生：HTTP 请求返回/任务 ctx 取消不中断重灌。
func (s *MemoryService) reindexAsync(ctx context.Context, doc *model.MemoryDoc) {
	log := logger.From(ctx)
	userID, orgID, content := doc.UserID, doc.OrgID, doc.Content
	bgCtx := context.WithoutCancel(ctx)
	safe.Go(log, "memory.reindex", func() {
		entries := memoryEntries(content)
		if len(entries) == 0 {
			// 内容清空：同步清掉向量
			if err := s.Vector.DeleteByFilter(bgCtx, memoriesCollection, map[string]string{
				"orgId":  strconv.FormatInt(orgID, 10),
				"userId": strconv.FormatInt(userID, 10),
			}); err != nil {
				log.Warn("清空记忆向量失败", "userId", userID, "err", err)
			}
			return
		}
		if err := s.reindex(bgCtx, orgID, userID, entries); err != nil {
			log.Warn("记忆向量重建失败", "userId", userID, "err", err)
		}
	})
}

// reindex 全量重灌该用户的记忆向量（先删后插，metadata 强制个人隔离）
func (s *MemoryService) reindex(ctx context.Context, orgID, userID model.ID, entries []string) error {
	client, err := s.embedClient(ctx, orgID)
	if err != nil {
		return err
	}
	const batch = 32
	orgKey, userKey := strconv.FormatInt(orgID, 10), strconv.FormatInt(userID, 10)
	metadata := map[string]any{"orgId": orgKey, "userId": userKey}

	// 先清旧向量（user 维度），避免残留过期条目
	if err := s.Vector.DeleteByFilter(ctx, memoriesCollection, map[string]string{
		"orgId": orgKey, "userId": userKey,
	}); err != nil {
		return fmt.Errorf("清理旧记忆向量失败: %w", err)
	}

	for start := 0; start < len(entries); start += batch {
		end := start + batch
		if end > len(entries) {
			end = len(entries)
		}
		vecs, err := client.Embed(ctx, entries[start:end])
		if err != nil {
			return fmt.Errorf("记忆向量化失败: %w", err)
		}
		points := make([]vector.Point, 0, end-start)
		for j, text := range entries[start:end] {
			if len(vecs[j]) == 0 {
				continue
			}
			points = append(points, vector.Point{
				ID:       fmt.Sprintf("mem_%d_%d", userID, start+j),
				Vector:   vecs[j],
				Content:  text,
				Metadata: metadata,
			})
		}
		if len(points) == 0 {
			continue
		}
		if err := s.Vector.EnsureCollection(ctx, memoriesCollection, len(vecs[0])); err != nil {
			return fmt.Errorf("记忆向量集合初始化失败: %w", err)
		}
		if err := s.Vector.Upsert(ctx, memoriesCollection, points); err != nil {
			return fmt.Errorf("记忆向量写入失败: %w", err)
		}
	}
	return nil
}

// chatClient org 默认 chat 供应商（记忆提取用）
func (s *MemoryService) chatClient(ctx context.Context, orgID model.ID) (*aiclient.Client, error) {
	p, err := s.Providers.GetDefault(ctx, orgID, model.ModelTypeChat)
	if err != nil {
		return nil, errs.BadRequest("未配置对话模型，无法提取记忆")
	}
	return s.Models.BuildClient(ctx, p)
}

// embedClient org 默认 embedding 供应商（记忆向量化/检索用）
func (s *MemoryService) embedClient(ctx context.Context, orgID model.ID) (*aiclient.Client, error) {
	p, err := s.Providers.GetDefault(ctx, orgID, model.ModelTypeEmbedding)
	if err != nil {
		return nil, errs.BadRequest("未配置向量（embedding）模型")
	}
	return s.Models.BuildClient(ctx, p)
}
