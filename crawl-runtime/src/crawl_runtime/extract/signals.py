"""框架/SPA 信号特征提取（T-P1-10；输出对齐 ``site-profile.schema.json`` signals）。

检测：``__NEXT_DATA__``、``__NUXT__``、``data-reactroot``、``ng-version``、
Docusaurus/VitePress/GitBook/WordPress、noscript、脚本数、正文文本占比 →
``framework`` / ``rendering`` / ``requires_js`` 判定。
"""

from __future__ import annotations

import re
from dataclasses import dataclass, field

FRAMEWORK_ENUM = (
    "vitepress",
    "vuepress",
    "docusaurus",
    "next",
    "nuxt",
    "astro",
    "hugo",
    "gatsby",
    "wordpress",
    "gitbook",
    "mkdocs",
    "sveltekit",
    "unknown",
)
RENDERING_ENUM = ("ssr", "ssg", "csr", "hybrid")

_SCRIPT_SRC_RE = re.compile(r"<script[^>]+src=[\"']([^\"']+)", re.IGNORECASE)
_META_GENERATOR_RE = re.compile(
    r"""<meta[^>]+name=["']generator["'][^>]+content=["']([^"']+)""", re.IGNORECASE
)


@dataclass
class PageSignals:
    framework: str = "unknown"
    rendering: str = "unknown"  # 判定后收敛到枚举
    requires_js: bool = False
    script_count: int = 0
    text_ratio: float = 0.0
    has_noscript: bool = False
    api_endpoint_hints: list[str] = field(default_factory=list)
    notes: list[str] = field(default_factory=list)


def _count_scripts(html: str) -> int:
    return len(re.findall(r"<script\b", html, re.IGNORECASE))


def _strip_tags(html: str) -> str:
    return re.sub(r"<[^>]+>", " ", html)


def _text_ratio(html: str) -> float:
    text = _strip_tags(html)
    text = re.sub(r"\s+", " ", text).strip()
    if not html:
        return 0.0
    return round(len(text) / max(1, len(html)), 4)


def _detect_framework(html: str, html_lower: str) -> tuple[str, list[str]]:
    notes: list[str] = []
    checks: list[tuple[str, str]] = [
        ("__NEXT_DATA__", "next"),
        ('id="__NEXT_DATA__"', "next"),
        ("__NUXT__", "nuxt"),
        ("__NUXT_data", "nuxt"),
        ("data-reactroot", "react"),
        ("ng-version", "angular"),
        ("docusaurus", "docusaurus"),
        ("vitepress", "vitepress"),
        ("vuepress", "vuepress"),
        ("gitbook", "gitbook"),
        ("wp-content", "wordpress"),
        ("wp-json", "wordpress"),
        ("generator" , "generator"),
        ("astro", "astro"),
        ("gatsby", "gatsby"),
        ("mkdocs", "mkdocs"),
        ("svelte", "sveltekit"),
    ]
    found: dict[str, int] = {}
    for needle, fw in checks:
        if needle in html_lower:
            found[fw] = found.get(fw, 0) + 1
    # generator meta 优先
    m = _META_GENERATOR_RE.search(html)
    if m:
        gen = m.group(1).lower()
        notes.append(f"generator={gen}")
        if "docusaurus" in gen:
            return "docusaurus", notes
        if "vitepress" in gen or "vuepress" in gen:
            return ("vitepress" if "vitepress" in gen else "vuepress"), notes
        if "wordpress" in gen:
            return "wordpress", notes
        if "gitbook" in gen:
            return "gitbook", notes
        if "hugo" in gen:
            return "hugo", notes
        if "astro" in gen:
            return "astro", notes
        if "gatsby" in gen:
            return "gatsby", notes
        if "mkdocs" in gen:
            return "mkdocs", notes
    if found:
        # 取命中次数最多者；react/angular 单独提示（非枚举成员）
        best = max(found.items(), key=lambda kv: kv[1])
        if best[0] in ("react", "angular"):
            notes.append(f"framework_hint={best[0]}")
            return "unknown", notes
        return best[0], notes
    return "unknown", notes


def extract_signals(html: str, *, rendered_text: str | None = None) -> PageSignals:
    """对（静态或渲染后）HTML 求值信号。``rendered_text`` 为渲染后正文（SPA 判定用）。"""
    sig = PageSignals()
    html_lower = html.lower()
    sig.script_count = _count_scripts(html)
    sig.has_noscript = "<noscript" in html_lower
    sig.text_ratio = _text_ratio(html)

    fw, notes = _detect_framework(html, html_lower)
    sig.framework = fw if fw in FRAMEWORK_ENUM else "unknown"
    sig.notes.extend(notes)

    # JSON API 端点提示（fetch/嗅探线索）
    for src in _SCRIPT_SRC_RE.findall(html)[:50]:
        if "/api/" in src or src.endswith(".json"):
            sig.api_endpoint_hints.append(src)

    # JS 壳判定：noscript 且正文占比低 / 空容器 / 脚本多文本少
    if rendered_text is not None:
        rendered_ratio = len(rendered_text.strip()) / max(1, len(html))
        if sig.has_noscript and sig.text_ratio < 0.05:
            sig.requires_js = True
            sig.rendering = "csr"
        elif rendered_ratio > 0.3 and sig.text_ratio < 0.1:
            sig.requires_js = True
            sig.rendering = "csr"
        elif sig.text_ratio >= 0.1:
            sig.requires_js = False
            sig.rendering = "ssr" if fw != "unknown" else "ssg"
        else:
            sig.requires_js = True
            sig.rendering = "csr"
    else:
        if sig.has_noscript and sig.text_ratio < 0.05:
            sig.requires_js = True
            sig.rendering = "csr"
        elif sig.text_ratio < 0.08 and sig.script_count >= 3:
            sig.requires_js = True
            sig.rendering = "csr"
        else:
            sig.requires_js = False
            sig.rendering = "ssg" if fw != "unknown" else "ssr"

    return sig


def signals_for_profile(sig: PageSignals) -> dict[str, object]:
    """对齐 ``site-profile.schema.json`` signals 字段（部分由侦察阶段补全）。"""
    out: dict[str, object] = {
        "framework": sig.framework if sig.framework in FRAMEWORK_ENUM else "unknown",
        "rendering": sig.rendering if sig.rendering in RENDERING_ENUM else "ssr",
        "requires_js": sig.requires_js,
    }
    if sig.api_endpoint_hints:
        out["has_api_endpoints"] = True
    return out


__all__ = ["PageSignals", "extract_signals", "signals_for_profile", "FRAMEWORK_ENUM", "RENDERING_ENUM"]