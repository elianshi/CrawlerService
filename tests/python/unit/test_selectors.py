"""CSS 选择器求值与分类单元用例（T-P1-10；lxml+soupsieve）。"""

from __future__ import annotations

from crawl_runtime.extract.selectors import (
    apply_remove_selectors,
    classify_matches,
    select_content_html,
    select_first_text,
)

NAV_HTML = (
    """<html>
<head><title>t</title></head>
<body>
<nav id="nav"><a href="/a">首页</a> <a href="/b">文档</a> <a href="/c">博客</a></nav>
<main><h1>标题</h1><p>"""
    + "正文内容。" * 20
    + """</p></main>
<footer><p>版权信息</p></footer>
</body>
</html>"""
)


def test_select_content_html() -> None:
    out = select_content_html(NAV_HTML, "main")
    assert out is not None
    assert "正文内容" in out
    assert "首页" not in out


def test_select_content_html_missing() -> None:
    assert select_content_html(NAV_HTML, "#nope") is None


def test_select_first_text() -> None:
    text = select_first_text(NAV_HTML, "h1")
    assert text == "标题"


def test_select_first_text_missing() -> None:
    assert select_first_text(NAV_HTML, "#nope") is None


def test_apply_remove_selectors() -> None:
    out = apply_remove_selectors(NAV_HTML, ["nav", "footer"])
    assert "首页" not in out
    assert "版权信息" not in out
    assert "正文内容" in out


def test_classify_matches_nav() -> None:
    m = classify_matches(NAV_HTML, "nav")
    assert m.matched == 1
    assert m.is_nav_footer is True
    assert m.is_content is False
    assert m.sample_texts


def test_classify_matches_footer() -> None:
    m = classify_matches(NAV_HTML, "footer")
    assert m.matched == 1
    assert m.is_nav_footer is True


def test_classify_matches_content() -> None:
    m = classify_matches(NAV_HTML, "main")
    assert m.matched == 1
    assert m.is_content is True


def test_classify_matches_missing_selector() -> None:
    m = classify_matches(NAV_HTML, "#nope")
    assert m.matched == 0
    assert m.is_content is False
    assert m.is_nav_footer is False


def test_classify_matches_content_heuristic() -> None:
    html = (
        """<html><body><div class="header">站点头部</div>
    <div class="content"><p>"""
        + "正文。" * 30
        + """</p></div></body></html>"""
    )
    m = classify_matches(html, ".content")
    assert m.matched == 1
    assert m.is_content is True


def test_classify_matches_empty_html() -> None:
    m = classify_matches("", "main")
    assert m.matched == 0
