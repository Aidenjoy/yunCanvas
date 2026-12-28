package mediaattempt

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"infinite-canvas/backend/internal/beeftv"
	"infinite-canvas/backend/internal/model"
	"infinite-canvas/backend/internal/modelcatalog"
	"infinite-canvas/backend/internal/repository"
	localtask "infinite-canvas/backend/internal/task"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func openTestMediaAttemptRepo(t *testing.T) (*repository.Repository, *gorm.DB) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "mediaattempt-test.db")
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&model.Task{}, &model.RouteAttempt{}, &model.ImageSubmission{}, &model.ApiCallLog{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil && sqlDB != nil {
			_ = sqlDB.Close()
		}
	})
	return repository.New(db), db
}

func TestFailedVideosForRecoveryExcludesRejectedNoJob(t *testing.T) {
	repo, db := openTestMediaAttemptRepo(t)
	task := model.Task{
		ID:       "vid-402-rejected",
		UserID:   "user-1",
		Type:     "canvas_video",
		Status:   model.TaskStatusFailed,
		Stage:    "调用失败",
		Error:    "可用积分不足。请先获取积分（前往积分超市充值或开通会员）后重试。",
		RouteRun: 1,
	}
	attempt := model.RouteAttempt{
		ID:            "attempt-402",
		TaskID:        task.ID,
		RouteRun:      1,
		AttemptNumber: 1,
		Status:        "failed",
		DispatchState: "rejected_no_job",
		FailureCode:   "insufficient_points",
		StartedAt:     time.Now(),
	}
	sub := model.ImageSubmission{
		AttemptID:   attempt.ID,
		TaskID:      task.ID,
		UserID:      task.UserID,
		QueryCipher: "encrypted-query-cipher",
		SendCount:   1,
	}
	for _, row := range []any{&task, &attempt, &sub} {
		if err := db.Create(row).Error; err != nil {
			t.Fatalf("seed row: %v", err)
		}
	}

	candidates, err := repo.FailedVideosForRecovery("", 10)
	if err != nil {
		t.Fatalf("FailedVideosForRecovery: %v", err)
	}
	if len(candidates) != 0 {
		t.Fatalf("expected 0 recovery candidates for rejected_no_job video task, got %d (%s)", len(candidates), candidates[0].ID)
	}
}

func TestResolveMissingManagedSubmissionStopsPollingOn404(t *testing.T) {
	repo, db := openTestMediaAttemptRepo(t)
	svc := New(Dependencies{Repository: repo})

	t.Run("rejected_no_job converges to RecoveryNoResult immediately", func(t *testing.T) {
		task := model.Task{
			ID:       "vid-404-rejected",
			UserID:   "user-1",
			Type:     "canvas_video",
			Status:   model.TaskStatusFailed,
			RouteRun: 1,
		}
		attempt := model.RouteAttempt{
			ID:            "attempt-404-rejected",
			TaskID:        task.ID,
			RouteRun:      1,
			AttemptNumber: 1,
			DispatchState: "rejected_no_job",
			StartedAt:     time.Now(),
		}
		for _, row := range []any{&task, &attempt} {
			if err := db.Create(row).Error; err != nil {
				t.Fatalf("seed: %v", err)
			}
		}

		outcome, resubmitted, err := svc.ResolveMissingManagedSubmission(context.Background(), task)
		if err != nil || resubmitted || outcome != localtask.RecoveryNoResult {
			t.Fatalf("got (outcome=%q, resubmitted=%v, err=%v), want (%q, false, nil)", outcome, resubmitted, err, localtask.RecoveryNoResult)
		}
	})

	t.Run("missing route attempt converges to RecoveryUnrecoverable immediately", func(t *testing.T) {
		task := model.Task{
			ID:       "vid-404-no-attempt",
			UserID:   "user-1",
			Type:     "canvas_video",
			Status:   model.TaskStatusFailed,
			RouteRun: 1,
		}
		if err := db.Create(&task).Error; err != nil {
			t.Fatalf("seed: %v", err)
		}

		outcome, resubmitted, err := svc.ResolveMissingManagedSubmission(context.Background(), task)
		if err != nil || resubmitted || outcome != localtask.RecoveryUnrecoverable {
			t.Fatalf("got (outcome=%q, resubmitted=%v, err=%v), want (%q, false, nil)", outcome, resubmitted, err, localtask.RecoveryUnrecoverable)
		}
	})
}

