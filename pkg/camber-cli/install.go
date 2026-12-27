package cambercli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

const skillMarker = "<!-- Installed by amber skill setup. -->"
const legacySkillMarker = "<!-- Installed by camber skill setup. -->"
const skillStub = "---\nname: amber\ndescription: Control the running Amber desktop, including agent configuration, conversations, projects, and workspaces.\n---\n\n" + skillMarker + "\n\n" +
	"Run `amber skill show` and follow the guide it prints.\n" +
	"Use `amber <command> --help` for task-specific details.\n" +
	"When asked to create a workspace for a task, start the task in its own conversation with `chat new --project ROOT --new-worktree NAME --text TASK`. If the workspace already exists, continue the conversation for that task or start one with `chat new --workspace PATH --text TASK`. Leave the work to that conversation.\n" +
	"Use `worktrees create` for setup alone and `chat subagent` for a sub-task in your current workspace (nested under and archived with you).\n" +
	"Set `CAMBER_CALLER_TOKEN` to the `callerToken` from your Amber host context in the environment of each individual invocation of `chat subagent`, `chat new`, `chat config set`, `chat send` and `chat steer`; permission-bypass modes, and prompting a conversation in one, require it. Keep it private.\n" +
	"If the guide cannot load, run `amber status --json` and `amber --help`.\n"

func addInstallCommands(root, skill *cobra.Command, emit func(*cobra.Command, json.RawMessage) error) {
	cli := &cobra.Command{Use: "cli", Short: "Manage the native command entrypoint"}
	root.AddCommand(cli)
	install := &cobra.Command{Use: "install", Short: "Link this executable into a directory on PATH", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		directory := getString(cmd, "directory")
		if directory == "" {
			return errors.New("--directory is required; choose a directory on your PATH")
		}
		executable, err := os.Executable()
		if err != nil {
			return err
		}
		executable, err = filepath.EvalSymlinks(executable)
		if err != nil {
			return err
		}
		path, err := installLink(directory, executable, cmd.Root().Name())
		if err != nil {
			return err
		}
		data, _ := json.Marshal(map[string]any{"path": path, "executable": executable})
		return emit(cmd, data)
	}}
	install.Flags().String("directory", "", "Directory on PATH in which to install the command link")
	cli.AddCommand(install)
	for _, action := range []string{"setup", "status", "remove"} {
		command := &cobra.Command{Use: action, Short: action + " the tiny Amber agent skill", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
			directory, err := skillDirectory(cmd)
			if err != nil {
				return err
			}
			path := filepath.Join(directory, "SKILL.md")
			content, readErr := os.ReadFile(path)
			owned := readErr == nil && (strings.Contains(string(content), skillMarker) || strings.Contains(string(content), legacySkillMarker))
			installed := readErr == nil
			switch action {
			case "setup":
				if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
					return readErr
				}
				if installed && !owned {
					return fmt.Errorf("refusing to replace an existing user-owned skill: %s", path)
				}
				if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
					return fmt.Errorf("refusing to replace a symlink: %s", path)
				}
				if err = os.MkdirAll(directory, 0755); err != nil {
					return err
				}
				if err = os.WriteFile(path, []byte(skillStub), 0644); err != nil {
					return err
				}
				installed = true
				owned = true
			case "remove":
				if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
					return readErr
				}
				if installed && !owned {
					return fmt.Errorf("refusing to remove a user-owned skill: %s", path)
				}
				if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
					return fmt.Errorf("refusing to remove a symlink: %s", path)
				}
				if owned {
					if err = os.Remove(path); err != nil {
						return err
					}
					_ = os.Remove(directory)
				}
				installed = false
				owned = false
			case "status":
				if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
					return readErr
				}
			}
			data, _ := json.Marshal(map[string]any{"path": path, "installed": installed, "owned": owned})
			return emit(cmd, data)
		}}
		command.Flags().String("directory", "", "Exact skill directory (overrides --agent and --scope)")
		command.Flags().String("agent", "shared", "Skill host: shared, codex, or claude")
		command.Flags().String("scope", "user", "Installation scope: user or project")
		skill.AddCommand(command)
	}
}

func installLink(directory, executable, name string) (string, error) {
	executable, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return "", err
	}
	absolute, err := filepath.Abs(directory)
	if err != nil {
		return "", err
	}
	path := filepath.Join(absolute, name)
	if path == executable {
		return path, nil
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink == 0 {
			return "", fmt.Errorf("refusing to replace existing file: %s", path)
		}
		target, err := filepath.EvalSymlinks(path)
		if err != nil {
			return "", fmt.Errorf("existing %s link cannot be verified: %w", name, err)
		}
		if target != executable {
			return "", fmt.Errorf("refusing to replace a link to a different executable: %s", path)
		}
		return path, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err = os.MkdirAll(absolute, 0755); err != nil {
		return "", err
	}
	if err = os.Symlink(executable, path); err != nil {
		return "", err
	}
	return path, nil
}
func skillDirectory(cmd *cobra.Command) (string, error) {
	if directory := getString(cmd, "directory"); directory != "" {
		return filepath.Abs(directory)
	}
	agent := getString(cmd, "agent")
	folder := ""
	switch agent {
	case "shared":
		folder = ".agents"
	case "codex":
		folder = ".codex"
	case "claude":
		folder = ".claude"
	default:
		return "", fmt.Errorf("unsupported skill host %q; choose shared, codex, or claude", agent)
	}
	scope := getString(cmd, "scope")
	var root string
	var err error
	switch scope {
	case "user":
		root, err = os.UserHomeDir()
	case "project":
		root, err = os.Getwd()
	default:
		return "", fmt.Errorf("unsupported skill scope %q; choose user or project", scope)
	}
	if err != nil {
		return "", err
	}
	return filepath.Join(root, folder, "skills", "amber"), nil
}
