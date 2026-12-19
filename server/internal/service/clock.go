package service

import "time"

// nowUTC 当前时间（service 层统一入口，方便测试替换）
func nowUTC() time.Time { return time.Now() }
