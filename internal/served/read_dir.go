package served

import (
	"cmp"
	"io/fs"
	"slices"

	"github.com/panphora/htmlclay/internal/platform"
)

// readDir is os.ReadDir for a folder that another program may rename or delete meanwhile.
func readDir(path string) ([]fs.DirEntry, error) {
	folder, err := platform.OpenShared(path)
	if err != nil {
		return nil, err
	}
	defer folder.Close()
	entries, err := folder.ReadDir(-1)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return cmp.Compare(a.Name(), b.Name()) })
	return entries, err
}
