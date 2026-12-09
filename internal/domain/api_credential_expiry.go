package domain

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	// apiCredentialExpiryDefault keeps the historical behavior of callers that
	// omit an explicit expiry.
	apiCredentialExpiryDefault = 30 * 24 * time.Hour
	apiCredentialExpiryMin     = 5 * time.Minute
	apiCredentialExpiryMax     = 3650 * 24 * time.Hour
)

// APICredentialExpiry is the parsed form of an API credential expiry spec.
// Duration is zero when Never is true. Spec is always the normalized form
// that can be stored and displayed back to the user.
type APICredentialExpiry struct {
	Never    bool
	Duration time.Duration
	Spec     string
}

// ParseAPICredentialExpiry parses an API credential expiry specification:
//
//   - ""                                            defaults to 30d
//   - "permanent", "never", "forever", "never_expires"  never expires
//   - "30d", "12h", "90m", "45s", "2w"              duration with a unit
//   - "2592000"                                     duration in seconds
//
// Accepted durations are inclusive between 5m and 3650d. The returned Spec is
// normalized to days, hours, minutes, or seconds (the largest unit that
// divides the duration exactly), or to "permanent". Invalid input yields a
// validation error.
func ParseAPICredentialExpiry(spec string) (APICredentialExpiry, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return APICredentialExpiry{
			Duration: apiCredentialExpiryDefault,
			Spec:     formatAPICredentialExpiry(apiCredentialExpiryDefault),
		}, nil
	}

	normalized := strings.ToLower(trimmed)
	switch normalized {
	case "permanent", "never", "forever", "never_expires":
		return APICredentialExpiry{Never: true, Spec: "permanent"}, nil
	}

	duration, err := parseAPICredentialExpiryDuration(normalized)
	if err != nil {
		return APICredentialExpiry{}, err
	}
	return APICredentialExpiry{
		Duration: duration,
		Spec:     formatAPICredentialExpiry(duration),
	}, nil
}

func parseAPICredentialExpiryDuration(value string) (time.Duration, error) {
	number := value
	unit := time.Second

	if last := value[len(value)-1]; last < '0' || last > '9' {
		number = value[:len(value)-1]
		switch last {
		case 's':
			unit = time.Second
		case 'm':
			unit = time.Minute
		case 'h':
			unit = time.Hour
		case 'd':
			unit = 24 * time.Hour
		case 'w':
			unit = 7 * 24 * time.Hour
		default:
			return 0, apiCredentialExpiryValidationError("未知单位 %q", string(last))
		}
	}

	if number == "" {
		return 0, apiCredentialExpiryValidationError("缺少数值: %q", value)
	}
	for i := 0; i < len(number); i++ {
		if number[i] < '0' || number[i] > '9' {
			return 0, apiCredentialExpiryValidationError("数值必须为正整数: %q", value)
		}
	}

	amount, err := strconv.ParseInt(number, 10, 64)
	if err != nil || amount <= 0 {
		return 0, apiCredentialExpiryValidationError("数值必须为正整数: %q", value)
	}
	// Compare before multiplying so oversized input cannot overflow the
	// time.Duration multiplication below.
	if amount > int64(apiCredentialExpiryMax/unit) {
		return 0, apiCredentialExpiryValidationError("超出范围 %s 到 %s: %q", formatAPICredentialExpiry(apiCredentialExpiryMin), formatAPICredentialExpiry(apiCredentialExpiryMax), value)
	}

	duration := time.Duration(amount) * unit
	if duration < apiCredentialExpiryMin {
		return 0, apiCredentialExpiryValidationError("超出范围 %s 到 %s: %q", formatAPICredentialExpiry(apiCredentialExpiryMin), formatAPICredentialExpiry(apiCredentialExpiryMax), value)
	}
	return duration, nil
}

// formatAPICredentialExpiry renders a duration using the largest unit that
// divides it exactly, keeping stored specs stable across equivalent inputs.
func formatAPICredentialExpiry(duration time.Duration) string {
	switch {
	case duration%(24*time.Hour) == 0:
		return fmt.Sprintf("%dd", int64(duration/(24*time.Hour)))
	case duration%time.Hour == 0:
		return fmt.Sprintf("%dh", int64(duration/time.Hour))
	case duration%time.Minute == 0:
		return fmt.Sprintf("%dm", int64(duration/time.Minute))
	default:
		return fmt.Sprintf("%ds", int64(duration/time.Second))
	}
}

func apiCredentialExpiryValidationError(format string, args ...any) error {
	return Wrap(KindValidation, fmt.Sprintf("API 凭据有效期无效: "+format, args...), nil)
}
