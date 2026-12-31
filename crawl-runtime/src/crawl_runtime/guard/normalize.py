"""语法校验与规范化（docs/06 §2.1 步骤 1–2）。

主机名按「合法域名或规范 IP 字面量」白名单式解析：
- 域名：点分 label，label 为 ``[A-Za-z0-9-]``（不含下划线），首尾非 ``-``；
- IPv4：点分四段十进制（0–255，**不接受**前导零/十六进制/八进制/短格式——
  ``2130706433``、``0177.0.0.1``、``0x7f.1``、``127.1`` 一律语法拒绝，覆盖 SSRF 绕过）；
- IPv6：方括号字面量（含 zone id 拒绝）；
- IDN：先转 punycode 再校验；
- 拒绝 userinfo、非 http(s)、控制字符、超长（≤2048）、非默认端口仅 80/443。

注意：``http://2130706433`` 等短格式按契约向量期望 ``url_blocked_private_address``
（cases G09–G11），即它们落入「字面量分类」路径而非纯语法拒绝——见 ``classify_host``。
"""

from __future__ import annotations

import ipaddress
import re
from dataclasses import dataclass
from urllib.parse import urlsplit, urlunsplit

import idna

from crawl_runtime.guard.errors import GuardError, GuardReason

CONTROL_CHARS = re.compile(r"[\x00-\x1f\x7f]")
LABEL_RE = re.compile(r"^(?!-)[A-Za-z0-9-]{1,63}(?<!-)$")
IPV4_OCTET_RE = re.compile(r"^(0|[1-9][0-9]{0,2})$")
# 纯十进制整数主机（2130706433）与点分形式（0177.0.0.1 / 0x7f.1 / 127.1）
DECIMAL_INT_RE = re.compile(r"^[0-9]+$")
DOTTED_NUMERIC_RE = re.compile(r"^(0[xX][0-9a-fA-F]+|0[0-7]+|[0-9]+)(\.(0[xX][0-9a-fA-F]+|0[0-7]+|[0-9]+))*$")


@dataclass(frozen=True)
class NormalizedUrl:
    url: str
    scheme: str
    host: str  # 规范化后（punycode / 小写）
    port: int
    path: str

    def replace_host(self, host: str, port: int | None = None) -> NormalizedUrl:
        p = port if port is not None else self.port
        netloc = f"[{host}]" if ":" in host else host
        if p not in (80, 443) or (p == 80 and self.scheme == "https") or (p == 443 and self.scheme == "http"):
            netloc = f"{netloc}:{p}"
        return NormalizedUrl(
            urlunsplit((self.scheme, netloc, self.path, "", "")),
            self.scheme,
            host,
            p,
            self.path,
        )


def is_ip_literal(host: str) -> bool:
    """host 是否为 IP 字面量（v4 点分 / v6 方括号已剥）。"""
    try:
        ipaddress.ip_address(host)
    except ValueError:
        return False
    return True


def _short_form_ip(host: str) -> ipaddress.IPv4Address | None:
    """十进制整数 / 点分短格式（inet_aton 兼容形式）→ IPv4；非短格式返回 None。

    仅用于分类（按契约 G09–G11 期望拒绝为私网）；不进入连接层。
    """
    import socket

    try:
        packed = socket.inet_aton(host)
    except OSError:
        return None
    return ipaddress.IPv4Address(packed)


