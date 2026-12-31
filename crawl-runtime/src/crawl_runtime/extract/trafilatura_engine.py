"""trafilatura 抽取引擎（T-P1-10）：HTML → Markdown + 元数据 + 质量分。

- ``extract_html``：正文/标题/语言/链接/表格/代码块计数 + 质量分（0–1）；
- 选择器覆盖（content/title/remove）经 lxml/soupsieve 预处理；
- ``extraction_version`` 显式版本化（AGENTS.md §5）；
- 质量分启发式：字符数/链接密度/正文占比/结构信号（可复现，样本回归用）。
"""

from __future__ import annotations

from dataclasses import dataclass, field

import trafilatura

from crawl_runtime.extract.selectors import apply_remove_selectors, select_content_html

EXTRACTION_VERSION = "1"


@dataclass
class ExtractOutput:
    markdown: str | None = None
    title: str | None = None
    language: str | None = None
    markdown_chars: int = 0
    quality: float = 0.0
    links: list[str] = field(default_factory=list)
    tables: int = 0
    code_blocks: int = 0
    extraction_version: str = EXTRACTION_VERSION


def _quality_score(text: str, links: list[str], n_tables: int) -> float:
    """启发式质量分（0–1）：长度 + 链接密度惩罚 + 结构信号。"""
    if not text:
        return 0.0
    chars = len(text)
    length_score = min(1.0, chars / 800)  # ≥800 字符满分
    link_density = len(links) / max(1, chars / 100)
    density_score = max(0.0, 1.0 - min(1.0, link_density / 3))
    structure_score = min(1.0, 0.5 + 0.25 * n_tables)
    return round(0.5 * length_score + 0.3 * density_score + 0.2 * structure_score, 3)


def extract_html(
    html: str,
    *,
    url: str = "",
    selectors: dict[str, str | None] | None = None,
    remove_selectors: list[str] | None = None,
    keep_tables: bool = True,
    keep_code: bool = True,
    max_chars: int = 20000,
) -> ExtractOutput:
    """对 HTML 求值抽取；``selectors``/``remove_selectors`` 为 CSS（lxml+soupsieve）。"""
    if not html.strip():
        return ExtractOutput(quality=0.0)

    prepared = html
    if remove_selectors:
        prepared = apply_remove_selectors(prepared, remove_selectors)
    content_selector = (selectors or {}).get("content")
    if content_selector:
        content_html = select_content_html(prepared, content_selector)
        if content_html:
            # 片段需包裹文档结构（trafilatura 对无 body 的片段判为无效 HTML）
            prepared = f"<html><body>{content_html}</body></html>"

    downloaded = trafilatura.extract(
        prepared,
        url=url or None,
        output_format="markdown" if (keep_tables or keep_code) else "txt",
        include_links=True,
        include_tables=keep_tables,
        include_images=False,
        include_formatting=True,
        favor_recall=True,
        no_fallback=False,
    )
    metadata = trafilatura.extract_metadata(prepared, default_url=url or None)

    title = getattr(metadata, "title", None) if metadata else None
    title_selector = (selectors or {}).get("title")
    if title_selector:
        from crawl_runtime.extract.selectors import select_first_text

        title = select_first_text(html, title_selector) or title
    language = getattr(metadata, "language", None) if metadata else None
    links_raw = getattr(metadata, "links", None) if metadata else []
    links: list[str] = [str(u) for u in (links_raw or [])][:200]

    markdown = downloaded or ""
    markdown = markdown[:max_chars]
    tables = markdown.count("\n|") // 2 if keep_tables else 0
    code_blocks = markdown.count("```") // 2 if keep_code else 0
    quality = _quality_score(markdown, links, tables)

    return ExtractOutput(
        markdown=markdown or None,
        title=title,
        language=language,
        markdown_chars=len(markdown),
        quality=quality,
        links=links,
        tables=tables,
        code_blocks=code_blocks,
    )


__all__ = ["ExtractOutput", "extract_html", "EXTRACTION_VERSION"]
