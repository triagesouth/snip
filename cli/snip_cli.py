"""snip cli. only uses the standard library."""

from __future__ import annotations

import argparse
import json
import os
import sys
import urllib.error
import urllib.parse
import urllib.request
from datetime import datetime
from typing import Any

__version__ = "0.1.0"

class SnipError(Exception):
    pass

class Client:
    def __init__(self, base_url: str, token: str | None = None, timeout: float = 10.0) -> None:
        self.base_url = base_url.rstrip("/")
        self.token = token
        self.timeout = timeout

    def request(self, method: str, path: str, body: dict[str, Any] | None = None) -> Any:
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(self.base_url + path, data=data, method=method)
        req.add_header("Accept", "application/json")
        if data is not None:
            req.add_header("Content-Type", "application/json")
        if self.token:
            req.add_header("Authorization", f"Bearer {self.token}")
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                raw = resp.read()
        except urllib.error.HTTPError as e:
            try:
                message = json.loads(e.read()).get("error") or f"HTTP {e.code}"
            except ValueError:
                message = f"HTTP {e.code}"
            raise SnipError(message) from None
        except (urllib.error.URLError, TimeoutError, ConnectionError) as e:
            raise SnipError(f"can't reach {self.base_url} ({getattr(e, 'reason', e)})") from None
        return json.loads(raw) if raw else None

    @staticmethod
    def _code(code: str) -> str:
        return urllib.parse.quote(code, safe="")

    def create(self, url: str, code: str | None, expires: str | None, max_clicks: int | None) -> dict:
        body = {"url": url, "code": code, "expires_in": expires, "max_clicks": max_clicks}
        return self.request("POST", "/api/links", {k: v for k, v in body.items() if v is not None})

    def list(self, limit: int) -> list[dict]:
        return self.request("GET", f"/api/links?limit={limit}")

    def get(self, code: str) -> dict:
        return self.request("GET", f"/api/links/{self._code(code)}")

    def stats(self, code: str, days: int) -> dict:
        return self.request("GET", f"/api/links/{self._code(code)}/stats?days={days}")

    def set_disabled(self, code: str, disabled: bool) -> dict:
        return self.request("PATCH", f"/api/links/{self._code(code)}", {"disabled": disabled})

    def qr_png(self, code: str, size: int) -> bytes:
        url = f"{self.base_url}/{self._code(code)}/qr?size={size}"
        try:
            with urllib.request.urlopen(url, timeout=self.timeout) as resp:
                return resp.read()
        except urllib.error.HTTPError as e:
            raise SnipError("link not found" if e.code == 404 else f"HTTP {e.code}") from None
        except (urllib.error.URLError, TimeoutError, ConnectionError) as e:
            raise SnipError(f"can't reach {self.base_url} ({getattr(e, 'reason', e)})") from None

    def delete(self, code: str) -> None:
        self.request("DELETE", f"/api/links/{self._code(code)}")

def bar(value: int, maximum: int, width: int = 30) -> str:
    if maximum <= 0 or value <= 0:
        return ""
    full = value * width / maximum
    blocks = int(full)
    rest = full - blocks
    partial = " ▏▎▍▌▋▊▉"[int(rest * 8)] if blocks < width else ""
    # a day with clicks should never look empty
    return ("█" * blocks + partial).rstrip() or "▏"

def short_date(iso: str | None) -> str:
    if not iso:
        return "-"
    return datetime.fromisoformat(iso.replace("Z", "+00:00")).astimezone().strftime("%Y-%m-%d %H:%M")

def truncate(text: str, width: int) -> str:
    return text if len(text) <= width else text[: width - 3] + "..."

def table(rows: list[list[str]], headers: list[str]) -> str:
    widths = [max(len(r[i]) for r in [headers, *rows]) for i in range(len(headers))]
    return "\n".join(
        "  ".join(cell.ljust(w) for cell, w in zip(r, widths)).rstrip() for r in [headers, *rows]
    )

def render_link(link: dict) -> str:
    lines = [
        f"{link['short_url']}  ->  {link['target_url']}",
        f"status   {link['status']}",
        f"clicks   {link['click_count']} total, {link['clicks_24h']} in the last 24h "
        f"({link['visitors_24h']} visitors)",
        f"created  {short_date(link['created_at'])}",
    ]
    if link.get("expires_at"):
        lines.append(f"expires  {short_date(link['expires_at'])}")
    if link.get("max_clicks"):
        lines.append(f"limit    {link['max_clicks']} clicks")
    return "\n".join(lines)

def render_stats(data: dict) -> str:
    daily = data["daily"]
    peak = max((d["clicks"] for d in daily), default=0)
    out = [f"{data['link']['short_url']}  last {data['days']} days", ""]
    for d in daily:
        visitors = f"{d['visitors']} visitor" + ("" if d["visitors"] == 1 else "s")
        label = f"{d['clicks']}" + (f" ({visitors})" if d["clicks"] else "")
        out.append(f"{d['day']}  {bar(d['clicks'], peak):<30}  {label}")
    total = sum(d["clicks"] for d in daily)
    out += ["", f"total {total} clicks"]
    if data["referrers"]:
        out += ["", "top referrers"]
        out += [f"  {r['clicks']:>6}  {r['host']}" for r in data["referrers"]]
    return "\n".join(out)

