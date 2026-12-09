package domain

import (
	"testing"
	"time"
)

func TestParseAPICredentialExpiry(t *testing.T) {
	for input, want := range map[string]APICredentialExpiry{
		"":        {Spec: "30d", Duration: 30 * 24 * time.Hour},
		" 2W ":    {Spec: "14d", Duration: 14 * 24 * time.Hour},
		"300":     {Spec: "5m", Duration: 5 * time.Minute},
		"3650d":   {Spec: "3650d", Duration: 3650 * 24 * time.Hour},
		"forever": {Spec: "permanent", Never: true},
		"301s":    {Spec: "301s", Duration: 301 * time.Second},
	} {
		got, err := ParseAPICredentialExpiry(input)
		if err != nil || got != want {
			t.Errorf("parse %q = %+v, %v, want %+v", input, got, err, want)
		}
	}
	for _, input := range []string{"299", "3651d", "999999999999999999w", "-5m", "1h30m", "permanent2"} {
		if _, err := ParseAPICredentialExpiry(input); !IsKind(err, KindValidation) {
			t.Errorf("parse %q = %v, want validation error", input, err)
		}
	}
}
