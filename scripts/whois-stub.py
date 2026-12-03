#!/usr/bin/env python3
# Stand-in for tailscaled's LocalAPI WhoIs on a private proof server only.
# Answers LoginName for a TCP connection whose client socket belongs to the
# Unix user named in LOGINS; every other connection gets 404, so the server
# falls back to key authentication.
import http.server, json, os, pwd, socketserver, sys, urllib.parse

SOCK = "/var/run/tailscale/tailscaled.sock"
LOGINS = {pwd.getpwnam("tina").pw_uid: "tina@example.test"}


def uid_of(addr):
    ip, port = addr.rsplit(":", 1)
    want = "%08X:%04X" % (int.from_bytes(bytes(map(int, ip.split("."))), "little"), int(port))
    with open("/proc/net/tcp") as f:
        for line in f.readlines()[1:]:
            cols = line.split()
            if cols[1] == want:
                return int(cols[7])
    return None


class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        q = urllib.parse.parse_qs(urllib.parse.urlparse(self.path).query)
        addr = q.get("addr", [""])[0]
        uid = uid_of(addr) if addr else None
        login = LOGINS.get(uid)
        sys.stderr.write("whois %s uid=%s -> %s\n" % (addr, uid, login))
        if not login:
            self.send_response(404)
            self.end_headers()
            self.wfile.write(b"no match")
            return
        body = json.dumps({"Node": {"StableID": "nstub-tina"}, "UserProfile": {"LoginName": login}}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(body)

    def address_string(self):
        return "unix"


class S(socketserver.ThreadingMixIn, socketserver.UnixStreamServer):
    daemon_threads = True


os.makedirs(os.path.dirname(SOCK), exist_ok=True)
if os.path.exists(SOCK):
    os.unlink(SOCK)
srv = S(SOCK, H)
os.chmod(SOCK, 0o666)
srv.serve_forever()
