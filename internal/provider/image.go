package provider

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"net/http"
	"strings"
)

const (
	// DefaultAvatarMaxDim is the maximum width/height used when converting animated GIF avatars to JPEG.
	DefaultAvatarMaxDim = 640
	// DefaultAvatarJPEGQuality is the initial JPEG quality used when compressing converted GIF avatars.
	DefaultAvatarJPEGQuality = 80
	maxCompressedGIFBytes    = 1 << 20 // 1 MiB
)

var (
	pngMagic  = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	jpegMagic = []byte{0xff, 0xd8, 0xff}
)

// IsGIF reports whether mimeType or image magic bytes indicate a GIF image.
func IsGIF(data []byte, mimeType string) bool {
	mime := normalizeMIME(mimeType)
	if mime == "image/gif" {
		return true
	}
	return bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a"))
}

// ConvertAnimatedGIFToJPEG decodes the first frame of a GIF image, flattens alpha onto
// a white background, downscales preserving aspect ratio if max(width, height) > maxDim,
// and encodes as a compressed JPEG.
func ConvertAnimatedGIFToJPEG(data []byte, maxDim int, quality int) ([]byte, int, int, error) {
	if len(data) == 0 {
		return nil, 0, 0, fmt.Errorf("gif image data is empty")
	}
	if maxDim <= 0 {
		maxDim = DefaultAvatarMaxDim
	}
	if quality <= 0 || quality > 100 {
		quality = DefaultAvatarJPEGQuality
	}

	img, err := gif.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("decode gif image: %w", err)
	}

	bounds := img.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil, 0, 0, fmt.Errorf("gif image has invalid dimensions %dx%d", srcW, srcH)
	}

	// Flatten alpha onto solid white background so transparent pixels do not turn black in JPEG.
	flat := image.NewRGBA(image.Rect(0, 0, srcW, srcH))
	draw.Draw(flat, flat.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	draw.Draw(flat, flat.Bounds(), img, bounds.Min, draw.Over)

	dst := flat
	dstW, dstH := fitWithinMaxDim(srcW, srcH, maxDim)
	if dstW != srcW || dstH != srcH {
		dst = scaleBilinearRGBA(flat, dstW, dstH)
	}

	qualities := []int{quality}
	for _, fallbackQ := range []int{65, 50} {
		if fallbackQ < quality {
			qualities = append(qualities, fallbackQ)
		}
	}

	var encoded []byte
	for _, q := range qualities {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: q}); err != nil {
			return nil, 0, 0, fmt.Errorf("encode gif frame as jpeg (q=%d): %w", q, err)
		}
		encoded = buf.Bytes()
		if len(encoded) <= maxCompressedGIFBytes {
			break
		}
	}
	return encoded, dstW, dstH, nil
}

// NormalizeImagePart converts animated GIF images to compressed JPEG and normalizes MIME type.
func NormalizeImagePart(data []byte, mimeType string) ([]byte, string, error) {
	if IsGIF(data, mimeType) {
		jpgBytes, _, _, err := ConvertAnimatedGIFToJPEG(data, DefaultAvatarMaxDim, DefaultAvatarJPEGQuality)
		if err != nil {
			return nil, "", err
		}
		return jpgBytes, "image/jpeg", nil
	}

	mime := normalizeMIME(mimeType)
	if mime == "" || mime == "application/octet-stream" {
		if len(data) > 0 {
			detected := normalizeMIME(http.DetectContentType(data))
			if strings.HasPrefix(detected, "image/") {
				mime = detected
			}
		}
	}
	if mime == "" {
		mime = "image/jpeg"
	}
	return data, mime, nil
}

// jevImageFormat normalizes an image (converting GIF to compressed JPEG) and returns
// the lowercase format token accepted by TypeSafe Jev / OpenRouter assets ("png" or "jpg").
func jevImageFormat(data []byte, mimeType string) (string, []byte, error) {
	normData, normMIME, err := NormalizeImagePart(data, mimeType)
	if err != nil {
		return "", nil, err
	}
	switch normMIME {
	case "image/png":
		return "png", normData, nil
	case "image/jpeg", "image/jpg":
		return "jpg", normData, nil
	default:
		if bytes.HasPrefix(normData, pngMagic) {
			return "png", normData, nil
		}
		if bytes.HasPrefix(normData, jpegMagic) {
			return "jpg", normData, nil
		}
		return "", nil, fmt.Errorf("jev provider only supports png, jpg, jpeg, or gif (converted to jpg) images, got %q", normMIME)
	}
}

func normalizeMIME(mimeType string) string {
	mime := strings.ToLower(strings.TrimSpace(mimeType))
	if idx := strings.Index(mime, ";"); idx >= 0 {
		mime = strings.TrimSpace(mime[:idx])
	}
	return mime
}

func fitWithinMaxDim(w, h, maxDim int) (int, int) {
	if w <= maxDim && h <= maxDim {
		return w, h
	}
	if w >= h {
		newH := (h * maxDim) / w
		if newH < 1 {
			newH = 1
		}
		return maxDim, newH
	}
	newW := (w * maxDim) / h
	if newW < 1 {
		newW = 1
	}
	return newW, maxDim
}

func scaleBilinearRGBA(src *image.RGBA, dstW, dstH int) *image.RGBA {
	srcBounds := src.Bounds()
	srcW := srcBounds.Dx()
	srcH := srcBounds.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))

	if dstW <= 0 || dstH <= 0 || srcW <= 0 || srcH <= 0 {
		return dst
	}

	for y := 0; y < dstH; y++ {
		gy := (float64(y) + 0.5) * float64(srcH) / float64(dstH) - 0.5
		if gy < 0 {
			gy = 0
		}
		y0 := int(gy)
		if y0 >= srcH {
			y0 = srcH - 1
		}
		y1 := y0 + 1
		if y1 >= srcH {
			y1 = srcH - 1
		}
		wy := gy - float64(y0)
		if wy < 0 {
			wy = 0
		}

		for x := 0; x < dstW; x++ {
			gx := (float64(x) + 0.5) * float64(srcW) / float64(dstW) - 0.5
			if gx < 0 {
				gx = 0
			}
			x0 := int(gx)
			if x0 >= srcW {
				x0 = srcW - 1
			}
			x1 := x0 + 1
			if x1 >= srcW {
				x1 = srcW - 1
			}
			wx := gx - float64(x0)
			if wx < 0 {
				wx = 0
			}

			i00 := y0*src.Stride + x0*4
			i10 := y0*src.Stride + x1*4
			i01 := y1*src.Stride + x0*4
			i11 := y1*src.Stride + x1*4

			di := y*dst.Stride + x*4
			for c := 0; c < 4; c++ {
				top := float64(src.Pix[i00+c])*(1-wx) + float64(src.Pix[i10+c])*wx
				bot := float64(src.Pix[i01+c])*(1-wx) + float64(src.Pix[i11+c])*wx
				val := top*(1-wy) + bot*wy + 0.5
				if val < 0 {
					val = 0
				} else if val > 255 {
					val = 255
				}
				dst.Pix[di+c] = uint8(val)
			}
		}
	}
	return dst
}
