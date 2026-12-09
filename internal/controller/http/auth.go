package http

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"oneimg/internal/domain"
	"oneimg/internal/service"
)

const (
	SessionCookieName       = "oneimg-session"
	GuestRecoveryCookieName = "oneimg-guest"
)

const guestRecoveryMaxAge = 365 * 24 * 60 * 60

const guestNotice = "游客身份由本浏览器的安全 Cookie 保存；清除此 Cookie 将无法恢复历史图片。旧指纹不能用于认领图片。"

type AuthController struct {
	service         service.AuthService
	externalService service.ExternalAuthService
	guestAuth       *service.GuestAuthService
	credentials     *service.APICredentialService
	verification    *service.HumanVerification
	ttl             time.Duration
	secure          bool
}

func NewAuthController(authService service.AuthService, ttl time.Duration, secure bool) *AuthController {
	return &AuthController{service: authService, verification: service.NewHumanVerification(nil, nil, nil), ttl: ttl, secure: secure}
}

// NewAuthControllerWithExternalAuth enables protocol-aware public login settings
// while preserving the legacy constructor and its AuthService fallback.
func NewAuthControllerWithExternalAuth(authService service.AuthService, externalService service.ExternalAuthService, ttl time.Duration, secure bool) *AuthController {
	controller := NewAuthController(authService, ttl, secure)
	controller.externalService = externalService
	return controller
}

// WithGuestAuth attaches cookie-backed guest identity recovery. The service
// always tags guest principals with RoleGuest; recovery material stays in its
// own HttpOnly cookie so a normal session can be rotated independently.
func (controller *AuthController) WithGuestAuth(guestAuth *service.GuestAuthService) *AuthController {
	controller.guestAuth = guestAuth
	return controller
}

func (controller *AuthController) WithAPICredentials(credentials *service.APICredentialService) *AuthController {
	controller.credentials = credentials
	return controller
}

func (controller *AuthController) WithHumanVerification(verification *service.HumanVerification) *AuthController {
	controller.verification = verification
	return controller
}

func (controller *AuthController) Register(routes gin.IRoutes) {
	routes.POST("/login", controller.Login)
	routes.POST("/register", controller.RegisterUser)
	routes.GET("/settings/login", controller.LoginSettings)
	routes.POST("/verify/cappow/challenge", controller.CapChallenge)
	routes.POST("/verify/cappow/redeem", controller.CapRedeem)
	routes.POST("/logout", controller.Logout)
	routes.GET("/logout", controller.Logout)
	routes.GET("/user/status", controller.Status)
}

type loginRequest struct {
	Username           string `json:"username"`
	Password           string `json:"password"`
	Action             string `json:"action"`
	TouristFingerprint string `json:"touristFingerprint"`
	TurnstileToken     string `json:"turnstileToken"`
	CapToken           string `json:"capToken"`
}

type registerRequest struct {
	Username       string `json:"username" binding:"required"`
	Password       string `json:"password" binding:"required"`
	TurnstileToken string `json:"turnstileToken"`
	CapToken       string `json:"capToken"`
}

type publicUser struct {
	ID       int    `json:"id"`
	Role     int    `json:"role"`
	Username string `json:"username"`
}

func userResponse(user domain.User) publicUser {
	return publicUser{ID: user.ID, Role: user.Role, Username: user.Username}
}

