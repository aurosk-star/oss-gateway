package service

import (
	"context"
	"testing"

	"oneimg/internal/domain"
)

func TestImageRefererAllowsConfiguredAliasesAndWhitelist(t *testing.T) {
	settings := &authSettingsFake{value: domain.AuthSettings{
		RefererWhiteEnable: true, RefererWhiteList: "https://partner.example.test, [::1]:8080",
	}}
	images := NewLocalImages(nil, settings, nil, nil)
	origins := []string{"https://images.example.test", "https://old.example.test:8443"}

	for _, tc := range []struct {
		referer string
		allowed bool
	}{
		{"https://images.example.test/gallery", true},
		{"https://old.example.test:8443/gallery", true},
		{"https://partner.example.test/blog", true},
		{"http://[::1]:8080/folder", true},
		{"https://sub.partner.example.test/blog", false},
		{"https://images.example.test.other.test/path", false},
		{"", false},
	} {
		policy, err := images.PublicDeliveryPolicy(context.Background(), tc.referer, origins...)
		if err != nil || !policy.RefererRestricted || policy.CanRedirect || policy.RefererAllowed != tc.allowed {
			t.Errorf("Referer %q: policy %+v, error %v", tc.referer, policy, err)
		}
	}
}

func TestImageDeliveryPolicyDisablesRedirectForDefaultWatermark(t *testing.T) {
	settings := &authSettingsFake{}
	images := NewLocalImages(nil, settings, nil, nil)
	policy, err := images.PublicDeliveryPolicy(t.Context(), "")
	if err != nil || !policy.CanRedirect {
		t.Fatalf("unrestricted delivery policy = %+v, error %v", policy, err)
	}
	settings.value.Watermark.Enabled = true
	policy, err = images.PublicDeliveryPolicy(t.Context(), "")
	if err != nil || policy.CanRedirect || !policy.Watermark.Enabled {
		t.Fatalf("watermarked delivery policy = %+v, error %v", policy, err)
	}
}
