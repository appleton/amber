# Install and run a remote helper

Run the daemon as the account that owns the workspaces. A paired desktop is trusted
as that user. It can read files, run agents, and obtain interactive PTYs. The
daemon owns the event log and provider processes. A viewer can disconnect during
a turn and resume from its last applied event. Handoffs and child conversations
use the same helper, its local control socket, and its configured agents.

## Install

### Install a release on Linux

Release binaries support amd64 (`x86_64`) and arm64 (`aarch64`) Linux with
glibc 2.31 or newer. Musl-based systems such as Alpine and systems with a
nonstandard glibc loader such as NixOS are unsupported.

Choose an exact release tag that has Linux assets and download both archives
and their checksums into an empty directory. Replace `helper/vX.Y.Z` with the
tag and change `amd64` to `arm64` for an arm64 host.

```sh
tag=helper/vX.Y.Z
arch=amd64
gh release download "$tag" -R appleton/amber \
  -p "amber-helper-linux-$arch.tar.gz" -p "amber-helper-linux-$arch.checksum" \
  -p "amber-cli-linux-$arch.tar.gz" -p "amber-cli-linux-$arch.checksum"
```

To download the same files over HTTPS using `curl`, set `tag` and `arch` as above.

```sh
base_url="https://github.com/appleton/camber/releases/download/$tag"
for binary in amber-helper amber-cli; do
  curl -fLO "$base_url/$binary-linux-$arch.tar.gz" || exit 1
  curl -fLO "$base_url/$binary-linux-$arch.checksum" || exit 1
done
```

Verify the SHA-256 checksums and GitHub build provenance before installing.

```sh
helper="amber-helper-linux-$arch"
cli="amber-cli-linux-$arch"
sha256sum -c "$helper.checksum" "$cli.checksum" &&
  gh attestation verify "$helper.tar.gz" -R appleton/amber &&
  gh attestation verify "$cli.tar.gz" -R appleton/amber &&
  tar -xzf "$helper.tar.gz" && tar -xzf "$cli.tar.gz" &&
  mkdir -p "$HOME/.local/bin" &&
  install -m 0755 "$helper" "$HOME/.local/bin/amber-helper" &&
  install -m 0755 "$cli" "$HOME/.local/bin/amber"
```

### Build from source

Use the repository's pinned Go toolchain, a native C compiler and SQLite FTS5 on
Linux or macOS. These commands build the helper and the CLI that agents use to
create subagents. The helper embeds the SQLite driver. Run them at the repository
root. Copy the resulting binaries to the matching server OS and architecture.
On Linux build on the target distribution or a compatible glibc baseline.

```sh
mkdir -p "$HOME/.local/bin"
CGO_ENABLED=1 go build -tags=fts5 -o "$HOME/.local/bin/amber-helper" ./cmd/amber-helper
CGO_ENABLED=1 go build -tags=fts5 -o "$HOME/.local/bin/amber" ./cmd/amber
```

On a second Mac of matching architecture you can also copy both signed binaries from an installed app bundle. For example, from the viewing Mac:

```sh
ssh server 'mkdir -p "$HOME/.local/bin"'
scp "/Applications/Amber.app/Contents/MacOS/amber-helper" "/Applications/Amber.app/Contents/MacOS/amber" server:.local/bin/
```

Modern scp uses SFTP. Quote the whole remote argument in your local shell if it contains spaces, for example `'server:Library/Application Support/Camber Helper Daemon/assistant.json'`. SFTP takes the path literally, including any backslashes.

### Prepare the service account

Put both binaries, Git, and the agent runtimes on the service's PATH. Provision
Tailscale on both machines, enable MagicDNS and HTTPS certificates for the
tailnet, and give the server account permission to run `tailscale cert`.
The tailnet policy must allow the client to reach TCP port 8737 on the server.

```sh
amber-helper daemon init
```

Edit the generated assistant.json as described below. Start the Linux user service or the recommended macOS LaunchAgent. For a foreground run use `amber-helper daemon`.

By default the daemon binds the address from `tailscale ip -4`, obtains the
MagicDNS certificate through the Tailscale CLI and checks it periodically on TLS
handshakes. Startup fails if it cannot bind or obtain that certificate. Use
`--listen :9876` to change the port or `--listen 100.x.y.z:9876` to require a
specific address. Use the complete MagicDNS name ending in `.ts.net` in the client's HTTPS origin. A `.local` name or raw Tailscale IP fails TLS hostname verification.

