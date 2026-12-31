package remoteaccess

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLegacyNamespaceCannotBypassRemoteDenylist(t *testing.T) {
	for _, method := range []string{"camber/control/dispatch", "camber/remoteAccess/createPairingCode"} {
		assert.False(t, MethodAllowed(method))
	}
}