func (controller *AuthController) Login(c *gin.Context) {
	var request loginRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		respond(c, http.StatusBadRequest, "请求参数错误", nil)
		return
	}
	guestRequest := strings.EqualFold(strings.TrimSpace(request.Action), "guest") ||
		strings.TrimSpace(request.TouristFingerprint) != "" ||
		request.Username == "guest" ||
		strings.HasPrefix(request.Username, "guest_")
	if !guestRequest && (strings.TrimSpace(request.Username) == "" || request.Password == "") {
		respond(c, http.StatusBadRequest, "请求参数错误", nil)
		return
	}
	if !controller.verifyHuman(c, request.TurnstileToken, request.CapToken) {
		return
	}
	if guestRequest {
		if controller.guestAuth != nil {
			recovery, _ := c.Cookie(GuestRecoveryCookieName)
			result, err := controller.guestAuth.Login(c.Request.Context(), recovery)
			if err != nil {
				respondError(c, err)
				return
			}
			controller.setGuestSessionCookies(c, result)
			respond(c, http.StatusOK, "游客登录成功", gin.H{
				"user":            userResponse(result.User),
				"guest_recovered": result.Recovered,
				"guest_notice":    guestNotice,
			})
			return
		}
		fingerprint := request.TouristFingerprint
		if strings.TrimSpace(fingerprint) == "" {
			fingerprint = request.Username
		}
		result, err := controller.service.LoginGuest(c.Request.Context(), fingerprint)
		if err != nil {
			respondError(c, err)
			return
		}
		controller.setSessionCookie(c, result.Token)
		respond(c, http.StatusOK, "登录成功", gin.H{"user": userResponse(result.User)})
		return
	}
	result, err := controller.service.Login(c.Request.Context(), service.LoginCommand{Username: request.Username, Password: request.Password})
	if err != nil {
		respondError(c, err)
		return
	}
	controller.setSessionCookie(c, result.Token)
	respond(c, http.StatusOK, "登录成功", gin.H{"user": userResponse(result.User)})
}

func (controller *AuthController) RegisterUser(c *gin.Context) {
	settings, err := controller.service.LoginSettings(c.Request.Context())
	if err != nil {
		respondError(c, err)
		return
	}
	if !settings.StartRegister {
		respond(c, http.StatusForbidden, "暂未开放注册", nil)
		return
	}
	var request registerRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		respond(c, http.StatusBadRequest, "参数校验失败", nil)
		return
	}
	if !controller.verifyHumanWithSettings(c, settings, request.TurnstileToken, request.CapToken) {
		return
	}
	user, err := controller.service.Register(c.Request.Context(), service.RegisterCommand{Username: request.Username, Password: request.Password})
	if err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "注册成功", userResponse(user))
}

func (controller *AuthController) LoginSettings(c *gin.Context) {
	settings, err := controller.service.LoginSettings(c.Request.Context())
	if err != nil {
		respondError(c, err)
		return
	}
	method, siteKey := controller.verification.PublicSettings(settings)
	public := gin.H{
		"pow_verify":         settings.PowVerify,
		"verify_method":      method,
		"max_upload_files":   settings.MaxUploadFiles,
		"tag_max_length":     settings.TagMaxLength,
		"random_image_limit": settings.RandomImageLimit,
		"turnstile_site_key": siteKey,
		"tourist":            settings.Tourist,
		"start_register":     settings.StartRegister,
		"oidc_enabled":       false,
		"oidc_display_name":  "OIDC 登录",
		"cas_enabled":        false,
		"cas_display_name":   "CAS 登录",
	}
	if controller.externalService != nil {
		settings, err := controller.externalService.LoginSettings(c.Request.Context())
		if err != nil {
			respondError(c, err)
			return
		}
		public["pow_verify"] = settings.PowVerify
		public["tourist"] = settings.Tourist
		public["start_register"] = settings.StartRegister
		public["oidc_enabled"] = settings.OIDCEnabled
		public["oidc_display_name"] = settings.OIDCDisplayName
		public["cas_enabled"] = settings.CASEnabled
		public["cas_display_name"] = settings.CASDisplayName
	}
	if c.GetBool(demoReadOnlyContext) {
		public["demo_read_only"] = true
		public["start_register"] = false
		public["oidc_enabled"] = false
		public["cas_enabled"] = false
	}
	respond(c, http.StatusOK, "ok", public)
}

func (controller *AuthController) Logout(c *gin.Context) {
	_ = controller.service.Logout(c.Request.Context(), controller.rawToken(c))
	controller.clearSessionCookie(c)
	respond(c, http.StatusOK, "退出登录成功", nil)
}

func (controller *AuthController) Status(c *gin.Context) {
	principal, err := controller.resolvePrincipal(c, "image:read")
	if err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "已登录", gin.H{
		"id":                      principal.UserID,
		"role":                    principal.Role,
		"isLoggedIn":              true,
		"isSuperAdmin":            principal.IsSuperAdmin(),
		"isAdmin":                 !principal.APIToken && principal.Role == domain.RoleAdmin,
		"permissions":             append([]string{}, principal.PermissionCodes...),
		"guest_identity_verified": principal.Role == domain.RoleGuest && controller.guestAuth != nil,
		"auth_method":             authMethod(principal),
		"user_id":                 principal.UserID,
		"username":                principal.Username,
		"logged_in":               true,
		"user_role":               principal.Role,
	})
}

