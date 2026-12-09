package service

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"oneimg/internal/domain"
)

var guestOwnerKeyPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func validateNewAccount(username, password string) error {
	usernameLength := utf8.RuneCountInString(username)
	if usernameLength < 3 || usernameLength > 50 || utf8.RuneCountInString(password) < 8 {
		return domain.Wrap(domain.KindValidation, "参数校验失败", nil)
	}
	if username != strings.TrimSpace(username) || username == "guest" || strings.HasPrefix(username, "guest_") || guestOwnerKeyPattern.MatchString(username) || len(password) > 72 {
		return domain.Wrap(domain.KindValidation, "用户名为保留名称或密码长度无效", nil)
	}
	return nil
}
