package ownfile

import "strings"

// followPath points each entry of a Windows PATH that names oldDir at newDir.
// expand resolves %LOCALAPPDATA% and the like. Every other entry stays as it is.
func followPath(value, oldDir, newDir string, expand func(string) string) (string, bool) {
	entries := strings.Split(value, ";")
	changed := false
	for i, entry := range entries {
		plain := strings.TrimRight(expand(strings.Trim(entry, `" `)), `\/`)
		if plain != "" && strings.EqualFold(plain, strings.TrimRight(oldDir, `\/`)) {
			entries[i], changed = newDir, true
		}
	}
	return strings.Join(entries, ";"), changed
}
