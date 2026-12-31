//go:build !darwin && !linux

package acpnav

// SQLite's capacity check and SQLITE_FULL still apply on other targets.
func ownedAvailableBytes(string) (uint64, error) {
	return ^uint64(0), nil
}
