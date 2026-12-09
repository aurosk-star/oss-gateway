package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
)

func pngData(t *testing.T, width, height int) []byte {
	t.Helper()
	var output bytes.Buffer
	if err := png.Encode(&output, image.NewNRGBA(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

func TestProcessWebPAndThumbnail(t *testing.T) {
	source := pngData(t, 600, 200)
	result, err := Process(t.Context(), bytes.NewReader(source), Options{ConvertWebP: true, Thumbnail: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Width != 600 || result.Height != 200 || result.MIME != "image/webp" || result.Extension != ".webp" {
		t.Fatalf("encoded result has incorrect metadata")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(result.Thumbnail))
	if err != nil || cfg.Width != 300 || cfg.Height != 100 || format != "webp" {
		t.Fatalf("thumbnail = %+v %q %v", cfg, format, err)
	}
	if result.ThumbnailMIME != "image/webp" || result.ThumbnailExtension != ".webp" {
		t.Fatalf("incorrect thumbnail metadata")
	}
}

func TestProcessRejectsInvalidOrOversizedImage(t *testing.T) {
	source := pngData(t, 100, 100)
	oversized := bytes.Clone(source)
	binary.BigEndian.PutUint32(oversized[16:20], 65535)
	binary.BigEndian.PutUint32(oversized[29:33], crc32.ChecksumIEEE(oversized[12:29]))
	tests := []struct {
		name    string
		input   []byte
		options Options
		want    error
	}{
		{"byte limit", source, Options{MaxBytes: 10}, ErrFileTooLarge},
		{"size header", oversized, Options{}, ErrImageDimensions},
		{"allowed types", source, Options{AllowedTypes: "image/jpeg"}, ErrUnsupportedImage},
		{"MIME mismatch", source, Options{DeclaredMIME: "image/jpeg"}, ErrUnsupportedImage},
		{"truncated raster", source[:len(source)-20], Options{}, ErrInvalidImage},
		{"active image", []byte("<svg xmlns='http://www.w3.org/2000/svg'/>"), Options{}, ErrUnsupportedImage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Process(t.Context(), bytes.NewReader(tt.input), tt.options); !errors.Is(err, tt.want) {
				t.Fatalf("got %v, want %v", err, tt.want)
			}
		})
	}
}

func TestProcessPreservesAnimatedGIF(t *testing.T) {
	frame := image.NewPaletted(image.Rect(0, 0, 2, 2), color.Palette{color.Black, color.White})
	var input bytes.Buffer
	if err := gif.EncodeAll(&input, &gif.GIF{Image: []*image.Paletted{frame, frame}, Delay: []int{10, 15}}); err != nil {
		t.Fatal(err)
	}
	result, err := Process(t.Context(), bytes.NewReader(input.Bytes()), Options{ConvertWebP: true, Thumbnail: true})
	if err != nil || !bytes.Equal(result.Data, input.Bytes()) || result.MIME != "image/gif" || len(result.Thumbnail) == 0 {
		t.Fatal("animation or thumbnail was discarded", err)
	}
}

func TestLocalStoreEncryptsCountsAndDeletes(t *testing.T) {
	dir := t.TempDir()
	store, err := NewLocalStore(dir, "test media encryption key")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := t.Context()
	key := "2026/12/photo.png"
	data := pngData(t, 2, 1)
	size, err := store.Put(ctx, key, data, true)
	if err != nil {
		t.Fatal(err)
	}
	onDisk, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(key)))
	if err != nil || size != int64(len(onDisk)) || len(onDisk) <= len(data) || bytes.Equal(onDisk, data) {
		t.Fatal("incorrect encrypted size or bytes", err)
	}
	if _, err := store.Put(ctx, key, data, false); !errors.Is(err, os.ErrExist) {
		t.Fatalf("overwrote an existing object: %v", err)
	}
	actual, err := store.Read(ctx, key)
	if err != nil || !bytes.Equal(actual, data) {
		t.Fatal("reading encrypted object", err)
	}
	onDisk[len(onDisk)-1] ^= 1
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(key)), onDisk, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Read(ctx, key); err == nil {
		t.Fatal("read corrupted encrypted object")
	}
	for range 2 {
		if err := store.Delete(ctx, key); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Read(ctx, key); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("deleted object still readable", err)
	}
}

func TestLocalStoreConfinesKeys(t *testing.T) {
	store, err := NewLocalStore(t.TempDir(), "test media encryption key")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(store.root.Name(), "outside")); err != nil {
		t.Skip(err)
	}
	for _, key := range []string{"../asset.png", "/asset.png", "outside/asset.png"} {
		if _, err := store.Put(t.Context(), key, []byte{1}, false); err == nil {
			t.Errorf("accepted unsafe key %q", key)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "asset.png")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("write escaped storage root")
	}
}

