package sandbox

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	opensandbox "github.com/alibaba/OpenSandbox/sdks/sandbox/go"

	"ai-agent-go/server/internal/config"
	"ai-agent-go/server/internal/logger"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
	"ai-agent-go/server/internal/safe"
)

/*
 * manager.go："每用户一个沙箱"的生命周期管理。
 *
 *   Acquire(orgID, userID) —— 取或建：
 *     1. 查 sandboxes 表 active 行 → ConnectSandbox 复用（连通性用 Stat 工作目录验证）；
 *     2. 无行 / 连接失败（沙箱被外部清理）→ 关旧行（若有）→ 创建新沙箱 + 写新行；
 *        并发创建由 DB 部分唯一索引兜底（ErrSandboxActiveExists → 回读重连一次）。
 *   Touch(userID) —— 任务完成后续期（expires_at = now + IdleTimeout）。
 *   GC 循环 —— 每 60s 扫过期 active 行：Destroy + MarkClosed；
 *     并发下 MarkClosed 失败（已被其他 worker 关闭）直接跳过。
 *
 * 沙箱进程不归本进程管，挂了的判定只能靠"连接/执行失败"，
 * 所以 Acquire 里连接失败一律走重建路径，保证用户拿到的实例可用。
 */

// Manager 沙箱生命周期管理器（worker 进程内单例）
type Manager struct {
	client *Client
	repo   repository.SandboxRepository
	cfg    config.SandboxConfig
	// locks 同一用户的取/建操作互斥（不同用户并行）
	locks sync.Map // model.ID -> *sync.Mutex
}

func (m *Manager) lockFor(userID model.ID) *sync.Mutex {
	mu, _ := m.locks.LoadOrStore(userID, &sync.Mutex{})
	return mu.(*sync.Mutex)
}

// NewManager 创建管理器
func NewManager(cfg config.SandboxConfig, repo repository.SandboxRepository) *Manager {
	return &Manager{client: NewClient(cfg), repo: repo, cfg: cfg}
}

