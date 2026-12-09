// Adapted from OneImg (https://github.com/onexru/oneimg).
// Copyright (c) 2026 onexru. See LICENSE at the repository root.
package watermark

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"strconv"
	"strings"
	"sync"

	"github.com/golang/freetype"
	"github.com/golang/freetype/truetype"
	"golang.org/x/image/math/fixed"
)

//go:embed object-harbor-watermark.ttf.gz
var fontData []byte

var bundledFont = sync.OnceValues(func() (*truetype.Font, error) {
	reader, err := gzip.NewReader(bytes.NewReader(fontData))
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	font, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	return truetype.Parse(font)
})

// Config describes the watermark applied to an image.
type Config struct {
	Text              string  // 水印文字
	Position          string  // 水印位置：top-left, top-right, bottom-left, bottom-right, center
	FontSize          int     // 字体大小（固定值，优先级低于动态计算）
	FontSizeRatio     float64 // 字体大小占图片最小边的比例（0-1，如0.02=2%）
	MinFontSize       int     // 最小字体大小（px）
	MaxFontSize       int     // 最大字体大小（px）
	FontColor         string  // 字体颜色 (RRGGBB 格式)
	Opacity           float64 // 透明度 (0-1)
	EnableDynamicSize bool    // 是否启用动态字体大小（默认true）
}

func calculateDynamicFontSize(imgBounds image.Rectangle, cfg Config) int {
	if !cfg.EnableDynamicSize {
		return cfg.FontSize
	}

	imgWidth := float64(imgBounds.Dx())
	imgHeight := float64(imgBounds.Dy())
	if imgWidth <= 0 || imgHeight <= 0 {
		return cfg.MinFontSize
	}

	minSide := math.Min(imgWidth, imgHeight)
	dynamicSize := minSide * cfg.FontSizeRatio

	dynamicSize = math.Max(float64(cfg.MinFontSize), dynamicSize)
	dynamicSize = math.Min(float64(cfg.MaxFontSize), dynamicSize)

	textLen := float64(len(cfg.Text))
	if textLen > 10 {
		scale := math.Max(0.5, 10/textLen)
		dynamicSize = dynamicSize * scale
		dynamicSize = math.Max(float64(cfg.MinFontSize), dynamicSize)
	}

	return int(math.Round(dynamicSize))
}

func addWatermarkToImage(img image.Image, cfg Config) (image.Image, error) {
	ttfFont, err := bundledFont()
	if err != nil {
		return nil, fmt.Errorf("parse watermark font: %w", err)
	}

	bounds := img.Bounds()
	rgba := image.NewRGBA(bounds)
	draw.Draw(rgba, bounds, img, image.Point{}, draw.Src)

	finalFontSize := min(calculateDynamicFontSize(bounds, cfg), bounds.Dy())

	// 创建绘制上下文
	c := freetype.NewContext()
	c.SetDPI(72)
	c.SetFont(ttfFont)
	c.SetFontSize(float64(finalFontSize))
	c.SetClip(rgba.Bounds())
	c.SetDst(rgba)
	c.SetSrc(&image.Uniform{C: parseColor(cfg.FontColor, cfg.Opacity)})

	// 计算水印位置
	x, y := calculateWatermarkPosition(rgba, ttfFont, cfg.Text, cfg.Position, finalFontSize)

	// 绘制水印文字
	_, err = c.DrawString(cfg.Text, fixed.Point26_6{
		X: fixed.Int26_6(x * 64),
		Y: fixed.Int26_6(y * 64),
	})
	if err != nil {
		return img, fmt.Errorf("绘制水印失败: %w", err)
	}

	return rgba, nil
}

// parseColor 解析颜色字符串 (RRGGBB) 并添加透明度
func parseColor(colorStr string, opacity float64) color.Color {
	if len(colorStr) != 6 {
		colorStr = "FFFFFF"
	}

	r, _ := strconv.ParseUint(colorStr[0:2], 16, 8)
	g, _ := strconv.ParseUint(colorStr[2:4], 16, 8)
	b, _ := strconv.ParseUint(colorStr[4:6], 16, 8)

	opacity = math.Max(0, math.Min(1, opacity))

	return &color.NRGBA{
		R: uint8(r),
		G: uint8(g),
		B: uint8(b),
		A: uint8(opacity * 255),
	}
}

// calculateWatermarkPosition 计算水印位置（修复了Hinting错误）
func calculateWatermarkPosition(img *image.RGBA, font *truetype.Font, text string, position string, fontSize int) (int, int) {
	// 获取图片尺寸
	imgWidth := img.Bounds().Dx()
	imgHeight := img.Bounds().Dy()

	// 计算文字宽度和高度
	textWidth := 0
	textHeight := fontSize

	if font != nil && len(text) > 0 {
		// 修复：移除了错误的 font.Hinting，使用默认的 Hinting 设置
		face := truetype.NewFace(font, &truetype.Options{
			Size: float64(fontSize),
			DPI:  72,
		})
		defer face.Close()

		// 计算总宽度
		var totalAdvance fixed.Int26_6
		for _, r := range text {
			advance, ok := face.GlyphAdvance(r)
			if ok {
				totalAdvance += advance
			} else {
				totalAdvance += fixed.I(fontSize)
			}
		}
		textWidth = int(totalAdvance >> 6)

		// 计算文字高度（包含基线）
		metrics := face.Metrics()
		textHeight = int((metrics.Ascent + metrics.Descent) >> 6)
	}

	// 动态边距
	margin := min(int(math.Max(8, math.Min(20, float64(imgWidth)*0.015))), min(imgWidth, imgHeight)/8)

	var x, y int

	// 计算基准位置
	switch position {
	case "top-left":
		x = margin
		y = textHeight + margin
	case "top-right":
		x = imgWidth - textWidth - margin
		y = textHeight + margin
	case "bottom-left":
		x = margin
		y = imgHeight - margin
	case "bottom-right":
		x = imgWidth - textWidth - margin
		y = imgHeight - margin
	case "center":
		x = (imgWidth - textWidth) / 2
		y = (imgHeight + textHeight/2) / 2
	}

	// 边界检查
	x = clamp(x, 0, max(0, imgWidth-textWidth-margin))
	y = clamp(y, min(textHeight, imgHeight-margin), imgHeight-margin)

	return x, y
}

// clamp 辅助函数：将值限制在min和max之间
func clamp(value, min, max int) int {
	if value < min {
		return min
	}
	if value > max {
		return max
	}
	return value
}

// Render decodes the image, draws a watermark and encodes the result.
func Render(reader io.Reader, cfg Config) (io.Reader, error) {
	img, format, err := image.Decode(reader)
	if err != nil {
		return nil, fmt.Errorf("解码图片失败: %w", err)
	}

	watermarkedImg, err := addWatermarkToImage(img, cfg)
	if err != nil {
		return nil, fmt.Errorf("添加水印失败: %w", err)
	}

	outBuf := new(bytes.Buffer)
	switch strings.ToLower(format) {
	case "jpeg", "jpg":
		err = jpeg.Encode(outBuf, watermarkedImg, &jpeg.Options{Quality: 90})
	case "png":
		err = png.Encode(outBuf, watermarkedImg)
	default:
		err = jpeg.Encode(outBuf, watermarkedImg, &jpeg.Options{Quality: 90})
	}

	if err != nil {
		return nil, fmt.Errorf("编码水印图片失败: %w", err)
	}

	return bytes.NewReader(outBuf.Bytes()), nil
}
