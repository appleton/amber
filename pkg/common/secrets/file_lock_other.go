//go:build !darwin && !linux

package secrets

import (
	"context"
	"errors"
	"os"
)

func ownedByDaemon(os.FileInfo) bool { return false }
func lockFileStore(context.Context, string) (func(), error) {
	return nil, errors.New("file secret storage requires Linux or macOS")
}
