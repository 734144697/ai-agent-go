package idgen

import (
	"fmt"
	"hash/fnv"
	"os"
	"sync"

	"github.com/bwmarrin/snowflake"
)

/*
 * idgen：全库统一的主键来源（雪花 ID）。
 *
 * 为什么不用自增 / uuid：
 *   - 自增依赖数据库序列，api/worker 双进程写入有竞争，分库分表受限；
 *   - uuid 是 36 字节随机串，主键索引膨胀且无序（B-tree 插入随机写）。
 * 雪花 ID：int64、应用侧生成、趋势递增——主键索引 append-only 插入，
 * 按 ID 排序≈按时间排序，8 字节即可表达全部关联列。
 *
 * 节点号（0~1023）必须在并发进程间错开：默认按 hostname+pid 哈希派生
 * （同机多进程天然不同），跨机部署可用 SNOWFLAKE_NODE_ID 显式指定。
 *
 * 进程启动时必须调用 Init（api 与 worker 都要），未初始化即生成 ID 会 panic——
 * 宁可启动失败，不能插出主键为 0/重复的脏数据。
 */

var (
	mu   sync.RWMutex
	node *snowflake.Node
)

// Init 初始化雪花节点。nodeID 取值 0~1023；传 0（未配置）时按 hostname+pid 派生。
func Init(nodeID int64) error {
	if nodeID <= 0 {
		nodeID = deriveNodeID()
	}
	n, err := snowflake.NewNode(nodeID)
	if err != nil {
		return fmt.Errorf("idgen: 初始化雪花节点失败(node=%d): %w", nodeID, err)
	}
	mu.Lock()
	node = n
	mu.Unlock()
	return nil
}

// Next 生成一个雪花 ID（int64，趋势递增）
func Next() int64 {
	mu.RLock()
	n := node
	mu.RUnlock()
	if n == nil {
		panic("idgen: 未初始化，进程启动时必须调用 idgen.Init")
	}
	return n.Generate().Int64()
}

// deriveNodeID 按 hostname+pid 派生节点号（0~1023）：同机多进程天然错开，
// 重启后 pid 变化节点号也变，不会与旧进程撞号。
func deriveNodeID() int64 {
	host, _ := os.Hostname()
	h := fnv.New32a()
	_, _ = fmt.Fprintf(h, "%s-%d", host, os.Getpid())
	return int64(h.Sum32() % 1024)
}
