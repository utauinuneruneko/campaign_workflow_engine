package handler

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/utauinuneruneko/campaign_workflow_engine/delivery"
	"github.com/utauinuneruneko/campaign_workflow_engine/models"
	"github.com/utauinuneruneko/campaign_workflow_engine/repo"
	"gorm.io/gorm"
)

const maxDeliverySyncAttempts = 3

var (
	errWorkflowNotRunning     = errors.New("workflow is not running")
	errWorkflowDeliveryClosed = errors.New("workflow delivery period is closed")
	errDeliverySyncConflict   = errors.New("delivery sync conflict")
	errDeliveryPlatform       = errors.New("delivery platform unavailable")
)

func (h *WorkerHandler) WorkflowDelivery(c *gin.Context) {
	workflowID, ok := parseWorkflowID(c)
	if !ok {
		return
	}

	task, err := repo.NewWorkflowRepository(h.worker.GetDB()).GetByID(workflowID)
	if err != nil {
		h.respondWorkflowDelivery(c, err, models.WorkflowTask{}, models.DeliveryMetric{})
		return
	}
	if task.Status != models.WorkflowTaskStatusRunning {
		h.respondWorkflowDelivery(c, errWorkflowNotRunning, task, models.DeliveryMetric{})
		return
	}

	snapshot, err := h.platform.FetchMetrics(strconv.FormatInt(workflowID, 10))
	if err != nil {
		h.respondWorkflowDelivery(c, fmt.Errorf("%w: %v", errDeliveryPlatform, err), task, models.DeliveryMetric{})
		return
	}

	var updatedTask models.WorkflowTask
	var updatedMetric models.DeliveryMetric
	err = h.runDeliverySync(workflowID, snapshot, &updatedTask, &updatedMetric)
	h.respondWorkflowDelivery(c, err, updatedTask, updatedMetric)
}

func parseWorkflowID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid workflow ID"})
		return 0, false
	}
	return id, true
}

func (h *WorkerHandler) runDeliverySync(
	workflowID int64,
	snapshot delivery.Metrics,
	updatedTask *models.WorkflowTask,
	updatedMetric *models.DeliveryMetric,
) error {
	for attempt := 0; attempt < maxDeliverySyncAttempts; attempt++ {
		err := h.worker.GetDB().Transaction(func(tx *gorm.DB) error {
			return h.applyDeliverySnapshot(tx, workflowID, snapshot, updatedTask, updatedMetric)
		})
		if errors.Is(err, errDeliverySyncConflict) {
			continue
		}
		return err
	}
	return errDeliverySyncConflict
}

func (h *WorkerHandler) applyDeliverySnapshot(
	tx *gorm.DB,
	workflowID int64,
	snapshot delivery.Metrics,
	updatedTask *models.WorkflowTask,
	updatedMetric *models.DeliveryMetric,
) error {
	now := time.Now()

	task, err := repo.NewWorkflowRepository(tx).GetByID(workflowID)
	if err != nil {
		return err
	}
	if task.Status != models.WorkflowTaskStatusRunning {
		return errWorkflowNotRunning
	}

	campaign, err := repo.NewCampaignRepository(tx).GetByID(task.CampaignID)
	if err != nil {
		return err
	}
	if campaign.Status != models.CampaignStatusDelivering || !campaign.EndTime.After(now) {
		return errWorkflowDeliveryClosed
	}

	metricRepo := repo.NewDeliveryMetricRepository(tx)
	metric, hasMetric, err := h.loadMetric(metricRepo, workflowID)
	if err != nil {
		return err
	}
	currentSpend := int64(0)
	if hasMetric {
		currentSpend = metric.Spend
	}

	delta := clampDelta(snapshot.Spend-currentSpend, task.Budget-currentSpend)
	delta = clampDelta(delta, campaign.Budget-campaign.SpentBudget)
	newSpend := currentSpend + delta
	reportedAt := snapshot.ReportedAt
	if reportedAt.IsZero() {
		reportedAt = now
	}

	interactions := map[string]interface{}{
		"impressions": snapshot.Impressions,
		"clicks":      snapshot.Clicks,
		"likes":       snapshot.Likes,
		"comments":    snapshot.Comments,
		"reported_at": reportedAt,
	}

	switch {
	case !hasMetric:
		created, err := metricRepo.CreateIfAbsent(&models.DeliveryMetric{
			WorkflowTaskID: workflowID,
			Impressions:    snapshot.Impressions,
			Clicks:         snapshot.Clicks,
			Likes:          snapshot.Likes,
			Comments:       snapshot.Comments,
			Spend:          newSpend,
			ReportedAt:     reportedAt,
		})
		if err != nil {
			return err
		}
		if created == 0 {
			return errDeliverySyncConflict
		}
	case delta > 0:
		interactions["spend"] = newSpend
		rows, err := metricRepo.CASUpdateSpendByTaskID(workflowID, currentSpend, interactions)
		if err != nil {
			return err
		}
		if rows == 0 {
			return errDeliverySyncConflict
		}
	default:
		if _, err := metricRepo.UpdateByTaskID(workflowID, interactions); err != nil {
			return err
		}
	}

	if newSpend >= task.Budget {
		if _, err := repo.NewWorkflowRepository(tx).MarkSuccessIfRunning(task.ID, now); err != nil {
			return err
		}
	}

	if delta > 0 {
		rows, err := repo.NewCampaignRepository(tx).AddSpentBudget(campaign.ID, delta)
		if err != nil {
			return err
		}
		if rows == 0 {
			return errDeliverySyncConflict
		}
	}

	reloadedTask, err := repo.NewWorkflowRepository(tx).GetByID(task.ID)
	if err != nil {
		return fmt.Errorf("reload workflow task: %w", err)
	}
	reloadedMetric, err := metricRepo.GetByTaskID(workflowID)
	if err != nil {
		return fmt.Errorf("reload delivery metric: %w", err)
	}
	*updatedTask = reloadedTask
	*updatedMetric = reloadedMetric
	return nil
}

func (h *WorkerHandler) loadMetric(
	metricRepo *repo.DeliveryMetricRepository,
	workflowID int64,
) (models.DeliveryMetric, bool, error) {
	metric, err := metricRepo.GetByTaskID(workflowID)
	if err == nil {
		return metric, true, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return models.DeliveryMetric{}, false, nil
	}
	return models.DeliveryMetric{}, false, err
}

// clampDelta 把增量限制在当前允许的剩余额度内。
func clampDelta(delta, remaining int64) int64 {
	if delta <= 0 || remaining <= 0 {
		return 0
	}
	if delta > remaining {
		return remaining
	}
	return delta
}

func (h *WorkerHandler) respondWorkflowDelivery(
	c *gin.Context,
	err error,
	task models.WorkflowTask,
	metric models.DeliveryMetric,
) {
	switch {
	case err == nil:
		c.JSON(http.StatusOK, gin.H{
			"workflow": task,
			"metric":   metric,
		})
	case errors.Is(err, gorm.ErrRecordNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "workflow not found"})
	case errors.Is(err, errWorkflowNotRunning),
		errors.Is(err, errWorkflowDeliveryClosed):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	case errors.Is(err, errDeliveryPlatform):
		c.JSON(http.StatusBadGateway, gin.H{"error": errDeliveryPlatform.Error()})
	case errors.Is(err, errDeliverySyncConflict):
		c.JSON(http.StatusConflict, gin.H{"error": "concurrent delivery sync, please retry"})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to sync workflow delivery"})
	}
}
