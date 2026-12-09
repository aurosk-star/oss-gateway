package http

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"oneimg/internal/domain"
)

func (controller *AuthController) verifyHuman(c *gin.Context, turnstileToken, capToken string) bool {
	ctx := c.Request.Context()
	settings, err := controller.service.LoginSettings(ctx)
	if err != nil {
		respondError(c, err)
		return false
	}
	return controller.verifyHumanWithSettings(c, settings, turnstileToken, capToken)
}

func (controller *AuthController) verifyHumanWithSettings(c *gin.Context, settings domain.AuthSettings, turnstileToken, capToken string) bool {
	fallback, err := controller.verification.Verify(c.Request.Context(), settings, turnstileToken, capToken, c.ClientIP())
	if fallback != "" {
		respond(c, http.StatusForbidden, err.Error(), gin.H{"verify_fallback": fallback})
		return false
	}
	if err != nil {
		respondError(c, err)
		return false
	}
	return true
}

func (controller *AuthController) CapChallenge(c *gin.Context) {
	settings, err := controller.service.LoginSettings(c.Request.Context())
	if err != nil {
		respond(c, http.StatusInternalServerError, "获取设置失败", nil)
		return
	}
	challenge, err := controller.verification.CapChallenge(settings.CappowDifficulty)
	if err != nil {
		respond(c, http.StatusInternalServerError, err.Error(), nil)
		return
	}
	c.JSON(http.StatusOK, challenge)
}

func (controller *AuthController) CapRedeem(c *gin.Context) {
	var request struct {
		Token     string `json:"token"`
		Solutions []int  `json:"solutions"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "请求参数错误", "success": false, "error": "invalid_body"})
		return
	}
	token, expires, ok := controller.verification.RedeemCapChallenge(request.Token, request.Solutions)
	if !ok {
		c.JSON(http.StatusForbidden, gin.H{"code": 403, "message": "人机验证失败，请重试", "success": false})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "token": token, "expires": expires})
}