## Enrol a window

With the daemon running, execute `amber-helper daemon code` on the server.
Enter the server's HTTPS origin and the printed eight-character code on the
viewing Mac. Each code expires after five minutes and is consumed when one
device enrols. To see device IDs run `amber-helper daemon devices`. Run
`amber-helper daemon revoke DEVICE_ID` to invalidate a credential and
disconnect that device, including its other windows. A disconnected profile
needs a new code after revocation. The operator commands reach only the
profile's same-user Unix socket.

## Profile and agents

Linux defaults to `$XDG_STATE_HOME/camber-helper-daemon`, falling back to
`~/.local/state/camber-helper-daemon`. macOS uses
`~/Library/Application Support/Camber Helper Daemon`. Use
`--state-dir /absolute/private/path` on the daemon **and** its operator
commands to select a different profile. An existing directory must belong
to the service account and have permissions 0700. Use a local filesystem
supporting SQLite WAL, Unix sockets and file locks. Keep the absolute path
short enough for `control/cli.sock` to fit the platform's Unix socket limit.

The profile contains the conversation database, approval keys, device-token
hashes, local TLS keys, machine settings and connector secrets. Back it up as
a unit while stopped, including the files in project-less chats. Each new
project-less chat works in `<profile>/state/poolside/chats/<sha256>`, where
the lowercase hexadecimal hash is derived from its conversation ID. Archive
keeps the directory. Deleting the chat removes its managed directory. Older
chats rooted at the service account’s home or `/` keep their original cwd.
Store tests and production in separate profiles.
For the server-local CLI, set `CAMBER_CONTROL_DIR` to `<profile>/control`.
Provider processes inherit it. The local dispatcher verifies the caller's
live conversation proof for permission-bypass operations.

Start with the fresh server configuration created by `amber-helper daemon init`. Copying a desktop assistant.json can leave invalid executable paths, arguments and environment settings such as CODEX_HOME. Set each path for the service account on this machine. Use `--agent-config /absolute/path/assistant.json` for an alternative file. A minimal custom agent entry looks like

```json
{
  "agent_servers": {
    "my-agent": {
      "type": "custom",
      "command": "/absolute/path/to/acp-agent",
      "args": []
    }
  }
}
```

Install a real ACP-speaking executable at the configured path. Its files,
authentication state, environment and working directories are on the server.
Device-code login progress goes to the initiating socket. For a terminal-based
provider login use a server PTY. Helper-initiated browser MCP sign-in and
desktop-only window actions return an unsupported error. Pending provider
permission and elicitation requests stay in the durable conversation until
answered or settled. Native dialogs, clipboard and notifications belong to
the viewing machine. CLI focus and authorized desktop project-removal
callbacks return an unsupported error in this profile.

In a remote window, choose **Sign in to Claude** or **Sign in with device code** for Codex. The bottom terminal runs the provider CLI with the configured server agent’s environment. Claude and modern Codex adapters bundle this CLI. For the legacy Zed Codex adapter, install the standalone `codex` executable on the server agent’s PATH. Click its verification URL to open the browser on the viewing Mac. Enter a device code on the provider page if requested. If the provider returns a code to paste, paste it into the login terminal and press Return. Select **I'm logged in** to verify the credential with the server agent. Only the initiating connection gets this terminal. If the connection closes during login, start the sign-in again.

