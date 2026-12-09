package media

import "encoding/binary"

// Account for every frame before DecodeAll allocates any raster.
func validateGIFFrames(data []byte, canvasWidth, canvasHeight int) error {
	const (
		maxFrames      = 200
		maxFramePixels = 64_000_000
	)
	if len(data) < 13 {
		return ErrInvalidImage
	}
	position := 13 + gifColorTableBytes(data[10])
	frames, pixels := 0, 0
	for position < len(data) {
		marker := data[position]
		position++
		switch marker {
		case 0x3b: // trailer
			if frames == 0 {
				return ErrInvalidImage
			}
			return nil
		case 0x21: // extension
			position++ // extension type
		case 0x2c: // image descriptor
			if len(data)-position < 9 {
				return ErrInvalidImage
			}
			descriptor := data[position : position+9]
			x := int(binary.LittleEndian.Uint16(descriptor))
			y := int(binary.LittleEndian.Uint16(descriptor[2:]))
			width := int(binary.LittleEndian.Uint16(descriptor[4:]))
			height := int(binary.LittleEndian.Uint16(descriptor[6:]))
			if width <= 0 || height <= 0 || x+width > canvasWidth || y+height > canvasHeight {
				return ErrImageDimensions
			}
			frames++
			pixels += width * height
			if frames > maxFrames || pixels > maxFramePixels {
				return ErrImageDimensions
			}
			position += 9 + gifColorTableBytes(descriptor[8]) + 1 // LZW code size
		default:
			return ErrInvalidImage
		}
		var err error
		position, err = skipGIFSubBlocks(data, position)
		if err != nil {
			return err
		}
	}
	return ErrInvalidImage
}

func gifColorTableBytes(packed byte) int {
	if packed&0x80 == 0 {
		return 0
	}
	return 3 << ((packed & 7) + 1)
}

func skipGIFSubBlocks(data []byte, position int) (int, error) {
	for position < len(data) {
		size := int(data[position])
		position++
		if size == 0 {
			return position, nil
		}
		position += size
	}
	return 0, ErrInvalidImage
}
