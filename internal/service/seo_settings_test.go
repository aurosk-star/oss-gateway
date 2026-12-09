package service

import (
	"context"
	"errors"
	"testing"

	"oneimg/internal/domain"
)

type seoSettingsRepositoryFake struct {
	settings domain.SEOSettings
	err      error
	calls    int
}

func (f *seoSettingsRepositoryFake) Get(context.Context) (domain.SEOSettings, error) {
	f.calls++
	return f.settings, f.err
}

var _ SEOSettingsService = (*seoSettingsService)(nil)

func TestSEOSettingsServiceReturnsRepositorySnapshot(t *testing.T) {
	expected := domain.SEOSettings{
		SEOTitle:       "初春图床",
		SEODescription: "一个免费、稳定、高效的图床服务",
		SEOKeywords:    "初春图床,图床",
		SEOICP:         "京ICP备00000000号",
		PublicSecurity: "京公网安备00000000号",
		SEOIcon:        "https://cdn.example.test/favicon.ico",
	}
	repository := &seoSettingsRepositoryFake{settings: expected}
	settings, err := NewSEOSettingsService(repository).SEOSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if settings != expected || repository.calls != 1 {
		t.Fatalf("settings = %#v calls = %d", settings, repository.calls)
	}
}

func TestSEOSettingsServicePropagatesRepositoryError(t *testing.T) {
	expected := domain.Wrap(domain.KindUnavailable, "settings unavailable", errors.New("database down"))
	_, err := NewSEOSettingsService(&seoSettingsRepositoryFake{err: expected}).SEOSettings(context.Background())
	if err != expected {
		t.Fatalf("err = %v, want %v", err, expected)
	}
}
