set -eu
export LC_ALL=C

field() { printf '%s\000%s\000' "$1" "$2"; }
os=$(uname -s)
printf 'AMBER_SSH_INSPECT_V1\000'
field os "$os"
field arch "$(uname -m)"
field home "$HOME"
field shell "${SHELL:-}"
hostname=$(hostname -s 2>/dev/null || hostname)
field hostname "${hostname%%.*}"

if [ -x "$HOME/.local/bin/amber-helper" ]; then
    field helper "$("$HOME/.local/bin/amber-helper" version 2>&1 </dev/null || :)"
fi
[ ! -x "$HOME/.local/bin/amber" ] || field cli yes
! command -v curl >/dev/null 2>&1 || field curl yes

case "$os" in
    Linux)
        os_id=$(sed -n 's/^ID=//p' /etc/os-release 2>/dev/null | head -n 1 | tr -d "\"'")
        field os_id "$os_id"
        [ ! -e /etc/NIXOS ] || field nixos yes
        libc=$(getconf GNU_LIBC_VERSION 2>/dev/null || :)
        case "$libc" in
            glibc\ *) ;;
            *) libc=$(ldd --version 2>&1 || :) ;;
        esac
        field libc "$libc"
        # Use the service manager's environment for the daemon's default XDG
        # directories. SSH and the user manager can have different values.
        if environment=$(systemctl --user show-environment 2>/dev/null); then
            field systemd yes
            state_home=$(printf '%s\n' "$environment" | sed -n 's/^XDG_STATE_HOME=//p')
            field state_home "$state_home"
            field config_home "$(printf '%s\n' "$environment" | sed -n 's/^XDG_CONFIG_HOME=//p')"
        else
            state_home=${XDG_STATE_HOME:-}
            field state_home "$state_home"
        fi
        state_root=${state_home:-$HOME/.local/state}
        if [ ! -e "$state_root/amber-helper-daemon" ] && [ -d "$state_root/camber-helper-daemon" ]; then
            field legacy_state_dir "$state_root/camber-helper-daemon"
        fi
        # The system service manager, which runs tailscaled.
        [ ! -d /run/systemd/system ] || field init_systemd yes
        field linger "$(loginctl show-user "$(id -un)" -p Linger 2>/dev/null || :)"
        ;;
    Darwin)
        if [ ! -e "$HOME/Library/Application Support/Amber Helper Daemon" ] && [ -d "$HOME/Library/Application Support/Camber Helper Daemon" ]; then
            field legacy_state_dir "$HOME/Library/Application Support/Camber Helper Daemon"
        fi
        field mac_version "$(sw_vers -productVersion 2>/dev/null || :)"
        field model "$(sysctl -n hw.model 2>/dev/null || :)"
        ;;
esac

if [ "$1" = tailscale ]; then
    tailscale=$(command -v tailscale || :)
    if [ -z "$tailscale" ] && [ "$os" = Darwin ] && [ -x /Applications/Tailscale.app/Contents/MacOS/Tailscale ]; then
        tailscale=/Applications/Tailscale.app/Contents/MacOS/Tailscale
    fi
    if [ -n "$tailscale" ]; then
        field tailscale yes
        status=$(TERM=dumb "$tailscale" status --json --peers=false 2>/dev/null || :)
        if [ -z "$status" ]; then
            status=$(TERM=dumb "$tailscale" status --json 2>/dev/null || :)
        fi
        field tailscale_status "$status"
    fi
fi
for agent in claude claude-agent-acp claude-code-acp codex codex-acp gemini opencode goose agy copilot auggie; do
    ! command -v "$agent" >/dev/null 2>&1 || field agent "$agent"
done
printf 'AMBER_SSH_INSPECT_END\000'
