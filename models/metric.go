package models

import (
	"time"
)

type DeliveryMetric struct {
	ID             int64     `gorm:"primaryKey" json:"id"`
	WorkflowTaskID int64     `gorm:"not null;uniqueIndex" json:"workflow_task_id"`
	Impressions    int64     `gorm:"not null;default:0" json:"impressions"`
	Clicks         int64     `gorm:"not null;default:0" json:"clicks"`
	Likes          int64     `gorm:"not null;default:0" json:"likes"`
	Comments       int64     `gorm:"not null;default:0" json:"comments"`
	Spend          int64     `gorm:"not null;default:0" json:"spend"`
	ReportedAt     time.Time `gorm:"not null;index" json:"reported_at"`
	CreateTime     time.Time `gorm:"column:create_time;autoCreateTime" json:"create_time"`
	ModifyTime     time.Time `gorm:"column:modify_time;autoUpdateTime" json:"modify_time"`
}

type Settlement struct {
	ID             int64     `gorm:"primaryKey" json:"id"`
	CampaignID     int64     `gorm:"not null;uniqueIndex" json:"campaign_id"`
	TotalSpend     int64     `gorm:"not null" json:"total_spend"`
	ValidTraffic   int64     `gorm:"not null" json:"valid_traffic"`
	InvalidTraffic int64     `gorm:"not null" json:"invalid_traffic"`
	Status         string    `gorm:"size:32;not null" json:"status"`
	CreateTime     time.Time `gorm:"column:create_time;autoCreateTime" json:"create_time"`
	ModifyTime     time.Time `gorm:"column:modify_time;autoUpdateTime" json:"modify_time"`
}
