"""Fake adsb.lol for chaos tests: fails until /tmp/healthy exists, then serves an empty v2
response ({"now": <ms>, "ac": []}). BLACKHOLE_MODE=timeout hangs instead of failing."""
import json
import os
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

MODE = os.environ.get("BLACKHOLE_MODE", "500")


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):  # noqa: N802 (http.server API)
        if not os.path.exists("/tmp/healthy"):
            if MODE == "timeout":
                time.sleep(60)
                return
            self.send_response(500)
            self.end_headers()
            self.wfile.write(b"chaos: upstream down\n")
            return
        body = json.dumps({"now": int(time.time() * 1000), "ac": [], "total": 0}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, fmt, *args):
        print("blackhole:", fmt % args, flush=True)


ThreadingHTTPServer(("0.0.0.0", 8080), Handler).serve_forever()
