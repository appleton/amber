package identity

import "os"

// ExistingPath leaves user data and running leases in place. Fresh installs use
// the Amber path; an existing legacy profile stays readable until explicitly moved.
func ExistingPath(primary, legacy string) string {
	if _, err := os.Lstat(primary); err == nil {
		return primary
	}
	if _, err := os.Lstat(legacy); err == nil {
		return legacy
	}
	return primary
}
