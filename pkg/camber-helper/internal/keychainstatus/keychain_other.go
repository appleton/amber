//go:build !darwin || !cgo

package keychainstatus

func LoginReadable() bool { return false }
