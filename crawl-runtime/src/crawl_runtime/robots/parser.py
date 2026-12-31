"""RFC 9309 robots.txt 解析器（自研，不依赖第三方库语义）。

- UA 组匹配：产品 token 大小写不敏感；多组匹配合并（本产品组 + ``*`` 组）；
- ``Allow``/``Disallow`` 最长匹配，等价时 Allow 优先；``*`` 通配、``$`` 结尾锚；
- 空 ``Disallow`` 允许全部；``Crawl-delay`` 仅提示不依赖；``Sitemap:`` 收集；
- 解析上限 ``max_bytes``（至少前 500KiB；超限截断按已解析部分判定）。
"""

from __future__ import annotations

import re
from dataclasses import dataclass, field


@dataclass(frozen=True)
class Rule:
    pattern: str
    allow: bool
    wildcard: bool = False
    end_anchor: bool = False

    def matches(self, path: str) -> bool:
        """path 为已含 query 的路径（RFC 9309：匹配以 '?' 起为 path+query）。"""
        if not self.pattern:
            return False
        if self.wildcard:
            regex = _wildcard_to_regex(self.pattern, self.end_anchor)
            return regex.match(path) is not None
        # 前缀匹配（无通配符时按最长前缀）
        return path.startswith(self.pattern)


def _wildcard_to_regex(pattern: str, end_anchor: bool) -> re.Pattern[str]:
    """``*`` → ``.*``；结尾 ``$`` → 锚（仅当 pattern 以 $ 结尾）。"""
    body = ""
    for ch in pattern:
        if ch == "*":
            body += ".*"
        elif ch == "$":
            body += "\\$"
        else:
            body += re.escape(ch)
    if end_anchor and pattern.endswith("$"):
        # 结尾 $ 是锚：去掉转义的 \$，替换为正则锚
        body = body[:-2] + "$"
    return re.compile(body)


@dataclass
class RobotGroup:
    user_agents: list[str] = field(default_factory=list)
    rules: list[Rule] = field(default_factory=list)


@dataclass
class RobotsFile:
    groups: list[RobotGroup] = field(default_factory=list)
    sitemaps: list[str] = field(default_factory=list)
    crawl_delay: float | None = None
    truncated: bool = False

    def rules_for(self, product_token: str) -> list[Rule]:
        """组匹配合并：本产品 UA 组（大小写不敏感子串/前缀匹配）+ ``*`` 组。"""
        token = product_token.lower()
        matched: list[Rule] = []
        for group in self.groups:
            for ua in group.user_agents:
                ua_l = ua.lower()
                if ua_l == "*" or token.startswith(ua_l) or ua_l in token:
                    matched.extend(group.rules)
                    break
        return matched

    def allowed(self, product_token: str, path: str) -> tuple[bool, Rule | None]:
        """最长匹配；等价 Allow 优先。返回 ``(allowed, rule)``。"""
        rules = self.rules_for(product_token)
        candidates = [r for r in rules if r.matches(path)]
        if not candidates:
            return True, None  # 无规则 → 允许（空 Disallow 语义）
        best_len = max(len(r.pattern) for r in candidates)
        best = [r for r in candidates if len(r.pattern) == best_len]
        # 等价 Allow 优先
        for r in best:
            if r.allow:
                return True, r
        r = best[0]
        return r.allow, r


def parse_robots(text: str, *, max_bytes: int = 512 * 1024) -> RobotsFile:
    """解析 robots.txt 文本；``max_bytes`` 上限（截断标记）。"""
    raw = text.encode("utf-8", "replace")
    truncated = len(raw) > max_bytes
    if truncated:
        raw = raw[:max_bytes]
    body = raw.decode("utf-8", "replace")

    rf = RobotsFile(truncated=truncated)
    current_group: RobotGroup | None = None
    for line in body.splitlines():
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        if ":" not in line:
            continue
        field_name, _, value = line.partition(":")
        field_name = field_name.strip().lower()
        value = value.strip()

        if field_name == "user-agent":
            if current_group is None or current_group.rules:
                current_group = RobotGroup()
                rf.groups.append(current_group)
            current_group.user_agents.append(value)
            continue
        if field_name == "disallow":
            if current_group is None:
                current_group = RobotGroup(user_agents=["*"])
                rf.groups.append(current_group)
            if value:
                current_group.rules.append(_make_rule(value, allow=False))
            continue
        if field_name == "allow":
            if current_group is None:
                current_group = RobotGroup(user_agents=["*"])
                rf.groups.append(current_group)
            if value:
                current_group.rules.append(_make_rule(value, allow=True))
            continue
        if field_name == "sitemap":
            rf.sitemaps.append(value)
            continue
        if field_name == "crawl-delay":
            try:
                rf.crawl_delay = float(value)
            except ValueError:
                pass
            continue
    return rf


def _make_rule(value: str, *, allow: bool) -> Rule:
    wildcard = "*" in value or value.endswith("$")
    end_anchor = value.endswith("$")
    return Rule(pattern=value, allow=allow, wildcard=wildcard, end_anchor=end_anchor)


__all__ = ["Rule", "RobotGroup", "RobotsFile", "parse_robots"]
