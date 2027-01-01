package packaging

import _ "embed"

// Uninstall is the uninstall.sh of this version.
//
//go:embed linux/uninstall.sh
var Uninstall []byte
