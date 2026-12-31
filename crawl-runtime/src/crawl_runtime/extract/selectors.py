"""CSS 选择器求值（lxml + soupsieve；T-P1-10 ``/internal/v1/validate-selectors``）。

- ``select_content_html`` / ``select_first_text``：样本 DOM 上取内容/标题；
- ``apply_remove_selectors``：去除导航/页脚等；
- ``classify_matches``：命中数 + 是否正文（content 信号）+ 是否导航页脚（nav/footer 信号）；
- 无效选择器/无效 DOM 不抛错，返回 0 命中（校验器容错）。
"""

from __future__ import annotations

import re
from dataclasses import dataclass

import soupsieve
from lxml import html as lxml_html

NAV_FOOTER_RE = re.compile(
    r"(^|[-_ ])(nav|navbar|footer|sidebar|menu|breadcrumb|pagination)([-_ ]|$)", re.IGNORECASE
)
CONTENT_HINT_RE = re.compile(
    r"(^|[-_ ])(content|article|main|post|doc|body|entry|markdown)([-_ ]|$)", re.IGNORECASE
)


@dataclass(frozen=True)
class SelectorMatch:
    selector: str
    matched: int
    is_content: bool
    is_nav_footer: bool
    sample_texts: list[str]


def _parse_document(html: str) -> lxml_html.HtmlElement | None:
    if not html.strip():
        return None
    try:
        return lxml_html.fromstring(html)
    except lxml_html.ParserError:
        try:
            return lxml_html.document_fromstring(html)
        except Exception:
            return None


def _select(tree: lxml_html.HtmlElement, selector: str) -> list[lxml_html.HtmlElement]:
    try:
        result: list[lxml_html.HtmlElement] = tree.cssselect(selector)
        return result
    except Exception:
        # lxml 内置 cssselect 缺失时退回 soupsieve 手工求值
        try:
            pattern = soupsieve.compile(selector)
        except Exception:
            return []
        return [el for el in tree.iter() if pattern.match(el)]


def _text_of(el: lxml_html.HtmlElement) -> str:
    return (el.text_content() or "").strip()[:200]


def select_content_html(html: str, selector: str) -> str | None:
    tree = _parse_document(html)
    if tree is None:
        return None
    matches = _select(tree, selector)
    if not matches:
        return None
    out: str = lxml_html.tostring(matches[0], encoding="unicode")
    return out


def select_first_text(html: str, selector: str) -> str | None:
    tree = _parse_document(html)
    if tree is None:
        return None
    matches = _select(tree, selector)
    if not matches:
        return None
    return _text_of(matches[0]) or None


def apply_remove_selectors(html: str, selectors: list[str]) -> str:
    tree = _parse_document(html)
    if tree is None:
        return html
    for selector in selectors:
        for el in _select(tree, selector):
            parent = el.getparent()
            if parent is not None:
                parent.remove(el)
    out: str = lxml_html.tostring(tree, encoding="unicode")
    return out


def classify_matches(html: str, selector: str) -> SelectorMatch:
    """命中数 + 正文/导航页脚分类（启发式：标签/类名/id + 文本占比）。"""
    tree = _parse_document(html)
    if tree is None:
        return SelectorMatch(
            selector=selector, matched=0, is_content=False, is_nav_footer=False, sample_texts=[]
        )
    matches = _select(tree, selector)
    if not matches:
        return SelectorMatch(
            selector=selector, matched=0, is_content=False, is_nav_footer=False, sample_texts=[]
        )

    is_nav_footer = False
    is_content = False
    samples: list[str] = []
    body_text = _text_of(tree) or ""
    for el in matches[:20]:
        tag = (el.tag if isinstance(el.tag, str) else "").lower()
        attrs = " ".join(str(v) for v in (el.get("class"), el.get("id"), el.get("role")) if v)
        haystack = f"{tag} {attrs}"
        if tag in ("nav", "footer", "aside", "header") or NAV_FOOTER_RE.search(haystack):
            is_nav_footer = True
        if tag in ("main", "article") or CONTENT_HINT_RE.search(haystack):
            is_content = True
        text = _text_of(el)
        if text:
            samples.append(text)

    total_text = sum(len(s) for s in samples)
    if body_text and total_text / max(1, len(body_text)) >= 0.5:
        is_content = True
    return SelectorMatch(
        selector=selector,
        matched=len(matches),
        is_content=is_content,
        is_nav_footer=is_nav_footer and not is_content,
        sample_texts=samples[:5],
    )


__all__ = [
    "SelectorMatch",
    "classify_matches",
    "select_content_html",
    "select_first_text",
    "apply_remove_selectors",
]
