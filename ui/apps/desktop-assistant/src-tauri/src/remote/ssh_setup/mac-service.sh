set -eu
umask 077
dir="$HOME/Library/LaunchAgents"
plist="$dir/com.camber.helper-daemon.plist"
marker="$HOME/.local/bin/.camber-helper-restart-required"
domain="gui/$(id -u)"
label="$domain/com.camber.helper-daemon"

mkdir -p "$dir"
tmp=$(mktemp "$dir/.camber-helper.XXXXXXXX")
trap 'rm -f "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
printf '%s' "$1" > "$tmp"
shift
/usr/bin/plutil -replace ProgramArguments.0 -string "$HOME/.local/bin/camber-helper" "$tmp"
/usr/bin/plutil -replace EnvironmentVariables.PATH -string "$HOME/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin" "$tmp"
index=2
for arg do
    /usr/bin/plutil -insert "ProgramArguments.$index" -string "$arg" "$tmp"
    index=$((index + 1))
done

if ! cmp -s "$tmp" "$plist"; then
    chmod 0644 "$tmp"
    : > "$marker"
    # Boot out before publishing so an interrupted run can always bootstrap
    # the current plist on retry.
    if launchctl print "$label" >/dev/null 2>&1; then
        launchctl bootout "$label"
    fi
    mv -f "$tmp" "$plist"
fi

if ! current=$(launchctl print "$label" 2>/dev/null); then
    launchctl enable "$label"
    launchctl bootstrap "$domain" "$plist"
elif [ -f "$marker" ]; then
    launchctl kickstart -k "$label"
elif ! printf '%s\n' "$current" | grep -Eq '^[[:space:]]*pid = [0-9]+'; then
    launchctl kickstart "$label"
else
    printf 'CAMBER_SERVICE_SKIPPED\n'
fi
rm -f "$marker"
