package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	generated "oneimg/ent"
)

type Registry struct {
	client                 *generated.Client
	decrypt                func(string) (string, error)
	localRoot, localSecret string
	outbound               *OutboundPolicy
	mu                     sync.Mutex
	drivers                map[int]cachedDriver
	closed                 bool
}

type driverConfiguration struct {
	kind, ciphertext, publicBaseURL string
}

type cachedDriver struct {
	config driverConfiguration
	driver Driver
}

func NewRegistry(client *generated.Client, decrypt func(string) (string, error), localRoot, localSecret string, outbound *OutboundPolicy) *Registry {
	return &Registry{client: client, decrypt: decrypt, localRoot: localRoot, localSecret: localSecret, outbound: outbound, drivers: make(map[int]cachedDriver)}
}
func (r *Registry) Resolve(ctx context.Context, id int) (Driver, error) {
	return r.resolve(ctx, id, false)
}

func (r *Registry) ResolveForDelete(ctx context.Context, id int) (Driver, error) {
	return r.resolve(ctx, id, true)
}

func (r *Registry) resolve(ctx context.Context, id int, allowDisabled bool) (Driver, error) {
	row, err := r.client.StorageBucket.Get(ctx, id)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, errors.New("storage registry is closed")
	}
	if err != nil {
		if generated.IsNotFound(err) {
			delete(r.drivers, id)
		}
		return nil, fmt.Errorf("storage bucket %d: %w", id, err)
	}
	if row.Disabled && !allowDisabled {
		return nil, fmt.Errorf("storage bucket %d is disabled", id)
	}
	version := driverConfiguration{row.Type, row.ConfigCiphertext, row.PublicBaseURL}
	if row.Type == "default" {
		version = driverConfiguration{kind: row.Type}
	}
	if cached, ok := r.drivers[id]; ok && cached.config == version {
		return cached.driver, nil
	}
	driver, err := r.newDriver(ctx, version)
	if err != nil {
		return nil, err
	}
	r.drivers[id] = cachedDriver{config: version, driver: driver}
	return driver, nil
}

func (r *Registry) newDriver(ctx context.Context, version driverConfiguration) (Driver, error) {
	if version.kind == "default" {
		return NewLocal(r.localRoot, r.localSecret)
	}
	var cfg Config
	if version.ciphertext != "" {
		if r.decrypt == nil {
			return nil, fmt.Errorf("storage config decryptor unavailable")
		}
		raw, err := r.decrypt(version.ciphertext)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return nil, err
		}
	}
	cfg.Type = version.kind
	if cfg.PublicBaseURL == "" {
		cfg.PublicBaseURL = version.publicBaseURL
	}
	return r.outbound.NewDriver(ctx, cfg, r.localSecret)
}

func NewDriver(ctx context.Context, cfg Config, localSecret string) (Driver, error) {
	return publicStoragePolicy.NewDriver(ctx, cfg, localSecret)
}

func (p *OutboundPolicy) NewDriver(ctx context.Context, cfg Config, localSecret string) (Driver, error) {
	if p == nil {
		p = publicStoragePolicy
	}
	switch cfg.Type {
	case "default":
		return NewLocal(cfg.Root, localSecret)
	case "s3", "r2":
		return newS3(ctx, cfg, p.client)
	case "webdav":
		return newWebDAV(cfg, p.client, p.publicGet)
	case "ftp":
		return newFTP(cfg, p.dialContext)
	case "telegram":
		return newTelegram(cfg, p.client)
	default:
		return nil, fmt.Errorf("unsupported storage type %q", cfg.Type)
	}
}

func (r *Registry) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	var result error
	for _, entry := range r.drivers {
		if closer, ok := entry.driver.(interface{ Close() error }); ok {
			result = errors.Join(result, closer.Close())
		}
	}
	clear(r.drivers)
	if r.outbound != nil {
		r.outbound.client.CloseIdleConnections()
	}
	return result
}
