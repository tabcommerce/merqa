"""Temporary IP setup. Never serve application files or accept shell arguments."""

import hmac
import ipaddress
import json
import re
import secrets
import socket
import ssl
import subprocess
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

HERE = Path(__file__).resolve().parent


def address(candidates):
    for raw in candidates:
        ip = ipaddress.ip_address(raw)
        if (
            ip.is_global
            and not ip.is_multicast
            and not ip.is_reserved
            and "%" not in raw
        ):
            return str(ip)
    raise ValueError(
        "No public IP detected. Check the network or run the domain installer."
    )


def detect():
    # Ask the routing table first. This needs no external HTTP service.
    for family, dest in [
        (socket.AF_INET, "1.1.1.1"),
        (socket.AF_INET6, "2606:4700:4700::1111"),
    ]:
        try:
            with socket.socket(family, socket.SOCK_DGRAM) as sock:
                sock.connect((dest, 443))
                return address([sock.getsockname()[0]])
        except (OSError, ValueError):
            continue
    # Hosts behind 1:1 NAT still have to pass the inbound ACME challenge.
    return address(
        [
            subprocess.check_output(
                ["curl", "-qfsS", "--max-time", "8", "https://api.ipify.org"], text=True
            ).strip()
        ]
    )


def plan(raw):
    if not isinstance(raw, str):
        raise ValueError
    name = (
        raw.strip()
        .lower()
        .removeprefix("https://")
        .removeprefix("http://")
        .removesuffix("/")
    )
    if len(name) > 247 or not re.fullmatch(
        r"([a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}", name
    ):
        raise ValueError
    return name, name + "/admin"


def resolve(name):
    return {
        r[4][0] for r in socket.getaddrinfo(name + ".", None, type=socket.SOCK_STREAM)
    }


def matches(name, ip):
    try:
        return resolve(name) == {ip}
    except socket.gaierror:
        return False


class Setup(ThreadingHTTPServer):
    request_queue_size = 32

    def __init__(self, bind, ip, install, context=None):
        self.address_family = socket.AF_INET6 if ":" in bind[0] else socket.AF_INET
        self.ip = address([ip])
        self.host = "[" + ip + "]" if ":" in ip else ip
        self.secret = secrets.token_urlsafe(32)
        self.deadline = time.monotonic() + 1200
        self.install = install
        self.running = threading.Lock()
        self.done = False
        self.failed = False
        self.context = context
        self.slots = threading.BoundedSemaphore(24)
        self.released = False
        super().__init__(bind, Handler)

    def process_request(self, request, client_address):
        if not self.slots.acquire(False):
            request.close()
            return
        super().process_request(request, client_address)

    def process_request_thread(self, request, client_address):
        try:
            request.settimeout(8)
            if self.context:
                request = self.context.wrap_socket(request, server_side=True)
            super().process_request_thread(request, client_address)
        except OSError:
            request.close()
        finally:
            self.slots.release()

    def release(self):
        # Keep the accepted TLS socket open for the final response. Only
        # the listening socket must move to the normal storefront.
        self.released = True
        self.socket.close()


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def reply(self, status, data):
        is_page = isinstance(data, bytes)
        body = data if is_page else json.dumps(data).encode()
        self.send_response(status)
        self.send_header(
            "Content-Type",
            "text/html; charset=utf-8" if is_page else "application/json",
        )
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-store")
        self.send_header("Referrer-Policy", "strict-origin")
        self.send_header("X-Content-Type-Options", "nosniff")
        self.send_header(
            "Content-Security-Policy",
            "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; form-action https://setup.merqa.app; base-uri 'none'; frame-ancestors 'none'",
        )
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path != "/" or self.headers.get("Host") != self.server.host:
            return self.reply(404, {})
        self.reply(200, (HERE / "setup.html").read_bytes())

    def do_POST(self):
        s = self.server
        if (
            self.headers.get("Host") != s.host
            or self.headers.get("Origin") != "https://" + s.host
            or self.headers.get("Content-Type") != "application/json"
            or not hmac.compare_digest(
                self.headers.get("Authorization", "").encode(),
                ("Bearer " + s.secret).encode(),
            )
            or time.monotonic() >= s.deadline
        ):
            return self.reply(403, {})
        if self.path not in ("/api/plan", "/api/check", "/api/install"):
            return self.reply(404, {})
        try:
            length = int(self.headers.get("Content-Length", "0"))
            if not 0 < length <= 1024 or "Transfer-Encoding" in self.headers:
                raise ValueError
            body = json.loads(self.rfile.read(length))
            if not isinstance(body, dict) or set(body) - {"shop", "empty", "directory"}:
                raise ValueError
            shop, admin = plan(body.get("shop"))
            empty = body.get("empty", False)
            directory = body.get("directory", False)
            if not isinstance(empty, bool) or not isinstance(directory, bool):
                raise ValueError
        except (ValueError, RecursionError):
            return self.reply(400, {})
        if not s.running.acquire(False):
            return self.reply(409, {})
        try:
            if s.done:
                return self.reply(409, {})
            # Do not seed a negative DNS cache before the user has created
            # the records. Some recursive servers retain NXDOMAIN for 30 min.
            if self.path == "/api/plan":
                return self.reply(200, dict(shop=shop, admin=admin, ip=s.ip))
            pending = [] if matches(shop, s.ip) else [shop]
            if self.path == "/api/check" or pending:
                return self.reply(
                    200, dict(shop=shop, admin=admin, ip=s.ip, pending=pending)
                )
            try:
                links = s.install(shop, admin, empty, s.release, directory)
            except (
                OSError,
                SystemExit,
                subprocess.CalledProcessError,
                ValueError,
            ) as exc:
                print("Setup failed:", type(exc).__name__, flush=True)
                s.failed = s.done = True
                return self.reply(500, {})
            s.done = True
            self.reply(200, {"links": links})
        finally:
            s.running.release()


def serve(install):
    ip = detect()
    with tempfile.TemporaryDirectory() as tmp:
        pem = Path(tmp) / "wizard.pem"
        print(
            "Securing the setup link with Let's Encrypt. Keep ports 80 and 443 open.",
            flush=True,
        )
        subprocess.run([HERE / "merqa-server", "setup-cert", ip, pem], check=True)
        ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        ctx.minimum_version = ssl.TLSVersion.TLSv1_2
        ctx.load_cert_chain(pem)
    with Setup(("::" if ":" in ip else "0.0.0.0", 443), ip, install, ctx) as server:
        server.timeout = 0.4
        print(
            f"Open this private link within 20 minutes. Keep this window open.\nhttps://{server.host}/#token={server.secret}",
            flush=True,
        )
        while (
            not server.done
            and not server.released
            and time.monotonic() < server.deadline
        ):
            server.handle_request()
        # The service may have taken over port 443 while the last request
        # is still waiting for the store's readiness probe.
        with server.running:
            if server.failed:
                raise SystemExit(
                    "Installation failed. See the message above and retry with the same domains."
                )
            if not server.done:
                raise SystemExit("Setup link expired. Run the installer again.")
