package builtin

const (
	FileSearch  = "file-search"
	FileConvert = "file-convert"
	FolderWatch = "folder-watch"
)

var IDs = []string{FileSearch, FileConvert, FolderWatch}

func Is(name string) bool {
	return name == FileSearch || name == FileConvert || name == FolderWatch
}

func Title(name string) string {
	switch name {
	case FileSearch:
		return "File search"
	case FileConvert:
		return "Image converter"
	case FolderWatch:
		return "Folder watcher"
	default:
		return name
	}
}
