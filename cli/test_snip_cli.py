import io
import json
import threading
import unittest
from contextlib import redirect_stdout
from http.server import BaseHTTPRequestHandler, HTTPServer

import snip_cli as cli

LINK = {
    "code": "docs",
    "short_url": "http://sn.ip/docs",
    "target_url": "https://example.com/docs",
    "status": "active",
    "click_count": 12,
    "clicks_24h": 4,
    "visitors_24h": 3,
    "created_at": "2026-01-01T12:00:00Z",
    "expires_at": None,
    "max_clicks": None,
}


class Fake(BaseHTTPRequestHandler):
    seen: list = []

    def log_message(self, *args):
        pass

    def reply(self, code, body=None):
        raw = b"" if body is None else json.dumps(body).encode()
        self.send_response(code)
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def body(self):
        n = int(self.headers.get("Content-Length") or 0)
        return json.loads(self.rfile.read(n)) if n else None

    def do_POST(self):
        b = self.body()
        Fake.seen.append(("POST", self.path, b, self.headers.get("Authorization")))
        if b.get("code") == "taken":
            return self.reply(409, {"error": "this code is already taken"})
        self.reply(201, {**LINK, "code": b.get("code", "aB3xYz"), "short_url": "http://sn.ip/aB3xYz"})

    def do_GET(self):
        Fake.seen.append(("GET", self.path, None, None))
        if self.path.startswith("/api/links?"):
            return self.reply(200, [LINK])
        if self.path.startswith("/api/links/docs/stats"):
            return self.reply(200, {
                "link": LINK, "days": 2,
                "daily": [{"day": "2026-01-01", "clicks": 2, "visitors": 1},
                          {"day": "2026-01-02", "clicks": 10, "visitors": 6}],
                "referrers": [{"host": "github.com", "clicks": 8}],
            })
        self.reply(404, {"error": "link not found"})

    def do_PATCH(self):
        b = self.body()
        Fake.seen.append(("PATCH", self.path, b, None))
        self.reply(200, {**LINK, "status": "disabled" if b["disabled"] else "active"})


class CliTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.srv = HTTPServer(("127.0.0.1", 0), Fake)
        cls.url = f"http://127.0.0.1:{cls.srv.server_address[1]}"
        threading.Thread(target=cls.srv.serve_forever, daemon=True).start()

    @classmethod
    def tearDownClass(cls):
        cls.srv.shutdown()

    def run_cli(self, *args):
        out = io.StringIO()
        with redirect_stdout(out):
            code = cli.main(["--server", self.url, "--token", "t0k", *args])
        return code, out.getvalue()

    def test_new_prints_short_url_and_sends_options(self):
        code, out = self.run_cli("new", "https://example.com", "--expires", "7d", "--max", "5")
        self.assertEqual(code, 0)
        self.assertEqual(out.strip(), "http://sn.ip/aB3xYz")
        _, path, body, auth = Fake.seen[-1]
        self.assertEqual(path, "/api/links")
        self.assertEqual(body, {"url": "https://example.com", "expires_in": "7d", "max_clicks": 5})
        self.assertEqual(auth, "Bearer t0k")

    def test_server_error_is_reported(self):
        err = io.StringIO()
        import contextlib
        with contextlib.redirect_stderr(err):
            code, _ = self.run_cli("new", "https://example.com", "--code", "taken")
        self.assertEqual(code, 1)
        self.assertIn("already taken", err.getvalue())

    def test_ls_and_stats(self):
        _, out = self.run_cli("ls")
        self.assertIn("docs", out)
        self.assertIn("CLICKS", out)
        _, out = self.run_cli("stats", "docs", "--days", "2")
        self.assertIn("total 12 clicks", out)
        self.assertIn("github.com", out)
        self.assertIn("█" * 30, out)  # the busiest day gets the full bar

    def test_disable(self):
        _, out = self.run_cli("disable", "docs")
        self.assertEqual(out.strip(), "docs is now disabled")
        self.assertEqual(Fake.seen[-1][2], {"disabled": True})

    def test_codes_are_url_encoded(self):
        with self.assertRaises(cli.SnipError):
            cli.Client(self.url).get("../etc")
        self.assertEqual(Fake.seen[-1][1], "/api/links/..%2Fetc")


class FormatTests(unittest.TestCase):
    def test_bar(self):
        self.assertEqual(cli.bar(0, 10), "")
        self.assertEqual(cli.bar(10, 10, width=4), "████")
        self.assertEqual(cli.bar(5, 10, width=4), "██")
        self.assertTrue(cli.bar(1, 100, width=10).startswith("▏"))

    def test_truncate(self):
        self.assertEqual(cli.truncate("abcdef", 10), "abcdef")
        self.assertEqual(cli.truncate("abcdefghijkl", 8), "abcde...")


if __name__ == "__main__":
    unittest.main()
