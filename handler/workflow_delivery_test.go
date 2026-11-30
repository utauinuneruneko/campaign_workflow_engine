package handler

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/utauinuneruneko/campaign_workflow_engine/delivery"
	"github.com/utauinuneruneko/campaign_workflow_engine/models"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type stubPlatform struct {
	mu      sync.Mutex
	metrics delivery.Metrics
	err     error
}

func (s *stubPlatform) FetchMetrics(string) (delivery.Metrics, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return delivery.Metrics{}, s.err
	}
	return s.metrics, nil
}

func setupDeliveryTest(
	t *testing.T,
	budget int64,
) (*gorm.DB, *WorkerHandler, models.Campaign, models.WorkflowTask, *stubPlatform) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	dsn := filepath.Join(t.TempDir(), "delivery.db") + "?_busy_timeout=5000&_txlock=immediate"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(
		&models.Campaign{},
		&models.WorkflowTask{},
		&models.DeliveryMetric{},
	); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	approvedAt := now.Add(-time.Hour)
	campaign := models.Campaign{
		Name:         "delivery test",
		AdvertiserID: "adv-1",
		StartTime:    now.Add(-24 * time.Hour),
		EndTime:      now.Add(7 * 24 * time.Hour),
		Budget:       10_000,
		Status:       models.CampaignStatusDelivering,
		ApprovedAt:   &approvedAt,
	}
	if err := db.Create(&campaign).Error; err != nil {
		t.Fatal(err)
	}

	task := models.WorkflowTask{
		CampaignID:       campaign.ID,
		Status:           models.WorkflowTaskStatusRunning,
		Budget:           budget,
		StartTime:        now.Add(-time.Hour),
		PredictedEndTime: now.Add(6 * 24 * time.Hour),
		IdempotencyKey:   fmt.Sprintf("campaign-%d-delivery-1", campaign.ID),
	}
	if err := db.Create(&task).Error; err != nil {
		t.Fatal(err)
	}

	platform := &stubPlatform{}
	return db, NewWorkerHandler(db, platform), campaign, task, platform
}