type stubAttemptStore struct {
	modelcatalog.RouteStore
	saved *model.RouteAttempt
}

func (s *stubAttemptStore) SaveRouteAttempt(attempt *model.RouteAttempt) error {
	cp := *attempt
	s.saved = &cp
	return nil
}

func TestVideo403PermissionRejectionConvergesAtSourceAndSkipsRecovery(t *testing.T) {
	repo, db := openTestMediaAttemptRepo(t)
	now := time.Now()
	poll := now.Add(20 * time.Second)
	leaseExp := now.Add(time.Minute)
	task := model.Task{
		ID:             "c82e84936769c2008d260a0bc588f570",
		UserID:         "user-10",
		Type:           "canvas_video",
		Status:         model.TaskStatusRunning,
		Stage:          "提交中",
		LeaseOwner:     "worker-1",
		LeaseExpiresAt: &leaseExp,
		RouteRun:       0,
		NextPollAt:     &poll,
	}
	if err := db.Create(&task).Error; err != nil {
		t.Fatalf("seed task: %v", err)
	}

	// 1. FinishRouteAttempt on HTTP 403 -> dispatch_state = rejected_no_job
	store := &stubAttemptStore{}
	attempt := &model.RouteAttempt{
		ID:            "ATTEMPT_000096",
		TaskID:        task.ID,
		RouteRun:      0,
		AttemptNumber: 1,
		StartedAt:     now,
	}
	modelcatalog.FinishRouteAttempt(
		store,
		attempt,
		&task,
		errors.New("模型请求被拒绝"),
		"当前渠道没有使用该模型的权限。",
		modelcatalog.FailureInfo{StatusCode: http.StatusForbidden},
		modelcatalog.ImageSubmissionView{},
		time.Now,
	)
	if store.saved == nil || store.saved.DispatchState != "rejected_no_job" {
		t.Fatalf("expected dispatch_state=rejected_no_job for HTTP 403, got %+v", store.saved)
	}
	if err := db.Create(store.saved).Error; err != nil {
		t.Fatalf("save attempt: %v", err)
	}
	sub := model.ImageSubmission{
		AttemptID:   store.saved.ID,
		TaskID:      task.ID,
		UserID:      task.UserID,
		QueryCipher: "cipher-403",
		SendCount:   1,
	}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatalf("save submission: %v", err)
	}

	// 2. UpdateTaskTerminalState persists recovery_outcome=no_result and clears next_poll_at
	updated, err := repo.UpdateTaskTerminalState(task.ID, "worker-1", model.TaskStatusRunning, model.TaskStatusFailed, "任务失败", "当前渠道没有使用该模型的权限。", "permission", now)
	if err != nil || !updated {
		t.Fatalf("UpdateTaskTerminalState = (%v, %v), want (true, nil)", updated, err)
	}
	stored, err := repo.Task(task.ID)
	if err != nil {
		t.Fatalf("load task: %v", err)
	}
	if stored.RecoveryOutcome == nil || *stored.RecoveryOutcome != localtask.RecoveryNoResult {
		t.Fatalf("expected recovery_outcome=no_result, got %v", stored.RecoveryOutcome)
	}
	if stored.NextPollAt != nil {
		t.Fatalf("expected next_poll_at=nil, got %v", stored.NextPollAt)
	}

	// 3. FailedVideosForRecovery must return 0 candidates
	candidates, err := repo.FailedVideosForRecovery("", 10)
	if err != nil {
		t.Fatalf("FailedVideosForRecovery: %v", err)
	}
	if len(candidates) != 0 {
		t.Fatalf("expected 0 recovery candidates for 403 permission rejection, got %d", len(candidates))
	}
}

