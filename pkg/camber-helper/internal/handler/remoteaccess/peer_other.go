//go:build !darwin && !linux

package remoteaccess

import "errors"

func peerUID(int) (uint32, error) {
	return 0, errors.New("daemon peer credentials require macOS or Linux")
}
