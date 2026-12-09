package watermark

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"testing"
)

func TestBundledFontRendersChineseEnglishAndDigits(t *testing.T) {
	const label = "对象港 水印测试 繁體中文 龍臺灣 OSS Gateway 0123456789"
	font, err := bundledFont()
	if err != nil {
		t.Fatal(err)
	}
	for _, char := range label {
		if font.Index(char) == 0 {
			t.Errorf("font lacks %q (%U)", char, char)
		}
	}
	var before bytes.Buffer
	if err := png.Encode(&before, image.NewRGBA(image.Rect(0, 0, 640, 96))); err != nil {
		t.Fatal(err)
	}
	result, err := Render(bytes.NewReader(before.Bytes()), Config{
		Text: label, Position: "center", FontSize: 18, FontColor: "#ffffff", Opacity: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := io.ReadAll(result)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(rendered, before.Bytes()) {
		t.Fatal("watermark did not change the image")
	}
}
