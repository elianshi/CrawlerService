# CrawlerService — 本地 CI 等价检查（Windows PowerShell，无需 make）
# 与 .github/workflows/ci.yml 相同检查；提交前必跑（GitHub 事件不唤醒 bot）
$ErrorActionPreference = 'Stop'
Set-Location (Join-Path $PSScriptRoot '..')

function Step($name, $script) {
    Write-Host "`n=== $name ===" -ForegroundColor Cyan
    & $script
    if ($LASTEXITCODE -ne 0) { Write-Host "FAIL: $name" -ForegroundColor Red; exit 1 }
}

Step 'ai-surface' { python scripts/check-ai-surface.py }

Step 'contracts-drift' {
    if (Test-Path control-api/scripts/gen-contracts.py) {
        Push-Location control-api
        python scripts/gen-contracts.py
        git diff --exit-code -- api/
        Pop-Location
    }
}

Step 'go (control-api)' {
    if (Test-Path control-api/go.mod) {
        Push-Location control-api
        $fmt = & gofmt -l . 2>$null
        if ($fmt) { Write-Host "gofmt needed:"; $fmt; Pop-Location; exit 1 }
        go vet ./...; go test -race ./...; go build ./...
        Pop-Location
    }
}

Step 'python (crawl-runtime)' {
    if (Test-Path crawl-runtime/pyproject.toml) {
        Push-Location crawl-runtime
        uv sync --frozen --all-extras
        uv run ruff check .; uv run ruff format --check .; uv run mypy src
        Pop-Location
        # pytest 入口在仓库根（tests/python/ 统一布局，qa 裁决）
        # 回归基线（2026-12-31）：224 passed / 6 skipped（~37s）；
        # 6 skip = G24–G28/G30 依赖 HTTP 行为，由 test_fetch_http 验证。
        uv run --project crawl-runtime pytest -q
    }
}

Step 'web' {
    if (Test-Path web/package.json) {
        Push-Location web
        npm run lint; npm run typecheck; npm run test:unit -- --run; npm run build
        Pop-Location
    }
}

Write-Host "`nCI ok" -ForegroundColor Green