// Acquire 取或建该用户的沙箱。返回实例 + DB 行（Touch 用）。
func (m *Manager) Acquire(ctx context.Context, orgID, userID model.ID) (Instance, *model.Sandbox, error) {
	mu := m.lockFor(userID)
	mu.Lock()
	defer mu.Unlock()

	// ① 有 active 行：连接复用
	if row, err := m.repo.GetActiveByUser(ctx, userID); err == nil {
		if ins, err := m.client.Connect(ctx, row.OpensandboxID); err == nil {
			// 连通性验证：工作目录存在即可用（沙箱重启会清空，重建更稳）
			if _, err := ins.Stat(ctx, m.cfg.Workspace); err == nil {
				// 复用即续期：重置空闲计时。否则 expires_at 还是上一轮任务
				// 结束时的时间，本轮任务跑得久就会被 GC 当空闲沙箱误收
				m.Touch(ctx, row)
				return ins, row, nil
			} else if !errors.Is(err, ErrNotFound) {
				// 其他错误（网络抖动等）直接透传，不盲目重建
				return nil, nil, err
			}
		}
		// 连接失败/工作目录没了：沙箱大概率已不存在，关行重建
		m.closeRow(context.WithoutCancel(ctx), row, "沙箱连接失败，回收重建")
	} else if !errors.Is(err, repository.ErrSandboxNotFound) {
		return nil, nil, err
	}

	// ② 新建：优先从用户快照恢复（工作区持久化），无快照/恢复失败用镜像新建；
	// 并发冲突则回读现有行重连一次
	ins, restored, err := m.createSandbox(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	if restored {
		logger.From(ctx).Info("sandbox restored from snapshot",
			"userId", userID, "sandboxId", ins.ID())
	}
	row := &model.Sandbox{
		OrgID:         orgID,
		UserID:        userID,
		OpensandboxID: ins.ID(),
		Image:         m.cfg.Image,
		Status:        model.SandboxActive,
		LastActiveAt:  time.Now(),
		ExpiresAt:     time.Now().Add(m.cfg.IdleTimeout),
	}
	if err := m.repo.Create(ctx, row); err != nil {
		if errors.Is(err, repository.ErrSandboxActiveExists) {
			// 并发下别的 worker 先建了：销毁自己多建的，回读复用
			_ = ins.Destroy(context.WithoutCancel(ctx))
			return m.retryAcquire(ctx, userID)
		}
		_ = ins.Destroy(context.WithoutCancel(ctx))
		return nil, nil, err
	}
	if !restored {
		logger.From(ctx).Info("sandbox created",
			"userId", userID, "sandboxId", ins.ID(), "image", m.cfg.Image)
	}
	return ins, row, nil
}

// createSandbox 新建沙箱实例：优先从该用户的最新快照恢复（文件延续上次工作区），
// 无快照或恢复失败则用配置镜像全新创建（隔离保证：全新容器不含任何历史数据）。
func (m *Manager) createSandbox(ctx context.Context, userID model.ID) (Instance, bool, error) {
	if snap, err := m.readySnapshot(ctx, userID); err == nil && snap != nil {
		ins, err := m.client.CreateFromSnapshot(ctx, snap.ID)
		if err == nil {
			return ins, true, nil
		}
		logger.From(ctx).Warn("从快照恢复沙箱失败，回退镜像新建（工作区数据不延续）",
			"userId", userID, "snapshotId", snap.ID, "err", err)
	}
	ins, err := m.client.Create(ctx)
	return ins, false, err
}

// snapshotName 用户工作区快照名（每用户固定一份，rotation 保最新）
func snapshotName(userID model.ID) string {
	return fmt.Sprintf("user-ws-%d", userID)
}

// readySnapshot 用户的最新 Ready 快照（恢复用）
func (m *Manager) readySnapshot(ctx context.Context, userID model.ID) (*opensandbox.SnapshotInfo, error) {
	items, err := m.client.ListSnapshotsByName(ctx, snapshotName(userID))
	if err != nil {
		return nil, err
	}
	var latest *opensandbox.SnapshotInfo
	for i := range items {
		if items[i].Status.State != opensandbox.SnapshotStateReady {
			continue
		}
		if latest == nil || items[i].CreatedAt.After(latest.CreatedAt) {
			latest = &items[i]
		}
	}
	return latest, nil
}

// Snapshot 任务结束后台调用：给沙箱打快照并 rotation（新的 Ready 后才删旧的，
// 任何时刻用户都有一份可用快照）。best-effort：失败只记日志，不影响任务。
func (m *Manager) Snapshot(ctx context.Context, row *model.Sandbox) {
	if row == nil {
		return
	}
	log := logger.From(ctx).With("sandboxRowId", row.ID, "userId", row.UserID, "opensandboxId", row.OpensandboxID)

	snapCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
	defer cancel()

	// ① 打新快照（返回时可能还在 Creating）
	info, err := m.client.SnapshotSandbox(snapCtx, row.OpensandboxID, snapshotName(row.UserID))
	if err != nil {
		log.Warn("创建工作区快照失败", "err", err)
		return
	}
	// ② 等新快照 Ready（通常秒级）
	if _, err := m.client.WaitSnapshotReady(snapCtx, info.ID, 2*time.Minute); err != nil {
		log.Warn("等待快照 Ready 失败（保留旧快照兜底）", "snapshotId", info.ID, "err", err)
		return
	}
	log.Info("工作区快照已就绪", "snapshotId", info.ID)

	// ③ 新快照 Ready 后清理旧的同名快照（保最新一份）
	items, err := m.client.ListSnapshotsByName(snapCtx, snapshotName(row.UserID))
	if err != nil {
		log.Warn("查询旧快照失败（跳过清理）", "err", err)
		return
	}
	for _, it := range items {
		if it.ID != info.ID {
			if derr := m.client.DeleteSnapshot(snapCtx, it.ID); derr != nil {
				log.Warn("删除旧快照失败", "oldSnapshotId", it.ID, "err", derr)
			}
		}
	}
}

// retryAcquire 并发冲突后的回读重连（只重试一次）
func (m *Manager) retryAcquire(ctx context.Context, userID model.ID) (Instance, *model.Sandbox, error) {
	row, err := m.repo.GetActiveByUser(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	ins, err := m.client.Connect(ctx, row.OpensandboxID)
	if err != nil {
		return nil, nil, err
	}
	return ins, row, nil
}

// Touch 任务完成后续期沙箱空闲计时
func (m *Manager) Touch(ctx context.Context, row *model.Sandbox) {
	if row == nil {
		return
	}
	if err := m.repo.Touch(ctx, row.ID, m.cfg.IdleTimeout); err != nil {
		logger.From(ctx).Warn("sandbox touch failed", "sandboxRowId", row.ID, "err", err)
	}
}

// StartGC 启动空闲回收循环（worker 进程入口调用一次）：
// 每 60s 扫一次过期 active 行 → 销毁沙箱 → 置 closed。
func (m *Manager) StartGC() {
	safe.Go(logger.L, "sandbox.gc", func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			m.RunGCCycle(context.Background())
		}
	})
}

// RunGCCycle 执行一轮回收（导出便于测试手动驱动）
func (m *Manager) RunGCCycle(ctx context.Context) {
	rows, err := m.repo.ListExpired(ctx, time.Now())
	if err != nil {
		logger.From(ctx).Error("sandbox gc list failed", "err", err)
		return
	}
	for _, row := range rows {
		m.closeRow(ctx, &row, "空闲超时回收")
	}
}

// closeRow 销毁沙箱 + 置 closed（独立 ctx：调用方 ctx 可能已取消）
func (m *Manager) closeRow(ctx context.Context, row *model.Sandbox, reason string) {
	log := logger.From(ctx).With("sandboxRowId", row.ID, "userId", row.UserID, "opensandboxId", row.OpensandboxID)

	destroyCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	err := m.client.Destroy(destroyCtx, row.OpensandboxID)
	cancel()
	if err != nil {
		log.Warn("sandbox destroy failed", "err", err, "reason", reason)
		// 销毁失败也关行：下次 Acquire 连接失败会再走重建；
		// 服务端 TTL（默认 24h）兜底最终回收
	} else {
		log.Info("sandbox closed", "reason", reason)
	}

	closeCtx, cancel2 := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel2()
	closeCtx = logger.ContextWithRequestID(closeCtx, logger.RequestIDFrom(ctx))
	if uid := logger.UserIDFrom(ctx); uid != 0 {
		closeCtx = logger.ContextWithUserID(closeCtx, uid)
	}
	if _, cerr := m.repo.MarkClosed(closeCtx, row.ID, reason); cerr != nil {
		log.Warn("sandbox mark closed failed", "err", cerr)
	}
}
