package safe

import (
	"log/slog"
	"runtime/debug"
)

/*
 * safe：goroutine 的 panic 兜底。
 *
 * 背景：panic 只能被"它发生的那个 goroutine"的 recover 捕获。
 * gin 的 Recovery 只保护 HTTP 请求 goroutine；自己 go 出来的 goroutine
 * 一旦 panic，整个进程直接崩。所以所有自建 goroutine 都应经 safe.Go 启动。
 *
 * 适用边界：safe.Go 的 panic 行为只有"记日志"。
 * 如果 panic 后需要特定善后动作（发错误事件、改状态），或者收尾动作之间
 * 有顺序依赖（如先 recover 发消息再 close channel），请手写 defer recover，
 * 并利用 defer 栈"后注册先执行"控制顺序——参见 agent.StreamChat。
 */

// Go 启动一个带 panic 兜底的 goroutine：panic 被捕获、记日志（含堆栈），进程不挂。
// name 用于日志定位（哪个 goroutine 出的事）。
func Go(log *slog.Logger, name string, fn func()) {
	go func() {
		Run(log, name, fn)
	}()
}

// Run 直接执行 fn 并兜底 panic（不带 goroutine），需要返回值/自定义收尾时用它包一层
func Run(log *slog.Logger, name string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			log.Error("panic recovered",
				"where", name,
				"panic", r,
				"stack", string(debug.Stack()))
		}
	}()
	fn()
}
