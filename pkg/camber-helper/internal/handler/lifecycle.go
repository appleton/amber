package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"

	"github.com/tliron/glsp"
)

// The shutdown request is sent from the client to the server. It asks the server to shut down, but to not exit
// (otherwise the response might not be delivered correctly to the client).
// https://microsoft.github.io/language-server-protocol/specifications/lsp/3.17/specification/#shutdown
func (h *CamberHandler) shutdown(request *glsp.Context) error {
	h.receivedShutdown.Store(true)

	var sealErr error
	if mode := h.desktopOwned.Load(); mode != nil {
		var opts struct {
			Seal bool `json:"sealOwnedConversations"`
		}
		if request != nil && len(request.Params) != 0 {
			sealErr = json.Unmarshal(request.Params, &opts)
		}
		if sealErr == nil && opts.Seal {
			// The release operation has already stopped every other sidecar in
			// this cohort. Inspect live work before cancelling its lifetime.
			sealErr = mode.writer.CloseForRollback(func() error {
				defer mode.cancel()
				if mode.settings.Load().HasLiveTurns() {
					return errors.New("rollback requires all owned turns to be settled")
				}
				return nil
			}, func() error { return mode.settings.Load().Seal(context.Background()) })
		}
		mode.cancel()
		<-mode.overviewDone
		if err := mode.writer.Close(); err != nil {
			slog.Error("owned writer shutdown", "err", err)
		}
	}
	for _, closable := range h.cleanupFns {
		if err := closable(); err != nil {
			slog.Error("cleanup function errored", "err", err)
		}
	}

	return sealErr
}

// "A notification to ask the server to exit its process. The server should exit with success code 0
// if the shutdown request has been received before; otherwise with error code 1."
// https://microsoft.github.io/language-server-protocol/specifications/lsp/3.17/specification/#exit
func (h *CamberHandler) exit(c *glsp.Context) error {
	if !h.receivedShutdown.Load() {
		osExit(1)
		return nil
	}

	osExit(0)
	return nil
}

var osExit = os.Exit
