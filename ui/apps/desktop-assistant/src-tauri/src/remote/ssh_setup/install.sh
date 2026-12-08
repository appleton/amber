set -eu
umask 077
os=$1
shift
bin="$HOME/.local/bin"
mkdir -p "$bin"
tmp=$(mktemp -d "$bin/.camber-install.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM

fetch() {
    dest=$1 url=$2 sha=$3 binary=$4
    curl -q -fsSL --proto '=https' --proto-redir '=https' --output "$tmp/$dest.tar.gz" -- "$url" || return 1
    if [ "$os" = linux ]; then
        actual=$(sha256sum "$tmp/$dest.tar.gz") || return 1
    else
        actual=$(shasum -a 256 "$tmp/$dest.tar.gz") || return 1
    fi
    if [ "${actual%% *}" != "$sha" ]; then
        printf 'SHA-256 mismatch for %s\n' "$binary" >&2
        return 1
    fi
    # Extract only the signed manifest's expected entry, to a file we create.
    tar -xOzf "$tmp/$dest.tar.gz" "$binary" >"$tmp/$dest" || return 1
    test -s "$tmp/$dest" || return 1
    chmod 0755 "$tmp/$dest"
}

fetch camber-helper "$1" "$2" "$3"
fetch camber "$4" "$5" "$6"
mv -f "$tmp/camber" "$bin/camber"
: > "$bin/.camber-helper-restart-required"
mv -f "$tmp/camber-helper" "$bin/camber-helper"
