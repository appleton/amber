"""Private HTTPS/WSS contract fixture launched by the Rust client test."""
import base64
import hashlib
import json
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
import ssl
import struct
import subprocess
import sys

root = Path(sys.argv[1])
expected_authority = sys.argv[2]
def openssl(*args):
    subprocess.run(["openssl", *args], cwd=root, check=True, capture_output=True)

(root / "ca.cnf").write_text("[req]\ndistinguished_name=dn\nx509_extensions=ca\n[dn]\n[ca]\nbasicConstraints=critical,CA:TRUE\nkeyUsage=critical,keyCertSign,cRLSign\n")
openssl("req", "-config", "ca.cnf", "-new", "-x509", "-nodes", "-newkey", "rsa:2048", "-days", "1",
        "-subj", "/CN=Amber R3 fixture CA", "-keyout", "ca.key", "-out", "ca.pem")
openssl("req", "-new", "-nodes", "-newkey", "rsa:2048", "-subj", "/CN=localhost",
        "-keyout", "tls.key", "-out", "tls.csr")
(root / "ext").write_text("subjectAltName=IP:127.0.0.1\nextendedKeyUsage=serverAuth\nbasicConstraints=CA:FALSE")
openssl("x509", "-req", "-in", "tls.csr", "-CA", "ca.pem", "-CAkey", "ca.key",
        "-set_serial", "2", "-days", "1", "-extfile", "ext", "-out", "tls.pem")

class Peer(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def parse_request(self):
        if not super().parse_request():
            return False
        if expected_authority and self.headers.get("Host") != expected_authority:
            self.send_error(400, "Incorrect origin authority")
            return False
        return True

    def json(self, value, cookie=False):
        self.send_response(200)
        if cookie:
            self.send_header("Set-Cookie", "camber_remote_session=fake; HttpOnly; Secure; SameSite=Strict")
        self.end_headers()
        self.wfile.write(json.dumps(value).encode())

    def upgrade(self):
        assert "Cookie" not in self.headers and "Origin" not in self.headers
        key = self.headers["Sec-WebSocket-Key"] + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
        self.protocol_version = "HTTP/1.1"
        self.send_response_only(101)
        self.send_header("Upgrade", "websocket")
        self.send_header("Connection", "Upgrade")
        self.send_header("Sec-WebSocket-Accept", base64.b64encode(hashlib.sha1(key.encode()).digest()).decode())
        self.end_headers()

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if self.path == "/api/enroll" and body == {"code":"fixture","deviceName":"Desktop"}:
            self.json({"deviceId":"test","deviceToken":"fake-device"})
        elif self.path == "/api/enroll" and body.get("code") == "oversize":
            self.json({"deviceToken": "x" * 100000})
        elif self.path == "/api/enroll" and body.get("code") == "redirect":
            self.send_response(307)
            self.send_header("Location", "/api/redirect-destination")
            self.end_headers()
        elif self.path == "/api/session" and body == {"deviceToken":"fake-device"}:
            self.json({"deviceId":"test"}, cookie=True)
        else:
            self.send_error(401)

    def do_GET(self):
        if self.path.startswith("/api/ws?"):
            assert self.path == "/api/ws?ticket=fake%2Fticket&conversationProtocol=2"
            self.upgrade()
            msg = b'{"jsonrpc":"2.0","method":"fixture/connected"}'
            self.wfile.write(struct.pack("BB", 129, len(msg)) + msg)
            for method in ("camber/workspaceFiles/read", "camber/workspaceFiles/exists"):
                opcode, length = self.rfile.read(2)
                assert opcode == 129 and 128 <= length < 254
                mask = self.rfile.read(4)
                request = json.loads(bytes(b ^ mask[i % 4] for i, b in enumerate(self.rfile.read(length - 128))))
                assert request["method"] == method
                result = {"content": "\x01" * (20 << 20)} if method.endswith("/read") else {"exists": True}
                payload = json.dumps({"jsonrpc": "2.0", "id": request["id"], "result": result}).encode()
                header = struct.pack("!BBQ", 129, 127, len(payload)) if len(payload) >= 126 else struct.pack("BB", 129, len(payload))
                self.wfile.write(header)
                self.wfile.write(payload)
        elif self.path == "/api/workspace-git?ticket=fake%2Fticket":
            assert self.headers.get("X-Amber-Stream") == "fixture-stream"
            self.upgrade()
            self.wfile.write(b"\x82\x03git")
            self.close_connection = True
        elif self.headers.get("Cookie") != "camber_remote_session=fake":
            self.send_error(401)
        elif self.path == "/api/ws-ticket":
            self.json({"ticket":"fake/ticket","conversationCapability":{
                "mode":"owned","protocolVersion":2,"storeId":"04a38d63-c06b-45dd-af4c-beac227751e5"}})
        else:
            self.json({"homeDirectory":"/fixture"})

peer = HTTPServer(("127.0.0.1", 0), Peer)
tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
tls.load_cert_chain(root / "tls.pem", root / "tls.key")
peer.socket = tls.wrap_socket(peer.socket, server_side=True)
print(peer.server_port, flush=True)
peer.serve_forever()
