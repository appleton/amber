package methods

type NeovimPosition struct {
	Line int `json:"line" msgpack:"line"`
	Byte int `json:"byte" msgpack:"byte"`
}

type NeovimCommandError struct {
	Sequence int    `json:"sequence" msgpack:"sequence"`
	Message  string `json:"message" msgpack:"message"`
}

// NeovimSnapshot sends text only when the client has missed a document update.
// Positions are Neovim's one-based lines and UTF-8 byte columns.
type NeovimSnapshot struct {
	Revision     int                 `json:"revision"`
	TextVersion  int                 `json:"textVersion"`
	Contents     *string             `json:"contents,omitempty" msgpack:"contents"`
	Modified     bool                `json:"modified" msgpack:"modified"`
	Number       bool                `json:"number" msgpack:"number"`
	Relative     bool                `json:"relative" msgpack:"relative"`
	Cursor       NeovimPosition      `json:"cursor" msgpack:"cursor"`
	CursorStyle  string              `json:"cursorStyle,omitempty" msgpack:"cursor_style"`
	Anchor       *NeovimPosition     `json:"anchor,omitempty" msgpack:"anchor"`
	Mode         string              `json:"mode" msgpack:"mode"`
	Exited       bool                `json:"exited,omitempty"`
	CommandLine  string              `json:"commandLine,omitempty" msgpack:"command_line"`
	CommandError *NeovimCommandError `json:"commandError,omitempty" msgpack:"command_error"`
	Error        string              `json:"error,omitempty" msgpack:"error"`
}

type NeovimOpenParams struct {
	Path string `json:"path"`
	Root string `json:"root,omitempty"`
	Line int    `json:"line,omitempty" minimum:"1"`
}

type NeovimOpenOutput struct {
	ID    string         `json:"id"`
	State NeovimSnapshot `json:"state"`
}

type NeovimWatchParams struct {
	// Reattachment must accept a cached snapshot even during a partial command.
	Reattach    bool   `json:"reattach,omitempty"`
	ID          string `json:"id"`
	Revision    int    `json:"revision"`
	TextVersion int    `json:"textVersion"`
}

type NeovimActionParams struct {
	ID     string          `json:"id"`
	Action string          `json:"action" enum:"input,paste,cursor,save,undo,redo"`
	Text   string          `json:"text,omitempty" maxLength:"5242880"`
	Cursor *NeovimPosition `json:"cursor,omitempty"`
}

type NeovimCloseParams struct {
	ID string `json:"id"`
}

type NeovimStatusOutput struct {
	Available bool   `json:"available"`
	Path      string `json:"path,omitempty"`
}

type NeovimWatchOutput struct {
	State *NeovimSnapshot `json:"state,omitempty"`
}
