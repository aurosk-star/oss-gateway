//go:build integration

package ent

import (
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"oneimg/internal/platform/config"
	"oneimg/internal/platform/postgres"
	"oneimg/internal/repository"
)

func TestStorageCheckLeasesRecoverAndFencePreviousWorker(t *testing.T) {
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
	defer client.Close()
	if err := postgres.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	bucket := client.StorageBucket.Create().SetName("probe-" + uuid.NewString()).SetType("webdav").SaveX(ctx)
	defer client.StorageBucket.DeleteOne(bucket).Exec(ctx)
	checks := NewStorageHealth(client)
	now := time.Now().UTC().Truncate(time.Microsecond)
	slot := now.Truncate(5 * time.Minute)
	first, err := checks.Claim(ctx, bucket.ID, slot, now, time.Second)
	if err != nil || first.ID == 0 {
		t.Fatalf("initial claim = %+v, %v", first, err)
	}
	if active, err := checks.Claim(ctx, bucket.ID, slot, now, time.Second); err != nil || active.ID != 0 {
		t.Fatalf("accepted active lease = %+v, %v", active, err)
	}
	if err := checks.Release(ctx, first); err != nil {
		t.Fatal(err)
	}
	second, err := checks.Claim(ctx, bucket.ID, slot, now, time.Second)
	if err != nil || second.ID != first.ID || second.Token == first.Token {
		t.Fatalf("reclaim after shutdown = %+v, %v", second, err)
	}
	// Compete after the second worker disappears without releasing its lease.
	results := make(chan repository.StorageCheckLease, 8)
	var wg sync.WaitGroup
	for range cap(results) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lease, err := checks.Claim(ctx, bucket.ID, slot, now.Add(2*time.Second), time.Minute)
			if err != nil {
				t.Error(err)
			}
			results <- lease
		}()
	}
	wg.Wait()
	close(results)
	var winner repository.StorageCheckLease
	for lease := range results {
		if lease.ID == 0 {
			continue
		}
		if winner.ID != 0 {
			t.Fatal("multiple workers reclaimed the expired lease")
		}
		winner = lease
	}
	if winner.ID != second.ID || winner.Token == second.Token {
		t.Fatalf("reclaim after process crash = %+v", winner)
	}
	if err := checks.Complete(ctx, second, repository.StorageCheck{CheckedAt: now.Add(time.Millisecond), Message: "stale"}); err != nil {
		t.Fatal(err)
	}
	if row := client.StorageCheck.GetX(ctx, winner.ID); row.CheckedAt != nil {
		t.Fatalf("stale instance changed the result: %+v", row)
	}
	if err := checks.Complete(ctx, winner, repository.StorageCheck{CheckedAt: now.Add(3 * time.Second), Success: true}); err != nil {
		t.Fatal(err)
	}
	if row := client.StorageCheck.GetX(ctx, winner.ID); row.CheckedAt == nil || !row.Success || row.LeaseToken != "" {
		t.Fatalf("completion was not committed: %+v", row)
	}
}
