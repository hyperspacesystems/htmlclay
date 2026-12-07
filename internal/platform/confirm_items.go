package platform

import "strings"

// ItemIcon names the icon an item line shows where the dialog can draw one.
type ItemIcon string

const (
	IconFolder ItemIcon = "folder"
	IconGlobe  ItemIcon = "globe"
)

// itemMark and itemSplit frame an item line inside a dialog message, so the
// message stays one string on every platform: Windows draws the line as an
// icon row, and macOS and Linux, whose dialogs show only text, as a bullet.
const (
	itemMark  = "\x1e"
	itemSplit = "\x1f"
)

// Item is one line of a list in a dialog message, with the icon Windows draws
// beside it.
func Item(icon ItemIcon, text string) string {
	return itemMark + string(icon) + itemSplit + text
}

// itemGlyphs are the Segoe MDL2 Assets characters the Windows dialog draws for
// each icon. The font ships with Windows 10 and 11; the dialog draws a bullet
// where it is missing.
var itemGlyphs = map[ItemIcon]string{
	IconFolder: "",
	IconGlobe:  "",
}

// plainItems writes every item line as a bullet, for dialogs that show only text.
func plainItems(message string) string {
	return mapItems(message, func(_ ItemIcon, text string) string { return "• " + text })
}

// glyphItems writes every item line as its mark, the icon's glyph, the
// separator and the text, the shape the Windows form script reads.
func glyphItems(message string) string {
	return mapItems(message, func(icon ItemIcon, text string) string {
		return itemMark + itemGlyphs[icon] + itemSplit + text
	})
}

func mapItems(message string, write func(ItemIcon, string) string) string {
	lines := strings.Split(message, "\n")
	for i, line := range lines {
		rest, ok := strings.CutPrefix(line, itemMark)
		if !ok {
			continue
		}
		icon, text, _ := strings.Cut(rest, itemSplit)
		lines[i] = write(ItemIcon(icon), text)
	}
	return strings.Join(lines, "\n")
}
