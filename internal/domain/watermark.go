package domain

import (
	"encoding/hex"
	"strings"
	"unicode"
)

const (
	DefaultWatermarkText     = "OSS Gateway"
	DefaultWatermarkPosition = "bottom-right"
	DefaultWatermarkSize     = 10
	DefaultWatermarkColor    = "#000000"
	DefaultWatermarkOpacity  = 0.5
	MaxWatermarkTextBytes    = 256
)

type ImageWatermark struct {
	Enabled  bool
	Text     string
	Position string
	Size     int
	Color    string
	Opacity  float64
}

func ValidWatermarkText(value string) bool {
	return len(value) <= MaxWatermarkTextBytes && strings.TrimSpace(value) != "" && strings.IndexFunc(value, unicode.IsControl) == -1
}

func ValidWatermarkPosition(value string) bool {
	switch value {
	case "top-left", "top-right", "bottom-left", "bottom-right", "center":
		return true
	default:
		return false
	}
}

func ValidWatermarkColor(value string) bool {
	hexColor := strings.TrimPrefix(value, "#")
	if len(hexColor) != 6 {
		return false
	}
	_, err := hex.DecodeString(hexColor)
	return err == nil
}
