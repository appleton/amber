# Carry the original TLS connection to this machine's Tailscale listener.
# The script is fixed. No ticket, token or project path goes through the shell.
set -eu
ts=$(command -v tailscale || echo /Applications/Tailscale.app/Contents/MacOS/Tailscale)
ip=$("$ts" ip -4)
case "$ip" in 100.*) ;; *) exit 1 ;; esac

port=8737
# Forward TLS
if command -v nc >/dev/null; then
    exec nc "$ip" "$port"
fi

# Minimal Linux hosts may have Python but no netcat.
exec python3 -I -c '
import os, select, socket, sys
with socket.create_connection((sys.argv[1], int(sys.argv[2]))) as peer:
    while True:
        ready, _, _ = select.select([0, peer], [], [])
        if 0 in ready:
            data = os.read(0, 65536)
            if not data:
                break
            peer.sendall(data)
        if peer in ready:
            data = peer.recv(65536)
            if not data:
                break
            sys.stdout.buffer.write(data)
            sys.stdout.buffer.flush()
' "$ip" "$port"
