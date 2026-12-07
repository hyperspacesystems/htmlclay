# WebKitGTK 6.0 and 4.1 for an ordinary user with no root: apt downloads the
# packages into a private cache, dpkg-deb unpacks them under $HOME/.wk, and the
# libraries' compiled-in helper paths are rewritten to point there. Source this,
# then call fetch_webkit; it exports LD_LIBRARY_PATH, XDG_DATA_DIRS and
# GIO_EXTRA_MODULES. Only test boxes use it; a desktop installs WebKitGTK with
# its package manager.
fetch_webkit() {
  local APT_ROOT=/tmp/htmlclay-apt WK_ROOT="$HOME/.wk"
  rm -rf "$APT_ROOT" "$WK_ROOT"
  mkdir -p "$APT_ROOT/state/lists/partial" "$APT_ROOT/cache/archives/partial" "$APT_ROOT/log" "$WK_ROOT"
  cp -a /var/lib/apt/lists/* "$APT_ROOT/state/lists/" 2>/dev/null || true
  local APT_OPTS=(-o "APT::Sandbox::User=" -o "Debug::NoLocking=1" -o "Dir::State=$APT_ROOT/state"
    -o "Dir::State::status=/var/lib/dpkg/status" -o "Dir::Cache=$APT_ROOT/cache" -o "Dir::Log=$APT_ROOT/log")
  local PKGS=(libwebkitgtk-6.0-4 libwebkit2gtk-4.1-0)
  command -v xvfb-run >/dev/null || PKGS+=(xvfb)
  command -v xauth >/dev/null || PKGS+=(xauth)
  command -v patchelf >/dev/null || PKGS+=(patchelf)
  ldconfig -p | grep -q 'libXtst.so.6 ' || PKGS+=(libxtst6)
  apt-get "${APT_OPTS[@]}" update -qq || true
  apt-get "${APT_OPTS[@]}" -y --no-install-recommends --download-only install "${PKGS[@]}" || return 1
  local deb
  for deb in "$APT_ROOT"/cache/archives/*.deb; do
    [ -f "$deb" ] && dpkg-deb -x "$deb" "$WK_ROOT"
  done
  export PATH="$PATH:$WK_ROOT/usr/bin"
  python3 - "$WK_ROOT" <<'PY' || return 1
import glob, os, pathlib, shutil, subprocess, sys

wk = pathlib.Path(sys.argv[1])
mappings = [
    ("/usr/lib/x86_64-linux-gnu/webkitgtk-6.0", "l6"),
    ("/usr/libexec/webkitgtk-6.0", "e6"),
    ("/usr/lib/x86_64-linux-gnu/webkit2gtk-4.1", "l4"),
    ("/usr/libexec/webkit2gtk-4.1", "e4"),
]
active_pairs = []
for orig, short in mappings:
    src = wk / orig.lstrip("/")
    if src.exists():
        dst = wk / short
        if dst.exists():
            shutil.rmtree(dst)
        shutil.copytree(src, dst, symlinks=True)
        base_str = str(wk)
        pad_len = len(orig) - len(base_str) - len(short)
        assert pad_len >= 1, f"path too long: {base_str}/{short} vs {orig}"
        repl = base_str + ("/" * pad_len) + short
        assert len(repl) == len(orig)
        active_pairs.append((orig.encode(), repl.encode()))
        print(f"Relocated {orig} ({len(orig)}B) -> {dst} via {repl}")

so_files = glob.glob(str(wk / "usr/lib/x86_64-linux-gnu/libwebkit*.so*")) + \
           glob.glob(str(wk / "usr/lib/x86_64-linux-gnu/libjavascriptcore*.so*"))
for p in so_files:
    if os.path.islink(p):
        continue
    data = pathlib.Path(p).read_bytes()
    changed = False
    for old_b, new_b in active_pairs:
        if old_b in data:
            cnt = data.count(old_b)
            data = data.replace(old_b, new_b)
            changed = True
            print(f"Patched {cnt} occurrences of {old_b.decode()} in {os.path.basename(p)}")
    if changed:
        pathlib.Path(p).write_bytes(data)

rpath = f"{wk}/usr/lib/x86_64-linux-gnu:{wk}/lib/x86_64-linux-gnu"
patchelf = shutil.which("patchelf") or str(wk / "usr/bin/patchelf")
targets = list(so_files)
for short in ("l6", "e6", "l4", "e4"):
    d = wk / short
    if d.is_dir():
        for f in d.iterdir():
            if f.is_file() and not f.is_symlink():
                targets.append(str(f))
for t in targets:
    if os.path.islink(t) or not os.path.isfile(t):
        continue
    with open(t, "rb") as fh:
        if fh.read(4) != b"\x7fELF":
            continue
    subprocess.run([patchelf, "--set-rpath", rpath, t], check=False)
PY
  export LD_LIBRARY_PATH="$WK_ROOT/usr/lib/x86_64-linux-gnu:$WK_ROOT/lib/x86_64-linux-gnu"
  export XDG_DATA_DIRS="$WK_ROOT/usr/share:/usr/local/share:/usr/share"
  export GIO_EXTRA_MODULES="$WK_ROOT/usr/lib/x86_64-linux-gnu/gio/modules"
  ldd "$WK_ROOT/usr/lib/x86_64-linux-gnu/libwebkitgtk-6.0.so.4" | grep -q 'not found' && return 1
  ldd "$WK_ROOT/usr/lib/x86_64-linux-gnu/libwebkit2gtk-4.1.so.0" | grep -q 'not found' && return 1
  return 0
}
