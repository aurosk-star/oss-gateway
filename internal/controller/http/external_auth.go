package http

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"oneimg/internal/domain"
	"oneimg/internal/service"
)

const externalAuthCookiePrefix = "oneimg-auth-flow-"

// ExternalAuthController is the HTTP adapter for protocol-neutral external
// authentication flows. Provider details remain in ExternalAuthService.
type ExternalAuthController struct {
	service    service.ExternalAuthService
	sessionTTL time.Duration
	secure     bool
}

func NewExternalAuthController(authService service.ExternalAuthService, sessionTTL time.Duration, secure bool) *ExternalAuthController {
	return &ExternalAuthController{service: authService, sessionTTL: sessionTTL, secure: secure}
}

func (controller *ExternalAuthController) Register(routes gin.IRoutes) {
	routes.GET("/auth/oidc/login", controller.StartOIDC)
	routes.GET("/auth/oidc/callback", controller.CallbackOIDC)
	routes.GET("/auth/cas/login", controller.StartCAS)
	routes.GET("/auth/cas/callback", controller.CallbackCAS)
}

func (controller *ExternalAuthController) StartOIDC(c *gin.Context) {
	result, err := controller.service.StartOIDC(c.Request.Context(), service.ExternalStartCommand{ClientIP: c.ClientIP()})
	if err != nil {
		externalAuthFailure(c, "oidc", controller.externalErrorCode("oidc", "start", err))
		return
	}
	controller.setFlowCookie(c, result)
	c.Redirect(http.StatusFound, result.RedirectURL)
}

func (controller *ExternalAuthController) StartCAS(c *gin.Context) {
	result, err := controller.service.StartCAS(c.Request.Context(), service.ExternalStartCommand{ClientIP: c.ClientIP()})
	if err != nil {
		externalAuthFailure(c, "cas", controller.externalErrorCode("cas", "start", err))
		return
	}
	controller.setFlowCookie(c, result)
	c.Redirect(http.StatusFound, result.RedirectURL)
}

func (controller *ExternalAuthController) CallbackOIDC(c *gin.Context) {
	state, stateOK := singleQueryValue(c, "state", 512)
	stateCandidate := queryCandidate(c, "state", 512)
	code, codeOK := singleQueryValue(c, "code", 16384)
	providerError, providerErrorOK := singleQueryValue(c, "error", 1024)
	providerErrorPresent := queryHasKey(c, "error")
	// Drop credentials from the request as soon as the bounded query values are
	// copied. No downstream middleware can accidentally inspect them.
	c.Request.URL.RawQuery = ""

	if !stateOK || state == "" || state != strings.TrimSpace(state) {
		controller.clearFlowCookie(c, stateCandidate)
		externalAuthFailure(c, "oidc", "invalid_state")
		return
	}
	signature, cookieOK := readFlowCookie(c, state)
	controller.clearFlowCookie(c, state)
	if !cookieOK {
		externalAuthFailure(c, "oidc", "invalid_state")
		return
	}
	if providerErrorPresent && !providerErrorOK {
		externalAuthFailure(c, "oidc", "provider_error")
		return
	}
	if providerErrorOK && providerError != "" {
		if providerError == "access_denied" {
			externalAuthFailure(c, "oidc", "access_denied")
		} else {
			externalAuthFailure(c, "oidc", "provider_error")
		}
		return
	}
	if !codeOK || strings.TrimSpace(code) == "" || code != strings.TrimSpace(code) {
		externalAuthFailure(c, "oidc", "missing_code")
		return
	}
	result, err := controller.service.CompleteOIDC(c.Request.Context(), service.OIDCCallbackCommand{
		State: state, Code: code, ProviderError: providerError, FlowCookieSignature: signature,
	})
	if err != nil {
		externalAuthFailure(c, "oidc", controller.externalErrorCode("oidc", "callback", err))
		return
	}
	controller.setSessionCookie(c, result.Token)
	externalAuthSuccess(c, "oidc")
}

func (controller *ExternalAuthController) CallbackCAS(c *gin.Context) {
	state, stateOK := singleQueryValue(c, "state", 512)
	stateCandidate := queryCandidate(c, "state", 512)
	ticket, ticketOK := singleQueryValue(c, "ticket", 4096)
	c.Request.URL.RawQuery = ""

	if !stateOK || state == "" || state != strings.TrimSpace(state) {
		controller.clearFlowCookie(c, stateCandidate)
		externalAuthFailure(c, "cas", "invalid_state")
		return
	}
	signature, cookieOK := readFlowCookie(c, state)
	controller.clearFlowCookie(c, state)
	if !cookieOK {
		externalAuthFailure(c, "cas", "invalid_state")
		return
	}
	if !ticketOK || strings.TrimSpace(ticket) == "" || ticket != strings.TrimSpace(ticket) {
		externalAuthFailure(c, "cas", "missing_ticket")
		return
	}
	result, err := controller.service.CompleteCAS(c.Request.Context(), service.CASCallbackCommand{
		State: state, Ticket: ticket, FlowCookieSignature: signature,
	})
	if err != nil {
		externalAuthFailure(c, "cas", controller.externalErrorCode("cas", "callback", err))
		return
	}
	controller.setSessionCookie(c, result.Token)
	externalAuthSuccess(c, "cas")
}

