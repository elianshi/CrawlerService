#!/usr/bin/env python3
"""contracts → control-api/api/ 生成脚本（T-P1-03/136；ADR-010 生成类型唯一来源）。

输入：contracts/openapi/control-api.yaml（openapi 3.1；$ref 外部 crawl-plan/site-profile schema）。
产物：control-api/api/models.gen.go（oapi-codegen types 模式；入库，勿手改）。

为什么需要 bundler：oapi-codegen v2 的 spec loader 对 3.1 `$defs`/跨文件 `$ref`
处理不完整（"failed to resolve $defs in fragment"），先把外部 schema 内联进
components/schemas 并改写 `#/$defs/*` 引用，再交给 oapi-codegen。

用法（control-api/ 目录内，需 oapi-codegen 在 PATH）：
    python scripts/gen-contracts.py
或：
    make gen-contracts
生成后 `git diff --exit-code` 校验无漂移（CI contracts-drift job）。
"""
from __future__ import annotations

import os
import shutil
import subprocess
import sys
import tempfile

try:
    import yaml
except ImportError:
    subprocess.check_call([sys.executable, "-m", "pip", "install", "--quiet", "pyyaml"])
    import yaml

HERE = os.path.dirname(os.path.abspath(__file__))
CONTROL_API = os.path.dirname(HERE)
REPO_ROOT = os.path.dirname(CONTROL_API)


def bundle(openapi_path: str) -> dict:
    """把外部 schema $ref 内联进 components/schemas，重写 $defs 引用。"""
    with open(openapi_path, encoding="utf-8") as f:
        oapi = yaml.safe_load(f)
    contracts = os.path.join(REPO_ROOT, "contracts")
    with open(os.path.join(contracts, "crawl-plan.schema.json"), encoding="utf-8") as f:
        plan = yaml.safe_load(f)
    with open(os.path.join(contracts, "site-profile.schema.json"), encoding="utf-8") as f:
        profile = yaml.safe_load(f)

    def fix(node):
        if isinstance(node, dict):
            ref = node.get("$ref")
            if ref == "../crawl-plan.schema.json":
                node.clear()
                node["$ref"] = "#/components/schemas/CrawlPlan"
                return
            if ref == "../site-profile.schema.json":
                node.clear()
                node["$ref"] = "#/components/schemas/SiteProfile"
                return
            for k, v in list(node.items()):
                if k == "$ref" and isinstance(v, str) and v.startswith("#/$defs/"):
                    name = v.rsplit("/", 1)[1]
                    node[k] = "#/components/schemas/" + name[:1].upper() + name[1:]
                else:
                    fix(v)
        elif isinstance(node, list):
            for v in node:
                fix(v)

    fix(oapi)
    oapi["components"]["schemas"]["UrlPattern"] = plan["$defs"]["urlPattern"]
    oapi["components"]["schemas"]["CrawlPlan"] = plan
    oapi["components"]["schemas"]["SiteProfile"] = profile
    fix(oapi)
    oapi["components"]["schemas"]["CrawlPlan"].pop("$defs", None)
    return oapi


def main() -> int:
    oapi = bundle(os.path.join(REPO_ROOT, "contracts", "openapi", "control-api.yaml"))

    with tempfile.NamedTemporaryFile(
        "w", suffix=".yaml", delete=False, encoding="utf-8"
    ) as tmp:
        # 保持 key 顺序（sort_keys=False）避免无意义 diff。
        yaml.dump(
            oapi,
            tmp,
            Dumper=yaml.SafeDumper,
            allow_unicode=True,
            sort_keys=False,
            width=1000,
        )
        tmp_path = tmp.name
    try:
        out = os.path.join(CONTROL_API, "api", "models.gen.go")
        os.makedirs(os.path.dirname(out), exist_ok=True)
        tool = shutil.which("oapi-codegen") or "oapi-codegen"
        cmd = [tool, "-generate", "types", "-package", "api", "-o", out, tmp_path]
        print(" ".join(cmd))
        return subprocess.call(cmd, cwd=CONTROL_API)
    finally:
        os.unlink(tmp_path)


if __name__ == "__main__":
    sys.exit(main())