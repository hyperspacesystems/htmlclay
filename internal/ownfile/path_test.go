package ownfile

import (
	"strings"
	"testing"
)

func TestFollowPath(t *testing.T) {
	const oldDir, newDir = `C:\Users\Ann\AppData\Local\Programs\HTMLClay`, `C:\Users\Ann\AppData\Local\Programs\Hyperclay Desktop`
	expand := func(s string) string {
		return strings.ReplaceAll(s, "%LOCALAPPDATA%", `C:\Users\Ann\AppData\Local`)
	}
	for _, tc := range []struct {
		in, want string
		changed  bool
	}{
		{`C:\bin;` + oldDir + `;D:\go`, `C:\bin;` + newDir + `;D:\go`, true},
		{`%LOCALAPPDATA%\programs\htmlclay\;%USERPROFILE%\go\bin`, newDir + `;%USERPROFILE%\go\bin`, true},
		{`C:\bin;` + oldDir + `\tools;`, `C:\bin;` + oldDir + `\tools;`, false},
		{"", "", false},
	} {
		if got, changed := followPath(tc.in, oldDir, newDir, expand); got != tc.want || changed != tc.changed {
			t.Errorf("followPath(%q) = %q, %v; want %q, %v", tc.in, got, changed, tc.want, tc.changed)
		}
	}
}
