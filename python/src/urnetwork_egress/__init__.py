"""URnetwork's one-line local egress for agents (DESIGN-COMPUTE §51.13).

Signed in with an agent key, it starts an HTTP proxy and a SOCKS5 proxy on
localhost whose connections leave through URnetwork, at the key's location and
under its caps::

    UR_AGENT_KEY=... urnetwork-egress            # or: python -m urnetwork_egress
    urnetwork-egress --key-file ~/.config/ur/agent-key --country de

It behaves as the Go egress (bringyour/egress) and the npm one
(@urnetwork/egress) do, flag for flag; sdk/egress/conformance runs all three
against the same fakes. Python's standard library only, and a package of its
own beside ``urnetwork``, so it runs without loading the native SDK.

The key is read from UR_AGENT_KEY, a file or the terminal, never from the
command line. The listeners stay on localhost unless --listen-any is given and
a password is set (UR_EGRESS_PASSWORD or --password-file).

The relay: the local HTTP proxy is a byte pipe to the hosted HTTPS proxy (TLS
to ``<token>.<host>:<port>``, the token in the host name being the proxy's only
credential); the local SOCKS5 proxy answers SOCKS5 itself and opens each
connection as a CONNECT through the hosted HTTPS proxy.
"""
from __future__ import annotations

import argparse
import asyncio
import base64
import getpass
import hmac
import ipaddress
import json
import os
import re
import signal
import ssl
import struct
import sys
import urllib.error
import urllib.parse
import urllib.request

VERSION = "0.0.0-dev"
MAX_HEAD_BYTES = 64 << 10
# An API key is "urn_" and 52 more characters (server session/client_session.go).
KEY_PATTERN = re.compile(r"urn_[A-Za-z0-9_-]{40,}")


class UsageError(Exception):
    pass


class RefusalError(Exception):
    pass


def refuse_key_in_args(args):
    for a in args:
        name = a.lstrip("-")
        if KEY_PATTERN.search(a) or name == "key" or name.startswith("key="):
            raise UsageError(
                "the agent key is never read from the command line: set UR_AGENT_KEY, "
                "use --key-file, or run in a terminal to be asked for it"
            )


def _parser():
    env = os.environ.get
    p = argparse.ArgumentParser(
        prog="urnetwork-egress",
        description="An HTTP and a SOCKS5 proxy on localhost, leaving through URnetwork. "
        "The agent key is read from UR_AGENT_KEY, from --key-file (or UR_AGENT_KEY_FILE), "
        "or from the terminal; never from the command line.",
        allow_abbrev=False,
    )
    p.add_argument("--http", default=env("UR_EGRESS_HTTP", "127.0.0.1:8080"),
                   help="the HTTP proxy's address (empty: no HTTP proxy)")
    p.add_argument("--socks", default=env("UR_EGRESS_SOCKS", "127.0.0.1:1080"),
                   help="the SOCKS5 proxy's address (empty: no SOCKS5 proxy)")
    p.add_argument("--listen-any", action="store_true",
                   help="allow addresses beyond localhost; needs a password")
    p.add_argument("--password-file", default=env("UR_EGRESS_PASSWORD_FILE", ""),
                   help="a file holding the local password (or UR_EGRESS_PASSWORD)")
    p.add_argument("--key-file", default=env("UR_AGENT_KEY_FILE", ""), help="a file holding the agent key")
    p.add_argument("--country", default=env("UR_EGRESS_COUNTRY", ""),
                   help="exit in this country, by its two-letter code")
    p.add_argument("--location-id", default=env("UR_EGRESS_LOCATION_ID", ""), help="exit at this location id")
    p.add_argument("--api-url", default=env("UR_API_URL", "https://api.bringyour.com"), help="the URnetwork api")
    p.add_argument("--ca-file", default=env("UR_EGRESS_CA_FILE", ""),
                   help="extra CA certificates (PEM) to trust for the api and the hosted proxy")
    p.add_argument("--version", action="store_true", help="print the version")
    return p


