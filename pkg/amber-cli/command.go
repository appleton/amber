package ambercli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/appleton/amber/pkg/common/identity"
)

// Caller is the desktop control transport; supplied implementations are useful to embedders.
type Caller interface {
	Call(context.Context, string, any) (json.RawMessage, error)
}

type commandKit struct {
	// Group returns the named top-level group, creating it if needed.
	Group func(name, summary string) *cobra.Command
	// Add registers a subcommand that dispatches the named control action with
	// the arguments build returns, and prints the result.
	Add func(parent *cobra.Command, use, summary, action string, args cobra.PositionalArgs, build func(*cobra.Command, []string) (map[string]any, error)) *cobra.Command
	// ChatArgs resolves a conversation ID from the first positional argument or
	// AMBER_CONVERSATION_ID, as {"conversationId": id}.
	ChatArgs func(*cobra.Command, []string) (map[string]any, error)
}

// NewCommand builds the CLI without starting or owning an agent process.
func NewCommand() *cobra.Command { return NewCommandWithClient(&Client{}) }

func NewCommandWithClient(caller Caller) *cobra.Command {
	var instanceID string
	var callerToken string
	var jsonOutput bool
	var timeout time.Duration
	root := &cobra.Command{Use: "amber", Short: "Control a running Amber desktop", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().StringVar(&instanceID, "instance", identity.Getenv("AMBER_INSTANCE_ID"), "Desktop instance ID (otherwise use inherited context or the unique running instance)")
	// No flag default: --help must never print the token. AMBER_CALLER_TOKEN
	// is read at dispatch time instead.
	root.PersistentFlags().StringVar(&callerToken, "caller-token", "", "Caller token from your Amber host context (default $AMBER_CALLER_TOKEN); proves which conversation is asking. Needed for permission-bypass modes on chat subagent, chat new and chat config set, for chat send, steer, archive, restore, rename, delete and open on conversations in a permission-bypass mode, and for projects add/remove and agents/mcp changes that define executables or endpoints; on chat new it also records your conversation as the origin")
	root.PersistentFlags().BoolVar(&jsonOutput, "json", false, "Print structured JSON (NDJSON when following)")
	root.PersistentFlags().DurationVar(&timeout, "timeout", 10*time.Minute, "Deadline for each desktop request (including workspace setup)")
	root.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		if client, ok := caller.(*Client); ok {
			client.InstanceID = instanceID
			client.Timeout = timeout
		}
		return nil
	}
	emit := func(cmd *cobra.Command, value json.RawMessage) error {
		if !json.Valid(value) {
			return errors.New("desktop returned invalid JSON")
		}
		return writeJSON(cmd.OutOrStdout(), value, !jsonOutput)
	}
	dispatch := func(cmd *cobra.Command, name string, args map[string]any) (json.RawMessage, error) {
		params := map[string]any{"command": name, "args": args}
		token := callerToken
		if !cmd.Flags().Changed("caller-token") {
			token = identity.Getenv("AMBER_CALLER_TOKEN")
		}
		if token != "" {
			params["callerToken"] = token
		}
		return caller.Call(cmd.Context(), "amber/control/dispatch", params)
	}
	run := func(name string, build func(*cobra.Command, []string) (map[string]any, error)) func(*cobra.Command, []string) error {
		return func(cmd *cobra.Command, args []string) error {
			input, err := build(cmd, args)
			if err != nil {
				return err
			}
			value, err := dispatch(cmd, name, input)
			if err != nil {
				return err
			}
			return emit(cmd, value)
		}
	}
	add := func(parent *cobra.Command, use, summary, name string, args cobra.PositionalArgs, build func(*cobra.Command, []string) (map[string]any, error)) *cobra.Command {
		cmd := &cobra.Command{Use: use, Short: summary, Args: args, RunE: run(name, build)}
		parent.AddCommand(cmd)
		return cmd
	}
	group := func(name, summary string) *cobra.Command {
		return subcommand(root, name, summary)
	}
	chatArgs := func(cmd *cobra.Command, args []string) (map[string]any, error) {
		id := identity.Getenv("AMBER_CONVERSATION_ID")
		if len(args) > 0 {
			id = args[0]
		}
		if id == "" {
			return nil, errors.New("a conversation ID is required (or set AMBER_CONVERSATION_ID)")
		}
		return map[string]any{"conversationId": id}, nil
	}
	instances := group("instances", "Discover running desktop instances")
	instances.AddCommand(&cobra.Command{Use: "list", Short: "List live, identity-verified desktops", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		client, ok := caller.(*Client)
		if !ok {
			return errors.New("instance discovery requires the desktop transport")
		}
		value, err := client.Instances(cmd.Context())
		if err != nil {
			return err
		}
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		return emit(cmd, data)
	}})
	root.AddCommand(&cobra.Command{Use: "status", Short: "Inspect the selected desktop connection", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		value, err := caller.Call(cmd.Context(), "amber/control/status", map[string]any{})
		if err != nil {
			return err
		}
		return emit(cmd, value)
	}})
	add(root, "context", "Inspect inherited caller context", "context", cobra.NoArgs, func(cmd *cobra.Command, args []string) (map[string]any, error) {
		return map[string]any{"conversationId": identity.Getenv("AMBER_CONVERSATION_ID"), "projectPath": identity.Getenv("AMBER_PROJECT_PATH"), "workspacePath": identity.Getenv("AMBER_WORKSPACE_PATH")}, nil
	})
	actions := group("actions", "Discover registered desktop actions")
	add(actions, "list", "List supported actions", "actions.list", cobra.NoArgs, noActionArgs)
	add(actions, "describe ACTION", "Inspect an action's contract", "actions.describe", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) (map[string]any, error) {
		return map[string]any{"name": args[0]}, nil
	})
	var actionInput string
	do := &cobra.Command{Use: "do ACTION", Short: "Invoke a registered action", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		input, err := readObject(actionInput, cmd.InOrStdin())
		if err != nil {
			return err
		}
		value, err := dispatch(cmd, args[0], input)
		if err != nil {
			return err
		}
		return emit(cmd, value)
	}}
	do.Flags().StringVar(&actionInput, "input", "{}", "JSON argument object, @file, or @- for stdin")
	root.AddCommand(do)
	agents := group("agents", "Discover, install and configure agents")
	add(agents, "list", "List available agents", "agents.list", cobra.NoArgs, noActionArgs)
	agentArgs := func(cmd *cobra.Command, args []string) (map[string]any, error) {
		return map[string]any{"agentServer": args[0], "workspacePath": getPath(cmd, "workspace")}, nil
	}
	inspectAgent := add(agents, "inspect AGENT", "Inspect an agent and its configuration", "agents.inspect", cobra.ExactArgs(1), agentArgs)
	inspectAgent.Flags().String("workspace", "", "Workspace path used for session-specific options")
	agentConfig := &cobra.Command{Use: "config", Short: "Agent configuration discovery"}
	agents.AddCommand(agentConfig)
	options := add(agentConfig, "options AGENT", "Discover option schemas, allowed values, and defaults", "agents.config.options", cobra.ExactArgs(1), agentArgs)
	options.Flags().String("workspace", "", "Workspace path used for session-specific options")
	projects := group("projects", "List, add and remove projects")
	add(projects, "list", "List projects", "projects.list", cobra.NoArgs, noActionArgs)
	worktrees := group("worktrees", "Inspect and manage project workspaces")
	listWorktrees := add(worktrees, "list", "List project workspaces", "worktrees.list", cobra.NoArgs, func(cmd *cobra.Command, args []string) (map[string]any, error) {
		return map[string]any{"projectPath": getPath(cmd, "project")}, nil
	})
	listWorktrees.Flags().String("project", identity.Getenv("AMBER_PROJECT_PATH"), "Project path")
	inspectWorktree := add(worktrees, "inspect PATH", "Inspect a workspace", "worktrees.inspect", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) (map[string]any, error) {
		return map[string]any{"workspacePath": absPath(args[0]), "projectPath": getPath(cmd, "project")}, nil
	})
	inspectWorktree.Flags().String("project", identity.Getenv("AMBER_PROJECT_PATH"), "Project path")
	createWorktree := add(worktrees, "create NAME", "Set up a workspace without a conversation. Use chat new --new-worktree to start a task", "worktrees.create", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) (map[string]any, error) {
		return map[string]any{"projectPath": getPath(cmd, "project"), "worktreeName": args[0]}, nil
	})
	createWorktree.Flags().String("project", identity.Getenv("AMBER_PROJECT_PATH"), "Project path")
	removeWorktree := add(worktrees, "remove PATH", "Remove a workspace through normal application validation", "worktrees.remove", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) (map[string]any, error) {
		return map[string]any{"projectPath": getPath(cmd, "project"), "workspacePath": absPath(args[0])}, nil
	})
	removeWorktree.Flags().String("project", identity.Getenv("AMBER_PROJECT_PATH"), "Project path")
	chat := group("chat", "Create, configure, and observe conversations")
	listChats := add(chat, "list", "List conversation summaries, most recent first (paged)", "chat.list", cobra.NoArgs, func(cmd *cobra.Command, args []string) (map[string]any, error) {
		archived, _ := cmd.Flags().GetBool("archived")
		limit, _ := cmd.Flags().GetInt("limit")
		input := map[string]any{"cursor": getString(cmd, "cursor")}
		if archived {
			input["archived"] = true
		}
		if limit != 0 {
			input["limit"] = limit
		}
		return input, nil
	})
	listChats.Flags().Bool("archived", false, "Include archived conversations")
	listChats.Flags().Int("limit", 0, "Conversations per page (default 200, max 500)")
	listChats.Flags().String("cursor", "", "nextCursor from a previous page; repeat while hasMore is true")
	for _, name := range []string{"inspect", "snapshot"} {
		add(chat, name+" [CHAT]", "Inspect or select a conversation", "chat."+name, cobra.MaximumNArgs(1), chatArgs)
	}
	children := add(chat, "children [CHAT]", "List a conversation's direct children as summaries, archived included (paged)", "chat.children", cobra.MaximumNArgs(1), func(cmd *cobra.Command, args []string) (map[string]any, error) {
		input, err := chatArgs(cmd, args)
		if err != nil {
			return nil, err
		}
		input["cursor"] = getString(cmd, "cursor")
		if limit, _ := cmd.Flags().GetInt("limit"); limit != 0 {
			input["limit"] = limit
		}
		return input, nil
	})
	children.Flags().Int("limit", 0, "Children per page (default 200, max 500)")
	children.Flags().String("cursor", "", "nextCursor from a previous page; repeat while hasMore is true")
	config := &cobra.Command{Use: "config", Short: "Inspect and change effective conversation configuration"}
	chat.AddCommand(config)
	add(config, "list [CHAT]", "Inspect effective options, values, and modes", "chat.config.list", cobra.MaximumNArgs(1), chatArgs)
	set := add(config, "set CHAT [KEY]", "Set one option or a batch before the next prompt", "chat.config.set", cobra.RangeArgs(1, 2), func(cmd *cobra.Command, args []string) (map[string]any, error) {
		input, err := configuration(cmd, args)
		if err != nil {
			return nil, err
		}
		return map[string]any{"conversationId": args[0], "config": input, "model": getString(cmd, "model"), "effort": getString(cmd, "effort"), "mode": getString(cmd, "mode")}, nil
	})
	configFlags(set)
	set.Flags().String("value-json", "", "JSON string or boolean value for KEY")
	// creationFlags are the task and configuration flags every creation
	// command shares.
	creationFlags := func(cmd *cobra.Command) {
		configFlags(cmd)
		cmd.Flags().String("agent", "", "Destination agent ID")
		cmd.Flags().String("text", "", "Initial prompt, @file, or @- for stdin")
		cmd.Flags().String("request-id", "", "Caller-supplied request ID")
		cmd.Flags().String("idempotency-key", "", "Alias for --request-id")
	}
	creationTask := func(cmd *cobra.Command) (map[string]any, error) {
		cfg, err := configuration(cmd, nil)
		if err != nil {
			return nil, err
		}
		text, err := readText(getString(cmd, "text"), cmd.InOrStdin())
		if err != nil {
			return nil, err
		}
		return map[string]any{"agentServer": getString(cmd, "agent"), "config": cfg, "model": getString(cmd, "model"), "effort": getString(cmd, "effort"), "mode": getString(cmd, "mode"), "text": text, "requestId": getString(cmd, "request-id")}, nil
	}
	subagent := add(chat, "subagent [PARENT]", "Create a sub-agent that works in the parent's workspace, nested under and archived with the parent", "chat.subagent", cobra.MaximumNArgs(1), func(cmd *cobra.Command, args []string) (map[string]any, error) {
		for _, name := range []string{"workspace", "worktree", "project", "new-worktree"} {
			if cmd.Flags().Changed(name) {
				return nil, fmt.Errorf("chat subagent always runs in the parent's workspace and does not accept --%s; use amber chat new (--workspace PATH, or --project PATH [--new-worktree NAME]) to start a separate conversation elsewhere", name)
			}
		}
		parent := identity.Getenv("AMBER_CONVERSATION_ID")
		if len(args) > 0 {
			parent = args[0]
		}
		if parent == "" {
			return nil, errors.New("a parent conversation ID is required (or set AMBER_CONVERSATION_ID)")
		}
		input, err := creationTask(cmd)
		if err != nil {
			return nil, err
		}
		input["parentId"] = parent
		return input, nil
	})
	creationFlags(subagent)
	// Defined only to explain the rejection rather than report an unknown flag.
	for _, name := range []string{"workspace", "worktree", "project", "new-worktree"} {
		subagent.Flags().String(name, "", "Not supported: use chat new")
		_ = subagent.Flags().MarkHidden(name)
	}
	newChat := add(chat, "new", "Create an independent conversation in an existing or new workspace", "chat.new", cobra.NoArgs, func(cmd *cobra.Command, args []string) (map[string]any, error) {
		asChat, _ := cmd.Flags().GetBool("chat")
		if asChat {
			for _, name := range []string{"workspace", "worktree", "project", "new-worktree"} {
				if cmd.Flags().Changed(name) {
					return nil, fmt.Errorf("chat new --chat creates a chat in the Chats section and does not accept --%s", name)
				}
			}
		}
		input, err := creationTask(cmd)
		if err != nil {
			return nil, err
		}
		if asChat {
			input["workspacePath"] = chatWorkspace
			return input, nil
		}
		worktree := getString(cmd, "new-worktree")
		project := getPath(cmd, "project")
		if project == "" && worktree != "" {
			// A new worktree needs its root project; default to the caller's.
			project = absPath(identity.Getenv("AMBER_PROJECT_PATH"))
		}
		input["workspacePath"] = getPath(cmd, "workspace")
		input["projectPath"] = project
		input["worktreeName"] = worktree
		return input, nil
	})
	creationFlags(newChat)
	newChat.Flags().Bool("chat", false, "Create the conversation in the Chats section instead of a workspace")
	newChat.Flags().String("workspace", "", "Existing registered workspace path")
	newChat.Flags().String("worktree", "", "Alias for --workspace")
	newChat.Flags().String("project", "", "Registered project path (default $AMBER_PROJECT_PATH with --new-worktree)")
	newChat.Flags().String("new-worktree", "", "New workspace name, created from --project")
	spawn := add(chat, "spawn [PARENT]", "Legacy alias: create a child and apply configuration before its initial prompt (prefer chat subagent or chat new)", "chat.spawn", cobra.MaximumNArgs(1), func(cmd *cobra.Command, args []string) (map[string]any, error) {
		parent := identity.Getenv("AMBER_CONVERSATION_ID")
		if len(args) > 0 {
			parent = args[0]
		}
		input, err := creationTask(cmd)
		if err != nil {
			return nil, err
		}
		project := getPath(cmd, "project")
		if parent != "" && !cmd.Flags().Changed("project") && getString(cmd, "new-worktree") == "" {
			// AMBER_PROJECT_PATH is only a default: without an explicit
			// --project a child stays in its parent's workspace.
			project = ""
		}
		input["parentId"] = parent
		input["workspacePath"] = getPath(cmd, "workspace")
		input["projectPath"] = project
		input["worktreeName"] = getString(cmd, "new-worktree")
		return input, nil
	})
	creationFlags(spawn)
	spawn.Flags().String("workspace", "", "Existing workspace path")
	spawn.Flags().String("worktree", "", "Alias for --workspace")
	spawn.Flags().String("project", identity.Getenv("AMBER_PROJECT_PATH"), "Project path")
	spawn.Flags().String("new-worktree", "", "New workspace name")
	for _, name := range []string{"send", "steer"} {
		command := &cobra.Command{Use: name + " [CHAT]", Short: "Submit a prompt to an existing conversation", Args: cobra.MaximumNArgs(1)}
		command.Flags().String("text", "", "Prompt text, @file, or @- for stdin")
		if name == "steer" {
			command.Flags().String("turn", "", "Target turn ID")
		} else {
			command.Flags().String("request-id", "", "Caller-supplied request ID")
			command.Flags().String("idempotency-key", "", "Alias for --request-id")
		}
		command.Flags().Bool("follow", false, "Observe output after submitting; disconnecting never stops generation")
		command.RunE = func(cmd *cobra.Command, args []string) error {
			input, err := chatArgs(cmd, args)
			if err != nil {
				return err
			}
			text, err := readText(getString(cmd, "text"), cmd.InOrStdin())
			if err != nil {
				return err
			}
			if text == "" {
				return errors.New("--text is required")
			}
			input["text"] = text
			input["requestId"] = getString(cmd, "request-id")
			if name == "steer" {
				input["turnId"] = getString(cmd, "turn")
			}
			value, err := dispatch(cmd, "chat."+name, input)
			if err != nil {
				return err
			}
			follow, _ := cmd.Flags().GetBool("follow")
			if !follow {
				return emit(cmd, value)
			}
			if err = writeJSON(cmd.OutOrStdout(), value, false); err != nil {
				return err
			}
			var started struct {
				ConversationID string `json:"conversationId"`
				TurnID         string `json:"turnId"`
				Cursor         string `json:"cursor"`
			}
			if err = json.Unmarshal(value, &started); err != nil {
				return err
			}
			if started.ConversationID == "" {
				started.ConversationID = input["conversationId"].(string)
			}
			return followConversation(cmd, dispatch, started.ConversationID, started.TurnID, started.Cursor)
		}
		chat.AddCommand(command)
	}
	stop := add(chat, "stop [CHAT]", "Explicitly cancel generation for a conversation", "chat.stop", cobra.MaximumNArgs(1), func(cmd *cobra.Command, args []string) (map[string]any, error) {
		input, err := chatArgs(cmd, args)
		if err != nil {
			return nil, err
		}
		input["turnId"] = getString(cmd, "turn")
		return input, nil
	})
	stop.Flags().String("turn", "", "Target turn ID")
	for _, name := range []string{"poll", "output", "watch"} {
		command := &cobra.Command{Use: name + " [CHAT]", Short: "Read conversation output with a reusable cursor", Args: cobra.MaximumNArgs(1)}
		command.Flags().String("cursor", "", "Resume after this opaque output cursor")
		command.Flags().String("turn", "", "Observe a specific turn")
		command.Flags().Int("wait-ms", 0, "Wait up to this many milliseconds for new output (maximum 30000)")
		command.Flags().Bool("follow", name == "watch", "Follow output as NDJSON until the turn completes")
		command.RunE = func(cmd *cobra.Command, args []string) error {
			input, err := chatArgs(cmd, args)
			if err != nil {
				return err
			}
			cursor := getString(cmd, "cursor")
			turn := getString(cmd, "turn")
			wait, _ := cmd.Flags().GetInt("wait-ms")
			if wait < 0 || wait > 30000 {
				return errors.New("--wait-ms must be between 0 and 30000")
			}
			follow, _ := cmd.Flags().GetBool("follow")
			if follow {
				return followConversation(cmd, dispatch, input["conversationId"].(string), turn, cursor)
			}
			input["cursor"] = cursor
			input["turnId"] = turn
			input["waitMs"] = wait
			method := name
			if method == "watch" {
				method = "poll"
			}
			value, err := dispatch(cmd, "chat."+method, input)
			if err != nil {
				return err
			}
			return emit(cmd, value)
		}
		chat.AddCommand(command)
	}
	skill := group("skill", "Load the installed desktop's agent guide")
	show := &cobra.Command{Use: "show [TOPIC]", Short: "Print the selected desktop's current guide", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		topic := ""
		if len(args) > 0 {
			topic = args[0]
		}
		value, err := dispatch(cmd, "skill.show", map[string]any{"topic": topic})
		if err != nil {
			return err
		}
		if jsonOutput {
			return emit(cmd, value)
		}
		var guide struct {
			Guide string `json:"guide"`
			Text  string `json:"text"`
		}
		if json.Unmarshal(value, &guide) == nil {
			text := guide.Guide
			if text == "" {
				text = guide.Text
			}
			if text != "" {
				_, err = fmt.Fprintln(cmd.OutOrStdout(), text)
				return err
			}
		}
		var text string
		if json.Unmarshal(value, &text) == nil {
			_, err = fmt.Fprintln(cmd.OutOrStdout(), text)
			return err
		}
		return emit(cmd, value)
	}}
	skill.AddCommand(show)
	addInstallCommands(root, skill, emit)
	kit := commandKit{Group: group, Add: add, ChatArgs: chatArgs}
	addManageCommands(kit)
	addAgentToolCommands(kit)
	addMCPCommands(kit)
	addSkillsCommands(kit)
	root.AddCommand(newAttachCommand())
	return root
}