func (controller *AuthController) resolvePrincipal(c *gin.Context, scope string) (domain.Principal, error) {
	if headers, present := c.Request.Header["Authorization"]; present {
		if len(headers) != 1 {
			return domain.Principal{}, domain.Wrap(domain.KindUnauthorized, "API 凭据无效", nil)
		}
		raw, bearer := strings.CutPrefix(headers[0], "Bearer ")
		if !bearer {
			var legacy bool
			raw, legacy = strings.CutPrefix(headers[0], "oneimg_token=")
			if !legacy {
				return domain.Principal{}, domain.Wrap(domain.KindUnauthorized, "API 凭据无效", nil)
			}
		}
		if raw == "" || len(raw) > 256 || strings.ContainsAny(raw, " ,\t\r\n") {
			return domain.Principal{}, domain.Wrap(domain.KindUnauthorized, "API 凭据无效", nil)
		}
		if controller.credentials != nil {
			if strings.HasPrefix(raw, "oi_") {
				return controller.credentials.Authenticate(c.Request.Context(), raw, scope)
			}
			legacyAllowed, err := controller.credentials.LegacyAllowed(c.Request.Context())
			if err != nil {
				return domain.Principal{}, err
			}
			if !legacyAllowed {
				return domain.Principal{}, domain.Wrap(domain.KindUnauthorized, "API 凭据无效", nil)
			}
		}
		principal, err := controller.service.AuthenticateAPI(c.Request.Context(), raw)
		principal.APIToken = true
		if err == nil {
			principal.Role = domain.RoleUser
			principal.PermissionCodes = []string{"image:read", "upload:write"}
			if !principal.HasPermissionCode(scope) {
				return domain.Principal{}, domain.Wrap(domain.KindForbidden, "API 凭据缺少访问权限", nil)
			}
		}
		return principal, err
	}
	principal, err := controller.service.Authenticate(c.Request.Context(), controller.rawToken(c))
	if err != nil {
		return domain.Principal{}, err
	}
	if controller.guestAuth != nil && principal.Role == domain.RoleGuest {
		recovery, _ := c.Cookie(GuestRecoveryCookieName)
		if err := controller.guestAuth.Verify(c.Request.Context(), principal, recovery); err != nil {
			return domain.Principal{}, err
		}
	}
	return principal, nil
}

// RequireImageScope accepts a browser session, with an optional API token scope.
func (controller *AuthController) RequireImageScope(scope string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if scope == "" && c.Request.Header.Values("Authorization") != nil {
			respond(c, http.StatusForbidden, "需要浏览器登录会话", nil)
			c.Abort()
			return
		}
		principal, err := controller.resolvePrincipal(c, scope)
		if err != nil {
			respondError(c, err)
			c.Abort()
			return
		}
		c.Set(PrincipalContextKey, principal)
		c.Next()
	}
}

func (controller *AuthController) rawToken(c *gin.Context) string {
	cookie, err := c.Request.Cookie(SessionCookieName)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(cookie.Value)
}

func (controller *AuthController) setSessionCookie(c *gin.Context, token string) {
	c.SetSameSite(http.SameSiteStrictMode)
	c.SetCookie(SessionCookieName, token, int(controller.ttl.Seconds()), "/", "", controller.secure, true)
}

func (controller *AuthController) setGuestSessionCookies(c *gin.Context, result service.GuestLoginResult) {
	controller.setSessionCookie(c, result.Token)
	http.SetCookie(c.Writer, &http.Cookie{
		Name: GuestRecoveryCookieName, Value: result.RecoveryToken, Path: "/",
		MaxAge: guestRecoveryMaxAge, Expires: result.ExpiresAt,
		HttpOnly: true, Secure: controller.secure, SameSite: http.SameSiteLaxMode,
	})
}

func (controller *AuthController) clearSessionCookie(c *gin.Context) {
	c.SetSameSite(http.SameSiteStrictMode)
	c.SetCookie(SessionCookieName, "", -1, "/", "", controller.secure, true)
}

func authMethod(principal domain.Principal) string {
	if principal.APIToken {
		return "api_token"
	}
	return "session"
}
