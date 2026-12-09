//go:build integration

package ent

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"oneimg/internal/platform/config"
	"oneimg/internal/platform/postgres"
	"oneimg/internal/repository"
)

func TestReplicaTaskClaimLeaseAndRetry(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	db, err := postgres.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	client := postgres.NewEntClient(db)
	t.Cleanup(func() { _ = client.Close() })
	if err := postgres.EnsureSchema(ctx, client); err != nil {
		t.Fatal(err)
	}
	repo := NewReplicaTasks(client)
	key := uuid.NewString()
	now := time.Now().UTC().Truncate(time.Microsecond)
	task, err := repo.Enqueue(ctx, 190001, 290001, "copy", key)
	if err != nil {
		t.Fatal(err)
	}
	defer client.ReplicaTask.DeleteOneID(task.ID).Exec(ctx)

	var wg sync.WaitGroup
	leases := make(chan string, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lease, err := repo.Claim(ctx, now.Add(time.Second), time.Minute)
			if err == nil {
				leases <- lease.LeaseToken
				return
			}
			if !errors.Is(err, repository.ErrReplicaTaskEmpty) {
				t.Errorf("claim: %v", err)
			}
		}()
	}
	wg.Wait()
	close(leases)
	var token string
	for value := range leases {
		if token != "" {
			t.Fatalf("task claimed twice with leases %q and %q", token, value)
		}
		token = value
	}
	if token == "" {
		t.Fatal("task was not claimed")
	}
	if err := repo.Complete(ctx, task.ID, "late-worker", task.OperationVersion); !errors.Is(err, repository.ErrReplicaTaskLeaseLost) {
		t.Fatalf("late completion error = %v", err)
	}
	if changed, err := repo.RequeueExpired(ctx, now.Add(2*time.Minute)); err != nil || changed != 1 {
		t.Fatalf("requeue expired = %d, %v", changed, err)
	}
	second, err := repo.Claim(ctx, now.Add(2*time.Minute), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if second.LeaseToken == token {
		t.Fatal("reclaimed task reused its lease token")
	}
	if err := repo.Fail(ctx, task.ID, token, task.OperationVersion, "late error", now.Add(time.Hour)); !errors.Is(err, repository.ErrReplicaTaskLeaseLost) {
		t.Fatalf("stale failure error = %v", err)
	}
	if err := repo.Complete(ctx, task.ID, second.LeaseToken, second.Task.OperationVersion); err != nil {
		t.Fatal(err)
	}
	final, err := repo.Get(ctx, task.ID)
	if err != nil || final.Status != "success" || final.Attempts != 2 {
		t.Fatalf("final task = %+v, %v", final, err)
	}
}

func TestWorkersClaimFromNonemptyBacklog(t *testing.T) {
	ctx := t.Context()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	db, err := postgres.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	client := postgres.NewEntClient(db)
	t.Cleanup(func() { _ = client.Close() })
	if err := postgres.EnsureSchema(ctx, client); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	replicas := NewReplicaTasks(client)
	direct := NewDirectUploadTasks(client)
	var replicaIDs []int
	var directIDs []string
	for range 2 {
		row, err := replicas.Enqueue(ctx, 190002, 290002, "copy", uuid.NewString())
		if err != nil {
			t.Fatal(err)
		}
		replicaIDs = append(replicaIDs, row.ID)
		defer client.ReplicaTask.DeleteOneID(row.ID).Exec(ctx)
		id := uuid.NewString()
		client.DirectUploadTask.Create().SetID(id).SetUserID(190002).SetBucketID(290002).
			SetStatus("queued").SetObjectKey("direct/" + id).SetFilename("queued.png").
			SetDeclaredSize(1).SetReservedBytes(1).SetExpiresAt(now.Add(time.Minute)).SaveX(ctx)
		directIDs = append(directIDs, id)
		defer client.DirectUploadTask.DeleteOneID(id).Exec(ctx)
	}
	t.Run("replica", func(t *testing.T) {
		for _, id := range replicaIDs {
			task, err := replicas.Claim(ctx, now.Add(time.Second), time.Minute)
			if err != nil || task.Task.ID != id {
				t.Fatalf("claim = %d, %v, want %d", task.Task.ID, err, id)
			}
		}
	})
	t.Run("direct", func(t *testing.T) {
		for _, id := range directIDs {
			task, err := direct.Claim(ctx, now.Add(time.Second), time.Minute)
			if err != nil || task.ID != id {
				t.Fatalf("claim = %q, %v, want %q", task.ID, err, id)
			}
		}
	})
}
