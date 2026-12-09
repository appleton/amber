# Runs the daemon as a detached process on servers without a systemd user
# manager. It keeps running after SSH disconnects but not across reboots.
set -eu
umask 077
state_dir=$1
shift
bin="$HOME/.local/bin"
helper="$bin/camber-helper"
marker="$bin/.camber-helper-restart-required"
dir="${XDG_STATE_HOME:-$HOME/.local/state}/camber-helper-service"
pidfile="$dir/daemon.pid"
log="$dir/daemon.log"
argsfile="$dir/daemon.args"
mkdir -p "$dir"

desired=$(mktemp "$dir/.daemon-args.XXXXXXXX")
trap 'rm -f "$desired"' EXIT
trap 'exit 1' HUP INT TERM
for arg do
    printf '%s\n' "$arg"
done >"$desired"
# A service installed before transport selection used the default daemon args.
if { [ -f "$argsfile" ] || [ -s "$desired" ]; } && ! cmp -s "$desired" "$argsfile"; then
    : > "$marker"
    mv -f "$desired" "$argsfile"
fi

running() {
    [ -f "$pidfile" ] || return 1
    pid=$(cat "$pidfile")
    [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null &&
        [ "$(cat "/proc/$pid/comm" 2>/dev/null)" = camber-helper ]
}

if running; then
    if [ ! -f "$marker" ]; then
        printf 'CAMBER_SERVICE_SKIPPED\n'
        exit 0
    fi
    kill "$pid"
    i=0
    while kill -0 "$pid" 2>/dev/null && [ "$i" -lt 50 ]; do
        sleep 0.2
        i=$((i + 1))
    done
    ! kill -0 "$pid" 2>/dev/null || kill -9 "$pid"
fi

cd "$HOME"
detach=
! command -v setsid >/dev/null 2>&1 || detach=setsid
PATH="$bin:/usr/local/bin:/usr/bin:/bin" $detach nohup "$helper" daemon --state-dir "$state_dir" "$@" \
    >>"$log" 2>&1 </dev/null &
pid=$!
printf '%s\n' "$pid" >"$pidfile"
sleep 1
if ! kill -0 "$pid" 2>/dev/null; then
    tail -n 50 "$log" >&2
    exit 1
fi
rm -f "$marker"
