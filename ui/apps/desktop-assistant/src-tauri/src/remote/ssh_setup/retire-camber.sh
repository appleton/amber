# Stops the daemon an install from before the Amber rename set up, so it does
# not run alongside amber-helper on the same state directory. The state
# directory keeps its name, so pairings and conversations carry over. The old
# binaries in ~/.local/bin are left in place.
set -u
units=$1

case "$(uname -s)" in
    Darwin)
        label="gui/$(id -u)/com.camber.helper-daemon"
        if launchctl print "$label" >/dev/null 2>&1; then
            launchctl bootout "$label" || exit 1
            printf 'CAMBER_RETIRED\n'
        fi
        rm -f "$HOME/Library/LaunchAgents/com.camber.helper-daemon.plist"
        ;;
    Linux)
        if [ -n "$units" ] && [ -f "$units/camber-helper.service" ]; then
            systemctl --user disable --now camber-helper.service || exit 1
            rm -f "$units/camber-helper.service"
            systemctl --user daemon-reload || :
            printf 'CAMBER_RETIRED\n'
        fi
        ;;
esac

# Servers without systemd ran it as a detached background process.
pidfile="${XDG_STATE_HOME:-$HOME/.local/state}/camber-helper-service/daemon.pid"
if [ -f "$pidfile" ]; then
    pid=$(cat "$pidfile")
    if [ -n "$pid" ] && [ "$(cat "/proc/$pid/comm" 2>/dev/null)" = camber-helper ]; then
        kill "$pid"
        i=0
        while kill -0 "$pid" 2>/dev/null && [ "$i" -lt 50 ]; do
            sleep 0.2
            i=$((i + 1))
        done
        ! kill -0 "$pid" 2>/dev/null || kill -9 "$pid"
        printf 'CAMBER_RETIRED\n'
    fi
    rm -f "$pidfile"
fi
