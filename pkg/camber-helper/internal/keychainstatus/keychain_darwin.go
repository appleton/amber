package keychainstatus

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <stdlib.h>
#include <Security/Security.h>

static int readableKeychain(const char *path) {
    SecKeychainRef keychain;
    if (SecKeychainOpen(path, &keychain) != errSecSuccess) return 0;
    SecKeychainStatus status = 0;
    OSStatus result = SecKeychainGetStatus(keychain, &status);
    CFRelease(keychain);
    return result == errSecSuccess && (status & kSecReadPermStatus) && (status & kSecUnlockStateStatus);
}
*/
import "C"

import (
	"os"
	"path/filepath"
	"unsafe"
)

// Query only the login keychain's status, without requesting any credential or unlock.
func LoginReadable() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	path := filepath.Join(home, "Library", "Keychains", "login.keychain-db")
	if _, err := os.Stat(path); err != nil {
		return false
	}
	p := C.CString(path)
	defer C.free(unsafe.Pointer(p))
	return C.readableKeychain(p) != 0
}
