package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
)

func loadDeployment(cfg *Config) error {
	rawAppURL := envString("APP_URL", "http://localhost:14327")
	key := "APP_URL"
	values := []string{rawAppURL}
	if rawList := os.Getenv("APP_URLS"); strings.TrimSpace(rawList) != "" {
		key = "APP_URLS"
		values = strings.FieldsFunc(rawList, func(r rune) bool {
			return strings.ContainsRune(",; \t\r\n", r)
		})
	}
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		origin, ok := normalizeAppOrigin(value)
		if !ok {
			return fmt.Errorf("%s must contain HTTP(S) origins", key)
		}
		if len(cfg.AppURLs) > 0 && strings.HasPrefix(cfg.AppURLs[0], "https://") != strings.HasPrefix(origin, "https://") {
			return fmt.Errorf("%s origins must use the same scheme for session cookies", key)
		}
		if !seen[origin] {
			cfg.AppURLs = append(cfg.AppURLs, origin)
			seen[origin] = true
		}
	}
	if len(cfg.AppURLs) == 0 {
		return fmt.Errorf("%s must contain an HTTP(S) origin", key)
	}
	cfg.AppURL = cfg.AppURLs[0]
	for _, value := range strings.Split(os.Getenv("TRUSTED_PROXIES"), ",") {
		proxy := strings.TrimSpace(value)
		if proxy == "" {
			continue
		}
		if net.ParseIP(proxy) == nil {
			if _, _, err := net.ParseCIDR(proxy); err != nil {
				return fmt.Errorf("TRUSTED_PROXIES must contain IP addresses or CIDR ranges")
			}
		}
		cfg.TrustedProxies = append(cfg.TrustedProxies, proxy)
	}
	if value := strings.TrimSpace(os.Getenv("DEMO_MODE")); value != "" {
		demo, err := strconv.ParseBool(strings.ToLower(value))
		if err != nil {
			return fmt.Errorf("DEMO_MODE must be true, false, 1, or 0")
		}
		cfg.DemoMode = demo
	}
	return nil
}

func (c Config) TrustedAppOrigins() []string {
	if len(c.AppURLs) > 0 {
		return c.AppURLs
	}
	if origin, ok := normalizeAppOrigin(c.AppURL); ok {
		return []string{origin}
	}
	return nil
}

// normalizeAppOrigin gives standard HTTP(S) origins an unambiguous scheme,
// host, and effective port representation.
func normalizeAppOrigin(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil ||
		u.Opaque != "" || u.Hostname() == "" || u.ForceQuery || u.RawQuery != "" ||
		strings.Contains(raw, "#") || (u.EscapedPath() != "" && u.EscapedPath() != "/") ||
		strings.Contains(u.Host, "*") || strings.HasSuffix(u.Host, ":") {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		// An IPv6 origin uses brackets. Zone identifiers are unsuitable for a
		// browser origin or deployment hostname.
		ip := net.ParseIP(host)
		if ip == nil || !strings.HasPrefix(u.Host, "[") {
			return "", false
		}
		host = "[" + ip.String() + "]"
	} else if strings.HasPrefix(u.Host, "[") {
		return "", false
	}
	if port := u.Port(); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return "", false
		}
		if !(u.Scheme == "https" && number == 443 || u.Scheme == "http" && number == 80) {
			host += ":" + strconv.Itoa(number)
		}
	}
	return u.Scheme + "://" + host, true
}

func (c Config) TrustsOrigin(raw string) bool {
	origin, ok := normalizeAppOrigin(raw)
	if !ok {
		return false
	}
	for _, candidate := range c.TrustedAppOrigins() {
		if allowed, ok := normalizeAppOrigin(candidate); ok && origin == allowed {
			return true
		}
	}
	return false
}

func SameAppOrigin(first, second string) bool {
	origin, valid := normalizeAppOrigin(first)
	target, targetValid := normalizeAppOrigin(second)
	return valid && targetValid && origin == target
}
