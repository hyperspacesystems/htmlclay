package htmlfileapps

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func writePNG(t *testing.T, path string, side int, c color.NRGBA) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, side, side))
	for y := 0; y < side; y++ {
		for x := 0; x < side; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func closeTo(c color.NRGBA, want color.NRGBA) bool {
	diff := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	return diff(c.R, want.R) <= 2 && diff(c.G, want.G) <= 2 && diff(c.B, want.B) <= 2
}

// An HTML file's <link rel="icon"> beside it becomes the app's icon on the same
// tile a monogram uses. Bug that fails it: DocumentIcon returning nil, so the
// app falls back to its monogram.
func TestDocumentIconReadsAFileBesideTheHTMLFile(t *testing.T) {
	dir := t.TempDir()
	doc := filepath.Join(dir, "app.htmlclay")
	if err := os.WriteFile(doc, []byte(`<link rel="icon" href="icon.png">`), 0o644); err != nil {
		t.Fatal(err)
	}
	want := color.NRGBA{0x20, 0x80, 0xC0, 0xFF}
	writePNG(t, filepath.Join(dir, "icon.png"), 256, want)
	icon := DocumentIcon(doc, mustRead(t, doc))
	if icon == nil {
		t.Fatal("no icon")
	}
	if icon.Bounds().Dx() != 1024 {
		t.Fatalf("icon is %v", icon.Bounds())
	}
	if got := icon.NRGBAAt(512, 512); !closeTo(got, want) {
		t.Fatalf("center = %+v, want %+v", got, want)
	}
	if _, _, _, a := icon.At(0, 0).RGBA(); a != 0 {
		t.Fatalf("corner alpha = %d, want 0", a)
	}
}

// An HTML file can never read a file above its own folder into its icon. Bug
// that fails it: a path check that lets ".." through.
func TestDocumentIconNeverLeavesTheFolder(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "sub")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(dir, "app.htmlclay")
	c := color.NRGBA{0x10, 0x20, 0x30, 0xFF}
	writePNG(t, filepath.Join(parent, "icon.png"), 256, c)
	for _, href := range []string{"../icon.png", "/etc/icon.png", "https://example.com/icon.png"} {
		body := []byte(`<link rel="icon" href="` + href + `">`)
		if err := os.WriteFile(doc, body, 0o644); err != nil {
			t.Fatal(err)
		}
		if icon := DocumentIcon(doc, body); icon != nil {
			t.Fatalf("%s gave an icon", href)
		}
	}
}

// An apple-touch-icon wins over a plain icon. Bug that fails it: reading the two
// rel kinds in file order.
func TestDocumentIconPrefersTheTouchIcon(t *testing.T) {
	dir := t.TempDir()
	doc := filepath.Join(dir, "app.htmlclay")
	body := []byte(`<link rel="icon" href="icon.png"><link rel="apple-touch-icon" href="touch.png">`)
	if err := os.WriteFile(doc, body, 0o644); err != nil {
		t.Fatal(err)
	}
	writePNG(t, filepath.Join(dir, "icon.png"), 256, color.NRGBA{0xFF, 0, 0, 0xFF})
	writePNG(t, filepath.Join(dir, "touch.png"), 256, color.NRGBA{0, 0, 0xFF, 0xFF})
	icon := DocumentIcon(doc, body)
	if icon == nil || !closeTo(icon.NRGBAAt(512, 512), color.NRGBA{0, 0, 0xFF, 0xFF}) {
		t.Fatalf("icon = %v", icon)
	}
}

// A small icon is skipped, and a data: icon is used. Bug that fails it: accepting
// an icon too small for the macOS grid.
func TestDocumentIconSkipsSmallAndDataIcons(t *testing.T) {
	dir := t.TempDir()
	doc := filepath.Join(dir, "app.htmlclay")
	writePNG(t, filepath.Join(dir, "small.png"), 32, color.NRGBA{1, 2, 3, 0xFF})
	small := []byte(`<link rel="icon" href="small.png">`)
	if err := os.WriteFile(doc, small, 0o644); err != nil {
		t.Fatal(err)
	}
	if icon := DocumentIcon(doc, small); icon != nil {
		t.Fatal("a 32 pixel icon was used")
	}
	data, err := os.ReadFile(filepath.Join(dir, "small.png"))
	if err != nil {
		t.Fatal(err)
	}
	writePNG(t, filepath.Join(dir, "big.png"), 200, color.NRGBA{4, 5, 6, 0xFF})
	big, err := os.ReadFile(filepath.Join(dir, "big.png"))
	if err != nil {
		t.Fatal(err)
	}
	_ = data
	body := []byte(`<link rel="icon" href="data:image/png;base64,` + base64.StdEncoding.EncodeToString(big) + `">`)
	if err := os.WriteFile(doc, body, 0o644); err != nil {
		t.Fatal(err)
	}
	if icon := DocumentIcon(doc, body); icon == nil {
		t.Fatal("a data: icon was skipped")
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeGrayPNG(t *testing.T, path string, w, h int) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
}

// An icon file that is a link to a picture outside the HTML file's folder is
// never read. Bug that fails it: checking the path text but opening through
// the link.
func TestDocumentIconNeverFollowsALinkOutOfItsFolder(t *testing.T) {
	outside := t.TempDir()
	writeGrayPNG(t, filepath.Join(outside, "private.png"), 256, 256)
	dir := t.TempDir()
	if err := os.Symlink(filepath.Join(outside, "private.png"), filepath.Join(dir, "icon.png")); err != nil {
		t.Fatal(err)
	}
	if icon := DocumentIcon(filepath.Join(dir, "a.htmlclay"), []byte(`<link rel="icon" href="icon.png">`)); icon != nil {
		t.Fatal("read an icon through a link out of the folder")
	}
}

// An icon wider or taller than 4096 pixels is skipped before it is decoded, so
// a small file cannot make Hyperclay Desktop allocate gigabytes. Bug that fails it:
// decoding before checking the size in the header.
func TestDocumentIconSkipsAnOversizedImage(t *testing.T) {
	dir := t.TempDir()
	writeGrayPNG(t, filepath.Join(dir, "wide.png"), 4097, 128)
	if icon := DocumentIcon(filepath.Join(dir, "a.htmlclay"), []byte(`<link rel="icon" href="wide.png">`)); icon != nil {
		t.Fatal("used a 4097 pixel wide icon")
	}
}
