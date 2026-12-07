package htmlfileapps

import (
	"bytes"
	"encoding/binary"
	"hash/fnv"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"
	"unicode"

	"golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// tileColors are the backgrounds a monogram icon picks from by its name. None is
// pure white or black.
var tileColors = []color.NRGBA{
	{0xC8, 0x6B, 0x3C, 0xFF},
	{0x3F, 0x6E, 0x8C, 0xFF},
	{0x4E, 0x7A, 0x4F, 0xFF},
	{0x8A, 0x4F, 0x7D, 0xFF},
	{0xB0, 0x8A, 0x2E, 0xFF},
	{0x2F, 0x5F, 0x5A, 0xFF},
}

var letterColor = color.NRGBA{0xF6, 0xF7, 0xF9, 0xFF}

// Monogram draws the 1024 px icon: a rounded tile on the macOS icon grid with the
// name's first letter or digit. The same name always draws the same icon.
func Monogram(name string) (*image.NRGBA, error) {
	const size = 1024
	const inset = 100.0
	const radius = 185.0
	h := fnv.New32a()
	h.Write([]byte(name))
	bg := tileColors[int(h.Sum32()%uint32(len(tileColors)))]
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	lo, hi := inset, float64(size)-inset
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			cov := roundedCoverage(float64(x)+0.5, float64(y)+0.5, lo, hi, radius)
			if cov <= 0 {
				continue
			}
			c := bg
			c.A = uint8(math.Round(cov * 255))
			img.SetNRGBA(x, y, c)
		}
	}
	letter := firstLetter(name)
	if letter == "" {
		return img, nil
	}
	parsed, err := opentype.Parse(gobold.TTF)
	if err != nil {
		return nil, err
	}
	face, err := opentype.NewFace(parsed, &opentype.FaceOptions{Size: 470, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		return nil, err
	}
	defer face.Close()
	bounds, advance := font.BoundString(face, letter)
	width := (bounds.Max.X - bounds.Min.X).Ceil()
	height := (bounds.Max.Y - bounds.Min.Y).Ceil()
	x := (size-width)/2 - bounds.Min.X.Floor()
	y := (size-height)/2 - bounds.Min.Y.Floor()
	_ = advance
	d := &font.Drawer{Dst: img, Src: image.NewUniform(letterColor), Face: face, Dot: fixed.P(x, y)}
	d.DrawString(letter)
	return img, nil
}

func firstLetter(name string) string {
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return strings.ToUpper(string(r))
		}
	}
	return ""
}

func roundedCoverage(px, py, lo, hi, r float64) float64 {
	cx := math.Max(lo+r, math.Min(px, hi-r))
	cy := math.Max(lo+r, math.Min(py, hi-r))
	dist := math.Hypot(px-cx, py-cy) - r
	if px < lo || px > hi || py < lo || py > hi {
		dist = math.Max(dist, math.Max(lo-px, math.Max(px-hi, math.Max(lo-py, py-hi))))
	}
	return math.Max(0, math.Min(1, 0.5-dist))
}

// ICNS wraps the 1024 px icon and its 512 and 256 px scalings as PNG chunks
// (ic10, ic09, ic08), which macOS reads without iconutil.
func ICNS(icon image.Image) ([]byte, error) {
	chunks := []struct {
		kind string
		size int
	}{{"ic08", 256}, {"ic09", 512}, {"ic10", 1024}}
	var body bytes.Buffer
	for _, c := range chunks {
		scaled := image.NewNRGBA(image.Rect(0, 0, c.size, c.size))
		draw.CatmullRom.Scale(scaled, scaled.Bounds(), icon, icon.Bounds(), draw.Src, nil)
		var pngBytes bytes.Buffer
		if err := png.Encode(&pngBytes, scaled); err != nil {
			return nil, err
		}
		body.WriteString(c.kind)
		binary.Write(&body, binary.BigEndian, uint32(8+pngBytes.Len()))
		body.Write(pngBytes.Bytes())
	}
	var out bytes.Buffer
	out.WriteString("icns")
	binary.Write(&out, binary.BigEndian, uint32(8+body.Len()))
	out.Write(body.Bytes())
	return out.Bytes(), nil
}
