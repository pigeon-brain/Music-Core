"""Explicit local-device access and identity-verified Tailscale Serve access.

Run Uvicorn with proxy_headers=False: client must be the TCP peer, never XFF.
Serve must run on this host and proxy to its loopback listener. No subnet/IP
range alone grants access, and incoming user identity headers are not trusted.
"""
import ipaddress
import json
import subprocess
import threading
import time
from datetime import datetime, timezone
from urllib.parse import urlsplit

from fastapi import HTTPException, Request


def origin_key(value: str):
    try:
        url = urlsplit(value)
        if url.scheme not in {"http", "https"} or not url.hostname or url.username or url.password:
            return None
        if url.path not in {"", "/"} or url.query or url.fragment:
            return None
        return url.scheme.lower(), url.hostname.lower(), url.port or (443 if url.scheme == "https" else 80)
    except ValueError:
        return None


def peer_ip(raw: str):
    try:
        value = ipaddress.ip_address(raw)
        return value.ipv4_mapped if isinstance(value, ipaddress.IPv6Address) and value.ipv4_mapped else value
    except ValueError:
        return None


class TrustedAccess:
    def __init__(self, settings):
        self.settings = settings
        self.local_origins = {origin_key(v) for v in settings.local_origins} - {None}
        self.serve_origins = {origin_key(v) for v in settings.tailscale_origins} - {None}
        self.cache = {}
        self.lock = threading.Lock()

    def command(self, *arguments):
        result = subprocess.run([self.settings.tailscale_cli, *arguments],
            capture_output=True, text=True, encoding="utf-8", timeout=3, check=True,
            creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))
        value = json.loads(result.stdout)
        if not isinstance(value, dict):
            raise ValueError("Invalid local Tailscale response")
        return value

    def self_identity(self, address):
        # `tailscale whois` looks up peers and excludes this node itself.
        # Visiting the Serve URL from the host is verified against local status.
        try:
            status = self.command("status", "--json")
            node = status.get("Self") or {}
            addresses = [ipaddress.ip_address(v) for v in node.get("TailscaleIPs", [])]
            if status.get("BackendState") != "Running" or peer_ip(address) not in addresses:
                return None
            return {"Node": {"ID": node.get("NodeID") or node.get("ID"), "StableID": node.get("ID"),
                    "User": node.get("UserID"), "Addresses": [f"{v}/{v.max_prefixlen}" for v in addresses],
                    "Expired": node.get("Expired", False), "KeyExpiry": node.get("KeyExpiry"),
                    "Tags": node.get("Tags", [])}, "UserProfile": {"ID": node.get("UserID")}}
        except (OSError, subprocess.SubprocessError, ValueError, TypeError):
            return None

    def whois(self, address: str):
        # A short cache avoids launching a CLI for each catalog/artwork request.
        with self.lock:
            cached = self.cache.get(address)
            if cached and cached[0] > time.monotonic():
                return cached[1]
        try:
            identity = self.command("whois", "--json", address)
        except (OSError, subprocess.SubprocessError, ValueError):
            identity = self.self_identity(address)
        if not identity:
            return None
        with self.lock:
            if len(self.cache) >= 256:
                self.cache.clear()
            self.cache[address] = (time.monotonic() + 5, identity)
        return identity

    def authorized_node(self, address: str):
        parsed = peer_ip(address)
        if parsed is None or not (parsed in ipaddress.ip_network("100.64.0.0/10") if parsed.version == 4
                                  else parsed in ipaddress.ip_network("fd7a:115c:a1e0::/48")):
            return False
        identity = self.whois(str(parsed))
        if not identity:
            return False
        node = identity.get("Node") or {}
        profile = identity.get("UserProfile") or {}
        if not node.get("ID") or node.get("Expired"):
            return False
        try:
            addresses = {ipaddress.ip_interface(v).ip for v in node.get("Addresses", [])}
            expires = node.get("KeyExpiry")
            if expires and not expires.startswith("0001-"):
                if datetime.fromisoformat(expires.replace("Z", "+00:00")) <= datetime.now(timezone.utc):
                    return False
        except (ValueError, TypeError):
            return False
        if parsed not in addresses:
            return False
        # Shared external users and unrelated tagged nodes are not auto-admins.
        if node.get("Tags"):
            return str(node.get("StableID", "")) in self.settings.tailscale_node_ids
        return (str(node.get("User", "")) in self.settings.tailscale_user_ids and
                str(profile.get("ID", "")) == str(node.get("User")))

    def verify_browser(self, request: Request, expected_origin):
        origin = request.headers.get("origin")
        if origin and origin_key(origin) != expected_origin:
            raise HTTPException(403, "다른 웹사이트에서 보낸 요청은 허용하지 않습니다.")
        if request.headers.get("sec-fetch-site") == "cross-site":
            raise HTTPException(403, "같은 Core 화면에서 다시 시도하세요.")
        if request.method not in {"GET", "HEAD", "OPTIONS"} and request.headers.get("x-music-core-request") != "controller":
            raise HTTPException(403, "Core 요청 확인 헤더가 필요합니다.")

    def mode(self, request: Request):
        peer = peer_ip(request.client.host) if request.client else None
        if peer is None or not peer.is_loopback:
            return None
        headers = request.headers
        forwarded = any(k == "forwarded" or k.startswith(("x-forwarded-", "tailscale-")) for k in headers)
        if forwarded:
            if "tailscale-funnel-request" in headers:
                return None
            origin = origin_key(f"{headers.get('x-forwarded-proto', 'http')}://{headers.get('x-forwarded-host', '')}")
            if origin not in self.serve_origins:
                return None
            self.verify_browser(request, origin)
            if self.authorized_node(headers.get("x-forwarded-for", "")):
                return "tailscale"
            return None
        origin = origin_key(f"{request.url.scheme}://{headers.get('host', '')}")
        if origin not in self.local_origins:
            return None
        self.verify_browser(request, origin)
        return "local"