def parse_config(args):
    refuse_key_in_args(args)
    cfg = _parser().parse_args(args)
    cfg.password = os.environ.get("UR_EGRESS_PASSWORD", "")
    if cfg.password_file:
        try:
            with open(cfg.password_file, encoding="utf-8") as f:
                cfg.password = f.read().strip()
        except OSError as e:
            raise UsageError(f"the password file: {e}")
    return cfg


def split_host_port(addr):
    m = re.fullmatch(r"\[([^\]]+)\]:(\d+)", addr) or re.fullmatch(r"([^:]*):(\d+)", addr)
    if not m:
        raise UsageError(f'"{addr}" is not host:port')
    return m.group(1), int(m.group(2))


def is_loopback(addr):
    host, _ = split_host_port(addr)
    if host == "localhost":
        return True
    try:
        return ipaddress.ip_address(host).is_loopback
    except ValueError:
        # a name other than localhost could resolve anywhere
        return False


def check_listen(cfg):
    """Both listeners stay on localhost unless --listen-any and a password say otherwise (AGENT-24 step 2)."""
    if not cfg.http and not cfg.socks:
        raise UsageError("both proxies are off: set --http or --socks")
    for addr in (cfg.http, cfg.socks):
        if not addr or is_loopback(addr):
            continue
        if not cfg.listen_any:
            raise UsageError(
                f"{addr} is beyond localhost: add --listen-any and set a password "
                "(UR_EGRESS_PASSWORD or --password-file)"
            )
        if not cfg.password:
            raise UsageError(
                f"{addr} is beyond localhost: --listen-any needs a password (UR_EGRESS_PASSWORD or --password-file)"
            )


def read_key(key_file):
    if key_file:
        try:
            with open(key_file, encoding="utf-8") as f:
                key = f.read().strip()
        except OSError as e:
            raise UsageError(f"the key file: {e}")
        if not key:
            raise UsageError("the key file is empty")
        return key
    key = os.environ.get("UR_AGENT_KEY", "").strip()
    if key:
        return key
    if sys.stdin is not None and sys.stdin.isatty():
        key = getpass.getpass("Agent key: ").strip()
        if not key:
            raise UsageError("no agent key was entered")
        return key
    raise UsageError("no agent key: set UR_AGENT_KEY, use --key-file, or run in a terminal to be asked for it")


def tls_context(ca_file):
    ctx = ssl.create_default_context()
    ctx.minimum_version = ssl.TLSVersion.TLSv1_2
    if ca_file:
        try:
            ctx.load_verify_locations(cafile=ca_file)
        except (OSError, ssl.SSLError) as e:
            raise UsageError(f"the CA file: {e}")
    return ctx


