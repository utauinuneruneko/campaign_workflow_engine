package repo

import (
	"fmt"

	"github.com/utauinuneruneko/campaign_workflow_engine/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DeliveryMetricRepository owns persistence operations for per-task metrics.
type DeliveryMetricRepository struct {
	db *gorm.DB
}

func NewDeliveryMetricRepository(db *gorm.DB) *DeliveryMetricRepository {
	return &DeliveryMetricRepository{db: db}
}

// WithDB binds this repository to another handle, such as a transaction.
func (r *DeliveryMetricRepository) WithDB(db *gorm.DB) *DeliveryMetricRepository {
	return NewDeliveryMetricRepository(db)
}

func (r *DeliveryMetricRepository) GetByTaskID(taskID int64) (models.DeliveryMetric, error) {
	var metric models.DeliveryMetric
	if err := r.db.Where("workflow_task_id = ?", taskID).First(&metric).Error; err != nil {
		return models.DeliveryMetric{}, err
	}
	return metric, nil
}

// CreateIfAbsent inserts a metric row for the task. It returns 0 rows when a row
// for the same workflow_task_id already exists, letting callers retry the update path.
func (r *DeliveryMetricRepository) CreateIfAbsent(metric *models.DeliveryMetric) (int64, error) {
	result := r.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "workflow_task_id"}},
		DoNothing: true,
	}).Create(metric)
	if result.Error != nil {
		return 0, fmt.Errorf("create delivery metric: %w", result.Error)
	}
	return result.RowsAffected, nil
}

// UpdateByTaskID updates the metric row without a spend condition. It is used
// when the snapshot brings no new spend and only interaction data is refreshed.
func (r *DeliveryMetricRepository) UpdateByTaskID(
	taskID int64,
	updates map[string]interface{},
) (int64, error) {
	result := r.db.Model(&models.DeliveryMetric{}).
		Where("workflow_task_id = ?", taskID).
		Updates(updates)
	if result.Error != nil {
		return 0, fmt.Errorf("update delivery metric for task %d: %w", taskID, result.Error)
	}
	return result.RowsAffected, nil
}

// CASUpdateSpendByTaskID updates the metric only if its spend still equals oldSpend.
// It returns 0 rows when another writer changed the spend concurrently.
func (r *DeliveryMetricRepository) CASUpdateSpendByTaskID(
	taskID int64,
	oldSpend int64,
	updates map[string]interface{},
) (int64, error) {
	result := r.db.Model(&models.DeliveryMetric{}).
		Where("workflow_task_id = ? AND spend = ?", taskID, oldSpend).
		Updates(updates)
	if result.Error != nil {
		return 0, fmt.Errorf("update delivery metric for task %d: %w", taskID, result.Error)
	}
	return result.RowsAffected, nil
}
