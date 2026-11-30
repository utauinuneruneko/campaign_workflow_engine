package delivery

import "time"

// Metrics 是投放平台针对某个任务返回的累计快照。
// Spend 为该任务截至目前累计消耗的金额，实现方必须保证同一 taskID 上单调不减。
type Metrics struct {
	Spend       int64
	Impressions int64
	Clicks      int64
	Likes       int64
	Comments    int64
	ReportedAt  time.Time
}

// Platform 模拟第三方投放平台的报表拉取能力。
// 约定 FetchMetrics 返回的是累计值，而非本次增量。
type Platform interface {
	FetchMetrics(taskID string) (Metrics, error)
}
