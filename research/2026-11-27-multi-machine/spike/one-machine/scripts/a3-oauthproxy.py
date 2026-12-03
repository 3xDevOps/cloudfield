#!/usr/bin/env python3
# A3/A4. Runs ON the track A machine (python3 -I a3-oauthproxy.py <port>
# <dir> <log>), listening on 127.0.0.1 only. An HTTPS proxy that answers a
# vendor's OAuth token endpoint itself, so an agent with a planted, fake,
# expired login refreshes it against this proxy and writes the "refreshed"
# login file, and nothing leaves the machine. No real login is involved:
# the tokens it hands out are the literal strings test-access-<n> and
# test-refresh-<n>.
#   CONNECT <host>:443  TLS with a certificate for <host> signed by the CA in
#                       <dir>/ca.pem (made on first start; give the agent
#                       NODE_EXTRA_CA_CERTS or SSL_CERT_FILE), then
#     POST .../oauth/token  200 {"access_token": "test-access-<n>", ...}
#                           after <dir>/delay seconds (a file holding a
#                           number; absent = 0): the refresh window A4 holds.
#                           With <dir>/cut present when the delay ends, the
#                           connection closes with no answer (A4's cut).
#                           With <dir>/rotate present, a refresh token
#                           presented a second time gets 400 invalid_grant:
#                           a model of a vendor that rotates refresh
#                           tokens, not any vendor's measured behaviour.
#     anything else         404
#   plain HTTP              the same answers, without TLS
# Every request's host, method, path and answer go to <log>, and for a
# token request the refresh token it carried when that is a test-... value.
import json
import re
import os
import socket
import ssl
import subprocess
import sys
import threading
import time

PORT, DIR, LOG = int(sys.argv[1]), sys.argv[2], sys.argv[3]
os.makedirs(DIR, exist_ok=True)
CA, CAKEY = os.path.join(DIR, "ca.pem"), os.path.join(DIR, "ca.key")
lock = threading.Lock()
count = [0]
used = set()


def run(*args):
    subprocess.run(args, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


if not os.path.exists(CA):
    run("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", CAKEY, "-out", CA,
        "-days", "30", "-subj", "/CN=spike test CA")


def context(host):
    crt, key = os.path.join(DIR, host + ".pem"), os.path.join(DIR, host + ".key")
    with lock:
        if not os.path.exists(crt):
            ext = os.path.join(DIR, host + ".ext")
            with open(ext, "w") as f:
                f.write("subjectAltName=DNS:%s\nextendedKeyUsage=serverAuth\n" % host)
            run("openssl", "req", "-newkey", "rsa:2048", "-nodes", "-keyout", key, "-out", crt + ".csr",
                "-subj", "/CN=" + host)
            run("openssl", "x509", "-req", "-in", crt + ".csr", "-CA", CA, "-CAkey", CAKEY, "-CAcreateserial",
                "-out", crt, "-days", "30", "-extfile", ext)
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    ctx.load_cert_chain(crt, key)
    ctx.set_alpn_protocols(["http/1.1"])
    return ctx


def log(text):
    with lock, open(LOG, "a") as f:
        f.write("%.3f %s\n" % (time.time(), text))


def read_request(f):
    line = f.readline().decode("latin-1").strip()
    if not line:
        return None, None, None
    headers = {}
    while True:
        h = f.readline().decode("latin-1")
        if h in ("\r\n", "\n", ""):
            break
        k, _, v = h.partition(":")
        headers[k.strip().lower()] = v.strip()
    n = int(headers.get("content-length") or 0)
    body = f.read(n) if n else b""
    return line, headers, body


def answer(conn, host, line, body=b""):
    method, path = line.split(" ")[0], line.split(" ")[1]
    if method == "POST" and path.split("?")[0].endswith("/oauth/token"):
        with lock:
            count[0] += 1
            n = count[0]
        try:
            delay = float(open(os.path.join(DIR, "delay")).read().strip())
        except (OSError, ValueError):
            delay = 0
        sent = re.search(rb"refresh_token[\"=:]+\"?(test-[a-z0-9-]*)", body)
        log("%s %s %s token %d for refresh token %s, held %.1f s" % (host, method, path, n, sent.group(1).decode() if sent else "<not a test token>", delay))
        time.sleep(delay)
        if os.path.exists(os.path.join(DIR, "cut")):
            log("%s %s %s token %d: cut, closed without an answer" % (host, method, path, n))
            return
        token = sent.group(1).decode() if sent else ""
        with lock:
            reused = token in used
            used.add(token)
        if reused and os.path.exists(os.path.join(DIR, "rotate")):
            body, status = json.dumps({"error": "invalid_grant", "error_description": "refresh token already used"}), "400 Bad Request"
        else:
            body = json.dumps({"access_token": "test-access-%d" % n, "refresh_token": "test-refresh-%d" % n,
                               "expires_in": 28800, "scope": "user:inference user:profile", "token_type": "Bearer"})
            status = "200 OK"
    else:
        body, status = "{}", "404 Not Found"
    data = body.encode()
    conn.sendall(("HTTP/1.1 %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n"
                  % (status, len(data))).encode() + data)
    log("%s %s %s -> %s" % (host, method, path, status.split()[0]))


def handle(c):
    try:
        f = c.makefile("rb")
        line, headers, body = read_request(f)
        if not line:
            return
        if line.startswith("CONNECT "):
            host = line.split()[1].split(":")[0]
            c.sendall(b"HTTP/1.1 200 Connection established\r\n\r\n")
            t = context(host).wrap_socket(c, server_side=True)
            line, headers, body = read_request(t.makefile("rb"))
            if line:
                answer(t, host, line, body)
            t.close()
        else:
            answer(c, headers.get("host", "?"), line, body)
    except Exception as e:  # a refused TLS handshake ends one connection
        log("error %r" % e)
    finally:
        c.close()


s = socket.socket()
s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("127.0.0.1", PORT))
s.listen(64)
while True:
    conn, _ = s.accept()
    threading.Thread(target=handle, args=(conn,), daemon=True).start()