class ApiKeySignIn:
    """The sign-in.

    TODO(track A, server branch feat/agents-accounts-1218): agent keys add caps,
    allowed locations, an expiry, revoke and a payment cap to today's ``urn_``
    API key; the server enforces them on these requests. When the key's allowed
    locations can be read, refuse a location the key doesn't allow here, and
    default to the key's own. Until then this is the stub: today's ``urn_`` key as
    a bearer on the api, as the Go egress's APIKeySignIn.
    """

    def __init__(self, api_url, key, ctx):
        self.api_url = api_url.rstrip("/")
        self.key = key
        self.ctx = ctx

    def _post(self, path, body):
        req = urllib.request.Request(
            self.api_url + path,
            data=json.dumps(body).encode(),
            method="POST",
            headers={
                "Content-Type": "application/json",
                "Authorization": f"Bearer {self.key}",
                "User-Agent": f"urnetwork-egress/{VERSION}",
            },
        )
        try:
            with urllib.request.urlopen(req, timeout=60, context=self.ctx) as res:
                data = res.read(1 << 20)
        except urllib.error.HTTPError as e:
            if e.code in (401, 403):
                raise RefusalError(f"the api refused the key (HTTP {e.code}): it may be revoked, expired or mistyped")
            if e.code == 402:
                raise RefusalError("the api answered 402: the key's network needs a plan or a top-up for this")
            raise RuntimeError(f"the api answered HTTP {e.code}")
        except (urllib.error.URLError, OSError) as e:
            raise RuntimeError(f"the api did not answer: {e}")
        try:
            return json.loads(data)
        except ValueError as e:
            raise RuntimeError(f"the api's answer is not json: {e}")

    def create_proxy(self, country_code="", location_id=""):
        if location_id:
            state = {"location": {"connect_location_id": {"location_id": location_id}}}
        elif country_code:
            state = {"country_code": country_code.lower()}
        else:
            state = {"location": {"connect_location_id": {"best_available": True}}}
        result = self._post("/network/auth-client", {
            "description": "egress",
            "device_spec": f"urnetwork-egress/{VERSION}",
            "proxy_config": {"initial_device_state": state},
        })
        e = result.get("error")
        if e:
            if e.get("upgrade_required"):
                raise RefusalError(
                    "the api refused the proxy: the network's plan doesn't allow another one (upgrade_required)")
            if e.get("client_limit_exceeded"):
                raise RefusalError("the api refused the proxy: the network is at its proxy or client limit "
                                   "(client_limit_exceeded); remove one and try again")
            raise RefusalError("the api refused the proxy" + (f": {e['message']}" if e.get("message") else ""))
        p = result.get("proxy_config_result") or {}
        if not p.get("https_proxy_url"):
            raise RuntimeError("the api created no proxy")
        return {"client_id": p.get("client_id") or result.get("client_id"), "https_proxy_url": p["https_proxy_url"]}

    def remove_proxy(self, proxy):
        if not proxy or not proxy.get("client_id"):
            return
        result = self._post("/network/remove-client", {"client_id": proxy["client_id"]})
        if result.get("error"):
            raise RuntimeError(f"the api did not remove the proxy: {result['error'].get('message', '')}")


def _location_text(cfg):
    if cfg.location_id:
        return f"location {cfg.location_id}"
    if cfg.country:
        return f"country {cfg.country.upper()}"
    return "best available location"


class Upstream:
    """The hosted HTTPS proxy."""

    def __init__(self, https_proxy_url, ctx):
        u = urllib.parse.urlsplit(https_proxy_url)
        if u.scheme != "https" or not u.hostname:
            raise RuntimeError("the api gave a proxy address the egress can't use")
        self.host = u.hostname
        self.port = u.port or 443
        self.ctx = ctx

    async def open(self):
        return await asyncio.wait_for(
            asyncio.open_connection(self.host, self.port, ssl=self.ctx, server_hostname=self.host), 30)


async def _copy(reader, writer):
    try:
        while True:
            data = await reader.read(65536)
            if not data:
                break
            writer.write(data)
            await writer.drain()
        if writer.can_write_eof():
            writer.write_eof()
        else:
            writer.close()
    except (ConnectionError, OSError, asyncio.CancelledError):
        writer.close()


async def _pipe(a_reader, a_writer, b_reader, b_writer):
    await asyncio.gather(_copy(a_reader, b_writer), _copy(b_reader, a_writer))
    for w in (a_writer, b_writer):
        w.close()


def _password_matches(want, got):
    return hmac.compare_digest(want.encode(), got.encode())


def _basic_password(value):
    m = re.fullmatch(r"\s*basic\s+(\S+)\s*", value, re.IGNORECASE)
    if not m:
        return None
    try:
        text = base64.b64decode(m.group(1)).decode("utf-8")
    except (ValueError, UnicodeDecodeError):
        return None
    _, sep, password = text.partition(":")
    return password if sep else None