def classify_host_syntax(host: str) -> tuple[str, ipaddress.IPv4Address | ipaddress.IPv6Address | None]:
    """返回 ``(host_for_checks, literal_ip_or_None)``。

    - IP 字面量：规范形式直接解析；短格式（十进制整数/点分缩写）解析为 IPv4；
    - 域名：IDN→punycode 小写，逐 label 校验；
    - 其他：抛 ``GuardError(INVALID_URL)``。
    """
    if not host:
        raise GuardError(GuardReason.INVALID_URL, "empty host")

    if host.startswith("[") and host.endswith("]"):
        try:
            return host, ipaddress.IPv6Address(host[1:-1])
        except ValueError as exc:
            raise GuardError(GuardReason.INVALID_URL, f"bad IPv6 literal: {host}") from exc

    # IPv6 字面量（urlsplit.hostname 已剥方括号，如 ``::1``）
    if ":" in host:
        try:
            return host, ipaddress.IPv6Address(host)
        except ValueError as exc:
            raise GuardError(GuardReason.INVALID_URL, f"bad IPv6 literal: {host}") from exc

    # 纯十进制整数（2130706433）或点分数字短格式（0177.0.0.1 / 0x7f.1 / 127.1）
    if DECIMAL_INT_RE.match(host) or DOTTED_NUMERIC_RE.match(host):
        ipv4 = _short_form_ip(host)
        if ipv4 is not None:
            return host, ipv4
        raise GuardError(GuardReason.INVALID_URL, f"bad numeric host: {host}")

    try:
        ipaddress.IPv4Address(host)
    except ValueError:
        pass
    else:
        return host, ipaddress.IPv4Address(host)

    # 域名：IDN → punycode
    try:
        encoded = idna.encode(host, uts46=True).decode("ascii").lower().rstrip(".")
    except (idna.IDNAError, UnicodeError) as exc:
        raise GuardError(GuardReason.INVALID_URL, f"bad IDN host: {host}") from exc
    if len(encoded) > 253:
        raise GuardError(GuardReason.INVALID_URL, "host too long")
    for label in encoded.split("."):
        if not LABEL_RE.match(label):
            raise GuardError(GuardReason.INVALID_URL, f"bad label in host: {host}")
    return encoded, None


def normalize_url(raw: str, *, max_length: int = 2048, allow_ports: list[int] | None = None) -> NormalizedUrl:
    """语法校验 + 规范化。拒绝：相对 URL、非 http(s)、userinfo、控制字符、超长、非法端口。"""
    allow = allow_ports if allow_ports is not None else [80, 443]
    if not raw or len(raw) > max_length:
        raise GuardError(GuardReason.INVALID_URL, f"url length {len(raw)} > {max_length}")
    if CONTROL_CHARS.search(raw):
        raise GuardError(GuardReason.INVALID_URL, "control characters in url")

    try:
        split = urlsplit(raw)
    except ValueError as exc:
        raise GuardError(GuardReason.INVALID_URL, "unparseable url") from exc

    scheme = split.scheme.lower()
    if scheme not in ("http", "https"):
        raise GuardError(GuardReason.INVALID_URL, f"scheme {scheme!r} not allowed")
    if split.netloc.find("@") >= 0:
        raise GuardError(GuardReason.INVALID_URL, "userinfo not allowed")

    host = split.hostname or ""
    try:
        port = split.port
    except ValueError as exc:
        raise GuardError(GuardReason.INVALID_URL, "bad port") from exc
    if port is None:
        port = 443 if scheme == "https" else 80
    if port not in allow:
        raise GuardError(GuardReason.INVALID_URL, f"port {port} not in allowlist {allow}")

    # IPv6 字面量：urlsplit.hostname 已剥方括号；重建 netloc 时必须还原
    is_ipv6_literal = ":" in host
    normalized_host, _ = classify_host_syntax(host)
    if not normalized_host:
        raise GuardError(GuardReason.INVALID_URL, "empty host")

    path = split.path or "/"
    # 用规范化 host/port 重建 url（保留 query）；IDN 转换后 url 也应为 punycode
    netloc = f"[{normalized_host}]" if is_ipv6_literal else normalized_host
    if port != (443 if scheme == "https" else 80):
        netloc = f"{netloc}:{port}"
    query = f"?{split.query}" if split.query else ""
    return NormalizedUrl(
        url=f"{scheme}://{netloc}{path}{query}",
        scheme=scheme,
        host=normalized_host,
        port=port,
        path=path,
    )
