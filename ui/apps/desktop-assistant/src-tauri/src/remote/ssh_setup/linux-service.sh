set -eu
umask 077
dir=$1
unit="$dir/amber-helper.service"
marker="$HOME/.local/bin/.amber-helper-restart-required"
mkdir -p "$dir"
tmp=$(mktemp "$dir/.amber-helper.XXXXXXXX")
trap 'rm -f "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
printf '%s' "$2" > "$tmp"

if ! cmp -s "$tmp" "$unit"; then
    chmod 0644 "$tmp"
    : > "$marker"
    mv -f "$tmp" "$unit"
fi

if [ -f "$marker" ] || [ "$(systemctl --user show -p NeedDaemonReload --value amber-helper.service)" = yes ]; then
    systemctl --user daemon-reload
fi
changed=no
if ! systemctl --user is-active --quiet amber-helper.service; then
    systemctl --user enable --now amber-helper.service
    changed=yes
else
    if ! systemctl --user is-enabled --quiet amber-helper.service; then
        systemctl --user enable --now amber-helper.service
        changed=yes
    fi
    if [ -f "$marker" ]; then
        systemctl --user restart amber-helper.service
        changed=yes
    fi
fi
if [ "$changed" = no ] && [ ! -f "$marker" ]; then
    printf 'CAMBER_SERVICE_SKIPPED\n'
fi
rm -f "$marker"