func TestFetchRejectsNonPublicAddress(t *testing.T) {
	for _, target := range []string{"http://localhost./image", "http://127.0.0.1/image", "http://[::ffff:127.0.0.1]/image", "http://100.64.1.1/image", "ftp://example.org/image", "http://abc:xyz@example.org/image"} {
		if _, _, err := Fetch(t.Context(), target, 1024); !errors.Is(err, ErrInvalidURL) {
			t.Errorf("%q: %v", target, err)
		}
	}
}

func TestFetchAddressPolicy(t *testing.T) {
	for _, addr := range []string{"0.0.0.0", "10.1.2.3", "127.0.0.1", "169.254.1.1", "168.63.129.16", "192.0.2.1", "198.18.0.1", "240.0.0.1", "2002:7f00:1::1", "3fff::1", "::1", "fe80::1%some-zone"} {
		if publicAddress(netip.MustParseAddr(addr)) {
			t.Errorf("allowed special-use address %s", addr)
		}
	}
	for _, addr := range []string{"1.1.1.1", "2606:4700::1111"} {
		if !publicAddress(netip.MustParseAddr(addr)) {
			t.Errorf("blocked globally routable address %s", addr)
		}
	}
}

func TestFetchLimitsResponseBody(t *testing.T) {
	client := &http.Client{Transport: transportFunc(func(request *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: stubBody{bytes.NewReader([]byte("long body"))}}, nil
	})}
	if _, _, err := fetchImage(context.Background(), client, "https://example.org/source.png", 4); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("admitted oversized body: %v", err)
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (fn transportFunc) RoundTrip(request *http.Request) (*http.Response, error) { return fn(request) }

type stubBody struct{ *bytes.Reader }

func (stubBody) Close() error { return nil }

func TestFetchChecksRedirectBeforeRequest(t *testing.T) {
	requests := 0
	client := &http.Client{
		CheckRedirect: checkRedirect,
		Transport: transportFunc(func(request *http.Request) (*http.Response, error) {
			requests++
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": {"http://127.0.0.1/image"}},
				Body:       stubBody{bytes.NewReader(nil)},
			}, nil
		}),
	}
	_, _, err := fetchImage(t.Context(), client, "https://example.org/source.png", 1024)
	if !errors.Is(err, ErrInvalidURL) || requests != 1 {
		t.Fatalf("followed blocked redirect: requests = %d, error = %v", requests, err)
	}
}

func TestFetchDialsOnlyValidatedLiteralAddress(t *testing.T) {
	var attempted []string
	dial := func(_ context.Context, network, address string) (net.Conn, error) {
		attempted = append(attempted, address)
		return nil, os.ErrDeadlineExceeded
	}
	public := netip.MustParseAddr("1.1.1.1")
	private := netip.MustParseAddr("10.0.0.1")
	if _, err := dialAddresses(t.Context(), "tcp", "443", []netip.Addr{public, private}, dial); !errors.Is(err, ErrInvalidURL) || len(attempted) != 0 {
		t.Fatalf("mixed DNS answer was attempted: %v %v", attempted, err)
	}
	if _, err := dialAddresses(t.Context(), "tcp", "443", []netip.Addr{public}, dial); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal(err)
	}
	if len(attempted) != 1 || attempted[0] != "1.1.1.1:443" {
		t.Fatalf("wrong dial destination: %v", attempted)
	}
}

func TestProcessRejectsGIFWithTooManyFrames(t *testing.T) {
	var frames []*image.Paletted
	var delays []int
	frame := image.NewPaletted(image.Rect(0, 0, 1, 1), color.Palette{color.Black, color.White})
	for range 201 {
		frames = append(frames, frame)
		delays = append(delays, 1)
	}
	var source bytes.Buffer
	if err := gif.EncodeAll(&source, &gif.GIF{Image: frames, Delay: delays}); err != nil {
		t.Fatal(err)
	}
	if _, err := Process(t.Context(), &source, Options{}); !errors.Is(err, ErrImageDimensions) {
		t.Fatalf("admitted GIF animation over frame limit: %v", err)
	}
}

func TestDeleteRemovesUnpublishedStagingFile(t *testing.T) {
	dir := t.TempDir()
	store, err := NewLocalStore(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	staging := filepath.Join(dir, stageName("image.png"))
	if err := os.WriteFile(staging, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(context.Background(), "image.png"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(staging); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging file remains: %v", err)
	}
}
