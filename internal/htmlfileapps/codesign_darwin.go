//go:build darwin && cgo

package htmlfileapps

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <sys/socket.h>
#include <sys/un.h>
#include <Security/Security.h>
#include <CoreFoundation/CoreFoundation.h>
#include <stdio.h>
#include <stdlib.h>

#ifndef LOCAL_PEERTOKEN
#define LOCAL_PEERTOKEN 0x006
#endif

static int htmlfileapps_cdhash(const char *path, char *out, size_t out_len) {
    CFStringRef s = CFStringCreateWithCString(kCFAllocatorDefault, path, kCFStringEncodingUTF8);
    if (!s) return -1;
    CFURLRef url = CFURLCreateWithFileSystemPath(kCFAllocatorDefault, s, kCFURLPOSIXPathStyle, false);
    CFRelease(s);
    if (!url) return -2;
    SecStaticCodeRef code = NULL;
    OSStatus st = SecStaticCodeCreateWithPath(url, kSecCSDefaultFlags, &code);
    CFRelease(url);
    if (st != errSecSuccess || !code) return st ? (int)st : -3;
    CFDictionaryRef info = NULL;
    st = SecCodeCopySigningInformation(code, kSecCSSigningInformation, &info);
    CFRelease(code);
    if (st != errSecSuccess || !info) return st ? (int)st : -4;
    CFDataRef unique = (CFDataRef)CFDictionaryGetValue(info, kSecCodeInfoUnique);
    if (!unique || CFGetTypeID(unique) != CFDataGetTypeID()) { CFRelease(info); return -5; }
    CFIndex n = CFDataGetLength(unique);
    if ((size_t)(n * 2 + 1) > out_len) { CFRelease(info); return -6; }
    const UInt8 *bytes = CFDataGetBytePtr(unique);
    static const char hex[] = "0123456789abcdef";
    for (CFIndex i = 0; i < n; i++) { out[i*2] = hex[bytes[i] >> 4]; out[i*2+1] = hex[bytes[i] & 0x0f]; }
    out[n*2] = 0;
    CFRelease(info);
    return 0;
}

static int htmlfileapps_team(const char *path, char *out, size_t out_len) {
    CFStringRef s = CFStringCreateWithCString(kCFAllocatorDefault, path, kCFStringEncodingUTF8);
    if (!s) return -1;
    CFURLRef url = CFURLCreateWithFileSystemPath(kCFAllocatorDefault, s, kCFURLPOSIXPathStyle, false);
    CFRelease(s);
    if (!url) return -2;
    SecStaticCodeRef code = NULL;
    OSStatus st = SecStaticCodeCreateWithPath(url, kSecCSDefaultFlags, &code);
    CFRelease(url);
    if (st != errSecSuccess || !code) return st ? (int)st : -3;
    CFDictionaryRef info = NULL;
    st = SecCodeCopySigningInformation(code, kSecCSSigningInformation, &info);
    CFRelease(code);
    if (st != errSecSuccess || !info) return st ? (int)st : -4;
    out[0] = 0;
    CFStringRef team = (CFStringRef)CFDictionaryGetValue(info, kSecCodeInfoTeamIdentifier);
    int rc = 0;
    if (team && CFGetTypeID(team) == CFStringGetTypeID() && !CFStringGetCString(team, out, out_len, kCFStringEncodingUTF8)) rc = -5;
    CFRelease(info);
    return rc;
}

