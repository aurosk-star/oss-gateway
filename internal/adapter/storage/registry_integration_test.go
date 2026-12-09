//go:build integration

package storage

import (
	"encoding/json"
	"sync"
	"testing"

	"github.com/google/uuid"
	"oneimg/internal/platform/config"
	"oneimg/internal/platform/postgres"
)

func TestRegistryReusesConfigAndHonorsDisable(t *testing.T) {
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
	configFor := func(endpoint string) string {
		data, err := json.Marshal(Config{Endpoint: endpoint, Username: "test", Password: "test"})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	row := client.StorageBucket.Create().SetName("registry-" + uuid.NewString()).SetType("webdav").
		SetConfigCiphertext(configFor("https://example.com/a")).SaveX(ctx)
	defer client.StorageBucket.DeleteOne(row).Exec(ctx)
	decryptions := 0
	registry := NewRegistry(client, func(raw string) (string, error) {
		decryptions++
		return raw, nil
	}, t.TempDir(), cfg.ConfigSecret, nil)
	defer registry.Close()

	drivers := make([]Driver, 8)
	var wg sync.WaitGroup
	for i := range drivers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			driver, err := registry.Resolve(ctx, row.ID)
			if err != nil {
				t.Error(err)
			}
			drivers[i] = driver
		}()
	}
	wg.Wait()
	for _, driver := range drivers {
		if driver == nil || driver != drivers[0] {
			t.Fatal("concurrent resolves did not share a driver")
		}
	}
	client.StorageBucket.UpdateOne(row).AddReserved(1).ExecX(ctx)
	if driver, err := registry.Resolve(ctx, row.ID); err != nil || driver != drivers[0] {
		t.Fatalf("usage update discarded the driver: %v", err)
	}
	client.StorageBucket.UpdateOne(row).SetConfigCiphertext(configFor("https://example.com/b")).ExecX(ctx)
	updated, err := registry.Resolve(ctx, row.ID)
	if err != nil || updated == drivers[0] || decryptions != 2 {
		t.Fatalf("configuration change resolved with %d decryptions: %v", decryptions, err)
	}
	client.StorageBucket.UpdateOne(row).SetDisabled(true).ExecX(ctx)
	if _, err := registry.Resolve(ctx, row.ID); err == nil {
		t.Fatal("resolved a disabled bucket")
	}
	if driver, err := registry.ResolveForDelete(ctx, row.ID); err != nil || driver != updated {
		t.Fatalf("disabled bucket could not reuse its cleanup driver: %v", err)
	}
	if err := registry.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.ResolveForDelete(ctx, row.ID); err == nil {
		t.Fatal("resolved a driver after shutdown")
	}
}
