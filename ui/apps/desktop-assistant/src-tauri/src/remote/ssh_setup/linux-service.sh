set -eu
umask 077
dir=$1
unit="$dir/camber-helper.service"
marker="$HOME/.local/bin/.camber-helper-restart-required"
mkdir -p "$dir"
tmp=$(mktemp "$dir/.camber-helper.XXXXXXXX")
trap 'rm -f "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
printf '%s' "$2" > "$tmp"

if ! cmp -s "$tmp" "$unit"; then
    chmod 0644 "$tmp"
    : > "$marker"
    mv -f "$tmp" "$unit"
fi

if [ -f "$marker" ] || [ "$(systemctl --user show -p NeedDaemonReload --value camber-helper.service)" = yes ]; then
    systemctl --user daemon-reload
fi
changed=no
if ! systemctl --user is-active --quiet camber-helper.service; then
    systemctl --user enable --now camber-helper.service
    changed=yes
else
    if ! systemctl --user is-enabled --quiet camber-helper.service; then
        systemctl --user enable --now camber-helper.service
        changed=yes
    fi
    if [ -f "$marker" ]; then
        systemctl --user restart camber-helper.service
        changed=yes
    fi
fi
if [ "$changed" = no ] && [ ! -f "$marker" ]; then
    printf 'CAMBER_SERVICE_SKIPPED\n'
fi
rm -f "$marker"