static int htmlfileapps_verify_peer(int fd, const char *cdhash, char *errbuf, size_t errlen) {
    audit_token_t token;
    socklen_t len = sizeof(token);
    if (getsockopt(fd, SOL_LOCAL, LOCAL_PEERTOKEN, &token, &len) != 0) {
        snprintf(errbuf, errlen, "LOCAL_PEERTOKEN failed");
        return -1;
    }
    CFDataRef data = CFDataCreate(kCFAllocatorDefault, (const UInt8 *)&token, sizeof(token));
    if (!data) { snprintf(errbuf, errlen, "CFDataCreate failed"); return -2; }
    const void *keys[] = { kSecGuestAttributeAudit };
    const void *vals[] = { data };
    CFDictionaryRef attrs = CFDictionaryCreate(kCFAllocatorDefault, keys, vals, 1,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    CFRelease(data);
    SecCodeRef guest = NULL;
    OSStatus st = SecCodeCopyGuestWithAttributes(NULL, attrs, kSecCSDefaultFlags, &guest);
    CFRelease(attrs);
    if (st != errSecSuccess || !guest) { snprintf(errbuf, errlen, "SecCodeCopyGuestWithAttributes=%d", (int)st); return -3; }
    char text[160];
    snprintf(text, sizeof(text), "cdhash H\"%s\"", cdhash);
    CFStringRef reqText = CFStringCreateWithCString(kCFAllocatorDefault, text, kCFStringEncodingUTF8);
    SecRequirementRef req = NULL;
    st = SecRequirementCreateWithString(reqText, kSecCSDefaultFlags, &req);
    CFRelease(reqText);
    if (st != errSecSuccess || !req) { CFRelease(guest); snprintf(errbuf, errlen, "SecRequirementCreateWithString=%d", (int)st); return -4; }
    st = SecCodeCheckValidity(guest, kSecCSStrictValidate, req);
    CFRelease(req);
    CFRelease(guest);
    if (st != errSecSuccess) { snprintf(errbuf, errlen, "SecCodeCheckValidity=%d", (int)st); return (int)st; }
    return 0;
}
*/
import "C"

import (
	"fmt"
	"net"
	"regexp"
	"unsafe"
)

var cdhashShape = regexp.MustCompile(`^[0-9a-f]{40}$`)

// CDHash reads the code directory hash of the signed code at path (a bundle or a
// bare Mach-O), as lowercase hex.
func CDHash(path string) (string, error) {
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	var out [130]C.char
	if rc := C.htmlfileapps_cdhash(cpath, &out[0], C.size_t(len(out))); rc != 0 {
		return "", fmt.Errorf("htmlfileapps: no code hash for %s (%d)", path, int(rc))
	}
	return C.GoString(&out[0]), nil
}

// TeamID reads the Apple team that signed the code at path, or empty for code
// signed ad hoc.
func TeamID(path string) (string, error) {
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	var out [64]C.char
	if rc := C.htmlfileapps_team(cpath, &out[0], C.size_t(len(out))); rc != 0 {
		return "", fmt.Errorf("htmlfileapps: no signature for %s (%d)", path, int(rc))
	}
	return C.GoString(&out[0]), nil
}

// VerifyPeer checks that the process on the other end of conn satisfies the code
// requirement cdhash H"<want>", with the Info.plist checked too. It reads the
// peer's audit token, never its pid, so a reused pid cannot pass. Resource files
// are not checked on a running process, so the loader checks its own bundle's
// seal before it reads Contents/Resources/app.json (HFACheckBundle), and the
// window library trusts nothing else it reads from Contents/Resources.
func VerifyPeer(conn net.Conn, want string) error {
	if !cdhashShape.MatchString(want) {
		return fmt.Errorf("%w: no recorded code hash", ErrPeerRefused)
	}
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return fmt.Errorf("%w: not a unix socket", ErrPeerRefused)
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return err
	}
	cwant := C.CString(want)
	defer C.free(unsafe.Pointer(cwant))
	var rc C.int
	var errbuf [200]C.char
	if cerr := raw.Control(func(fd uintptr) {
		rc = C.htmlfileapps_verify_peer(C.int(fd), cwant, &errbuf[0], C.size_t(len(errbuf)))
	}); cerr != nil {
		return cerr
	}
	if rc != 0 {
		return fmt.Errorf("%w: %s", ErrPeerRefused, C.GoString(&errbuf[0]))
	}
	return nil
}
