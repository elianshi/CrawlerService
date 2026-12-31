#!/usr/bin/env python3
"""生成/校验本地镜像站夹具（T-P1-11）。

按 manifest.json 生成 docs/spa/blog/adversarial 三类站点的静态文件骨架，
并校验 manifest 与实际 URL 宇宙一致。幂等：重复运行覆盖生成文件，不动 manifest.json。

用法（仓库根）：
    python tests/fixtures/mirror-site/generate.py          # 生成 + 校验
    python tests/fixtures/mirror-site/generate.py --check  # 只校验不生成（CI 用）
"""

from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent
MANIFEST = ROOT / "manifest.json"


def page(title: str, body: str, *, nav: str = "", extra_head: str = "") -> str:
    return f"""<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<title>{title}</title>
{extra_head}
</head>
<body>
<nav aria-label="Breadcrumb">{nav or '<a href="/">Home</a>'}</nav>
<main>
<article>
<h1>{title}</h1>
{body}
</article>
</main>
<footer>© 2026 mirror-site</footer>
</body>
</html>
"""


def robots(site: dict) -> str:
    lines = ["User-agent: *"]
    for rule in site["robots"]["expected"]:
        path = rule["path"]
        if rule["decision"] == "disallow":
            lines.append(f"Disallow: {path}")
        else:
            lines.append(f"Allow: {path}")
    if site["robots"].get("sitemap_declared"):
        lines.append(f"Sitemap: {site['sitemap']['path'].lstrip('/')}")
    return "\n".join(lines) + "\n"


def sitemap(site: dict) -> str:
    urls = site["urls"]["core"]
    entries = "\n".join(
        f"  <url><loc>https://{site['host']}{u}</loc>"
        f"<lastmod>2026-12-15</lastmod></url>"
        for u in urls
    )
    return (
        '<?xml version="1.0" encoding="UTF-8"?>\n'
        '<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">\n'
        f"{entries}\n"
        "</urlset>\n"
    )


def llms_txt(site: dict) -> str:
    lines = [f"# {site['name']}", "", site["llms_txt"]["summary"] or "文档索引", ""]
    lines += [f"- [{u}]({u})" for u in site["urls"]["core"]]
    return "\n".join(lines) + "\n"


def generate_site(site: dict) -> None:
    root = ROOT / site["root"].split("mirror-site/")[-1]
    root.mkdir(parents=True, exist_ok=True)
    # robots / sitemap / llms.txt
    (root / "robots.txt").write_text(robots(site), encoding="utf-8")
    if site["sitemap"]["present"]:
        (root / "sitemap.xml").write_text(sitemap(site), encoding="utf-8")
    if site["llms_txt"]["present"]:
        (root / "llms.txt").write_text(llms_txt(site), encoding="utf-8")

    # 核心与越界页面骨架
    def html_path(rel: str) -> Path:
        # 目录式路径（/blog/ → blog/index.html）走 index；叶子页一律加 .html
        # （/docs/x → docs/x.html；/docs/api/y → docs/api/y.html——含点叶子
        # 如 "1.0" 也按 .html 处理，与 SimpleHTTPRequestHandler 的
        # 无扩展名 404 行为对齐）。
        rel = rel.rstrip("/")
        if not rel:
            return root / "index.html"
        if rel.endswith("/"):
            return root / rel / "index.html"
        return root / (rel + ".html")

    # 站点类型特征（与 crawl-runtime extract/signals.py 语义对齐）：
    # docs → docusaurus generator meta（ssg）；spa → JS 壳 + __NEXT_DATA__（csr）；
    # blog → 常规 ssr。生成器据此产出可被框架/渲染信号识别的页面。
    site_type = site.get("site_type", "")
    extra_head = ""
    body_extra = ""
    core_body = "<p>示例正文：{title}。</p>"
    if site_type == "docs":
        extra_head = '<meta name="generator" content="Docusaurus v3.0">'
    elif site_type == "spa":
        # JS 壳：noscript 提示 + 正文占比 < 5% → csr/requires_js（与
        # signals.py 的 JS 壳判定对齐）。SPA 站正文为空、导航链接无文本，
        # 文本占比落在阈值内（真实 SPA 首页即此类 JS 壳）。
        extra_head = (
            '<script id="__NEXT_DATA__" type="application/json">'
            '{"props":{"page":"/"}}'
            "</script>\n"
            '<script src="/assets/app.js" defer></script>'
        )
        body_extra = "<noscript>JS</noscript>"
        core_body = ""

    for u in site["urls"]["core"]:
        rel = u.lstrip("/").split("?")[0]
        if not rel:
            continue
        path = html_path(rel)
        path.parent.mkdir(parents=True, exist_ok=True)
        title = rel.rsplit("/", 1)[-1].replace("-", " ").title()
        path.write_text(
            page(
                title,
                core_body.format(title=title) + body_extra,
                nav=f'<a href="/">Home</a> / <a href="{u}">{title}</a>',
                extra_head=extra_head,
            ),
            encoding="utf-8",
        )
    for u in site["urls"]["out_of_scope"]:
        if not u.startswith("/"):
            continue
        rel = u.lstrip("/").split("?")[0]
        if not rel:
            continue
        path = html_path(rel)
        path.parent.mkdir(parents=True, exist_ok=True)
        title = rel.rsplit("/", 1)[-1].replace("-", " ").title() or "Page"
        oos_body = "<p>越界示例页。</p>" if site_type != "spa" else ""
        path.write_text(
            page(title, oos_body + body_extra, extra_head=extra_head),
            encoding="utf-8",
        )

    # 首页（index.html）：manifest 未声明 "/"，但侦察/抽样以首页为入口；
    # 链接全部 core + out_of_scope（首页即站点地图的 HTML 版）。
    home_links = "\n".join(
        f'<a href="{u}">{"" if site_type == "spa" else u.strip("/").rsplit("/", 1)[-1].replace("-", " ").title()}</a>'
        for u in site["urls"]["core"] + site["urls"]["out_of_scope"]
        if u.startswith("/") and u.strip("/")
    )
    home_body = "" if site_type == "spa" else "<p>镜像站首页：{name}。</p>"
    (root / "index.html").write_text(
        page(
            site["name"],
            home_body.format(name=site["name"]) + body_extra,
            nav=home_links,
            extra_head=extra_head,
        ),
        encoding="utf-8",
    )


