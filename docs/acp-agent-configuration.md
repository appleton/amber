# Configure agents

Amber uses `assistant-v2.json` to configure local providers, custom
[Agent Client Protocol (ACP)](https://agentclientprotocol.com) agents and
defaults for registry-managed agents.

Registry agents are installed and managed from **Settings >
Agents**. Edit `assistant-v2.json` when you need to run a custom executable,
such as a development build of an agent.

## Configuration file

Amber uses `~/.config/amber/assistant-v2.json`, or
`$XDG_CONFIG_HOME/amber/assistant-v2.json` when `XDG_CONFIG_HOME` is nonempty.
Existing `poolside` config is migrated once, with a compatibility link for older
clients. See [configuration paths](./amber-rebrand.md#configuration-paths) for
conflict handling and recovery. Set `CAMBER_ASSISTANT_CONFIG_PATH` to use an
explicit file path instead.

New configuration files include the published
[JSON Schema](../schemas/assistant/v2.json):

```json
{
  "$schema": "https://raw.githubusercontent.com/appleton/amber/main/schemas/assistant/v2.json",
  "agent_servers": {}
}
```

The `$schema` field gives compatible editors validation, field descriptions,
and completion. The schema validates documented fields but accepts unknown
fields for compatibility with future Amber versions and other ACP clients.
`assistant-v2.json` is strict JSON and does not support comments.

## Claude Code and Codex

Amber looks for the local [Claude Code CLI](https://code.claude.com/docs/en/setup)
and [Codex CLI](https://developers.openai.com/codex/cli/) at desktop startup
and when refreshing the agent list. Installed CLIs appear automatically.
**Settings > Agents > Local agents** shows a setup guide only when a CLI is
missing. Return to the panel after installation to check again. Removing a
CLI hides it from the picker and preserves its chats and settings for a
future reinstall. Amber never runs an installer for these entries.
The standalone remote daemon uses its configured entries.

Entries with `"type": "native"` run the provider CLI directly. Claude Code uses bidirectional streaming JSON. Codex uses
[app-server](https://developers.openai.com/codex/app-server/) over standard
input and output. Amber’s helper translates both into its internal ACP
conversation interface. No registry adapter or separate Node installation
is needed by Amber for these connections.

The CLI checks its own account. A signed-out user can start login from chat.
The CLI’s normal profile, hooks, workspace settings and MCP servers apply to
real conversations. Chats and attached context may appear in the CLI’s local
history. A custom API endpoint or API key in the environment can change the
account or billing method. Amber does not copy provider credential files.

### Use a different Codex profile

This example uses a separate entry and an existing profile. Replace the
absolute paths with the paths on the agent host. Keep the same entry key to use an existing chat with its original profile.

```json
{
  "$schema": "https://raw.githubusercontent.com/appleton/amber/main/schemas/assistant/v2.json",
  "agent_servers": {
    "codex-native": {
      "type": "native",
      "command": "codex",
      "env": {
        "CODEX_HOME": "/Users/me/.codex-work",
        "CODEX_PATH": "/Users/me/.local/bin/codex"
      }
    }
  },
  "default_agent_server": "codex-native"
}
```

Use `command` equal to `claude` with `CLAUDE_CONFIG_DIR` and optionally
`CLAUDE_PATH` for Claude Code. Omit the executable override for normal PATH
lookup. An explicit path must be absolute and executable. Amber ignores
relative PATH entries for discovery. It also checks `~/.local/bin`, common
macOS installation directories and the Codex app’s bundled CLI. Native
entries do not take adapter arguments or binary distributions.

### Existing installations

On the first desktop launch, Amber copies `assistant.json` to
`assistant-v2.json` if the latter does not exist. It leaves the original
file for older versions. The two files do not synchronize. A custom path
named `assistant.json` uses the same sibling file convention. Other explicit
filenames select that file directly.

Amber switches recognized Claude and Codex adapters in place in the new
config, including the versioned Codex npx command. It keeps the keys
`claude-acp` and `codex-acp`, environment overrides, defaults and pins. Only
options supported by the CLI apply. Arbitrary wrappers stay separate.
Fresh installs may use the keys `claude-native` and `codex-native`.
If a preview build created two entries for the same CLI and environment,
Amber records the merge so chats using either key still open. If a separate
profile becomes unavailable, restore it to continue its chats. Amber won’t
redirect them to another account.

Both versions share the chat database. Existing chats keep their agent and
session IDs. Opening a chat asks the CLI to resume that session in the
configured profile. If the provider cannot resume, restore its history or
select the original profile and retry. Amber does not silently start a new
session. An older version may be unable to open sessions created by newer
CLIs. Keeping the old config does not back up chats or provider history.

Set `AMBER_NATIVE_PROVIDERS=0` before startup to use the original configuration
and skip discovery.

### Differences from a provider app

Each open native session runs its own CLI process. Resume uses Amber’s event
log and the corresponding CLI session ID. Removing CLI history or changing
the profile or project path can prevent resume. Amber can load history from
the provider for an existing chat. It does not import unrelated CLI chats.
Provider-side listing, deletion, forking and Claude title changes are
unavailable in these drivers.

[Codex approval decisions](https://developers.openai.com/codex/app-server/)
and [Claude permission suggestions](https://code.claude.com/docs/en/agent-sdk/user-input)
come from the CLI. Change Codex permissions between turns. A session grant
expires with the CLI process, including when Amber restarts an idle process
to refresh MCP connectors. A saved rule can affect other tools using the
same profile. Only select a persistent option after reviewing its rule and
destination. Unsupported requests and unknown responses grant nothing.

Amber presents the settings it can map from each CLI. Model, speed, effort,
mode, quota and usage reporting depend on the CLI version and account.
Claude starts in manual permission mode before explicit Amber selections
apply. A provider can reject an option under managed policy. Use the
provider CLI for client-only commands, advanced permission profiles and
MCP management. Some slash commands pass through as text. Background
agents, subagent transcripts, goals, plan transitions and tool diffs may
have less detail in Amber. Text and images work in both drivers. Claude
also accepts PDFs. Codex accepts stdio and HTTP MCP connections, Claude
also accepts SSE. Some interactive forms, including secret inputs, are
unavailable. Update the CLI if it rejects a required flag or protocol call.

## Add a custom agent

Add an entry to `agent_servers`. The entry's key is the name shown in Amber.

```json
{
  "$schema": "https://raw.githubusercontent.com/appleton/amber/main/schemas/assistant/v2.json",
  "agent_servers": {
    "my-agent": {
      "type": "custom",
      "command": "my-agent",
      "args": ["acp"]
    }
  }
}
```

`command` may be an executable name found on `PATH` or an absolute path.
Amber starts it directly and passes every `args` item verbatim; it does not
interpret shell syntax. If the agent requires a shell command, invoke the shell
explicitly:

```json
{
  "$schema": "https://raw.githubusercontent.com/appleton/amber/main/schemas/assistant/v2.json",
  "agent_servers": {
    "agent-from-source": {
      "type": "custom",
      "command": "bash",
      "args": [
        "-lc",
        "cd /path/to/agent && exec ./run-agent acp"
      ]
    }
  }
}
```

### Run a development build of an agent

Give a development executable its own name so it can coexist with an installed
registry agent:

```json
{
  "$schema": "https://raw.githubusercontent.com/appleton/amber/main/schemas/assistant/v2.json",
  "agent_servers": {
    "my-agent-dev": {
      "type": "custom",
      "command": "/Users/me/projects/my-agent/bin/agent",
      "args": ["acp"]
    }
  },
  "default_agent_server": "my-agent-dev"
}
```

## Configure a registry agent

Install and remove registry agents from **Settings > Agents**. An
`assistant-v2.json` registry entry stores only the agent type and optional default
configuration; Amber manages its command and distribution separately.

```json
{
  "$schema": "https://raw.githubusercontent.com/appleton/amber/main/schemas/assistant/v2.json",
  "agent_servers": {
    "claude-acp": {
      "type": "registry",
      "default_config_options": {
        "mode": "auto",
        "model": "claude-sonnet"
      }
    }
  }
}
```

Do not copy registry distribution fields such as `command` or `binary` into a
registry entry. Install the agent through the UI instead.

## Fields

| Field | Type | Behavior |
| --- | --- | --- |
| `agent_servers` | object | Maps agent IDs to configurations. |
| `default_agent_server` | string | Selects the agent for new conversations. Set this to the ID of your chosen agent. |
| `type` | `native`, `custom` or `registry` | `native` runs the provider CLI, `custom` starts your ACP command and `registry` uses a UI-managed registry installation. A custom entry may omit `type`. |
| `command` | string | Executable name or path for a custom agent. Use `claude` or `codex` for a native agent. |
| `args` | string array | Arguments passed verbatim to the custom agent. |
| `env` | string map | Variables added to the agent process environment. |
| `default_config_options` | string map | Agent-defined select option IDs and values used as defaults for new sessions. |

`default_config_options` is agent-specific. Amber applies a value only when
the agent advertises a matching select option and valid value. Use the option
IDs and values shown by that agent in the conversation controls.

For inherited defaults and legacy agent aliases, see the
[compatibility notes](./amber-rebrand.md).

## Environment variables and secrets

Values in `env` are stored as plain text in `assistant-v2.json`. Do not store API
keys, tokens, or other secrets there. Prefer an agent's login flow, inherited
environment, or Amber's connector and secret-management UI.

## Apply changes

After editing `assistant-v2.json` manually, restart Amber so the
agent picker and running subprocesses use the new configuration.

Changes made through Amber's settings controls stop the affected subprocess
automatically.

Malformed JSON does not prevent Amber from starting. Amber
continues with the last loaded agent configuration and shows an error above the
conversation composer. Fix the file, then select **Retry** in that banner.

## Troubleshooting

- Use a JSON-aware editor with the `$schema` field enabled for completion and
  validation of documented fields. Unknown fields are intentionally accepted.
- Fields used by other ACP clients are not necessarily supported. For example,
  Amber ignores Zed's `favorite_config_option_values`, but the schema accepts
  it for compatibility.
- Use a distinct name such as `my-agent-dev` for a development build.
- If an executable is not found, use its absolute path.
