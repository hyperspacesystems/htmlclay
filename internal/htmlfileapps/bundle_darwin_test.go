//go:build darwin

package htmlfileapps

import (
	"bytes"
	"debug/macho"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func testTemplate(t *testing.T) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), "template")
	if err := copyFile("/usr/bin/true", dst, 0o755); err != nil {
		t.Fatal(err)
	}
	return dst
}

func testIcon(t *testing.T, name string) []byte {
	t.Helper()
	img, err := Monogram(name)
	if err != nil {
		t.Fatal(err)
	}
	data, err := ICNS(img)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// A launcher is a signed, quarantine-free bundle whose recorded hash is the one
// codesign reports, named after the document, with the localhost ATS exception.
// Bugs that fail it: reading the hash before signing, a plist without the ATS
// block or the installing account, or a bundle that keeps its staging name.
func TestBuildLauncherSealsANamedBundle(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "Hyperclay Desktop Apps")
	info := LauncherInfo{ID: NewID(), Name: "Focus Timer", HostBundleID: "com.htmlclay.HTMLClay", HostAppPath: "/Applications/HTMLClay.app", SocketPath: "/tmp/x.sock", OwnerUID: "501"}
	seal, err := BuildLauncher(folder, testTemplate(t), info, testIcon(t, info.Name))
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(folder, "Focus Timer.app"); seal.LauncherPath != want {
		t.Fatalf("launcher at %s, want %s", seal.LauncherPath, want)
	}
	out, err := exec.Command("/usr/bin/codesign", "-dvvv", seal.LauncherPath).CombinedOutput()
	if err != nil {
		t.Fatalf("codesign -d: %v %s", err, out)
	}
	if !strings.Contains(string(out), "CDHash="+seal.CDHash) {
		t.Fatalf("recorded hash %s is not the signed one:\n%s", seal.CDHash, out)
	}
	if err := exec.Command("/usr/bin/codesign", "--verify", "--strict", seal.LauncherPath).Run(); err != nil {
		t.Fatalf("codesign --verify: %v", err)
	}
	xattrs, _ := exec.Command("/usr/bin/xattr", seal.LauncherPath).Output()
	if bytes.Contains(xattrs, []byte("com.apple.quarantine")) {
		t.Fatal("launcher carries com.apple.quarantine")
	}
	plist, err := os.ReadFile(filepath.Join(seal.LauncherPath, "Contents", "Info.plist"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<string>" + BundleIDPrefix + info.ID + "</string>", "NSExceptionAllowsInsecureHTTPLoads", "<string>/tmp/x.sock</string>", "<key>HTMLClayOwnerUID</key>\n\t<string>501</string>"} {
		if !bytes.Contains(plist, []byte(want)) {
			t.Fatalf("Info.plist lacks %s", want)
		}
	}
	if out, err := exec.Command("/usr/bin/plutil", "-lint", filepath.Join(seal.LauncherPath, "Contents", "Info.plist")).CombinedOutput(); err != nil {
		t.Fatalf("plutil -lint: %v %s", err, out)
	}
	entries, _ := os.ReadDir(filepath.Join(folder, ".staging"))
	if len(entries) != 0 {
		t.Fatalf("staging left behind: %v", entries)
	}
}

// A second install with the same name never replaces the first app.
// Bug that fails it: renaming over an existing bundle.
func TestBuildLauncherKeepsAnExistingName(t *testing.T) {
	folder := t.TempDir()
	template := testTemplate(t)
	first, err := BuildLauncher(folder, template, LauncherInfo{ID: NewID(), Name: "Notes"}, testIcon(t, "Notes"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := BuildLauncher(folder, template, LauncherInfo{ID: NewID(), Name: "Notes"}, testIcon(t, "Notes"))
	if err != nil {
		t.Fatal(err)
	}
	if first.LauncherPath == second.LauncherPath || filepath.Base(second.LauncherPath) != "Notes 2.app" {
		t.Fatalf("paths %s and %s", first.LauncherPath, second.LauncherPath)
	}
}

// A symlink planted inside the bundle stops the seal.
// Bug that fails it: plainTree no longer refusing non-regular entries.
func TestPlainTreeRefusesASymlink(t *testing.T) {
	root := filepath.Join(t.TempDir(), "x.app")
	if err := os.MkdirAll(filepath.Join(root, "Contents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hosts", filepath.Join(root, "Contents", "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := plainTree(root); err == nil {
		t.Fatal("plainTree accepted a symlink")
	}
}

// A bundle swapped while codesign runs is refused, and nothing is installed.
// Bug that fails it: comparing the tree identity before and after is dropped.
func TestBuildLauncherRefusesASwapDuringSigning(t *testing.T) {
	folder := t.TempDir()
	saved := codesignTool
	t.Cleanup(func() { codesignTool = saved })
	codesignTool = func(bundle, entitlements string) error {
		moved := bundle + ".old"
		if err := os.Rename(bundle, moved); err != nil {
			return err
		}
		return exec.Command("/bin/cp", "-R", moved, bundle).Run()
	}
	_, err := BuildLauncher(folder, testTemplate(t), LauncherInfo{ID: NewID(), Name: "Swap"}, testIcon(t, "Swap"))
	if err == nil || !strings.Contains(err.Error(), "changed while it was being signed") {
		t.Fatalf("got %v, want the swap refused", err)
	}
	if _, statErr := os.Stat(filepath.Join(folder, "Swap.app")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("a swapped bundle was installed")
	}
}

// A launcher keeps only this Mac's slice of a universal template, so the code hash
// the store records is the one codesign reports on whichever chip runs it. Bug that
// fails it: copying the whole template, which leaves a fat launcher whose hash is
// the pair's, not the running slice's.
func TestBuildLauncherKeepsOnlyThisMacsSlice(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "Hyperclay Desktop Apps")
	info := LauncherInfo{ID: NewID(), Name: "Focus Timer", HostBundleID: "com.htmlclay.HTMLClay", HostAppPath: "/Applications/HTMLClay.app", SocketPath: "/tmp/x.sock", OwnerUID: "501"}
	seal, err := BuildLauncher(folder, "/usr/bin/true", info, testIcon(t, info.Name))
	if err != nil {
		t.Fatal(err)
	}
	bin, err := macho.Open(filepath.Join(seal.LauncherPath, "Contents", "MacOS", ExecutableName))
	if err != nil {
		t.Fatalf("the launcher is not a single-architecture binary: %v", err)
	}
	defer bin.Close()
	want := macho.CpuArm64
	if runtime.GOARCH == "amd64" {
		want = macho.CpuAmd64
	}
	if bin.Cpu != want {
		t.Fatalf("launcher is built for %v, want %v", bin.Cpu, want)
	}
}

// A bundle holds the loader's facts in app.json, is signed with exactly the one
// entitlement that lets the loader load Hyperclay Desktop's window library, and its seal
// names the loader version for the record. Bugs that fail it: signing without
// the entitlement (the loader is refused the library), writing app.json after
// signing or not at all, or a seal that leaves the record at 0, so the bundle
// is rebuilt at every start.
func TestBuildLauncherHoldsTheLoaderAndOneEntitlement(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "Hyperclay Desktop Apps")
	info := LauncherInfo{ID: NewID(), Name: "Focus Timer", HostBundleID: "com.htmlclay.HTMLClay", HostAppPath: "/Applications/HTMLClay.app", SocketPath: "/tmp/x.sock", OwnerUID: "501", TeamID: "JC7YGGXYKH"}
	seal, err := BuildLauncher(folder, testTemplate(t), info, testIcon(t, info.Name))
	if err != nil {
		t.Fatal(err)
	}
	if seal.Loader != LoaderVersion {
		t.Fatalf("seal.Loader = %d, want %d", seal.Loader, LoaderVersion)
	}
	data, err := os.ReadFile(filepath.Join(seal.LauncherPath, "Contents", "Resources", "app.json"))
	if err != nil {
		t.Fatal(err)
	}
	var app map[string]any
	if err := json.Unmarshal(data, &app); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"entry": float64(LoaderVersion), "appId": info.ID, "hostBundleId": "com.htmlclay.HTMLClay", "teamId": "JC7YGGXYKH"}
	if !reflect.DeepEqual(app, want) {
		t.Fatalf("app.json = %v, want %v", app, want)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--verify", "--strict", seal.LauncherPath).CombinedOutput(); err != nil {
		t.Fatalf("app.json is not sealed: %v %s", err, out)
	}
	out, err := exec.Command("/usr/bin/codesign", "-d", "--entitlements", "-", "--xml", seal.LauncherPath).Output()
	if err != nil {
		t.Fatalf("codesign -d --entitlements: %v", err)
	}
	keys := regexp.MustCompile(`<key>([^<]+)</key>\s*<true/>`).FindAllStringSubmatch(string(out), -1)
	if len(keys) != 1 || keys[0][1] != "com.apple.security.cs.disable-library-validation" || strings.Count(string(out), "<key>") != 1 {
		t.Fatalf("entitlements = %s, want only com.apple.security.cs.disable-library-validation", out)
	}
	flags, _ := exec.Command("/usr/bin/codesign", "-dvvv", seal.LauncherPath).CombinedOutput()
	if !regexp.MustCompile(`flags=0x[0-9a-f]+\([^)]*runtime`).Match(flags) {
		t.Fatalf("the bundle is not signed with the hardened runtime:\n%s", flags)
	}
}
