# Install and run a remote helper

Run the daemon as the account that owns the workspaces. A paired desktop is trusted
as that user. It can read files, run agents, and obtain interactive PTYs. The
daemon owns the event log and provider processes. A viewer can disconnect during
a turn and resume from its last applied event. Handoffs and child conversations
use the same helper, its local control socket, and its configured agents.

## Install

Use the repository's pinned Go toolchain, a native C compiler and SQLite FTS5 on
Linux or macOS. These commands build the helper and the CLI that agents use to
create subagents. The helper embeds the SQLite driver. Run them at the repository
root. Copy the resulting binaries to the matching server OS and architecture.
On Linux build on the target distribution or a compatible glibc baseline.

```sh
mkdir -p "$HOME/.local/bin"
CGO_ENABLED=1 go build -tags=fts5 -o "$HOME/.local/bin/camber-helper" ./cmd/camber-helper
CGO_ENABLED=1 go build -tags=fts5 -o "$HOME/.local/bin/camber" ./cmd/camber
```

Put both binaries, Git, and the agent runtimes on the service's PATH. Provision
Tailscale on both machines, enable MagicDNS and HTTPS certificates for the
tailnet, and give the server account permission to run `tailscale cert`.
The tailnet policy must allow the client to reach TCP port 8737 on the server.

```sh
camber-helper daemon
```

By default the daemon binds the address from `tailscale ip -4`, obtains the
MagicDNS certificate through the Tailscale CLI and checks it periodically on TLS
handshakes. Startup fails if it cannot bind or obtain that certificate. Use
`--listen :9876` to change the port or `--listen 100.x.y.z:9876` to require a
specific address. Use the MagicDNS hostname in the client's HTTPS origin.

## Enrol a window

With the daemon running, execute `camber-helper daemon code` on the server.
Enter the server's HTTPS origin and the printed eight-character code on the
viewing Mac. Each code expires after five minutes and is consumed when one
device enrols. To see device IDs run `camber-helper daemon devices`. Run
`camber-helper daemon revoke DEVICE_ID` to invalidate a credential and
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
a unit while stopped. Store tests and production in separate profiles.
For the server-local CLI, set `CAMBER_CONTROL_DIR` to `<profile>/control`.
Provider processes inherit it. The local dispatcher verifies the caller's
live conversation proof for permission-bypass operations.

Use `--agent-config /absolute/path/assistant.json` or create
`assistant.json` in the profile. A minimal custom agent entry looks like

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

On a new headless host, install the provider's CLI or ACP adapter as the
service account. Run the provider's documented login command in an SSH shell
as that same account if it needs an initial terminal login. For a device-code
flow, open the provider's verification URL on the viewing machine and enter
the code there. Keep provider credentials on the server. After configuring the
executable and restarting the daemon, check discovery and runtime availability.

```sh
export CAMBER_CONTROL_DIR="$profile/control"  # profile is the daemon's absolute state directory
camber agents runtimes
camber agents list --json
```

