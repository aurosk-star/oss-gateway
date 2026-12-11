package harbor

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const DefaultRegion = "us-east-1"

type Config struct {
	Endpoint  string `json:"endpoint,omitempty"`
	Bucket    string `json:"bucket,omitempty"`
	Region    string `json:"region,omitempty"`
	AccessKey string `json:"access_key,omitempty"`
	SecretKey string `json:"secret_key,omitempty"`
}

var configFields = []struct {
	name  string
	field func(*Config) *string
}{
	{"ENDPOINT", func(c *Config) *string { return &c.Endpoint }},
	{"BUCKET", func(c *Config) *string { return &c.Bucket }},
	{"REGION", func(c *Config) *string { return &c.Region }},
	{"ACCESS_KEY", func(c *Config) *string { return &c.AccessKey }},
	{"SECRET_KEY", func(c *Config) *string { return &c.SecretKey }},
}

func configLocation(env []string, homeDir string) (path, profile string, values map[string]string) {
	values = make(map[string]string)
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		values[key] = value
	}
	path = values["OBJECT_HARBOR_CONFIG"]
	if path == "" && homeDir != "" {
		path = filepath.Join(homeDir, ".config", "objectharbor", "config.json")
	}
	profile = values["OBJECT_HARBOR_PROFILE"]
	if profile == "" {
		profile = "default"
	}
	return
}

func readProfiles(path string) (map[string]Config, error) {
	profiles := make(map[string]Config)
	if path == "" {
		return profiles, nil
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return profiles, nil
	}
	if err != nil {
		return nil, ErrLocal
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, ErrLocal
	}
	if info.Mode().Perm() != 0600 || info.Size() > 64<<10 {
		return nil, ErrConfig
	}
	data, err := io.ReadAll(io.LimitReader(file, (64<<10)+1))
	if err != nil {
		return nil, ErrLocal
	}
	if len(data) > 64<<10 || json.Unmarshal(data, &profiles) != nil || profiles == nil {
		return nil, ErrConfig
	}
	return profiles, nil
}

func LoadConfig(env []string, homeDir string) (Config, error) {
	path, profile, values := configLocation(env, homeDir)
	profiles, err := readProfiles(path)
	if err != nil {
		return Config{}, err
	}
	cfg := profiles[profile]
	for _, entry := range configFields {
		if value, ok := values["OBJECT_HARBOR_"+entry.name]; ok {
			*entry.field(&cfg) = value
		}
	}
	if cfg.Region == "" {
		cfg.Region = DefaultRegion
	}
	return cfg, nil
}

func SaveConfig(env []string, homeDir string, cfg Config) error {
	if _, err := NewClient(cfg); err != nil {
		return err
	}
	path, profile, _ := configLocation(env, homeDir)
	if path == "" {
		return ErrConfig
	}
	profiles, err := readProfiles(path)
	if err != nil {
		return err
	}
	profiles[profile] = cfg
	data, err := json.MarshalIndent(profiles, "", "  ")
	if err != nil || len(data) > 64<<10 {
		return ErrConfig
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return ErrLocal
	}
	file, err := os.CreateTemp(dir, ".objectharbor-config-*")
	if err != nil {
		return ErrLocal
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return ErrLocal
	}
	if file.Close() != nil || os.Rename(file.Name(), path) != nil {
		return ErrLocal
	}
	return nil
}

func validEndpoint(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	ip := net.ParseIP(u.Hostname())
	return u.Scheme == "http" && (strings.EqualFold(u.Hostname(), "localhost") || ip != nil && ip.IsLoopback())
}
