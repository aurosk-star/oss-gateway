package service

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

const (
	storageCheckInterval = 5 * time.Minute
	storageCheckSlots    = 60
	storageCheckWorkers  = 4
	storageCheckLease    = 45 * time.Second
	storageCheckRetry    = 15 * time.Second
)

type StorageHealth struct {
	buckets repository.StorageBucketRepository
	checks  repository.StorageHealth
	cipher  SecretCipher
	drivers StorageDriverFactory
	now     func() time.Time
}

func NewStorageHealth(buckets repository.StorageBucketRepository, checks repository.StorageHealth, cipher SecretCipher, drivers StorageDriverFactory, now func() time.Time) *StorageHealth {
	return &StorageHealth{buckets: buckets, checks: checks, cipher: cipher, drivers: drivers, now: now}
}

type StorageHealthView struct {
	IntervalSeconds int                   `json:"interval_seconds"`
	Slots           int                   `json:"slots"`
	WindowStart     time.Time             `json:"window_start"`
	WindowEnd       time.Time             `json:"window_end"`
	Buckets         []StorageBucketHealth `json:"buckets"`
}

type StorageBucketHealth struct {
	ID     int                       `json:"id"`
	Name   string                    `json:"name"`
	Type   string                    `json:"type"`
	Status string                    `json:"status"`
	Rate   *float64                  `json:"success_rate"`
	P50    *float64                  `json:"p50_ms"`
	Checks []repository.StorageCheck `json:"checks"`
}

func (s *StorageHealth) View(ctx context.Context, actor domain.Principal) (StorageHealthView, error) {
	if !actor.CanManage() || (actor.Role != domain.RoleAdmin && !actor.CanManagePermission("storage:create") &&
		!actor.CanManagePermission("storage:update") && !actor.CanManagePermission("storage:delete")) {
		return StorageHealthView{}, domain.Wrap(domain.KindForbidden, "无权查看存储监控", nil)
	}
	buckets, err := s.buckets.List(ctx)
	if err != nil {
		return StorageHealthView{}, err
	}
	end := s.now().UTC().Truncate(storageCheckInterval)
	start := end.Add(-storageCheckInterval * (storageCheckSlots - 1))
	checks, err := s.checks.History(ctx, start)
	if err != nil {
		return StorageHealthView{}, err
	}
	byBucket := make(map[int][]repository.StorageCheck, len(buckets))
	for _, check := range checks {
		byBucket[check.BucketID] = append(byBucket[check.BucketID], check)
	}
	result := StorageHealthView{
		IntervalSeconds: int(storageCheckInterval.Seconds()), Slots: storageCheckSlots, WindowStart: start, WindowEnd: end,
		Buckets: make([]StorageBucketHealth, 0, len(buckets)),
	}
	for _, bucket := range buckets {
		result.Buckets = append(result.Buckets, summarizeStorageChecks(bucket, byBucket[bucket.ID], end))
	}
	return result, nil
}

func summarizeStorageChecks(bucket domain.StorageBucket, checks []repository.StorageCheck, currentSlot time.Time) StorageBucketHealth {
	result := StorageBucketHealth{ID: bucket.ID, Name: bucket.Name, Type: bucket.Type, Status: "pending",
		Checks: append([]repository.StorageCheck{}, checks...)}
	if bucket.Disabled {
		result.Status = "paused"
	} else if len(checks) > 0 {
		last := checks[len(checks)-1]
		switch {
		case last.Slot.Before(currentSlot.Add(-storageCheckInterval)):
			result.Status = "stale"
		case last.Success:
			result.Status = "healthy"
		default:
			result.Status = "failed"
		}
	}
	if len(checks) == 0 {
		return result
	}
	durations := make([]int, 0, len(checks))
	for _, check := range checks {
		if check.Success {
			durations = append(durations, check.DurationMS)
		}
	}
	rate := 100 * float64(len(durations)) / float64(len(checks))
	result.Rate = &rate
	if count := len(durations); count > 0 {
		slices.Sort(durations)
		median := (float64(durations[(count-1)/2]) + float64(durations[count/2])) / 2
		result.P50 = &median
	}
	return result
}

func (s *StorageHealth) Run(ctx context.Context) {
	for ctx.Err() == nil {
		slot := s.now().UTC().Truncate(storageCheckInterval)
		if err := s.runSlot(ctx, slot); err != nil && ctx.Err() == nil {
			slog.Warn("storage health check", "error", err)
		}
		delay := max(slot.Add(storageCheckInterval).Sub(s.now()), 0)
		timer := time.NewTimer(min(delay, storageCheckRetry))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (s *StorageHealth) runSlot(ctx context.Context, slot time.Time) error {
	dbCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	buckets, err := s.buckets.List(dbCtx)
	if err == nil {
		err = s.checks.Prune(dbCtx, slot.Add(-24*time.Hour))
	}
	cancel()
	if err != nil {
		return err
	}

	probeCtx, cancel := context.WithDeadline(ctx, slot.Add(storageCheckInterval))
	defer cancel()
	jobs := make(chan domain.StorageBucket)
	var workers sync.WaitGroup
	for range min(storageCheckWorkers, len(buckets)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for bucket := range jobs {
				if err := s.check(probeCtx, bucket, slot); err != nil && probeCtx.Err() == nil {
					slog.Warn("record storage health check", "bucket_id", bucket.ID, "error", err)
				}
			}
		}()
	}
	defer workers.Wait()
	defer close(jobs)
	for _, bucket := range buckets {
		if bucket.Disabled {
			continue
		}
		select {
		case jobs <- bucket:
		case <-probeCtx.Done():
			return nil
		}
	}
	return nil
}

func (s *StorageHealth) check(ctx context.Context, bucket domain.StorageBucket, slot time.Time) error {
	claimCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	lease, err := s.checks.Claim(claimCtx, bucket.ID, slot, s.now().UTC(), storageCheckLease)
	cancel()
	if err != nil || lease.ID == 0 {
		return err
	}
	started := s.now()
	manager := storageManagementService{cipher: s.cipher, drivers: s.drivers}
	config, err := manager.decryptConfig(bucket.ConfigCiphertext)
	message := ""
	if err != nil {
		message = "存储配置无法读取"
	} else if err = manager.probe(ctx, bucket, config); err != nil {
		var failure *domain.Error
		message = "连接测试失败"
		if errors.As(err, &failure) {
			message = failure.Message
		}
	}
	if ctx.Err() != nil {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return s.checks.Release(releaseCtx, lease)
	}
	ended := s.now()
	recordCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return s.checks.Complete(recordCtx, lease, repository.StorageCheck{
		CheckedAt: ended.UTC(), Success: err == nil, DurationMS: int(max(ended.Sub(started).Milliseconds(), 0)), Message: message,
	})
}
