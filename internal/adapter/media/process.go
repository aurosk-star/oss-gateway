package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"strings"

	"github.com/chai2010/webp"
	"github.com/disintegration/imaging"
)

const (
	MaxUploadBytes    = 32 << 20
	MaxImageDimension = 8192
	MaxImagePixels    = 16_000_000
	thumbnailSize     = 300
)

var (
	ErrFileTooLarge     = errors.New("file exceeds byte limit")
	ErrInvalidImage     = errors.New("invalid image data")
	ErrUnsupportedImage = errors.New("unsupported image format")
	ErrImageDimensions  = errors.New("image exceeds dimension limit")

	processingSlots = make(chan struct{}, 2)
)

type Options struct {
	MaxBytes     int64
	AllowedTypes string
	DeclaredMIME string
	ConvertWebP  bool
	Compress     bool
	Thumbnail    bool
}

type Image struct {
	Data               []byte
	MIME               string
	Extension          string
	Width              int
	Height             int
	Thumbnail          []byte
	ThumbnailMIME      string
	ThumbnailExtension string
}

type imageFormat struct {
	mime      string
	extension string
}

var rasterFormats = map[string]imageFormat{
	"gif":  {"image/gif", ".gif"},
	"jpeg": {"image/jpeg", ".jpg"},
	"png":  {"image/png", ".png"},
	"webp": {"image/webp", ".webp"},
}

// UploadByteLimit caps input even when the configured limit is absent.
func UploadByteLimit(configured int64) int64 {
	if configured > 0 && configured < MaxUploadBytes {
		return configured
	}
	return MaxUploadBytes
}

func readLimited(reader io.Reader, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, ErrFileTooLarge
	}
	return body, nil
}

func Process(ctx context.Context, reader io.Reader, options Options) (Image, error) {
	select {
	case processingSlots <- struct{}{}:
		defer func() { <-processingSlots }()
	case <-ctx.Done():
		return Image{}, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return Image{}, err
	}
	data, err := readLimited(reader, UploadByteLimit(options.MaxBytes))
	if err != nil {
		return Image{}, err
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	descriptor, supported := rasterFormats[format]
	if err != nil || !supported || !acceptsMIME(descriptor.mime, options) {
		return Image{}, ErrUnsupportedImage
	}
	if exceedsDimensions(config.Width, config.Height) {
		return Image{}, ErrImageDimensions
	}
	decoded, err := decodeRaster(data, format, config)
	if err != nil {
		return Image{}, err
	}
	if err := ctx.Err(); err != nil {
		return Image{}, err
	}
	if format != "gif" && shouldEncodeWebP(format, len(data), options) {
		quality := float32(100)
		if options.Compress {
			quality = 85
		}
		data, err = webp.EncodeRGBA(decoded, quality)
		if err != nil {
			return Image{}, fmt.Errorf("encode WebP: %w", err)
		}
		if len(data) > MaxUploadBytes {
			return Image{}, ErrFileTooLarge
		}
		descriptor = rasterFormats["webp"]
	}
	result := Image{
		Data:      data,
		MIME:      descriptor.mime,
		Extension: descriptor.extension,
		Width:     config.Width,
		Height:    config.Height,
	}
	if options.Thumbnail {
		thumbnail := imaging.Fit(decoded, thumbnailSize, thumbnailSize, imaging.Lanczos)
		result.Thumbnail, err = webp.EncodeRGBA(thumbnail, 80)
		if err != nil {
			return Image{}, fmt.Errorf("encode thumbnail: %w", err)
		}
		result.ThumbnailMIME = rasterFormats["webp"].mime
		result.ThumbnailExtension = rasterFormats["webp"].extension
	}
	return result, ctx.Err()
}

func acceptsMIME(actual string, options Options) bool {
	declared, _, err := mime.ParseMediaType(options.DeclaredMIME)
	if err == nil && declared != "" && declared != "application/octet-stream" && declared != actual {
		return false
	}
	return allowedMIME(actual, options.AllowedTypes)
}

// AllowedMIMEs returns the configured raster formats supported by Process.
func AllowedMIMEs(configured string) []string {
	formats := []string{"image/jpeg", "image/png", "image/gif", "image/webp"}
	allowed := make([]string, 0, len(formats))
	for _, mediaType := range formats {
		if allowedMIME(mediaType, configured) {
			allowed = append(allowed, mediaType)
		}
	}
	return allowed
}

func allowedMIME(actual, configured string) bool {
	if strings.TrimSpace(configured) == "" {
		return true
	}
	for _, item := range strings.Split(configured, ",") {
		value, _, err := mime.ParseMediaType(strings.TrimSpace(item))
		if err == nil && value == actual {
			return true
		}
	}
	return false
}

func exceedsDimensions(width, height int) bool {
	return width <= 0 || height <= 0 || width > MaxImageDimension || height > MaxImageDimension || width*height > MaxImagePixels
}

func shouldEncodeWebP(format string, size int, options Options) bool {
	if format == "webp" {
		return options.Compress && size > 1<<20
	}
	return options.ConvertWebP || options.Compress
}

func decodeRaster(data []byte, format string, config image.Config) (image.Image, error) {
	if format == "gif" {
		if err := validateGIFFrames(data, config.Width, config.Height); err != nil {
			return nil, err
		}
		animation, err := gif.DecodeAll(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidImage, err)
		}
		return animation.Image[0], nil
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidImage, err)
	}
	if bounds := decoded.Bounds(); bounds.Dx() != config.Width || bounds.Dy() != config.Height {
		return nil, ErrInvalidImage
	}
	return decoded, nil
}
