set -eu
umask 077
bin="$HOME/.local/bin"

matches() {
    if command -v sha256sum >/dev/null 2>&1; then
        digest=$(sha256sum <"$1") || return 1
    else
        digest=$(shasum -a 256 <"$1") || return 1
    fi
    test "${digest%% *}" = "$2"
}

case "$1" in
    check)
        matches "$bin/amber-helper" "$2"
        matches "$bin/amber" "$3"
        exit 0
        ;;
    amber|amber-helper) ;;
    *) exit 1 ;;
esac

mkdir -p "$bin"
tmp=$(mktemp "$bin/.amber-upload.XXXXXXXX")
trap 'rm -f "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
cat > "$tmp"
test -s "$tmp"
matches "$tmp" "$2" || { echo "SHA-256 mismatch for $1" >&2; exit 1; }
chmod 0755 "$tmp"
if [ "$1" = amber-helper ]; then
    : > "$bin/.amber-helper-restart-required"
fi
mv -f "$tmp" "$bin/$1"
