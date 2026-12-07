//go:build !darwin && !linux && !windows

package htmlfileapps

import (
	"errors"
	"net"
)

// BuildLauncher builds launchers only on a Mac for now.
func BuildLauncher(folder, template string, info LauncherInfo, icns []byte) (Seal, error) {
	return Seal{}, errors.New("htmlfileapps: launchers are built only on a Mac for now")
}

// RepairLauncher has nothing to repair where no launcher can be built.
func RepairLauncher(string, LauncherInfo) (bool, error) { return false, nil }

// Register has nothing to register where no launcher can be built.
func Register(bundle string) error {
	return errors.New("htmlfileapps: launchers are registered only on a Mac for now")
}

// Unregister has nothing to unregister where no launcher can be built.
func Unregister(string) error { return nil }

// VerifyPeer refuses every peer where no launcher can be sealed.
func VerifyPeer(conn net.Conn, want string) error { return ErrPeerRefused }

// AppsFolder is where launchers go on this OS.
func AppsFolder(home string) string { return "" }
