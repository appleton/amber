//go:build !darwin

package acpproxy

func diskWorkspacePath(path string) string { return path }
