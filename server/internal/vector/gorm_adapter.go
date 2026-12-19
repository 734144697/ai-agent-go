package vector

import (
	"gorm.io/gorm"
)

/*
 * GormDB：vector.DB 接口在 gorm 上的适配器。
 * pgvector 实现只依赖 Exec/Query 最小接口，未来换成不依赖 SQL 的
 * 向量库（Milvus/Qdrant）时，接口和实现互不影响。
 */
type GormDB struct{ DB *gorm.DB }

func (g GormDB) Exec(sql string, values ...any) error {
	return g.DB.Exec(sql, values...).Error
}

func (g GormDB) Query(sql string, dest any, values ...any) error {
	return g.DB.Raw(sql, values...).Scan(dest).Error
}
