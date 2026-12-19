package model

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"gorm.io/gorm"

	"ai-agent-go/server/internal/idgen"
)

/*
 * model：数据库表结构（每张表一个文件，gorm tag 即建表语句）。
 * 全局约定（v4）：
 *   1. 主键统一 int64 雪花 ID：Base 嵌入结构自动生成（internal/idgen），禁止自增序列；
 *   2. 对外 JSON 中所有 int64 ID 一律序列化为字符串（json:",string"）——
 *      雪花值超出 JS Number 2^53 精度，直接输出数字会被前端截断；
 *   3. 禁止数据库外键——关联关系靠字段 + 代码层维护，只建索引；
 *   4. 每个字段必须带 comment（建表自动生成列注释）；
 *   5. 所有表携带 created_at / updated_at（append-only 表除外，如 audit_logs）；
 *   6. 删除策略三类，删除策略矩阵见 docs/identity-design.md：
 *        软删（gorm.DeletedAt，回收站语义）：业务主体，被引用、误删要能恢复；
 *        硬删：关系/授权/派生/流水数据（撤权立即生效、可重建）；
 *        不删（status 承担生命周期）：用户/部门/企业等身份数据。
 *   7. 资源（kb/mcp/skill/agent）不带可见性字段，协作授权统一见 resource_grants。
 */

// ID 全库主键与关联 ID 类型：int64 雪花 ID（时间有序、应用侧生成）
type ID = int64

// Base 全库主键嵌入结构：各表嵌入即获得雪花主键，BeforeCreate 自动补 ID（批量插入同样生效）
type Base struct {
	// autoIncrement:false 必须显式声明——gorm 会默认把 64 位整型主键建成自增
	// （postgres 下生成 bigserial/序列），雪花 ID 是应用侧生成，不走序列。
	ID ID `gorm:"primaryKey;autoIncrement:false;comment:主键（雪花ID，应用侧生成，时间有序）" json:"id,string"`
}

// BeforeCreate gorm 钩子：主键为 0 时生成雪花 ID
func (b *Base) BeforeCreate(tx *gorm.DB) error {
	if b.ID == 0 {
		b.ID = idgen.Next()
	}
	return nil
}

/*
 * IDs：雪花 ID 列表的 JSON 载体。
 * 对外一律字符串数组（防 JS 2^53 精度丢失），Go 侧是 []ID；
 * 标准库不支持 []int64 元素级 ,string tag，故自定义 UnmarshalJSON。
 */
type IDs []ID

// UnmarshalJSON 兼容字符串数组（首选）与数字数组（容错）
func (s *IDs) UnmarshalJSON(b []byte) error {
	var arr []string
	if err := json.Unmarshal(b, &arr); err == nil {
		out := make([]ID, 0, len(arr))
		for _, x := range arr {
			if v, e := strconv.ParseInt(x, 10, 64); e == nil {
				out = append(out, v)
			}
		}
		*s = out
		return nil
	}
	var nums []int64
	if err := json.Unmarshal(b, &nums); err == nil {
		*s = nums
		return nil
	}
	return fmt.Errorf("model: 无法解析 ID 列表: %s", string(b))
}

/*
 * JSONB：jsonb 列的统一 Go 载体。
 * 空字符串写入 NULL——'' 不是合法 JSON，直接插入 jsonb 列会报
 * "invalid input syntax for type json"；NULL 读出为空字符串。
 * 非空内容必须是合法 JSON（由写入方保证，服务层构造时序列化）。
 */
type JSONB string

// Value 写库：空串 → NULL
func (j JSONB) Value() (driver.Value, error) {
	if j == "" {
		return nil, nil
	}
	return string(j), nil
}

// Scan 读库：NULL → 空串
func (j *JSONB) Scan(src any) error {
	if src == nil {
		*j = ""
		return nil
	}
	switch v := src.(type) {
	case string:
		*j = JSONB(v)
	case []byte:
		*j = JSONB(v)
	default:
		return fmt.Errorf("model: 无法把 %T 扫描为 JSONB", src)
	}
	return nil
}

// 时间戳列（各表按需嵌入；append-only 表只取 CreatedAt）
type Timestamps struct {
	CreatedAt time.Time `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt time.Time `gorm:"comment:更新时间" json:"updatedAt"`
}
