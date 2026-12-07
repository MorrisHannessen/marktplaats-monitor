package scam

import (
	"bytes"
	"image"
	"image/jpeg"
	_ "image/png"
	"math/bits"
	"time"
)

// Photo fingerprints catch scammers who reuse the same pictures under new
// accounts. A 64-bit difference hash survives Marktplaats re-encoding and
// resizing, so a few differing bits still count as the same photo. Hashes are
// shared by all watches and kept for half a year.
const (
	PhotosPerListing = 4
	photoMatchBits   = 6
	PhotoRetention   = 180 * 24 * time.Hour // 147x196, enough for a fingerprint
	PhotoAISize      = "83"                 // 358x477, enough for the AI check to read details
	PhotoAIImages    = 3
)

// differenceHash compares neighbouring brightness in a 9x8 grey thumbnail.
func differenceHash(img image.Image) uint64 {
	bounds := img.Bounds()
	var grey [8][9]float64
	for y := range 8 {
		for x := range 9 {
			x0, x1 := bounds.Min.X+x*bounds.Dx()/9, bounds.Min.X+(x+1)*bounds.Dx()/9
			y0, y1 := bounds.Min.Y+y*bounds.Dy()/8, bounds.Min.Y+(y+1)*bounds.Dy()/8
			var sum float64
			var n int
			for py := y0; py < max(y1, y0+1); py++ {
				for px := x0; px < max(x1, x0+1); px++ {
					r, g, b, _ := img.At(px, py).RGBA()
					sum += 0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b)
					n++
				}
			}
			grey[y][x] = sum / float64(n)
		}
	}
	var hash uint64
	for y := range 8 {
		for x := range 8 {
			hash <<= 1
			if grey[y][x] < grey[y][x+1] {
				hash |= 1
			}
		}
	}
	return hash
}

// HashPhoto returns false for near-uniform images, whose hashes would match
// every other blank or single-colour picture.
func HashPhoto(b []byte) (uint64, bool) {
	img, ok := decodePhoto(b)
	if !ok {
		return 0, false
	}
	hash := differenceHash(img)
	ones := bits.OnesCount64(hash)
	return hash, ones >= 8 && ones <= 56
}

// maxPhotoSide is the most pixels a side of a photo may have. Marktplaats
// serves the sizes asked for (PhotoHashSize, PhotoAISize), far below it; a
// file that claims more is refused before it is decoded, so a small PNG
// can't claim a huge picture and use up the scraper's memory (#114).
const (
	maxPhotoSide   = 4000
	maxPhotoPixels = 4_000_000
)

// photoHeader reads a photo's format from its header: JPEG or PNG, each side
// between 1 and maxPhotoSide pixels, at most maxPhotoPixels in all.
func photoHeader(b []byte) (string, bool) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || format != "jpeg" && format != "png" {
		return "", false
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxPhotoSide || cfg.Height > maxPhotoSide || cfg.Width*cfg.Height > maxPhotoPixels {
		return "", false
	}
	return format, true
}

// decodePhoto decodes a photo whose header passed photoHeader.
func decodePhoto(b []byte) (image.Image, bool) {
	if _, ok := photoHeader(b); !ok {
		return nil, false
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	return img, err == nil
}

func SamePhoto(a, b uint64) bool { return bits.OnesCount64(a^b) <= photoMatchBits }

// JpegOnly re-encodes photos the API would not accept as image/jpeg.
func JpegOnly(b []byte) ([]byte, bool) {
	format, ok := photoHeader(b)
	if !ok {
		return nil, false
	}
	if format == "jpeg" {
		return b, true
	}
	img, ok := decodePhoto(b)
	if !ok {
		return nil, false
	}
	var out bytes.Buffer
	if jpeg.Encode(&out, img, &jpeg.Options{Quality: 85}) != nil {
		return nil, false
	}
	return out.Bytes(), true
}
