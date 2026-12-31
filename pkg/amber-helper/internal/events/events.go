package events

import (
	"github.com/appleton/amber/pkg/amber-helper/gopls/pkg/protocol"
)

type TextDocumentDidChange struct {
	URI        protocol.DocumentURI
	NewContent []byte
	OldContent []byte
}
