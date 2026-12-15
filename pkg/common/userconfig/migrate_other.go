//go:build !darwin && !linux

package userconfig

import "errors"

// PublishDirectory requires an atomic non-replacing rename.
func PublishDirectory(string, string) error {
	return errors.New("directory publication is supported only on macOS and Linux")
}

func lockConfigHome(string) (func(), error) {
	return nil, errors.New("config migration is supported only on macOS and Linux")
}

func swapConfigDirectory(string, string) error {
	return errors.New("config migration is supported only on macOS and Linux")
}

func lockStorageLeases(string) (func(), error) { return func() {}, nil }
