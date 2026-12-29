//go:build cgo && (darwin || linux)

package remoteterminal

/*
#include <pwd.h>
#include <unistd.h>
#include <stdlib.h>
#include <string.h>
#include <errno.h>

static char *accountShell(void) {
    for (size_t size = 1024; size <= 65536; size *= 2) {
        char *buf = malloc(size);
        if (!buf) return NULL;
        struct passwd pwd, *found = NULL;
        int err = getpwuid_r(getuid(), &pwd, buf, size, &found);
        char *shell = (!err && found && pwd.pw_shell) ? strdup(pwd.pw_shell) : NULL;
        free(buf);
        if (err != ERANGE) return shell;
    }
    return NULL;
}
*/
import "C"
import (
	"os/exec"
	"path/filepath"
	"unsafe"
)

func accountLoginShell() string {
	ptr := C.accountShell()
	if ptr == nil {
		return ""
	}
	defer C.free(unsafe.Pointer(ptr))
	path := C.GoString(ptr)
	if filepath.IsAbs(path) {
		if _, err := exec.LookPath(path); err == nil {
			return path
		}
	}
	return ""
}