func TestLegacyDirtyPermissionTaskConvergesOnFirstRecoveryAnd404(t *testing.T) {
	repo, db := openTestMediaAttemptRepo(t)
	svc := New(Dependencies{Repository: repo})
	now := time.Now().Add(-5 * time.Second)

	// Pre-seed legacy upgraded dirty row: status=failed, error_code=permission,
	// provider_request_id='', recovery_outcome=NULL, next_poll_at=now, dispatch_state=submission_unknown
	dirty := model.Task{
		ID:                "2e7c58743a19c713d1a09778515dab88",
		UserID:            "user-10",
		Type:              "canvas_video",
		Status:            model.TaskStatusFailed,
		Stage:             "submission_unknown",
		ErrorCode:         "permission",
		Error:             "当前渠道没有使用该模型的权限。",
		ProviderRequestID: "",
		RecoveryOutcome:   nil,
		NextPollAt:        &now,
		RouteRun:          0,
	}
	attempt := model.RouteAttempt{
		ID:            "ATTEMPT_000097",
		TaskID:        dirty.ID,
		RouteRun:      0,
		AttemptNumber: 1,
		Status:        "failed",
		DispatchState: "submission_unknown",
		FailureCode:   "upstream_403",
		StartedAt:     now,
	}
	for _, row := range []any{&dirty, &attempt} {
		if err := db.Create(row).Error; err != nil {
			t.Fatalf("seed dirty row: %v", err)
		}
	}

	// 1. ResolveMissingManagedSubmission converges immediately on 404 even when dispatch_state != rejected_no_job
	outcome, resubmitted, err := svc.ResolveMissingManagedSubmission(context.Background(), dirty)
	if err != nil || resubmitted || outcome != localtask.RecoveryNoResult {
		t.Fatalf("ResolveMissingManagedSubmission = (%q, %v, %v), want (%q, false, nil)", outcome, resubmitted, err, localtask.RecoveryNoResult)
	}

	// 2. ClassifyFailedVideoQueryOutcome converges immediately on MediaTaskMissingError
	missingErr := &beeftv.MediaTaskMissingError{}
	if classified := ClassifyFailedVideoQueryOutcome(dirty, "", missingErr, time.Now()); classified != localtask.RecoveryNoResult {
		t.Fatalf("ClassifyFailedVideoQueryOutcome = %q, want %q", classified, localtask.RecoveryNoResult)
	}

	// 3. One pass of RecoverFailedVideo converges recovery_outcome=no_result and clears next_poll_at without hitting upstream
	upstreamCalls := 0
	err = localtask.RecoverFailedVideo(
		context.Background(),
		repo,
		func(*model.Task) {},
		func(context.Context, model.Task) (bool, error) {
			upstreamCalls++
			return true, nil
		},
		func(model.Task, time.Time) bool { return false },
		func(target *model.Task, claimUserID string) {
			localtask.RecordMissingVideoReceiptOutcome(repo, func() string { return "lease-1" }, nil, func(model.Task) time.Duration { return time.Minute }, target, claimUserID)
		},
		func(*model.Task, string) {},
		func(context.Context, *model.Task, string) (*localtask.ProviderTaskQueryResult, error) {
			upstreamCalls++
			return nil, nil
		},
		func(model.Task) time.Duration { return time.Minute },
		func(target *model.Task, claimUserID string, fn func(*model.Task) error) error {
			return localtask.WithFailedVideoRecoveryLease(repo, func() string { return "lease-2" }, target, claimUserID, fn)
		},
		dirty,
	)
	if err != nil {
		t.Fatalf("RecoverFailedVideo error = %v", err)
	}
	if upstreamCalls != 0 {
		t.Fatalf("expected 0 upstream calls for definite rejection dirty row, got %d", upstreamCalls)
	}
	converged, err := repo.Task(dirty.ID)
	if err != nil {
		t.Fatalf("reload task: %v", err)
	}
	if converged.RecoveryOutcome == nil || *converged.RecoveryOutcome != localtask.RecoveryNoResult {
		t.Fatalf("expected converged recovery_outcome=no_result, got %v", converged.RecoveryOutcome)
	}
	if converged.NextPollAt != nil {
		t.Fatalf("expected converged next_poll_at=nil, got %v", converged.NextPollAt)
	}

	// 4. Subsequent FailedVideosForRecovery returns 0 candidates (polling strictly 0)
	candidates, err := repo.FailedVideosForRecovery("", 10)
	if err != nil {
		t.Fatalf("FailedVideosForRecovery after convergence: %v", err)
	}
	if len(candidates) != 0 {
		t.Fatalf("expected 0 candidates after convergence, got %d", len(candidates))
	}
}