async def _handle_http(reader, writer, upstream, password, logf):
    first = b""
    try:
        if password:
            head = await asyncio.wait_for(reader.readuntil(b"\r\n\r\n"), 30)
            lines = head.decode("latin-1").split("\r\n")
            authorized = False
            kept = []
            for i, line in enumerate(lines):
                name, sep, value = line.partition(":")
                if 0 < i and sep and name.strip().lower() == "proxy-authorization":
                    got = _basic_password(value)
                    if got is not None and _password_matches(password, got):
                        authorized = True
                    # never forwarded: the password is for this egress only
                    continue
                kept.append(line)
            if not authorized:
                writer.write(b'HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic '
                             b'realm="urnetwork-egress"\r\nContent-Length: 0\r\nConnection: close\r\n\r\n')
                await writer.drain()
                writer.close()
                return
            first = "\r\n".join(kept).encode("latin-1")
        try:
            up_reader, up_writer = await upstream.open()
        except (OSError, asyncio.TimeoutError, ssl.SSLError) as e:
            logf(f"http: the hosted proxy did not answer: {e}")
            writer.write(b"HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
            await writer.drain()
            writer.close()
            return
        if first:
            up_writer.write(first)
        await _pipe(reader, writer, up_reader, up_writer)
    except (asyncio.IncompleteReadError, asyncio.LimitOverrunError, asyncio.TimeoutError, ConnectionError, OSError):
        writer.close()


def _socks_reply(writer, code):
    writer.write(bytes([5, code, 0, 1, 0, 0, 0, 0, 0, 0]))


async def _handle_socks(reader, writer, upstream, password, logf):
    try:
        async def exact(n):
            return await asyncio.wait_for(reader.readexactly(n), 60)

        ver, nmethods = await exact(2)
        if ver != 5:
            writer.close()
            return
        methods = await exact(nmethods)
        want = 0x02 if password else 0x00
        if want not in methods:
            writer.write(bytes([5, 0xFF]))
            await writer.drain()
            writer.close()
            return
        writer.write(bytes([5, want]))
        if password:
            sub, ulen = await exact(2)
            if sub != 1:
                writer.close()
                return
            await exact(ulen)
            (plen,) = await exact(1)
            got = (await exact(plen)).decode("utf-8", "replace")
            if not _password_matches(password, got):
                writer.write(bytes([1, 1]))
                await writer.drain()
                writer.close()
                return
            writer.write(bytes([1, 0]))
        ver, cmd, _, atyp = await exact(4)
        if ver != 5:
            writer.close()
            return
        if atyp == 1:
            host = str(ipaddress.IPv4Address(await exact(4)))
        elif atyp == 4:
            host = str(ipaddress.IPv6Address(await exact(16)))
        elif atyp == 3:
            (n,) = await exact(1)
            host = (await exact(n)).decode("utf-8", "replace")
        else:
            _socks_reply(writer, 0x08)
            await writer.drain()
            writer.close()
            return
        (port,) = struct.unpack("!H", await exact(2))
        if cmd != 1:
            # BIND and UDP ASSOCIATE are not carried
            _socks_reply(writer, 0x07)
            await writer.drain()
            writer.close()
            return
        target = f"[{host}]:{port}" if ":" in host else f"{host}:{port}"
        try:
            up_reader, up_writer = await upstream.open()
        except (OSError, asyncio.TimeoutError, ssl.SSLError) as e:
            logf(f"socks5: the hosted proxy did not answer: {e}")
            _socks_reply(writer, 0x01)
            await writer.drain()
            writer.close()
            return
        up_writer.write(f"CONNECT {target} HTTP/1.1\r\nHost: {target}\r\n\r\n".encode())
        try:
            head = await asyncio.wait_for(up_reader.readuntil(b"\r\n\r\n"), 60)
            status = head.split(b"\r\n", 1)[0].split(b" ")[1].decode()
        except (asyncio.IncompleteReadError, asyncio.LimitOverrunError, asyncio.TimeoutError, IndexError, OSError):
            status = ""
        if status != "200":
            code = 0x04 if status in ("502", "504") else 0x05 if status in ("403", "407") else 0x01
            _socks_reply(writer, code)
            await writer.drain()
            up_writer.close()
            writer.close()
            return
        _socks_reply(writer, 0x00)
        await _pipe(reader, writer, up_reader, up_writer)
    except (asyncio.IncompleteReadError, asyncio.TimeoutError, ConnectionError, OSError):
        writer.close()


async def _start(addr, handler):
    host, port = split_host_port(addr)
    server = await asyncio.start_server(handler, host, port, limit=MAX_HEAD_BYTES)
    sockname = server.sockets[0].getsockname()
    text = f"[{sockname[0]}]:{sockname[1]}" if ":" in sockname[0] else f"{sockname[0]}:{sockname[1]}"
    return server, text


async def run(cfg, sign_in, ctx, logf, ready=None, stopped=None):
    """Signs in, creates the hosted proxy, serves both local proxies until `stopped` is set, then removes it."""
    check_listen(cfg)
    handlers = {}
    servers = []
    bound = {}

    def close_all():
        for s in servers:
            s.close()

    try:
        if cfg.http:
            server, bound["http"] = await _start(cfg.http, lambda r, w: handlers["http"](r, w))
            servers.append(server)
        if cfg.socks:
            server, bound["socks"] = await _start(cfg.socks, lambda r, w: handlers["socks"](r, w))
            servers.append(server)
    except OSError:
        close_all()
        raise
    try:
        proxy = await asyncio.to_thread(sign_in.create_proxy, cfg.country, cfg.location_id)
    except BaseException:
        close_all()
        raise

    async def remove_proxy():
        try:
            await asyncio.to_thread(sign_in.remove_proxy, proxy)
        except Exception as e:  # noqa: BLE001 - reported, the stop goes on
            logf(f"the hosted proxy was not removed ({e}); it is removed after about 30 days unused, "
                 "or remove it at ur.io/app/proxies")

    try:
        upstream = Upstream(proxy["https_proxy_url"], ctx)
    except RuntimeError:
        close_all()
        await remove_proxy()
        raise
    password = cfg.password or ""
    handlers["http"] = lambda r, w: _handle_http(r, w, upstream, password, logf)
    handlers["socks"] = lambda r, w: _handle_socks(r, w, upstream, password, logf)
    if ready:
        ready(bound)
    if stopped is None:
        stopped = asyncio.Event()
    await stopped.wait()
    close_all()
    await remove_proxy()


def main(argv=None):
    args = sys.argv[1:] if argv is None else argv

    def logf(message):
        print(f"egress: {message}", file=sys.stderr, flush=True)

    try:
        cfg = parse_config(args)
        if cfg.version:
            print(f"urnetwork-egress {VERSION}", file=sys.stderr)
            return 0
        # check the addresses before the key is used, so a refused start creates nothing
        check_listen(cfg)
        key = read_key(cfg.key_file)
        ctx = tls_context(cfg.ca_file)
    except UsageError as e:
        logf(str(e))
        return 2

    async def go():
        stopped = asyncio.Event()
        loop = asyncio.get_running_loop()
        for sig in (signal.SIGINT, signal.SIGTERM):
            try:
                loop.add_signal_handler(sig, stopped.set)
            except (NotImplementedError, RuntimeError):
                signal.signal(sig, lambda *_: loop.call_soon_threadsafe(stopped.set))

        def ready(bound):
            if "http" in bound:
                logf(f"HTTP proxy on http://{bound['http']}")
            if "socks" in bound:
                logf(f"SOCKS5 proxy on socks5h://{bound['socks']}")
            logf(f"leaving through URnetwork, {_location_text(cfg)}; Ctrl-C stops and removes the hosted proxy")

        await run(cfg, ApiKeySignIn(cfg.api_url, key, ctx), ctx, logf, ready=ready, stopped=stopped)

    try:
        asyncio.run(go())
    except RefusalError as e:
        logf(str(e))
        return 3
    except (RuntimeError, OSError, UsageError) as e:
        logf(str(e))
        return 1
    return 0
