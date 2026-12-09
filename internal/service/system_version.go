package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"oneimg/internal/domain"
	"oneimg/internal/platform/config"
)

const systemReleaseRepository = "aurosk-star/oss-gateway"

type SystemVersion struct {
	Current         string         `json:"current_version"`
	Repository      string         `json:"repository"`
	Latest          *SystemRelease `json:"latest,omitempty"`
	UpdateAvailable *bool          `json:"update_available,omitempty"`
	ReleaseError    string         `json:"release_error,omitempty"`
}

type SystemRelease struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	PublishedAt string `json:"published_at"`
	HTMLURL     string `json:"html_url"`
	Body        string `json:"body"`
}

type releaseChecker struct {
	mu       sync.Mutex
	expires  time.Time
	info     *SystemRelease
	err      string
	inflight chan struct{}
}

func (s *OperationsService) SystemVersion(ctx context.Context, actor domain.Principal, check bool) (SystemVersion, error) {
	if !actor.CanManage() || (actor.Role != domain.RoleAdmin && !actor.CanManagePermission(domain.PermissionSettingList)) {
		return SystemVersion{}, domain.Wrap(domain.KindForbidden, "无权查看系统信息，需要权限 setting:list", nil)
	}
	version := SystemVersion{Current: config.Version, Repository: systemReleaseRepository}
	if check {
		version.Latest, version.ReleaseError = s.release.latest(ctx)
		if version.Latest != nil {
			newer := newerVersion(version.Current, version.Latest.TagName)
			version.UpdateAvailable = &newer
		}
	}
	return version, nil
}

func (r *releaseChecker) latest(ctx context.Context) (*SystemRelease, string) {
	r.mu.Lock()
	if r.expires.After(time.Now()) {
		info, message := r.info, r.err
		r.mu.Unlock()
		return info, message
	}
	if pending := r.inflight; pending != nil {
		r.mu.Unlock()
		select {
		case <-pending:
			r.mu.Lock()
			info, message := r.info, r.err
			r.mu.Unlock()
			return info, message
		case <-ctx.Done():
			return nil, "检查更新已取消"
		}
	}
	r.inflight = make(chan struct{})
	r.mu.Unlock()
	info, message := requestLatestRelease(context.WithoutCancel(ctx))
	r.mu.Lock()
	r.info, r.err, r.expires = info, message, time.Now().Add(5*time.Minute)
	close(r.inflight)
	r.inflight = nil
	r.mu.Unlock()
	return info, message
}

func requestLatestRelease(ctx context.Context) (*SystemRelease, string) {
	const failure = "检查更新失败，请稍后重试"
	client := &http.Client{
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/"+systemReleaseRepository+"/releases/latest", nil)
	if err != nil {
		return nil, failure
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "oss-gateway-version-check")
	resp, err := client.Do(req)
	if err != nil {
		return nil, "无法连接更新服务，请检查网络后重试"
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, "尚未发布任何版本"
	case http.StatusForbidden, http.StatusTooManyRequests:
		return nil, "更新检查过于频繁，请稍后重试"
	default:
		return nil, failure
	}
	info, err := decodeSystemRelease(resp.Body)
	if err != nil {
		return nil, failure
	}
	return &info, ""
}

func decodeSystemRelease(body io.Reader) (SystemRelease, error) {
	const maxBody = 256 << 10
	raw, err := io.ReadAll(io.LimitReader(body, maxBody+1))
	if err != nil {
		return SystemRelease{}, err
	}
	if len(raw) > maxBody {
		return SystemRelease{}, errors.New("release response too large")
	}
	var info SystemRelease
	if err := json.Unmarshal(raw, &info); err != nil {
		return SystemRelease{}, err
	}
	info.TagName = strings.TrimSpace(info.TagName)
	if info.TagName == "" {
		return SystemRelease{}, errors.New("release has no tag")
	}
	link, err := url.Parse(info.HTMLURL)
	if err != nil || link.Scheme != "https" || link.Host != "github.com" || link.User != nil ||
		!strings.HasPrefix(link.Path, "/"+systemReleaseRepository+"/releases/") {
		info.HTMLURL = ""
	}
	if notes := []rune(info.Body); len(notes) > 4000 {
		info.Body = string(notes[:4000]) + "…"
	}
	return info, nil
}

func newerVersion(current, latest string) bool {
	parse := func(raw string) ([]uint64, bool) {
		value := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(raw), "v"), "V")
		if i := strings.IndexAny(value, "-+"); i >= 0 {
			value = value[:i]
		}
		parts := strings.Split(value, ".")
		numbers := make([]uint64, len(parts))
		for i, part := range parts {
			number, err := strconv.ParseUint(part, 10, 64)
			if err != nil {
				return nil, false
			}
			numbers[i] = number
		}
		return numbers, true
	}
	a, okA := parse(current)
	b, okB := parse(latest)
	if !okA || !okB {
		return false
	}
	for i := range max(len(a), len(b)) {
		var old, new uint64
		if i < len(a) {
			old = a[i]
		}
		if i < len(b) {
			new = b[i]
		}
		if old != new {
			return new > old
		}
	}
	return false
}