func configFlags(cmd *cobra.Command) {
	cmd.Flags().String("input", "{}", "Configuration JSON object, @file, or @- for stdin")
	cmd.Flags().String("config", "", "Alias for --input")
	cmd.Flags().String("model", "", "Model ID from discovered options")
	cmd.Flags().String("effort", "", "Reasoning effort from discovered options")
	cmd.Flags().String("mode", "", "Agent mode ID")
}

// getPath reads a path flag as an absolute, cleaned path: the desktop
// rejects relative and ".."-containing paths.
func getPath(cmd *cobra.Command, name string) string {
	return absPath(getString(cmd, name))
}

// absPath resolves path against the working directory; empty stays empty.
func absPath(path string) string {
	if path == "" {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

func getString(cmd *cobra.Command, name string) string {
	value, _ := cmd.Flags().GetString(name)
	aliases := map[string]string{"input": "config", "workspace": "worktree", "request-id": "idempotency-key"}
	if alias := aliases[name]; alias != "" && cmd.Flags().Lookup(alias) != nil && cmd.Flags().Changed(alias) && !cmd.Flags().Changed(name) {
		value, _ = cmd.Flags().GetString(alias)
	}
	return value
}
func configuration(cmd *cobra.Command, args []string) (map[string]any, error) {
	input, err := readObject(getString(cmd, "input"), cmd.InOrStdin())
	if err != nil {
		return nil, err
	}
	if len(args) == 2 {
		if cmd.Flags().Changed("input") || cmd.Flags().Changed("config") {
			return nil, errors.New("use KEY --value-json or --input, rather than both")
		}
		raw := getString(cmd, "value-json")
		if raw == "" {
			return nil, errors.New("--value-json is required with KEY")
		}
		var value any
		if err = json.Unmarshal([]byte(raw), &value); err != nil {
			return nil, fmt.Errorf("invalid --value-json: %w", err)
		}
		input[args[1]] = value
	} else if cmd.Flags().Lookup("value-json") != nil && cmd.Flags().Changed("value-json") {
		return nil, errors.New("KEY is required with --value-json")
	}
	for key, value := range input {
		switch value.(type) {
		case string, bool:
		default:
			return nil, fmt.Errorf("configuration %q must be a string or boolean", key)
		}
	}
	return input, nil
}
func readObject(value string, stdin io.Reader) (map[string]any, error) {
	text, err := readText(value, stdin)
	if err != nil {
		return nil, err
	}
	var object map[string]any
	if err = json.Unmarshal([]byte(text), &object); err != nil {
		return nil, fmt.Errorf("invalid JSON object: %w", err)
	}
	if object == nil {
		return nil, errors.New("input must be a JSON object")
	}
	return object, nil
}
func readText(value string, stdin io.Reader) (string, error) {
	if strings.HasPrefix(value, "@@") {
		return strings.TrimPrefix(value, "@"), nil
	}
	if value == "@-" || value == "-" {
		data, err := io.ReadAll(io.LimitReader(stdin, maxFrameBytes+1))
		if len(data) > maxFrameBytes {
			return "", errors.New("input exceeds 1 MiB")
		}
		return string(data), err
	}
	if strings.HasPrefix(value, "@") {
		data, err := os.ReadFile(strings.TrimPrefix(value, "@"))
		if len(data) > maxFrameBytes {
			return "", errors.New("input exceeds 1 MiB")
		}
		return string(data), err
	}
	return value, nil
}
func writeJSON(writer io.Writer, value json.RawMessage, pretty bool) error {
	encoder := json.NewEncoder(writer)
	encoder.SetEscapeHTML(false)
	if pretty {
		encoder.SetIndent("", "  ")
	}
	return encoder.Encode(value)
}
func followConversation(cmd *cobra.Command, dispatch func(*cobra.Command, string, map[string]any) (json.RawMessage, error), conversationID, turnID, cursor string) error {
	retries := 0
	previousWaiting := ""
	for {
		value, err := dispatch(cmd, "chat.poll", map[string]any{"conversationId": conversationID, "turnId": turnID, "cursor": cursor, "waitMs": 30000})
		if err != nil {
			// Polling is read-only. Retry a dropped reader from the last emitted
			// cursor, never resubmitting a prompt or hiding prolonged failure.
			if retries < 3 && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)) {
				timer := time.NewTimer(100 * time.Millisecond << retries)
				retries++
				select {
				case <-cmd.Context().Done():
					timer.Stop()
					return cmd.Context().Err()
				case <-timer.C:
					continue
				}
			}
			return err
		}
		retries = 0
		var page struct {
			Cursor        string `json:"cursor"`
			NextCursor    string `json:"nextCursor"`
			TurnActive    bool   `json:"turnActive"`
			HasMore       bool   `json:"hasMore"`
			ResetRequired bool   `json:"resetRequired"`
			Terminal      bool   `json:"terminal"`
			Status        string `json:"status"`
			Error         string `json:"error"`
		}
		if err = json.Unmarshal(value, &page); err != nil {
			return err
		}
		if page.Status != "waiting_for_input" || string(value) != previousWaiting {
			if err = writeJSON(cmd.OutOrStdout(), value, false); err != nil {
				return err
			}
		}
		previousWaiting = ""
		if page.Status == "waiting_for_input" {
			previousWaiting = string(value)
		}
		if page.ResetRequired {
			return errors.New("output cursor expired; retained output is incomplete; inspect chat snapshot and the desktop transcript")
		}
		if page.NextCursor != "" {
			cursor = page.NextCursor
		} else {
			cursor = page.Cursor
		}
		if !page.HasMore && page.Status != "waiting_for_input" && (page.Terminal || !page.TurnActive) {
			switch page.Status {
			case "completed":
				return nil
			case "failed", "cancelled", "interrupted":
				if page.Error != "" {
					return fmt.Errorf("turn %s: %s", page.Status, page.Error)
				}
				return fmt.Errorf("turn %s", page.Status)
			default:
				return fmt.Errorf("no completed turn observed (status %q)", page.Status)
			}
		}
		// Pending interactions return immediately so polling callers can act.
		// A streaming reader should not flood stdout while waiting for a person.
		delay := 50 * time.Millisecond
		if page.Status == "waiting_for_input" {
			delay = 5 * time.Second
		}
		timer := time.NewTimer(delay)
		select {
		case <-cmd.Context().Done():
			timer.Stop()
			return cmd.Context().Err()
		case <-timer.C:
		}
	}
}
