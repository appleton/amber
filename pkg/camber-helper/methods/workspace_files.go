package methods

import "github.com/danielgtaylor/huma/v2"

const WorkspaceFilesPrefix = "camber/workspaceFiles/"
const WorkspaceFilesDidChangeMethod = WorkspaceFilesPrefix + "didChange"

// Root is an absolute directory chosen on the authenticated server. All
// other paths are relative to that directory and use slash separators.
type WorkspaceFilePath struct {
	Root string `json:"root"`
	Path string `json:"path"`
}
type WorkspaceListParams struct {
	WorkspaceFilePath
	IncludeGitIgnored bool `json:"includeGitIgnored,omitempty"`
}
type WorkspaceEntry struct {
	Inaccessible bool   `json:"inaccessible,omitempty"`
	Path         string `json:"path"`
	RelativePath string `json:"relativePath"`
	Kind         string `json:"kind"`
	GitIgnored   bool   `json:"gitIgnored"`
}
type WorkspaceGitStatus struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}
type WorkspaceListOutput struct {
	WatchPartial        bool                 `json:"watchPartial,omitempty"`
	RootPath            string               `json:"rootPath"`
	Entries             []WorkspaceEntry     `json:"entries"`
	DeferredDirectories []string             `json:"deferredDirectories"`
	GitStatus           []WorkspaceGitStatus `json:"gitStatus"`
}
type WorkspaceReadParams struct {
	WorkspaceFilePath
	Image bool `json:"image,omitempty"`
}
type WorkspaceReadOutput struct {
	Path     string `json:"path"`
	Content  string `json:"content"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}
type WorkspaceExistsParams WorkspaceFilePath
type WorkspaceExistsOutput struct {
	Exists bool `json:"exists"`
}
type WorkspaceCreateParams struct {
	WorkspaceFilePath
	Directory bool `json:"directory,omitempty"`
}
type WorkspaceWriteParams struct {
	WorkspaceFilePath
	Content *string `json:"content" nullable:"false"`
	// When supplied, require the existing text to match this lowercase SHA-256 digest.
	ExpectedSHA256 string `json:"expectedSha256,omitempty"`
}
type WorkspaceMoveParams struct {
	WorkspaceFilePath
	Destination string `json:"destination"`
}
type WorkspaceTrashParams WorkspaceFilePath
type WorkspaceTrashOutput struct {
	RecoveryPath string `json:"recoveryPath"`
}
type WorkspaceUploadParams struct {
	WorkspaceFilePath
	Data []byte `json:"data"`
}
type WorkspaceWatchParams struct {
	Root string `json:"root"`
}
type WorkspaceUnwatchParams WorkspaceWatchParams
type WorkspaceChange struct {
	Kind string `json:"kind,omitempty"`
	Path string `json:"path"`
	Type int    `json:"type"`
}
type WorkspaceChangedParams struct {
	Changes []WorkspaceChange `json:"changes"`
}
type WorkspaceWatchOutput struct {
	Partial bool `json:"partial"`
}
type WorkspaceMutationOutput struct{}

func (WorkspaceListParams) MethodName() string { return WorkspaceFilesPrefix + "list" }
func (WorkspaceListParams) Description() string {
	return "List one directory of a server workspace tree"
}

func (WorkspaceReadParams) MethodName() string  { return WorkspaceFilesPrefix + "read" }
func (WorkspaceReadParams) Description() string { return "Preview a server workspace file" }

func (WorkspaceExistsParams) MethodName() string  { return WorkspaceFilesPrefix + "exists" }
func (WorkspaceExistsParams) Description() string { return "Check a server workspace path" }

func (WorkspaceCreateParams) MethodName() string { return WorkspaceFilesPrefix + "create" }
func (WorkspaceCreateParams) Description() string {
	return "Create a file or directory without replacement"
}

func (WorkspaceWriteParams) MethodName() string { return WorkspaceFilesPrefix + "write" }
func (WorkspaceWriteParams) Description() string {
	return "Replace the contents of an existing server workspace text file"
}

func (WorkspaceMoveParams) MethodName() string { return WorkspaceFilesPrefix + "move" }
func (WorkspaceMoveParams) Description() string {
	return "Move or rename a server workspace entry without replacement"
}

func (WorkspaceTrashParams) MethodName() string { return WorkspaceFilesPrefix + "trash" }
func (WorkspaceTrashParams) Description() string {
	return "Move a workspace entry to recoverable server trash"
}

func (WorkspaceUploadParams) MethodName() string { return WorkspaceFilesPrefix + "upload" }
func (WorkspaceUploadParams) Description() string {
	return "Upload a new file from client-supplied bytes"
}

func (WorkspaceWatchParams) MethodName() string  { return WorkspaceFilesPrefix + "watch" }
func (WorkspaceWatchParams) Description() string { return "Watch a server workspace for this socket" }

func (WorkspaceUnwatchParams) MethodName() string  { return WorkspaceFilesPrefix + "unwatch" }
func (WorkspaceUnwatchParams) Description() string { return "Release this socket’s workspace watch" }

// RegisterWorkspaceSchemas publishes the paired socket API without enabling stdio dispatch.
func RegisterWorkspaceSchemas(api huma.API) {
	registerConversationSchema[WorkspaceListParams, WorkspaceListOutput](api, (WorkspaceListParams{}).MethodName())
	registerConversationSchema[WorkspaceExistsParams, WorkspaceExistsOutput](api, (WorkspaceExistsParams{}).MethodName())
	registerConversationSchema[WorkspaceReadParams, WorkspaceReadOutput](api, (WorkspaceReadParams{}).MethodName())
	registerConversationSchema[WorkspaceCreateParams, WorkspaceMutationOutput](api, (WorkspaceCreateParams{}).MethodName())
	registerConversationSchema[WorkspaceWriteParams, WorkspaceMutationOutput](api, (WorkspaceWriteParams{}).MethodName())
	registerConversationSchema[WorkspaceMoveParams, WorkspaceMutationOutput](api, (WorkspaceMoveParams{}).MethodName())
	registerConversationSchema[WorkspaceTrashParams, WorkspaceTrashOutput](api, (WorkspaceTrashParams{}).MethodName())
	registerConversationSchema[WorkspaceUploadParams, WorkspaceMutationOutput](api, (WorkspaceUploadParams{}).MethodName())
	registerConversationSchema[WorkspaceWatchParams, WorkspaceWatchOutput](api, (WorkspaceWatchParams{}).MethodName())
	registerConversationSchema[WorkspaceUnwatchParams, WorkspaceMutationOutput](api, (WorkspaceUnwatchParams{}).MethodName())
	publishConversationNotification[WorkspaceChangedParams](api, WorkspaceFilesDidChangeMethod)
}
