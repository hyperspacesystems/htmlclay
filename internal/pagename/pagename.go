// Package pagename is the one place in the host that knows which endings the file
// of a page can have. An ending needs a letter before its dot: ".hyperclay" alone
// is the hidden folder where a served folder keeps its versions.
package pagename

import "strings"

// New is the ending of a file Hyperclay Desktop makes.
const New = ".hyperclay"

// Endings are the endings of a page, in the order a name without one is looked up.
var Endings = []string{".html", ".htmlclay", ".hyperclay"}

// AppEndings are the endings that are Hyperclay Desktop's own. Its document type
// has them, and a file with one carries an id that its history follows.
var AppEndings = []string{".hyperclay", ".htmlclay"}

// Pattern matches the ending of a page after its dot, for use in a longer pattern
// that already asks for a letter before the dot.
const Pattern = `(?:html|htmlclay|hyperclay)`

// Route matches a path that names a page. The first group is the page, and the
// second is the client-side route behind it.
const Route = `(?i)^(.*?[^/]\.` + Pattern + `)(/.*)?$`

// Of answers the ending of name as it is written there, or "" when name is no page.
func Of(name string) string { return endingIn(name, Endings) }

// Is reports whether name is a page.
func Is(name string) bool { return Of(name) != "" }

// IsApp reports whether name has one of Hyperclay Desktop's own endings.
func IsApp(name string) bool { return endingIn(name, AppEndings) != "" }

// IsHTML reports whether name is a page or a .htm file, which the app opens too.
func IsHTML(name string) bool { return Is(name) || endingIn(name, []string{".htm"}) != "" }

// Stem is name without the ending of a page.
func Stem(name string) string { return strings.TrimSuffix(name, Of(name)) }

// OtherNames are the same name with the app's other endings: where a page went when
// a person changed its ending by hand.
func OtherNames(name string) []string {
	if !IsApp(name) {
		return nil
	}
	var names []string
	for _, ending := range AppEndings {
		if !strings.EqualFold(Of(name), ending) {
			names = append(names, Stem(name)+ending)
		}
	}
	return names
}

// SameNames are every name a page called name can have in its folder. A new page
// takes none of them, so no program makes two pages that differ by ending only.
func SameNames(name string) []string {
	if !Is(name) {
		return []string{name}
	}
	names := []string{name}
	for _, ending := range Endings {
		if !strings.EqualFold(Of(name), ending) {
			names = append(names, Stem(name)+ending)
		}
	}
	return names
}

// With is a set of extensions: the endings of a page, and more.
func With(more ...string) map[string]bool {
	set := map[string]bool{}
	for _, ending := range append(more, Endings...) {
		set[ending] = true
	}
	return set
}

// Choosable are the extensions a chooser of HTML files shows, without the dot.
func Choosable() []string {
	var list []string
	for _, ending := range append(append([]string{}, AppEndings...), ".html", ".htm") {
		list = append(list, ending[1:])
	}
	return list
}

// Globs are the same extensions as file patterns.
func Globs() []string {
	var globs []string
	for _, extension := range Choosable() {
		globs = append(globs, "*."+extension)
	}
	return globs
}

func endingIn(name string, endings []string) string {
	for _, ending := range endings {
		at := len(name) - len(ending)
		if at > 0 && strings.EqualFold(name[at:], ending) && name[at-1] != '/' && name[at-1] != '\\' {
			return name[at:]
		}
	}
	return ""
}
