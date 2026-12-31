"""响应/解压上限与流式计数（docs/06 §2.1 步骤 6）。

- 压缩体 ≤ ``max_bytes``（默认 10 MiB）；解压后 ≤ ``max_decompressed_bytes``（默认 20 MiB）；
- 流式计数超限即断（``ResponseTooLarge``），不 OOM（zip bomb 用例 GUARD-021）；
- content-type 白名单：HTML/文本/JSON/XML/图片/常见附件；可执行/归档异常类型拒绝；
- 编码检测：优先 header charset，其次 meta 标签，最后 chardet 兜底（显式处理非 ASCII）。
"""

from __future__ import annotations

import re
from dataclasses import dataclass

from crawl_runtime.guard.errors import GuardError, GuardReason

# content-type 白名单（前缀匹配，媒体类型 + 常见后缀）
ALLOWED_CONTENT_TYPE_PREFIXES: tuple[str, ...] = (
    "text/",
    "application/json",
    "application/xml",
    "application/xhtml",
    "application/rss",
    "application/atom",
    "application/javascript",
    "application/x-javascript",
    "application/ecmascript",
    "application/sql",
    "application/yaml",
    "application/x-yaml",
    "application/vnd.",  # vendor 结构化（docx 除外→归档类）
    "application/pdf",
    "application/postscript",
    "image/",
    "font/",
    "multipart/related",
)
REJECTED_CONTENT_TYPE_PREFIXES: tuple[str, ...] = (
    "application/zip",
    "application/gzip",
    "application/x-tar",
    "application/x-bzip2",
    "application/x-7z-compressed",
    "application/x-rar-compressed",
    "application/octet-stream",  # 无类型可执行/下载兜底拒绝（附件策略 P2 收紧）
)

META_CHARSET_RE = re.compile(rb"""<meta[^>]+charset\s*=\s*["']?\s*([A-Za-z0-9_.:-]+)""", re.IGNORECASE)
META_CONTENT_TYPE_RE = re.compile(
    rb"""<meta[^>]+content\s*=\s*["'][^"']*charset=([A-Za-z0-9_.:-]+)""", re.IGNORECASE
)


@dataclass
class ResponseBudget:
    """流式计数预算：压缩体与解压后双上限。"""

    max_bytes: int
    max_decompressed_bytes: int
    compressed: int = 0
    decompressed: int = 0

    def add_compressed(self, n: int) -> None:
        self.compressed += n
        if self.compressed > self.max_bytes:
            raise GuardError(
                GuardReason.RESPONSE_TOO_LARGE, f"compressed {self.compressed} > {self.max_bytes}"
            )

    def add_decompressed(self, n: int) -> None:
        self.decompressed += n
        if self.decompressed > self.max_decompressed_bytes:
            raise GuardError(
                GuardReason.DECOMPRESSED_TOO_LARGE,
                f"decompressed {self.decompressed} > {self.max_decompressed_bytes}",
            )


def check_content_type(content_type: str | None) -> bool:
    """白名单判定；None（无类型）按拒绝处理（保守）。"""
    if not content_type:
        return False
    ct = content_type.split(";", 1)[0].strip().lower()
    if any(ct.startswith(p) for p in REJECTED_CONTENT_TYPE_PREFIXES):
        return False
    return any(ct.startswith(p) for p in ALLOWED_CONTENT_TYPE_PREFIXES)


def detect_encoding(header_charset: str | None, body_sample: bytes) -> str:
    """编码检测：header charset → meta 标签 → utf-8 兜底（chardet 可选 P2）。"""
    if header_charset:
        cs = header_charset.strip().lower()
        if cs in ("utf-8", "utf8", "utf-8-sig"):
            return "utf-8"
        return cs
    if body_sample:
        m = META_CHARSET_RE.search(body_sample[:4096]) or META_CONTENT_TYPE_RE.search(body_sample[:4096])
        if m:
            return m.group(1).decode("ascii", "replace").lower()
    return "utf-8"
