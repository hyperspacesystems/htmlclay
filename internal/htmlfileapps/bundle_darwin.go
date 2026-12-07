//go:build darwin

package htmlfileapps

import (
	"debug/macho"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// codesignTool signs a bundle in place with the entitlements file; tests replace it.
var codesignTool = func(bundle, entitlements string) error {
	out, err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", "--options", "runtime", "--timestamp=none", "--entitlements", entitlements, bundle).CombinedOutput()
	if err != nil {
		return fmt.Errorf("codesign: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// loaderEntitlements is the one entitlement a bundle is signed with: its loader
// may load the window library, which our team signed and this Mac did not.
// The loader checks the library's signature itself before it loads it.
const loaderEntitlements = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>com.apple.security.cs.disable-library-validation</key>
	<true/>
</dict>
</plist>
`

// lsregister is Launch Services' own registration tool.
const lsregister = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"

// Register tells Launch Services and Spotlight about a launcher at once, so the
// app shows in Spotlight and Finder knows it before its first launch, instead of
// whenever the next crawl finds it. BuildLauncher leaves it to the caller, so a
// launcher built in a scratch folder never enters the Launch Services database.
func Register(bundle string) error {
	if out, err := exec.Command(lsregister, "-f", bundle).CombinedOutput(); err != nil {
		return fmt.Errorf("lsregister: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("/usr/bin/mdimport", bundle).CombinedOutput(); err != nil {
		return fmt.Errorf("mdimport: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Unregister removes a launcher from the Launch Services database.
func Unregister(bundle string) error {
	if out, err := exec.Command(lsregister, "-u", bundle).CombinedOutput(); err != nil {
		return fmt.Errorf("lsregister -u: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// BuildLauncher writes <folder>/<info.Name>.app from the loader template binary
// and app.json, signs it ad hoc on this Mac with the loader's one entitlement
// and returns its code hash. It builds in a private
// staging folder beside the destination, refuses anything but plain files and
// folders inside the bundle, and checks the bundle was not swapped while codesign
// ran (same device and inode before and after). A name already taken gets " 2",
// " 3" and so on. Nothing it writes carries com.apple.quarantine, so Gatekeeper
// never asks about it.
func BuildLauncher(folder, template string, info LauncherInfo, icns []byte) (Seal, error) {
	if !ValidID(info.ID) {
		return Seal{}, fmt.Errorf("htmlfileapps: bad id %q", info.ID)
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return Seal{}, err
	}
	staging, err := os.MkdirTemp(folder, ".staging-"+info.ID+"-")
	if err != nil {
		return Seal{}, err
	}
	defer os.RemoveAll(staging)
	bundle := filepath.Join(staging, info.ID+".app")
	if err := writeBundle(bundle, template, info, icns); err != nil {
		return Seal{}, err
	}
	before, err := plainTree(bundle)
	if err != nil {
		return Seal{}, err
	}
	entitlements := filepath.Join(staging, "entitlements.plist")
	if err := os.WriteFile(entitlements, []byte(loaderEntitlements), 0o644); err != nil {
		return Seal{}, err
	}
	if err := codesignTool(bundle, entitlements); err != nil {
		return Seal{}, err
	}
	after, err := plainTree(bundle)
	if err != nil {
		return Seal{}, err
	}
	if before != after {
		return Seal{}, errors.New("htmlfileapps: the launcher changed while it was being signed")
	}
	hash, err := CDHash(bundle)
	if err != nil {
		return Seal{}, err
	}
	dest, err := freeName(folder, info.Name)
	if err != nil {
		return Seal{}, err
	}
	if err := os.Rename(bundle, dest); err != nil {
		return Seal{}, err
	}
	return Seal{LauncherPath: dest, BundleID: BundleIDPrefix + info.ID, CDHash: hash, Loader: LoaderVersion}, nil
}

func writeBundle(bundle, template string, info LauncherInfo, icns []byte) error {
	contents := filepath.Join(bundle, "Contents")
	for _, dir := range []string{"MacOS", "Resources"} {
		if err := os.MkdirAll(filepath.Join(contents, dir), 0o755); err != nil {
			return err
		}
	}
	if err := copyNativeSlice(template, filepath.Join(contents, "MacOS", ExecutableName), 0o755); err != nil {
		return fmt.Errorf("htmlfileapps: launcher template: %w", err)
	}
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), InfoPlist(info), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(contents, "PkgInfo"), []byte("APPL????"), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(contents, "Resources", "app.json"), AppJSON(info), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(contents, "Resources", "AppIcon.icns"), icns, 0o644)
}

func copyFile(src, dst string, mode os.FileMode) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a plain file", src)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// copyNativeSlice copies the launcher template, keeping only this Mac's
// architecture when the template is universal. The launcher then has one code
// hash, the one the store records, so it still passes the peer check under
// Rosetta or after Migration Assistant moves it to a Mac with another chip.
func copyNativeSlice(src, dst string, mode os.FileMode) error {
	fat, err := macho.OpenFat(src)
	if errors.Is(err, macho.ErrNotFat) {
		return copyFile(src, dst, mode)
	}
	if err != nil {
		return err
	}
	defer fat.Close()
	want := macho.CpuArm64
	if runtime.GOARCH == "amd64" {
		want = macho.CpuAmd64
	}
	for _, arch := range fat.Arches {
		if arch.Cpu != want {
			continue
		}
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, io.NewSectionReader(in, int64(arch.Offset), int64(arch.Size))); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	}
	return fmt.Errorf("htmlfileapps: the launcher template has no %s slice", runtime.GOARCH)
}

type treeID struct{ dev, ino uint64 }

// plainTree refuses a symlink or any special file inside the bundle and returns
// the bundle root's device and inode.
func plainTree(root string) (treeID, error) {
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() && !d.IsDir() {
			return fmt.Errorf("htmlfileapps: %s is not a plain file or folder", path)
		}
		return nil
	})
	if err != nil {
		return treeID{}, err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return treeID{}, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return treeID{}, errors.New("htmlfileapps: no inode")
	}
	return treeID{dev: uint64(st.Dev), ino: st.Ino}, nil
}

func freeName(folder, name string) (string, error) {
	for n := 1; n < 100; n++ {
		label := name
		if n > 1 {
			label = fmt.Sprintf("%s %d", name, n)
		}
		path := filepath.Join(folder, label+".app")
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return path, nil
		}
	}
	return "", fmt.Errorf("htmlfileapps: no free name for %s", name)
}
