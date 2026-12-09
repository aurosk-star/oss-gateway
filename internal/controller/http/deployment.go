package http

import (
	"fmt"
	"net/http"
	"net/netip"
	"strings"

	"github.com/gin-gonic/gin"
	"oneimg/internal/platform/config"
)

const allowedAPIMethods = "GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS"
const allowedAPIHeaders = "Origin, Content-Type, Accept, Authorization, X-Requested-With"
const demoReadOnlyContext = "demo_read_only"

// ConfigureDeployment must run before registering routes.
func ConfigureDeployment(router *gin.Engine, cfg config.Config) error {
	if err := router.SetTrustedProxies(cfg.TrustedProxies); err != nil {
		return fmt.Errorf("invalid TRUSTED_PROXIES: %w", err)
	}
	router.RemoteIPHeaders = []string{"X-Forwarded-For"}
	trusted := make([]netip.Prefix, 0, len(cfg.TrustedProxies))
	for _, proxy := range cfg.TrustedProxies {
		prefix, err := netip.ParsePrefix(proxy)
		if err != nil {
			addr, parseErr := netip.ParseAddr(proxy)
			if parseErr != nil {
				return fmt.Errorf("invalid TRUSTED_PROXIES: %w", parseErr)
			}
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		}
		trusted = append(trusted, prefix)
	}
	router.Use(apiDeploymentPolicy(cfg, trusted))
	return nil
}

func apiDeploymentPolicy(cfg config.Config, trusted []netip.Prefix) gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.Request.URL.Path
		if path != "/api" && !strings.HasPrefix(path, "/api/") {
			c.Next()
			return
		}

		method := c.Request.Method
		origin := c.GetHeader("Origin")
		preflightMethod := c.GetHeader("Access-Control-Request-Method")
		preflight := method == http.MethodOptions && preflightMethod != ""
		c.Writer.Header().Add("Vary", "Origin")
		if preflight {
			c.Writer.Header().Add("Vary", "Access-Control-Request-Method, Access-Control-Request-Headers")
		}
		if len(c.Request.Header.Values("Origin")) > 1 || (origin != "" && !cfg.TrustsOrigin(origin)) {
			rejectDeploymentRequest(c, "请求来源无效，请检查 APP_URL 或 APP_URLS")
			return
		}
		if preflight {
			if origin == "" || !headerListAllows(preflightMethod, allowedAPIMethods) ||
				!headerListAllows(c.GetHeader("Access-Control-Request-Headers"), allowedAPIHeaders) {
				rejectDeploymentRequest(c, "不允许此跨域预检请求")
				return
			}
			c.Header("Access-Control-Allow-Methods", allowedAPIMethods)
			c.Header("Access-Control-Allow-Headers", allowedAPIHeaders)
			c.Header("Access-Control-Max-Age", "43200")
		}
		if origin != "" {
			c.Header("Access-Control-Allow-Origin", origin)
			c.Header("Access-Control-Allow-Credentials", "true")
			c.Header("Access-Control-Expose-Headers", "Content-Length")
		}
		if preflight {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		if cfg.DemoMode && (strings.HasPrefix(path, "/api/auth/oidc/") || strings.HasPrefix(path, "/api/auth/cas/")) {
			rejectDeploymentRequest(c, "演示模式：外部登录不可用")
			return
		}
		if cfg.DemoMode {
			c.Set(demoReadOnlyContext, true)
		}

		// The external callback consumes a host-only flow cookie on the
		// canonical origin, so begin the flow there as well.
		if method == http.MethodGet && (path == "/api/auth/oidc/login" || path == "/api/auth/cas/login") {
			target, _ := requestTarget(c, trusted)
			if cfg.TrustsOrigin(target) && !config.SameAppOrigin(cfg.AppURL, target) {
				c.Header("Cache-Control", "no-store")
				c.Redirect(http.StatusFound, cfg.AppURL+path)
				c.Abort()
				return
			}
		}

		switch method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			c.Next()
			return
		}
		fetchSite := strings.ToLower(strings.TrimSpace(c.GetHeader("Sec-Fetch-Site")))
		if fetchSite == "cross-site" || fetchSite == "same-site" {
			rejectDeploymentRequest(c, "不允许跨站写入")
			return
		}
		if origin != "" {
			target, forwarded := requestTarget(c, trusted)
			if (forwarded || cfg.TrustsOrigin(target)) && !config.SameAppOrigin(origin, target) {
				rejectDeploymentRequest(c, "请求目标与来源不一致")
				return
			}
		}
		if cfg.DemoMode && !demoAllowsWrite(method, path) {
			rejectDeploymentRequest(c, "演示模式：禁止修改操作，仅可浏览与查询")
			return
		}
		c.Next()
	}
}

func requestTarget(c *gin.Context, trusted []netip.Prefix) (origin string, forwarded bool) {
	peer, err := netip.ParseAddr(c.RemoteIP())
	if err == nil {
		for _, prefix := range trusted {
			if prefix.Contains(peer) || prefix.Contains(peer.Unmap()) {
				hosts := c.Request.Header.Values("X-Forwarded-Host")
				schemes := c.Request.Header.Values("X-Forwarded-Proto")
				if len(hosts) == 1 && len(schemes) == 1 {
					return schemes[0] + "://" + hosts[0], true
				}
				if len(hosts) != 0 || len(schemes) != 0 {
					return "", true
				}
				break
			}
		}
	}
	scheme := "http"
	if c.Request.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + c.Request.Host, false
}

func rejectDeploymentRequest(c *gin.Context, message string) {
	respond(c, http.StatusForbidden, message, nil)
	c.Abort()
}

func headerListAllows(requested, allowed string) bool {
	if strings.TrimSpace(requested) == "" {
		return true
	}
	options := strings.Split(allowed, ", ")
	for _, value := range strings.Split(requested, ",") {
		found := false
		for _, option := range options {
			if strings.EqualFold(strings.TrimSpace(value), option) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func demoAllowsWrite(method, path string) bool {
	if method != http.MethodPost {
		return false
	}
	switch path {
	case "/api/login", "/api/logout", "/api/verify/cappow/challenge", "/api/verify/cappow/redeem":
		return true
	}
	return false
}
