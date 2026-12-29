//go:build !cgo || (!darwin && !linux)

package remoteterminal

func accountLoginShell() string { return "" }
