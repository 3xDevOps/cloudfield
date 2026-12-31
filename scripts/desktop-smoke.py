#!/usr/bin/env python3
import json
import os
from http.server import BaseHTTPRequestHandler
from pathlib import Path
from socketserver import TCPServer


class Gateway(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.send_header("Content-Type", "text/html")
        self.end_headers()
        self.wfile.write(b"<title>Cloudfield</title>")
        if self.path.startswith("/smoke"):
            (Path(os.environ["RUNNER_TEMP"]) / "opened").touch()


server = TCPServer(("127.0.0.1", 0), Gateway)
addr = f"127.0.0.1:{server.server_address[1]}"
print(json.dumps({"addr": addr, "url": f"http://{addr}/smoke"}), flush=True)
server.serve_forever()
