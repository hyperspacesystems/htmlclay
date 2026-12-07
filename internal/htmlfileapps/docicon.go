package htmlfileapps

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/image/draw"
	"golang.org/x/net/html"
)

const (
	iconFileLimit = 2 << 20
	iconMinSide   = 128
	iconMaxSide   = 4096
)

// DocumentIcon is the icon an HTML file names for itself, drawn on the macOS
// icon grid, or nil. It reads <link rel="apple-touch-icon"> first, then
// <link rel="icon">, as a data: address or a file beside the HTML file (never
// above its folder, never the network), PNG or JPEG, at least 128 pixels on its
// short side and at most 4096 on its long side.
func DocumentIcon(docPath string, doc []byte) *image.NRGBA {
	for _, href := range iconHrefs(doc) {
		data := iconBytes(docPath, href)
		if data == nil {
			continue
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || min(cfg.Width, cfg.Height) < iconMinSide || max(cfg.Width, cfg.Height) > iconMaxSide {
			continue
		}
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			continue
		}
		return iconTile(img)
	}
	return nil
}

// iconScan is how much of a file iconHrefs reads: icon links sit in the head.
const iconScan = 512 << 10

func iconHrefs(doc []byte) []string {
	if len(doc) > iconScan {
		doc = doc[:iconScan]
	}
	var touch, plain []string
	z := html.NewTokenizer(bytes.NewReader(doc))
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			return append(touch, plain...)
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			continue
		}
		name, hasAttr := z.TagName()
		if string(name) != "link" || !hasAttr {
			continue
		}
		var rel, href string
	attrs:
		for {
			key, val, more := z.TagAttr()
			switch string(key) {
			case "rel":
				rel = strings.ToLower(string(val))
			case "href":
				href = strings.TrimSpace(string(val))
			}
			if !more {
				break attrs
			}
		}
		if href == "" {
			continue
		}
		for _, word := range strings.Fields(rel) {
			switch word {
			case "apple-touch-icon", "apple-touch-icon-precomposed":
				touch = append(touch, href)
			case "icon":
				plain = append(plain, href)
			}
		}
	}
}

func iconBytes(docPath, href string) []byte {
	if strings.HasPrefix(href, "data:") {
		meta, payload, ok := strings.Cut(strings.TrimPrefix(href, "data:"), ",")
		if !ok || !strings.HasSuffix(meta, ";base64") || len(payload) > iconFileLimit*4/3 {
			return nil
		}
		switch strings.TrimSuffix(meta, ";base64") {
		case "image/png", "image/jpeg":
		default:
			return nil
		}
		data, err := base64.StdEncoding.DecodeString(payload)
		if err != nil {
			return nil
		}
		return data
	}
	u, err := url.Parse(href)
	if err != nil || u.Scheme != "" || u.Host != "" || u.Path == "" || strings.HasPrefix(u.Path, "/") {
		return nil
	}
	root, err := os.OpenRoot(filepath.Dir(docPath))
	if err != nil {
		return nil
	}
	defer root.Close()
	f, err := root.Open(filepath.FromSlash(u.Path))
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > iconFileLimit {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, iconFileLimit+1))
	if err != nil || len(data) > iconFileLimit {
		return nil
	}
	return data
}

// iconTile draws src, cropped to a centred square, on the same rounded tile a
// monogram uses, over an off-white base so a transparent icon stays visible.
func iconTile(src image.Image) *image.NRGBA {
	const size = 1024
	const inset = 100.0
	const radius = 185.0
	lo, hi := inset, float64(size)-inset
	inner := image.Rect(int(lo), int(lo), int(hi), int(hi))
	canvas := image.NewNRGBA(image.Rect(0, 0, size, size))
	draw.Draw(canvas, inner, &image.Uniform{C: letterColor}, image.Point{}, draw.Src)
	b := src.Bounds()
	side := min(b.Dx(), b.Dy())
	crop := image.Rect(b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2, b.Min.X+(b.Dx()-side)/2+side, b.Min.Y+(b.Dy()-side)/2+side)
	draw.CatmullRom.Scale(canvas, inner, src, crop, draw.Over, nil)
	out := image.NewNRGBA(canvas.Bounds())
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			cov := roundedCoverage(float64(x)+0.5, float64(y)+0.5, lo, hi, radius)
			if cov <= 0 {
				continue
			}
			c := canvas.NRGBAAt(x, y)
			out.SetNRGBA(x, y, color.NRGBA{c.R, c.G, c.B, uint8(math.Round(float64(c.A) * cov))})
		}
	}
	return out
}
