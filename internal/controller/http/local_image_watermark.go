package http

import (
	"bytes"
	"errors"
	"image"
	"io"
	"net/url"
	"strconv"
	"strings"

	"oneimg/internal/adapter/media"
	"oneimg/internal/adapter/media/watermark"
	"oneimg/internal/domain"
)

var watermarkSlots = make(chan struct{}, 2)

func imageWatermarkConfig(settings domain.ImageWatermark, query url.Values) (watermark.Config, error) {
	if !settings.Enabled {
		return watermark.Config{}, nil
	}
	cfg := watermark.Config{
		Text: settings.Text, Position: settings.Position,
		FontSize: 24, FontSizeRatio: float64(settings.Size) / 100, MinFontSize: 10, MaxFontSize: 500,
		FontColor: strings.TrimPrefix(settings.Color, "#"), Opacity: settings.Opacity,
		EnableDynamicSize: true,
	}
	if flag := query.Get("watermark"); flag != "true" && flag != "1" {
		return cfg, nil
	}
	if text := query.Get("wm_text"); text != "" {
		if !domain.ValidWatermarkText(text) {
			return cfg, domain.Wrap(domain.KindValidation, "水印文字无效或过长", nil)
		}
		cfg.Text = text
	}
	if position := query.Get("wm_pos"); domain.ValidWatermarkPosition(position) {
		cfg.Position = position
	}
	if size, err := strconv.Atoi(query.Get("wm_size")); err == nil && size > 0 && size <= 100 {
		cfg.FontSize = size
	}
	if dynamic := query.Get("wm_dynamic"); dynamic == "false" || dynamic == "0" {
		cfg.EnableDynamicSize = false
	}
	if ratio, err := strconv.ParseFloat(query.Get("wm_ratio"), 64); err == nil && ratio > 0 && ratio <= 0.1 {
		cfg.FontSizeRatio = ratio
	}
	if minSize, err := strconv.Atoi(query.Get("wm_min_size")); err == nil && minSize > 0 && minSize <= cfg.MaxFontSize {
		cfg.MinFontSize = minSize
	}
	if maxSize, err := strconv.Atoi(query.Get("wm_max_size")); err == nil && maxSize > cfg.MinFontSize && maxSize <= 500 {
		cfg.MaxFontSize = maxSize
	}
	if color := query.Get("wm_color"); domain.ValidWatermarkColor(color) {
		cfg.FontColor = strings.TrimPrefix(color, "#")
	}
	if opacity, err := strconv.ParseFloat(query.Get("wm_opacity"), 64); err == nil && opacity >= 0 && opacity <= 1 {
		cfg.Opacity = opacity
	}
	return cfg, nil
}

func renderImageWatermark(data []byte, config watermark.Config) ([]byte, error) {
	const maxRenderBytes = 64 << 20
	dimensions, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if dimensions.Width <= 0 || dimensions.Height <= 0 || dimensions.Width > media.MaxImageDimension ||
		dimensions.Height > media.MaxImageDimension || dimensions.Width*dimensions.Height > media.MaxImagePixels {
		return nil, media.ErrImageDimensions
	}
	rendered, err := watermark.Render(bytes.NewReader(data), config)
	if err != nil {
		return nil, err
	}
	output, err := io.ReadAll(io.LimitReader(rendered, maxRenderBytes+1))
	if len(output) == 0 || len(output) > maxRenderBytes {
		return nil, errors.New("invalid rendered image size")
	}
	return output, err
}
