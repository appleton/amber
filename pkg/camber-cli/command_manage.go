package cambercli

import (
	"fmt"

	"github.com/spf13/cobra"
)

// chatWorkspace is the workspacePath of the desktop's Chats section.
const chatWorkspace = "CHAT"

// Conversation, project and worktree management commands. Each dispatches an
// action that runs the same code as the matching desktop operation.
func addManageCommands(kit commandKit) {
	chat := kit.Group("chat", "Create, configure, and observe conversations")
	for _, spec := range []struct{ name, summary string }{
		{"archive", "Archive a conversation and the sub-agents shown under it, as the sidebar does (cancels a running turn)"},
		{"restore", "Restore an archived conversation"},
		{"open", "Focus the desktop window and select the conversation"},
	} {
		kit.Add(chat, spec.name+" [CHAT]", spec.summary, "chat."+spec.name, cobra.MaximumNArgs(1), kit.ChatArgs)
	}
	kit.Add(chat, "rename CHAT NAME", "Rename a conversation as the desktop does", "chat.rename", cobra.ExactArgs(2), func(cmd *cobra.Command, args []string) (map[string]any, error) {
		return map[string]any{"conversationId": args[0], "name": args[1]}, nil
	})
	deleteChat := kit.Add(chat, "delete CHAT", "Permanently delete a conversation and its agent session (requires --yes)", "chat.delete", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) (map[string]any, error) {
		if yes, _ := cmd.Flags().GetBool("yes"); !yes {
			return nil, fmt.Errorf("chat delete permanently deletes conversation %s and its agent session; pass --yes to confirm, or use chat archive to keep it restorable", args[0])
		}
		return map[string]any{"conversationId": args[0], "confirm": true}, nil
	})
	deleteChat.Flags().Bool("yes", false, "Confirm permanent deletion")

	projects := kit.Group("projects", "Discover projects")
	kit.Add(projects, "add PATH", "Register a folder as a project, as the desktop's Add Project does", "projects.add", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) (map[string]any, error) {
		return map[string]any{"projectPath": absPath(args[0])}, nil
	})
	kit.Add(projects, "remove PATH", "Unregister a project as the desktop sidebar does (files stay on disk)", "projects.remove", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) (map[string]any, error) {
		return map[string]any{"projectPath": absPath(args[0])}, nil
	})

	worktrees := kit.Group("worktrees", "Inspect and manage project workspaces")
	kit.Add(worktrees, "rename PATH NAME", "Rename a workspace's display name and its helper-created, unpublished branch (directory unchanged; no repo hooks run)", "worktrees.rename", cobra.ExactArgs(2), func(cmd *cobra.Command, args []string) (map[string]any, error) {
		return map[string]any{"workspacePath": absPath(args[0]), "name": args[1]}, nil
	})
}