func serveDelivery(h *WorkerHandler, workflowID int64) *httptest.ResponseRecorder {
	r := gin.New()
	r.POST("/workflows/:id/delivery", h.WorkflowDelivery)
	req := httptest.NewRequest(
		http.MethodPost,
		fmt.Sprintf("/workflows/%d/delivery", workflowID),
		nil,
	)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func reloadTask(t *testing.T, db *gorm.DB, id int64) models.WorkflowTask {
	t.Helper()
	var task models.WorkflowTask
	if err := db.First(&task, id).Error; err != nil {
		t.Fatal(err)
	}
	return task
}

func reloadCampaign(t *testing.T, db *gorm.DB, id int64) models.Campaign {
	t.Helper()
	var campaign models.Campaign
	if err := db.First(&campaign, id).Error; err != nil {
		t.Fatal(err)
	}
	return campaign
}

func loadMetric(t *testing.T, db *gorm.DB, taskID int64) models.DeliveryMetric {
	t.Helper()
	var metric models.DeliveryMetric
	if err := db.Where("workflow_task_id = ?", taskID).First(&metric).Error; err != nil {
		t.Fatal(err)
	}
	return metric
}

func TestDeliveryFirstSyncCreatesMetric(t *testing.T) {
	db, h, campaign, task, platform := setupDeliveryTest(t, 1_000)
	platform.metrics = delivery.Metrics{
		Spend: 300, Impressions: 1_000, Clicks: 50, Likes: 5, Comments: 2,
		ReportedAt: time.Now(),
	}

	rec := serveDelivery(h, task.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	metric := loadMetric(t, db, task.ID)
	if metric.Spend != 300 || metric.Impressions != 1_000 || metric.Clicks != 50 ||
		metric.Likes != 5 || metric.Comments != 2 {
		t.Fatalf("unexpected metric: %+v", metric)
	}
	if got := reloadTask(t, db, task.ID); got.Status != models.WorkflowTaskStatusRunning {
		t.Fatalf("task status=%v want RUNNING", got.Status)
	}
	if got := reloadCampaign(t, db, campaign.ID); got.SpentBudget != 300 {
		t.Fatalf("campaign spent=%d want 300", got.SpentBudget)
	}
}

func TestDeliveryRepeatedSnapshotIsIdempotent(t *testing.T) {
	db, h, campaign, task, platform := setupDeliveryTest(t, 1_000)
	platform.metrics = delivery.Metrics{Spend: 300, ReportedAt: time.Now()}

	if rec := serveDelivery(h, task.ID); rec.Code != http.StatusOK {
		t.Fatalf("first status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := serveDelivery(h, task.ID); rec.Code != http.StatusOK {
		t.Fatalf("second status=%d body=%s", rec.Code, rec.Body.String())
	}

	if got := loadMetric(t, db, task.ID); got.Spend != 300 {
		t.Fatalf("metric spend=%d want 300", got.Spend)
	}
	if got := reloadCampaign(t, db, campaign.ID); got.SpentBudget != 300 {
		t.Fatalf("campaign spent=%d want 300 (no double deduction)", got.SpentBudget)
	}
	var count int64
	db.Model(&models.DeliveryMetric{}).Where("workflow_task_id = ?", task.ID).Count(&count)
	if count != 1 {
		t.Fatalf("metric rows=%d want 1", count)
	}
}

func TestDeliveryReachingBudgetMarksSuccess(t *testing.T) {
	db, h, campaign, task, platform := setupDeliveryTest(t, 300)
	platform.metrics = delivery.Metrics{Spend: 300, ReportedAt: time.Now()}

	if rec := serveDelivery(h, task.ID); rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	got := reloadTask(t, db, task.ID)
	if got.Status != models.WorkflowTaskStatusSuccess {
		t.Fatalf("task status=%v want SUCCESS", got.Status)
	}
	if got.RealEndTime == nil {
		t.Fatal("real_end_time should be set")
	}
	if got := reloadCampaign(t, db, campaign.ID); got.SpentBudget != 300 {
		t.Fatalf("campaign spent=%d want 300", got.SpentBudget)
	}
}

func TestDeliveryClampsToTaskBudget(t *testing.T) {
	db, h, campaign, task, platform := setupDeliveryTest(t, 100)
	platform.metrics = delivery.Metrics{Spend: 500, ReportedAt: time.Now()}

	if rec := serveDelivery(h, task.ID); rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	if got := loadMetric(t, db, task.ID); got.Spend != 100 {
		t.Fatalf("metric spend=%d want 100 (clamped)", got.Spend)
	}
	if got := reloadCampaign(t, db, campaign.ID); got.SpentBudget != 100 {
		t.Fatalf("campaign spent=%d want 100", got.SpentBudget)
	}
	if got := reloadTask(t, db, task.ID); got.Status != models.WorkflowTaskStatusSuccess {
		t.Fatalf("task status=%v want SUCCESS", got.Status)
	}
}

func TestDeliveryPlatformErrorLeavesDBUntouched(t *testing.T) {
	db, h, campaign, task, platform := setupDeliveryTest(t, 1_000)
	platform.err = errors.New("boom")

	rec := serveDelivery(h, task.ID)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status=%d want 502 body=%s", rec.Code, rec.Body.String())
	}

	var count int64
	db.Model(&models.DeliveryMetric{}).Where("workflow_task_id = ?", task.ID).Count(&count)
	if count != 0 {
		t.Fatalf("metric rows=%d want 0", count)
	}
	if got := reloadCampaign(t, db, campaign.ID); got.SpentBudget != 0 {
		t.Fatalf("campaign spent=%d want 0", got.SpentBudget)
	}
}

func TestDeliveryAfterPredictedEndStillSyncs(t *testing.T) {
	db, h, _, task, platform := setupDeliveryTest(t, 1_000)
	past := time.Now().Add(-time.Hour)
	if err := db.Model(&models.WorkflowTask{}).Where("id = ?", task.ID).
		Update("predicted_end_time", past).Error; err != nil {
		t.Fatal(err)
	}
	platform.metrics = delivery.Metrics{Spend: 200, ReportedAt: time.Now()}

	if rec := serveDelivery(h, task.ID); rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := loadMetric(t, db, task.ID); got.Spend != 200 {
		t.Fatalf("metric spend=%d want 200", got.Spend)
	}
}

func TestDeliveryRejectsNonRunningTask(t *testing.T) {
	db, h, _, task, _ := setupDeliveryTest(t, 1_000)
	if err := db.Model(&models.WorkflowTask{}).Where("id = ?", task.ID).
		Update("status", models.WorkflowTaskStatusSuccess).Error; err != nil {
		t.Fatal(err)
	}

	rec := serveDelivery(h, task.ID)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status=%d want 409 body=%s", rec.Code, rec.Body.String())
	}
}

func TestDeliveryConcurrentSyncsDoNotDoubleSpend(t *testing.T) {
	db, h, campaign, task, platform := setupDeliveryTest(t, 1_000)
	platform.metrics = delivery.Metrics{Spend: 300, ReportedAt: time.Now()}

	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			serveDelivery(h, task.ID)
		}()
	}
	wg.Wait()

	if got := loadMetric(t, db, task.ID); got.Spend != 300 {
		t.Fatalf("metric spend=%d want 300", got.Spend)
	}
	if got := reloadCampaign(t, db, campaign.ID); got.SpentBudget != 300 {
		t.Fatalf("campaign spent=%d want 300 (no double deduction)", got.SpentBudget)
	}
	var count int64
	db.Model(&models.DeliveryMetric{}).Where("workflow_task_id = ?", task.ID).Count(&count)
	if count != 1 {
		t.Fatalf("metric rows=%d want 1", count)
	}
}