For Claude, use an adapter bundling Claude Code 2.1.126 or newer for pasted OAuth codes over SSH. If the terminal never offers to accept a code, update the adapter or use the token route below. [Claude Code remote-login fix](https://github.com/anthropics/claude-code/issues/49393)

Codex uses the server account's configured credential store and CODEX_HOME. For a service without a usable keyring, select file storage with `cli_auth_credentials_store = "file"` in that server user's Codex config.toml and protect the directory. For Claude on macOS see the login keychain and token instructions below.

To check agent discovery on the server:

```sh
export CAMBER_CONTROL_DIR="$profile/control"  # profile is the daemon's absolute state directory
amber agents runtimes
amber agents list --json
```

In the desktop, add a **server** project and choose the configured agent in
that project's new-conversation composer. A successful first turn verifies the
service PATH, project permissions and provider login together. The server CLI
also supports registry installs and agent configuration subject to the ordinary
caller-token checks. [Agent management commands](../amber-cli.md#agents-connectors-skills-and-models)

## Linux user service

```sh
mkdir -p ~/.config/systemd/user
install -m 0644 packaging/remote-helper/amber-helper.service ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now amber-helper.service
journalctl --user -u amber-helper.service
```

Set PATH or replace ExecStart in a systemd user override if the binaries,
profile or agent configuration use different paths. For operation across
logouts, arrange user lingering with the machine's administrator.

## macOS launch agent

Use the supplied LaunchAgent in the logged-in service user's Aqua session on macOS. Claude Code can keep its login in that user's login keychain. A daemon launched from SSH or with a locked keychain can see Claude as signed out. Recent Claude Code versions can fall back to a mode-0600 credentials file when the keychain rejects a write. The fallback depends on the installed version. [Claude credential storage](https://code.claude.com/docs/en/authentication#credential-management)

Install and bootstrap the plist below while the service user is logged in. For a foreground launch, run `security unlock-keychain` in the launching shell first. Alternatively, run `claude setup-token` and set `CLAUDE_CODE_OAUTH_TOKEN` in the Claude agent's `env` in the private server assistant.json. Keep this file private and use mode 0600.

If the login terminal completes but Claude still reports signed out, the daemon may lack access to the login keychain where Claude saved the credential. Use the LaunchAgent or unlock that keychain, or supply the token above and choose **I'm logged in** again.

The plist uses an absolute helper path and explicitly sets the service PATH:

```sh
mkdir -p ~/Library/LaunchAgents
plist="$HOME/Library/LaunchAgents/com.amber.helper-daemon.plist"
install -m 0644 packaging/remote-helper/com.amber.helper-daemon.plist "$plist"
/usr/bin/plutil -replace ProgramArguments.0 -string "$HOME/.local/bin/amber-helper" "$plist"
/usr/bin/plutil -replace EnvironmentVariables.PATH -string "$HOME/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin" "$plist"
launchctl bootstrap "gui/$(id -u)" "$plist"
launchctl print "gui/$(id -u)/com.amber.helper-daemon"
```

## Loopback TLS

```sh
profile=$(mktemp -d)
amber-helper daemon --state-dir "$profile" --tailscale=false --listen 127.0.0.1:18737
```

Use `https://127.0.0.1:18737` and trust the public root
`$profile/remote-access-ca.pem` in the test client's TLS trust store. Transfer
the public certificate through a trusted channel. The CA private key stays in
the profile. Certificate and hostname verification remain enabled. For the
client exchange and reconnect sequence see [the transport contract](CONTRACT.md).

## Connect from the desktop

On a viewing Mac running macOS 14 or later, open **Hosts** in the sidebar (or choose **File → Open Remote Server…**, which opens the same page). **Add Remote Host…** sets a server up over SSH: it installs or reuses the helper, starts the daemon, checks it and pairs this Mac, so a server you installed by hand is detected and paired the same way. Choose **Tailscale** for the default Tailscale mode or **SSH tunnel** for loopback mode reached through an SSH port forward. **Connect** on a host's card opens a window on it; the window uses that server for projects, terminals, agents and conversations, and **Connect** again opens another. Click a card to rename it, change its icon, or **Delete Host…**, which closes that host's windows and removes its device credential from the Mac's Keychain. Use the server's revoke command to invalidate a credential on a lost Mac.

The Files tab starts at the conversation's server working directory. It follows relative and absolute symlinks whose targets resolve inside the selected tree. Writes require a regular file at the final path component. Open the target as a separate server project if needed.

Interactive terminals start the server account's login shell in the selected working directory, with its normal user configuration and login PATH. The account database selects the shell, with SHELL as a fallback. While the remote connection is down the composer keeps its draft and disables Send. Reconnect and submit the draft when ready.

## Secret storage

The daemon sets `CAMBER_SECRET_STORE_DIR` to its profile’s `secrets` directory before loading handlers. Connector credentials and named secrets use an AES-256-GCM encrypted file, `credentials.enc`, and an adjacent random key, `store.key`. The directory is mode 0700 and the files are mode 0600. Back up both together and protect the backup as a credential. Access to both permits decryption. Revocable device credentials use a separate server-side hash store. Desktop sidecars keep their existing OS keyring. Provider CLIs can also maintain their own authentication files under the service account’s home.

## Upgrading from camber-helper

Let active turns finish before stopping the old daemon. On Linux run
`systemctl --user disable --now camber-helper.service`. On macOS run
`launchctl bootout "gui/$(id -u)/com.camber.helper-daemon"` and remove the old
`~/Library/LaunchAgents/com.camber.helper-daemon.plist`. Install the new binary
and service or LaunchAgent using the instructions above. Use the same service
account and state directory to retain conversations, configuration, and pairings.

Setting a host up again from the desktop's Hosts page does this for you. It
stops the old service or background daemon, installs `amber-helper` and
`amber`, and starts the new service on the same state directory. It leaves the
old binaries in `~/.local/bin`.

## Upgrade and uninstall

On Linux stop the service with `systemctl --user stop amber-helper.service`. On macOS run `launchctl bootout "gui/$(id -u)/com.amber.helper-daemon"`. Allow active turns to finish before stopping. Back up the stopped profile, including SQLite sidecars, key material, enrolments and agent configuration. Back up provider-managed session data separately. Build replacement binaries for that machine, install both to the paths in the service definition, then start the Linux service or repeat the launchd bootstrap command. Open an existing conversation from the desktop and verify that it resumes. Restore the matched profile backup and binaries together if rolling back across a database migration.

To uninstall, revoke enrolled devices while the daemon is running. On Linux run `systemctl --user disable --now amber-helper.service`, remove its unit file from `~/.config/systemd/user`, then run `systemctl --user daemon-reload`. On macOS boot out the launch agent and remove its plist from `~/Library/LaunchAgents`. Remove the installed binaries if they are dedicated to this service. Retain the stopped profile for recovery, or delete that specific daemon profile to erase its conversations, managed chat directories and keys. Forget the server on the viewing Macs.

## Verify on a real tailnet

1. Enrol both machines in the tailnet. In the admin console’s DNS page enable MagicDNS and HTTPS certificates, acknowledging the public certificate-transparency entry for the machine’s fully qualified DNS name. Permit the viewing Mac to reach TCP 8737 on the server. [Tailscale HTTPS setup](https://tailscale.com/docs/how-to/set-up-https-certificates)
2. As the **service account**, run `tailscale ip -4` and `tailscale status --json`. Record the IPv4 address and `Self.DNSName`. Set `fqdn` in each shell to that full name without its trailing dot. Check issuance permissions with `tailscale cert --cert-file - --key-file - "$fqdn" >/dev/null`. Keep stdout redirected because it contains the private key. Resolve any local tailscaled permissions before starting the service.
3. Start the service in its default Tailscale mode. On the viewing Mac run `tailscale ping "$fqdn"` and `curl -sS -o /dev/null -w '%{http_code}\n' "https://$fqdn:8737/api/me"`. Expect an unauthenticated 401 over fully validated TLS. Use the full hostname in the desktop origin.
4. Run `amber-helper daemon code` on the server. Enrol the Mac, open a server project, send a prompt, answer its permission request, and verify a terminal’s `hostname`. Open a local window and check its projects separately. Restart the service and reopen the transcript. The profile should reconnect without another code.
5. On the server run `amber-helper daemon devices`, then `amber-helper daemon revoke DEVICE_ID` for the test enrolment. Confirm the window disconnects and the saved profile cannot reconnect. Forget the profile on the viewing Mac.
6. Inspect the served leaf with `openssl s_client -connect "$fqdn:8737" -servername "$fqdn" </dev/null 2>/dev/null | openssl x509 -noout -subject -dates -serial`. Repeat near expiry after a fresh handshake. The daemon checks at most hourly while the certificate is healthy and requests a new certificate inside its final 24 hours. Compare serial and expiry and reconnect with normal hostname verification enabled.

## Diagnose a server

`amber-helper daemon doctor` prints what the daemon will use for the service
account: the resolved login shell and how it was found, the shell and arguments a
new terminal runs, HOME, the XDG directories and PATH source as a terminal sees
them, whether the login keychain is readable, and each configured agent's
resolved command. Pass `--state-dir` when the profile is not the default. Run it
on the server and attach the output when reporting a setup problem.

## Terminal shell

Terminals in a remote-bound window run the account's login shell from the
system account database as an interactive login shell. If the shell you use is
started by your terminal application instead of being the account shell, start
the daemon with `--terminal-shell /absolute/path/to/shell` (for example
`/opt/homebrew/bin/fish`), restart it, and open a new terminal.