def cmd_new(c: Client, a: argparse.Namespace) -> Any:
    link = c.create(a.url, a.code, a.expires, a.max)
    return link if a.json else link["short_url"]

def cmd_ls(c: Client, a: argparse.Namespace) -> Any:
    links = c.list(a.limit)
    if a.json:
        return links
    if not links:
        return "No links yet. Create one with: snip new URL"
    rows = [
        [l["code"], l["status"], str(l["click_count"]), str(l["clicks_24h"]), truncate(l["target_url"], 50)]
        for l in links
    ]
    return table(rows, ["CODE", "STATUS", "CLICKS", "24H", "TARGET"])

def cmd_info(c: Client, a: argparse.Namespace) -> Any:
    link = c.get(a.code)
    return link if a.json else render_link(link)

def cmd_stats(c: Client, a: argparse.Namespace) -> Any:
    data = c.stats(a.code, a.days)
    return data if a.json else render_stats(data)

def cmd_toggle(c: Client, a: argparse.Namespace) -> Any:
    link = c.set_disabled(a.code, a.command == "disable")
    return f"{link['code']} is now {link['status']}"

def cmd_qr(c: Client, a: argparse.Namespace) -> Any:
    out = a.out or f"{a.code}.png"
    with open(out, "wb") as f:
        f.write(c.qr_png(a.code, a.size))
    return f"saved {out}"

def cmd_rm(c: Client, a: argparse.Namespace) -> Any:
    if not a.yes:
        answer = input(f"Delete {a.code} and all of its stats? [y/N] ").strip().lower()
        if answer not in ("y", "yes"):
            return "cancelled"
    c.delete(a.code)
    return f"deleted {a.code}"

def build_parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser(prog="snip", description="Short links from the terminal.")
    p.add_argument("--server", default=os.environ.get("SNIP_URL", "http://127.0.0.1:8080"),
                   help="server URL (env: SNIP_URL)")
    p.add_argument("--token", default=os.environ.get("SNIP_TOKEN"), help="API token (env: SNIP_TOKEN)")
    p.add_argument("--version", action="version", version=f"%(prog)s {__version__}")
    sub = p.add_subparsers(dest="command", required=True)

    def json_flag(sp: argparse.ArgumentParser) -> None:
        sp.add_argument("--json", action="store_true", help="print raw JSON")

    n = sub.add_parser("new", help="shorten a URL")
    n.add_argument("url")
    n.add_argument("--code", help="custom code instead of a random one")
    n.add_argument("--expires", metavar="DURATION", help='e.g. "2h" or "7d"')
    n.add_argument("--max", type=int, metavar="N", help="stop redirecting after N clicks")
    json_flag(n)
    n.set_defaults(func=cmd_new)

    ls = sub.add_parser("ls", help="list links")
    ls.add_argument("--limit", type=int, default=50)
    json_flag(ls)
    ls.set_defaults(func=cmd_ls)

    i = sub.add_parser("info", help="details of one link")
    i.add_argument("code")
    json_flag(i)
    i.set_defaults(func=cmd_info)

    s = sub.add_parser("stats", help="clicks per day and top referrers")
    s.add_argument("code")
    s.add_argument("--days", type=int, default=14)
    json_flag(s)
    s.set_defaults(func=cmd_stats)

    for name in ("disable", "enable"):
        t = sub.add_parser(name, help=f"{name} a link")
        t.add_argument("code")
        t.set_defaults(func=cmd_toggle, json=False)

    q = sub.add_parser("qr", help="save a qr code for a link as png")
    q.add_argument("code")
    q.add_argument("-o", "--out", help="file name, default <code>.png")
    q.add_argument("--size", type=int, default=8, help="pixels per square (4-20)")
    q.set_defaults(func=cmd_qr, json=False)

    r = sub.add_parser("rm", help="delete a link")
    r.add_argument("code")
    r.add_argument("-y", "--yes", action="store_true", help="don't ask")
    r.set_defaults(func=cmd_rm, json=False)
    return p

def main(argv: list[str] | None = None) -> int:
    args = build_parser().parse_args(argv)
    client = Client(args.server, args.token)
    try:
        result = args.func(client, args)
    except SnipError as e:
        print(f"error: {e}", file=sys.stderr)
        return 1
    if getattr(args, "json", False):
        print(json.dumps(result, indent=2, ensure_ascii=False))
    else:
        print(result)
    return 0

if __name__ == "__main__":
    if hasattr(sys.stdout, "reconfigure"):
        sys.stdout.reconfigure(encoding="utf-8")  # block characters on Windows consoles
    sys.exit(main())
