//go:build !darwin

package acpproxy

func diskWorkspacePath(path string) string { return path }

func withinFoldedWorkspace(workspace, cwd string) bool { return false }