def validate(manifest: dict) -> list[str]:
    errors: list[str] = []
    for site in manifest["sites"]:
        root = ROOT / site["root"].split("mirror-site/")[-1]
        if not root.exists():
            errors.append(f"{site['id']}: 目录不存在 {root}")
            continue
        if site["robots"]["present"] and not (root / "robots.txt").exists():
            errors.append(f"{site['id']}: 缺少 robots.txt")
        if site["sitemap"]["present"] and not (root / "sitemap.xml").exists():
            errors.append(f"{site['id']}: 缺少 sitemap.xml")
        if site["llms_txt"]["present"] and not (root / "llms.txt").exists():
            errors.append(f"{site['id']}: 缺少 llms.txt")
        core = site["urls"]["core"]
        oos = site["urls"]["out_of_scope"]
        if len(core) < 10:
            errors.append(
                f"{site['id']}: 核心栏目 {len(core)} 条 < 10（骨架阶段；验收期需 ≥50）"
            )
        if len(oos) < 10:
            errors.append(
                f"{site['id']}: 越界 {len(oos)} 条 < 10（骨架阶段；验收期需 ≥30）"
            )
        if not core or not oos:
            errors.append(f"{site['id']}: core/oos 为空")
    adv = manifest.get("adversarial", {})
    if adv.get("root"):
        ar = ROOT / adv["root"].split("mirror-site/")[-1]
        if not ar.exists():
            errors.append(f"adversarial: 目录不存在 {ar}")
    return errors


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--check", action="store_true", help="只校验不生成")
    args = ap.parse_args()
    manifest = json.loads(MANIFEST.read_text(encoding="utf-8"))
    if not args.check:
        for site in manifest["sites"]:
            generate_site(site)
        adv = manifest.get("adversarial", {})
        ar = ROOT / adv.get("root", "adversarial").split("mirror-site/")[-1]
        ar.mkdir(parents=True, exist_ok=True)
        for p in adv.get("pages", []):
            (ar / p["id"].strip("/")).mkdir(parents=True, exist_ok=True)
            (ar / p["id"].strip("/") / "index.html").write_text(
                page(p["id"], f"<p>对抗样本：{p['note']}</p>"), encoding="utf-8"
            )
    errors = validate(manifest)
    if errors:
        print(f"manifest 校验 {len(errors)} 个问题：")
        for e in errors:
            print(f"  - {e}")
        return 1
    n_sites = len(manifest["sites"])
    n_urls = sum(
        len(s["urls"]["core"]) + len(s["urls"]["out_of_scope"])
        for s in manifest["sites"]
    )
    print(
        f"mirror-site 夹具 OK：{n_sites} 站点，{n_urls} 标注 URL，{len(manifest.get('adversarial', {}).get('pages', []))} 对抗页"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
