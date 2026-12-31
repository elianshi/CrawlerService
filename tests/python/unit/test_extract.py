"""抽取与信号单元用例（T-P1-10；trafilatura 引擎 / signals / site-profile 对齐）。"""

from __future__ import annotations

from crawl_runtime.extract.signals import (
    FRAMEWORK_ENUM,
    RENDERING_ENUM,
    extract_signals,
    signals_for_profile,
)
from crawl_runtime.extract.trafilatura_engine import EXTRACTION_VERSION, extract_html

SSR_HTML = (
    """<!DOCTYPE html>
<html>
<head><title>示例页</title></head>
<body>
<article>
<h1>标题</h1>
<p>这是一段足够长的正文内容，用于触发 trafilatura 抽取与质量分。"""
    + "正文内容填充。" * 30
    + """</p>
<p><a href="https://example.com/link1">链接一</a></p>
</article>
</body>
</html>"""
)


def test_extract_html_basic() -> None:
    out = extract_html(SSR_HTML, url="https://example.com/a")
    assert out.markdown is not None
    assert out.markdown_chars > 0
    assert out.title == "标题"  # trafilatura 取正文首个标题（非 <title>）
    assert out.extraction_version == EXTRACTION_VERSION
    assert 0.0 < out.quality <= 1.0


def test_extract_empty_html() -> None:
    out = extract_html("")
    assert out.markdown is None
    assert out.quality == 0.0


def test_extract_links_collected() -> None:
    out = extract_html(SSR_HTML, url="https://example.com/a")
    assert isinstance(out.links, list)
    assert out.extraction_version == EXTRACTION_VERSION


def test_extract_remove_selectors() -> None:
    html = (
        """<html><body><nav>导航</nav><p>""" + "正文。" * 100 + """</p></body></html>"""
    )
    out = extract_html(html, remove_selectors=["nav"])
    assert out.markdown is not None
    assert "导航" not in (out.markdown or "")
    assert out.markdown_chars > 0


def test_extract_content_selector() -> None:
    html = (
        """<html><body><div id="other">无关"""
        + "内容。" * 50
        + """</div>
    <main><p>"""
        + "主体。" * 50
        + """</p></main></body></html>"""
    )
    out = extract_html(html, selectors={"content": "main"})
    assert out.markdown is not None
    assert "无关" not in (out.markdown or "")


def test_extract_max_chars_truncation() -> None:
    out = extract_html(SSR_HTML, max_chars=10)
    assert out.markdown is not None
    assert out.markdown_chars <= 10


# ── signals ──


def test_signals_next() -> None:
    html = (
        """<html><body><div id="__next_data__">x</div>"""
        + "正文" * 50
        + """</body></html>"""
    )
    sig = extract_signals(html)
    assert sig.framework == "next"


def test_signals_nuxt() -> None:
    html = (
        """<html><body><div id="__NUXT__">x</div>"""
        + "正文" * 50
        + """</body></html>"""
    )
    sig = extract_signals(html)
    assert sig.framework == "nuxt"


def test_signals_wordpress_generator() -> None:
    html = (
        """<html><head><meta name="generator" content="WordPress 6.4"></head>
    <body>"""
        + "正文" * 50
        + """</body></html>"""
    )
    sig = extract_signals(html)
    assert sig.framework == "wordpress"


def test_signals_docusaurus_generator() -> None:
    html = (
        """<html><head><meta name="generator" content="Docusaurus v3"></head>
    <body>"""
        + "正文" * 50
        + """</body></html>"""
    )
    sig = extract_signals(html)
    assert sig.framework == "docusaurus"


def test_signals_react_hint_only() -> None:
    html = (
        """<html><body><div data-reactroot>x</div>"""
        + "正文" * 50
        + """</body></html>"""
    )
    sig = extract_signals(html)
    assert sig.framework == "unknown"
    assert any("react" in n for n in sig.notes)


def test_signals_plain_html_ssr() -> None:
    sig = extract_signals(SSR_HTML)
    assert sig.framework in FRAMEWORK_ENUM
    assert sig.rendering in RENDERING_ENUM
    assert sig.script_count == 0
    assert sig.has_noscript is False


def test_signals_js_shell_csr() -> None:
    html = """<html><body><div id="root"><noscript>需要 JS</noscript></div>
    <script src="/app.js"></script><script src="/vendor.js"></script><script src="/api/data.json"></script>
    </body></html>"""
    sig = extract_signals(html)
    assert sig.requires_js is True
    assert sig.rendering == "csr"
    assert sig.has_noscript is True


def test_signals_api_endpoint_hints() -> None:
    html = (
        """<html><head><script src="https://cdn.example.com/api/v1.js"></script></head>
    <body>"""
        + "正文" * 50
        + """</body></html>"""
    )
    sig = extract_signals(html)
    assert sig.api_endpoint_hints


def test_signals_for_profile_enum_alignment() -> None:
    sig = extract_signals(SSR_HTML)
    out = signals_for_profile(sig)
    assert out["framework"] in FRAMEWORK_ENUM
    assert out["rendering"] in RENDERING_ENUM
    assert isinstance(out["requires_js"], bool)


def test_signals_rendered_text_spa() -> None:
    html = """<html><body><div id="app"></div><noscript>JS</noscript>
    <script src="/main.js"></script></body></html>"""
    sig = extract_signals(html, rendered_text="渲染后的大段正文内容" * 50)
    assert sig.requires_js is True
    assert sig.rendering == "csr"