In the desktop, add a **server** project and choose the configured agent in
that project's new-conversation composer. A successful first turn verifies the
service PATH, project permissions and provider login together. The server CLI
also supports registry installs and agent configuration subject to the ordinary
caller-token checks. [Agent management commands](../camber-cli.md#agents-connectors-skills-and-models)

## Linux user service

```sh
mkdir -p ~/.config/systemd/user
install -m 0644 packaging/remote-helper/camber-helper.service ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now camber-helper.service
journalctl --user -u camber-helper.service
```

Set PATH or replace ExecStart in a systemd user override if the binaries,
profile or agent configuration use different paths. For operation across
logouts, arrange user lingering with the machine's administrator.

## macOS launch agent

The supplied plist uses `/usr/local/bin/camber-helper`. Set its first
ProgramArguments entry to the absolute path of the installed helper and make
the CLI and providers available in its PATH. The following installs the plist
for the current user's background launchd domain using the binaries built above.
The user domain must be active. For a host that must serve before any user
logs in, an administrator can install a LaunchDaemon in
`/Library/LaunchDaemons` under the `system` domain. For that configuration,
set `UserName` to a dedicated unprivileged account, remove
`LimitLoadToSessionType`, and specify that account's absolute home, PATH and
private state directory. Set root ownership on the system plist.

```sh
mkdir -p ~/Library/LaunchAgents
plist="$HOME/Library/LaunchAgents/com.camber.helper-daemon.plist"
install -m 0644 packaging/remote-helper/com.camber.helper-daemon.plist "$plist"
/usr/bin/plutil -replace ProgramArguments.0 -string "$HOME/.local/bin/camber-helper" "$plist"
/usr/bin/plutil -replace EnvironmentVariables.PATH -string "$HOME/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin" "$plist"
launchctl bootstrap "user/$(id -u)" "$plist"
launchctl print "user/$(id -u)/com.camber.helper-daemon"
```

## Loopback TLS

```sh
profile=$(mktemp -d)
camber-helper daemon --state-dir "$profile" --tailscale=false --listen 127.0.0.1:18737
```

Use `https://127.0.0.1:18737` and trust the public root
`$profile/remote-access-ca.pem` in the test client's TLS trust store. Transfer
the public certificate through a trusted channel. The CA private key stays in
the profile. Certificate and hostname verification remain enabled. For the
client exchange and reconnect sequence see [the transport contract](CONTRACT.md).

## Connect from the desktop

On a viewing Mac running macOS 14 or later, choose **File → Open Remote Server…**. Enter the full HTTPS origin including the port, a label and a fresh operator code. For the loopback test, expand **Private certificate authority** and select the profile’s public CA PEM. Click **Connect**. The new window uses that server for projects, terminals, agents and conversations. Use **Open** in the same dialog to open a second window with the saved profile. **Forget** closes that profile’s windows and removes its device credential from the Mac’s Keychain. Use the server’s revoke command to invalidate a credential on a lost Mac.

## Secret storage

The daemon sets `CAMBER_SECRET_STORE_DIR` to its profile’s `secrets` directory before loading handlers. Connector credentials and named secrets use an AES-256-GCM encrypted file, `credentials.enc`, and an adjacent random key, `store.key`. The directory is mode 0700 and the files are mode 0600. Back up both together and protect the backup as a credential. Access to both permits decryption. Revocable device credentials use a separate server-side hash store. Desktop sidecars keep their existing OS keyring. Provider CLIs can also maintain their own authentication files under the service account’s home.

## Upgrade and uninstall

On Linux stop the service with `systemctl --user stop camber-helper.service`. On macOS run `launchctl bootout "user/$(id -u)/com.camber.helper-daemon"`. Allow active turns to finish before stopping. Back up the stopped profile, including SQLite sidecars, key material, enrolments and agent configuration. Back up provider-managed session data separately. Build replacement binaries for that machine, install both to the paths in the service definition, then start the Linux service or repeat the launchd bootstrap command. Open an existing conversation from the desktop and verify that it resumes. Restore the matched profile backup and binaries together if rolling back across a database migration.

To uninstall, revoke enrolled devices while the daemon is running. On Linux run `systemctl --user disable --now camber-helper.service`, remove its unit file from `~/.config/systemd/user`, then run `systemctl --user daemon-reload`. On macOS boot out the launch agent and remove its plist from `~/Library/LaunchAgents`. Remove the installed binaries if they are dedicated to this service. Retain the stopped profile for recovery, or delete that specific daemon profile to erase its conversations and keys. Forget the server on the viewing Macs.

## Verify on a real tailnet

1. Enrol both machines in the tailnet. In the admin console’s DNS page enable MagicDNS and HTTPS certificates, acknowledging the public certificate-transparency entry for the machine’s fully qualified DNS name. Permit the viewing Mac to reach TCP 8737 on the server. [Tailscale HTTPS setup](https://tailscale.com/docs/how-to/set-up-https-certificates)
2. As the **service account**, run `tailscale ip -4` and `tailscale status --json`. Record the IPv4 address and `Self.DNSName`. Set `fqdn` in each shell to that full name without its trailing dot. Check issuance permissions with `tailscale cert --cert-file - --key-file - "$fqdn" >/dev/null`. Keep stdout redirected because it contains the private key. Resolve any local tailscaled permissions before starting the service.
3. Start the service in its default Tailscale mode. On the viewing Mac run `tailscale ping "$fqdn"` and `curl -sS -o /dev/null -w '%{http_code}\n' "https://$fqdn:8737/api/me"`. Expect an unauthenticated 401 over fully validated TLS. Use the full hostname in the desktop origin.
4. Run `camber-helper daemon code` on the server. Enrol the Mac, open a server project, send a prompt, answer its permission request, and verify a terminal’s `hostname`. Open a local window and check its projects separately. Restart the service and reopen the transcript. The profile should reconnect without another code.
5. On the server run `camber-helper daemon devices`, then `camber-helper daemon revoke DEVICE_ID` for the test enrolment. Confirm the window disconnects and the saved profile cannot reconnect. Forget the profile on the viewing Mac.
6. Inspect the served leaf with `openssl s_client -connect "$fqdn:8737" -servername "$fqdn" </dev/null 2>/dev/null | openssl x509 -noout -subject -dates -serial`. Repeat near expiry after a fresh handshake. The daemon checks at most hourly while the certificate is healthy and requests a new certificate inside its final 24 hours. Compare serial and expiry and reconnect with normal hostname verification enabled.
