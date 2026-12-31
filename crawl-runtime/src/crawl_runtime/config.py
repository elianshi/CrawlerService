"""配置：pydantic-settings，环境变量前缀 ``CS_``（compose 已映射同名变量）。

约定（docs/06、AGENTS.md §6、compose crawl-runtime 段）：
- ``GUARD_TEST_ALLOWLIST``：精确 ``host[:port]`` 逗号分隔，仅 ``APP_ENV∈{dev,test}`` 生效；
  production 配置了该值则启动即拒（fail-closed）。contracts/security/url-guard-cases.json
  与 tests/fixtures/mirror-site/manifest.json 中的 ``GUARD_TEST_ALLOW_HOSTS`` 为其文档别名
  （语义相同），qa 测试按 ``guard.allow_hosts_env`` 注入时映射到本变量。
- ``SERVICE_TOKEN``：``X-Service-Token`` 内网服务令牌；为空时仅 dev/test 放行（health 除外）。
"""

from __future__ import annotations

from functools import lru_cache
from typing import Literal

from pydantic import Field, SecretStr
from pydantic_settings import BaseSettings, SettingsConfigDict

EnvName = Literal["dev", "test", "production"]


class Settings(BaseSettings):
    model_config = SettingsConfigDict(env_prefix="CS_", env_file=".env", extra="ignore")

    app_env: EnvName = "dev"
    log_level: str = "info"
    log_format: Literal["json", "console"] = "json"

    service_token: SecretStr = SecretStr("")

    host: str = "0.0.0.0"
    port: int = 8081

    # ── Guard（docs/06 §2）──
    guard_allow_ports: list[int] = Field(default_factory=lambda: [80, 443])
    guard_dns_timeout_ms: int = 2000
    guard_dns_cache_ttl_s: int = 300
    guard_dns_cache_negative_ttl_s: int = 60
    guard_max_url_length: int = 2048
    guard_connect_timeout_s: float = 5.0
    guard_read_timeout_s: float = 20.0
    guard_total_timeout_s: float = 60.0
    guard_max_response_bytes: int = 10 * 1024 * 1024
    guard_max_decompressed_bytes: int = 20 * 1024 * 1024
    guard_max_redirects: int = 5
    guard_test_allowlist: str = ""  # 逗号分隔 host[:port]；仅 dev/test 生效
    guard_hostmap: str = ""  # `host=ip;host=ip`（分号分隔）；测试/镜像站 DNS 映射（dev/test）

    # ── robots（RFC 9309 / docs/06 §3）──
    crawl_user_agent: str = "CrawlerServiceBot/0.1 (+https://crawlerservice.local/bot)"
    robots_cache_ttl_s: int = 24 * 3600
    robots_unavailable_ttl_s: int = 300
    robots_max_bytes: int = 512 * 1024  # 抓取上限；解析至少前 500KiB
    robots_min_parse_bytes: int = 500 * 1024

    # ── 限速（Redis 令牌桶；Redis 不可用 fail-closed）──
    redis_url: str = "redis://127.0.0.1:6379/0"
    ratelimit_enabled: bool = True
    ratelimit_default_delay_ms: int = 1000
    ratelimit_default_concurrency: int = 1
    ratelimit_default_max_rps: float = 1.0
    ratelimit_backoff_max_s: int = 300
    ratelimit_wait_timeout_ms: int = 30_000

    # ── fetch ──
    fetch_max_redirects: int = 5

    # ── headless_browser ──
    headless_enabled: bool = False

    @property
    def test_allowlist_hosts(self) -> frozenset[str]:
        """解析 ``GUARD_TEST_ALLOWLIST``；production 强制为空。"""
        if self.app_env == "production":
            return frozenset()
        return frozenset(
            item.strip().lower() for item in self.guard_test_allowlist.split(",") if item.strip()
        )

    @property
    def service_token_value(self) -> str:
        return self.service_token.get_secret_value()


@lru_cache
def get_settings() -> Settings:
    return Settings()
