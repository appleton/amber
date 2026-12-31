package filesystem

import (
	"github.com/appleton/amber/pkg/common/userconfig"
	"os"
)

const fallbackDir = "amber-cache"

// AmberCacheDir creates a cache directory in either os user cache dir or tmp,
// and returns the path
func AmberCacheDir() (string, error) {
	p, err := userconfig.CacheDirectory()
	if err != nil {
		return os.MkdirTemp("", fallbackDir)
	}

	if err := userconfig.PrepareCache(); err != nil {
		return "", err
	}
	err = os.MkdirAll(p, os.ModePerm)
	if err != nil {
		return os.MkdirTemp("", fallbackDir)
	}
	return p, nil
}
