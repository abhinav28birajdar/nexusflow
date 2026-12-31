"""Publish the initial routes once through the loopback admin interface."""
from http.client import HTTPConnection
from http.cookies import SimpleCookie
import json
import sys


def seed(password):
    cookies = SimpleCookie()

    def request(method, path, payload=None, etag=None):
        # Never follow redirects or use a proxy for credentials.
        conn = HTTPConnection("127.0.0.1", 8181, timeout=10)
        headers = {"Host": "localhost:8181", "Content-Type": "application/json",
                   "X-Nexusflow": "1"}
        if cookies:
            headers["Cookie"] = "; ".join(m.OutputString() for m in cookies.values())
        if etag:
            headers["If-Match"] = etag
        try:
            conn.request(method, "/api/v1/" + path,
                         json.dumps(payload) if payload is not None else None, headers)
            res = conn.getresponse()
            if res.status < 200 or res.status >= 300:
                raise RuntimeError(f"{method} {path} returned HTTP {res.status}")
            for cookie in res.headers.get_all("Set-Cookie", []):
                jar = SimpleCookie(cookie)
                for name, item in jar.items():
                    if name in ("nf_access", "nf_refresh"):
                        cookies[name] = item.value
            return res.getheader("ETag"), json.loads(res.read() or b"{}")
        finally:
            conn.close()

    request("POST", "auth/login", {"name": "admin", "password": password})
    try:
        etag, current = request("GET", "config")
        if etag != '"1"' or any(current.values()):
            raise RuntimeError("The configuration was already edited. No routes changed.")
        settings = {
            "services": [{"id": "sample", "balance": "round_robin", "health": "/health"}],
            "instances": [{"id": name, "service": "sample", "url": f"http://{name}:9000"}
                          for name in ("demo1", "demo2")],
            "routes": [
                {"id": "demo", "service": "sample", "path": "/demo", "methods": ["GET"],
                 "exact": True, "public": True},
                {"id": "hello", "service": "sample", "path": "/hello", "methods": ["GET"],
                 "exact": True, "scope": "read"}],
            "rate_limits": [
                {"id": "demo", "route": "demo", "scope": "global", "kind": "fixed",
                 "count": 5, "window": 30},
                {"id": "hello", "route": "hello", "scope": "key", "kind": "fixed",
                 "count": 30, "window": 60}],
            "cache": [], "circuit_breakers": []
        }
        request("PUT", "config", settings, etag)
    finally:
        request("POST", "auth/logout", {})


if __name__ == "__main__":
    seed(sys.stdin.readline().strip())