func (controller *ExternalAuthController) setFlowCookie(c *gin.Context, result service.ExternalStartResult) {
	ttl := 10 * time.Minute
	if !result.ExpiresAt.IsZero() {
		ttl = time.Until(result.ExpiresAt)
	}
	if ttl <= 0 {
		ttl = time.Second
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name: externalAuthCookieName(result.State), Value: result.FlowCookieSignature,
		Path: "/api/auth", MaxAge: maxAgeSeconds(ttl), Expires: time.Now().Add(ttl),
		HttpOnly: true, Secure: controller.secure, SameSite: http.SameSiteLaxMode,
	})
}

func (controller *ExternalAuthController) clearFlowCookie(c *gin.Context, state string) {
	if state == "" || utf8.RuneCountInString(state) > 512 {
		return
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name: externalAuthCookieName(state), Value: "", Path: "/api/auth", MaxAge: -1,
		Expires: time.Unix(1, 0), HttpOnly: true, Secure: controller.secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (controller *ExternalAuthController) setSessionCookie(c *gin.Context, token string) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name: SessionCookieName, Value: token, Path: "/", MaxAge: maxAgeSeconds(controller.sessionTTL),
		Expires: time.Now().Add(controller.sessionTTL), HttpOnly: true, Secure: controller.secure,
		SameSite: http.SameSiteStrictMode,
	})
}

func (controller *ExternalAuthController) externalErrorCode(provider, stage string, err error) string {
	if err == nil {
		return "internal_error"
	}
	switch {
	case domain.IsKind(err, domain.KindValidation):
		return "not_configured"
	case domain.IsKind(err, domain.KindUnavailable):
		return "provider_error"
	case domain.IsKind(err, domain.KindConflict), domain.IsKind(err, domain.KindNotFound):
		return "account_error"
	case domain.IsKind(err, domain.KindForbidden):
		return "account_error"
	case domain.IsKind(err, domain.KindUnauthorized):
		message := strings.ToLower(err.Error())
		if strings.Contains(message, "配置") && (strings.Contains(message, "变更") || strings.Contains(message, "漂移") || strings.Contains(message, "改变")) {
			return "not_configured"
		}
		if strings.Contains(message, "state") || strings.Contains(message, "流程") {
			return "invalid_state"
		}
		if strings.Contains(message, "disabled") || strings.Contains(message, "禁用") || strings.Contains(message, "用户不存在") || strings.Contains(message, "自动创建") || strings.Contains(message, "账户无效") || strings.Contains(message, "account disabled") || strings.Contains(message, "user not found") || strings.Contains(message, "auto-provision") {
			return "account_error"
		}
		if stage == "callback" {
			if provider == "cas" {
				return "invalid_ticket"
			}
			if strings.Contains(message, "token") || strings.Contains(message, "exchange") || strings.Contains(message, "交换") {
				return "token_exchange_failed"
			}
			return "authentication_failed"
		}
		return "provider_error"
	default:
		return "internal_error"
	}
}

func maxAgeSeconds(ttl time.Duration) int {
	if ttl <= 0 {
		return 0
	}
	seconds := int(ttl / time.Second)
	if seconds < 1 {
		return 1
	}
	return seconds
}

func readFlowCookie(c *gin.Context, state string) (string, bool) {
	name := externalAuthCookieName(state)
	var values []string
	for _, cookie := range c.Request.Cookies() {
		if cookie.Name == name {
			values = append(values, cookie.Value)
		}
	}
	if len(values) != 1 || strings.TrimSpace(values[0]) == "" {
		return "", false
	}
	return values[0], true
}

func singleQueryValue(c *gin.Context, key string, max int) (string, bool) {
	values, ok := c.Request.URL.Query()[key]
	if !ok || len(values) != 1 || utf8.RuneCountInString(values[0]) > max {
		return "", false
	}
	return values[0], true
}

func queryHasKey(c *gin.Context, key string) bool {
	_, ok := c.Request.URL.Query()[key]
	return ok
}

// queryCandidate is used only for best-effort cookie cleanup after malformed
// state input. It never forwards the candidate to the service.
func queryCandidate(c *gin.Context, key string, max int) string {
	values := c.Request.URL.Query()[key]
	if len(values) == 0 || utf8.RuneCountInString(values[0]) > max || values[0] == "" || values[0] != strings.TrimSpace(values[0]) {
		return ""
	}
	return values[0]
}

func externalAuthCookieName(state string) string {
	sum := hashExternalAuthState(state)
	return externalAuthCookiePrefix + sum[:16]
}

func hashExternalAuthState(state string) string {
	sum := sha256.Sum256([]byte(state))
	return hex.EncodeToString(sum[:])
}

func externalAuthSuccess(c *gin.Context, provider string) {
	query := url.Values{"external_login": {"success"}, "provider": {provider}}
	c.Redirect(http.StatusFound, "/login?"+query.Encode())
}

func externalAuthFailure(c *gin.Context, provider, code string) {
	allowed := map[string]bool{
		"access_denied": true, "invalid_state": true, "missing_code": true, "missing_ticket": true,
		"invalid_ticket": true, "token_exchange_failed": true, "account_error": true, "not_configured": true,
		"provider_error": true, "authentication_failed": true, "internal_error": true,
	}
	if !allowed[code] {
		code = "internal_error"
	}
	query := url.Values{"external_login": {"error"}, "provider": {provider}, "error_code": {code}}
	c.Redirect(http.StatusFound, "/login?"+query.Encode())
}
