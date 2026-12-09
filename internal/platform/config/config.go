package config

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

const defaultDatabaseURL = "postgres://oneimg:oneimg_dev@localhost:55439/oneimg?sslmode=disable"

type Config struct {
	HTTPPort                int
	DatabaseURL             string
	DatabaseMaxOpenConns    int
	DatabaseMaxIdleConns    int
	AppURL                  string
	AppURLs                 []string
	TrustedProxies          []string
	DemoMode                bool
	ConfigSecret            string
	DefaultAdminUsername    string
	DefaultAdminPassword    string
	SessionTTL              time.Duration
	LocalStorageRoot        string
	ImageImportDNSTLS       string
	StoragePrivateEndpoints string
	S3ListenAddr            string
	MetricsToken            string
}

func Load() (Config, error) {
	port, err := envInt("HTTP_PORT", 18473)
	if err != nil || port < 1 || port > 65535 {
		return Config{}, fmt.Errorf("HTTP_PORT must be between 1 and 65535")
	}
	maxOpen, err := envInt("DATABASE_MAX_OPEN_CONNS", 20)
	if err != nil || maxOpen < 1 {
		return Config{}, fmt.Errorf("DATABASE_MAX_OPEN_CONNS must be positive")
	}
	maxIdle, err := envInt("DATABASE_MAX_IDLE_CONNS", 5)
	if err != nil || maxIdle < 0 || maxIdle > maxOpen {
		return Config{}, fmt.Errorf("DATABASE_MAX_IDLE_CONNS must be between 0 and DATABASE_MAX_OPEN_CONNS")
	}
	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if databaseURL == "" {
		databaseURL = defaultDatabaseURL
	}
	if !strings.HasPrefix(databaseURL, "postgres://") && !strings.HasPrefix(databaseURL, "postgresql://") {
		return Config{}, fmt.Errorf("DATABASE_URL must use postgres or postgresql scheme")
	}
	sessionTTL, err := envDuration("SESSION_TTL", 24*time.Hour)
	if err != nil || sessionTTL <= 0 {
		return Config{}, fmt.Errorf("SESSION_TTL must be a positive duration")
	}
	configSecret := strings.TrimSpace(os.Getenv("CONFIG_SECRET"))
	if len(configSecret) < 32 {
		return Config{}, fmt.Errorf("CONFIG_SECRET must contain at least 32 characters")
	}
	cfg := Config{
		HTTPPort:                port,
		DatabaseURL:             databaseURL,
		DatabaseMaxOpenConns:    maxOpen,
		DatabaseMaxIdleConns:    maxIdle,
		ConfigSecret:            configSecret,
		DefaultAdminUsername:    envString("DEFAULT_ADMIN_USERNAME", "admin"),
		DefaultAdminPassword:    envString("DEFAULT_ADMIN_PASSWORD", "123456"),
		SessionTTL:              sessionTTL,
		LocalStorageRoot:        envString("LOCAL_STORAGE_ROOT", "uploads"),
		ImageImportDNSTLS:       envString("IMAGE_IMPORT_DNS_TLS", ""),
		StoragePrivateEndpoints: envString("STORAGE_PRIVATE_ENDPOINTS", ""),
		S3ListenAddr:            envString("S3_LISTEN_ADDR", ""),
		MetricsToken:            envString("METRICS_TOKEN", ""),
	}
	if cfg.S3ListenAddr != "" {
		_, rawPort, err := net.SplitHostPort(cfg.S3ListenAddr)
		port, portErr := strconv.Atoi(rawPort)
		if err != nil || portErr != nil || port < 1 || port > 65535 || port == cfg.HTTPPort {
			return Config{}, fmt.Errorf("S3_LISTEN_ADDR must be a host:port with a separate port from HTTP_PORT")
		}
	}
	if err := loadDeployment(&cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c Config) HTTPAddress() string {
	return fmt.Sprintf(":%d", c.HTTPPort)
}

func (c Config) CookieSecure() bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(c.AppURL)), "https://")
}

func envString(key, fallback string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return value
}

func envDuration(key string, fallback time.Duration) (time.Duration, error) {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("%s must be a duration: %w", key, err)
	}
	return parsed, nil
}

func envInt(key string, fallback int) (int, error) {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", key, err)
	}
	return parsed, nil
}
