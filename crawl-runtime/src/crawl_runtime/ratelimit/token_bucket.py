"""按 host 限速：Redis Lua 令牌桶 + 并发槽 + Retry-After 退避（T-P1-08）。

- 令牌桶 ``cs.rl:{host}``：rate/delay_ms/concurrency 由任务策略给出，系统上限兜底
  （计划只能收紧，放宽受系统上限约束）；
- 并发槽 ``cs.rl:conc:{host}``：ZSET 租约（TTL 自动释放）；
- ``429``/``503`` 优先 ``Retry-After`` → ``cs.rl:backoff:{host}``（上限 300s），
  期间所有 worker 跳过该 host；
- Redis 不可用：**fail-closed**（``RateLimitUnavailable``，调用方暂停/退避）。
"""

from __future__ import annotations

import contextlib
import time
from dataclasses import dataclass

import redis.asyncio as aioredis

#: 令牌桶 Lua：原子 take；返回 (allowed, wait_ms, tokens_left)。
_BUCKET_LUA = """
local key = KEYS[1]
local rate = tonumber(ARGV[1])        -- 每秒令牌数
local capacity = tonumber(ARGV[2])    -- 桶容量
local now = tonumber(ARGV[3])         -- 毫秒
local requested = tonumber(ARGV[4])
local bucket = redis.call('HMGET', key, 'tokens', 'ts')
local tokens = tonumber(bucket[1])
local ts = tonumber(bucket[2])
if tokens == nil then
  tokens = capacity
  ts = now
end
local elapsed = (now - ts) / 1000.0
if elapsed < 0 then elapsed = 0 end
tokens = math.min(capacity, tokens + elapsed * rate)
-- 注意：allowed 必须在扣减前判定（tokens 扣减后 0 >= 1 为假，
-- 会让首次 acquire 也返回 not-allowed——真实 Redis 下曾因此饿死整轮分析）
local allowed = tokens >= requested
local wait_ms = 0
if allowed then
  tokens = tokens - requested
else
  wait_ms = math.ceil((requested - tokens) / rate * 1000)
end
redis.call('HSET', key, 'tokens', tokens, 'ts', now)
redis.call('EXPIRE', key, math.ceil(capacity / rate) + 60)
return {allowed and 1 or 0, wait_ms, math.floor(tokens)}
"""

#: 并发槽 Lua：ZSET 租约（member=token, score=expire_ms）；返回 (acquired, slot_key, ttl_ms)。
_CONC_LUA = """
local key = KEYS[1]
local now = tonumber(ARGV[1])
local ttl_ms = tonumber(ARGV[2])
local limit = tonumber(ARGV[3])
redis.call('ZREMRANGEBYSCORE', key, '-inf', now)
local count = redis.call('ZCARD', key)
if count >= limit then
  return {0, '', 0}
end
local member = ARGV[4]
redis.call('ZADD', key, now + ttl_ms, member)
redis.call('PEXPIRE', key, ttl_ms + 60000)
return {1, member, ttl_ms}
"""

_RELEASE_LUA = """
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', tonumber(ARGV[1]))
redis.call('ZREM', KEYS[1], ARGV[2])
return 1
"""


@dataclass(frozen=True)
class RateLimitPolicy:
    delay_ms: int = 1000
    concurrency: int = 1
    max_rps: float = 1.0

    @property
    def capacity(self) -> int:
        return max(1, self.concurrency)


@dataclass(frozen=True)
class AcquireResult:
    waited_ms: int
    retry_after_ms: int | None = None
    #: 并发槽 ZSET 的 member（token）；acquire 拿到槽后非空，供 release 删除槽条目。
    #: backoff 快路径（未占槽）为 None。
    member: str | None = None


class RateLimiter:
    """跨进程（Redis）限速；不可用时 fail-closed。"""

    def __init__(
        self,
        redis_client: aioredis.Redis[bytes],
        *,
        backoff_max_s: int = 300,
        wait_timeout_ms: int = 30_000,
        system_max_rps: float = 1.0,
        system_max_concurrency: int = 1,
    ) -> None:
        self._redis = redis_client
        self._backoff_max_s = backoff_max_s
        self._wait_timeout_ms = wait_timeout_ms
        # 系统上限兜底：策略只能收紧
        self._system_max_rps = system_max_rps
        self._system_max_concurrency = system_max_concurrency
        self._seq = 0

    def _clamp(self, policy: RateLimitPolicy) -> RateLimitPolicy:
        rps = min(policy.max_rps, self._system_max_rps) if policy.max_rps > 0 else self._system_max_rps
        conc = min(policy.concurrency, self._system_max_concurrency)
        delay = max(policy.delay_ms, int(1000 / rps) if rps > 0 else policy.delay_ms)
        return RateLimitPolicy(delay_ms=delay, concurrency=conc, max_rps=rps)

    async def acquire(self, host: str, policy: RateLimitPolicy) -> AcquireResult:
        """取令牌 + 并发槽 + 退避检查；返回等待信息。Redis 故障抛 ``RateLimitUnavailable``。

        等待预算 ``wait_timeout_ms``：桶补令牌等待 + 槽满重试共用，超时抛
        ``RateLimitWaitTimeout``（调用方暂停/退避，而非降级继续）。
        """
        pol = self._clamp(policy)
        backoff_ms = await self._get_backoff(host)
        if backoff_ms is not None:
            return AcquireResult(waited_ms=backoff_ms, retry_after_ms=backoff_ms)

        waited = 0
        deadline = time.monotonic() + self._wait_timeout_ms / 1000
        slot_key = f"cs.rl:conc:{host}"
        bucket_key = f"cs.rl:{host}"
        now_ms = int(time.time() * 1000)
        # 唯一 member（毫秒 + 单调计数）：同毫秒多次 acquire 不冲突，release 按此删槽。
        self._seq += 1
        member = f"{now_ms}-{self._seq}-{id(self):x}"

        while True:
            # 1) 令牌桶（KEYS[1]=bucket；ARGV=rate, capacity, now_ms, requested）
            try:
                allowed, wait_ms, _ = await self._eval(
                    _BUCKET_LUA, 1, bucket_key, str(pol.max_rps), str(pol.capacity), str(now_ms), "1"
                )
            except aioredis.RedisError as exc:
                raise RateLimitUnavailable(str(exc)) from exc
            if allowed:
                # 2) 并发槽（KEYS[1]=slot；ARGV=now_ms, ttl_ms, limit, member）
                try:
                    got, _slot_member, _ttl = await self._eval(
                        _CONC_LUA,
                        1,
                        slot_key,
                        str(now_ms),
                        str(self._wait_timeout_ms),
                        str(pol.concurrency),
                        member,
                    )
                except aioredis.RedisError as exc:
                    raise RateLimitUnavailable(str(exc)) from exc
                if got:
                    return AcquireResult(waited_ms=waited, member=member)
                if time.monotonic() > deadline:
                    raise RateLimitWaitTimeout(f"host {host} concurrency slots exhausted")
                # 槽满：等一小会儿再试（租约 TTL 内自动释放）
                await _sleep(0.05)
            else:
                wait_ms_i = int(str(wait_ms))
                # 预算判定：累计等待（含本次建议等待）超出 wait_timeout_ms 即超时，
                # 与槽循环的 deadline 判定一致；不再要求实际时间已越过 deadline，
                # 否则小预算（如 10ms）下大等待（如 10s）会先睡满再成功返回。
                if waited + wait_ms_i > self._wait_timeout_ms:
                    raise RateLimitWaitTimeout(f"host {host} bucket exhausted")
                await _sleep(wait_ms_i / 1000)
                waited += wait_ms_i
                now_ms = int(time.time() * 1000)

    async def _eval(self, script: str, numkeys: int, *args: object) -> list[object]:
        """redis-py eval 包装（types-redis 存根不全，统一 Any 出口）。"""
        result: object = await self._redis.eval(script, numkeys, *args)  # type: ignore[no-untyped-call]
        if isinstance(result, list):
            return result
        return [result]

    async def release(self, host: str, member: str | None) -> None:
        """释放并发槽（按 acquire 返回的 member 删除槽条目）。

        ``member is None``（backoff 快路径未占槽）或 Redis 故障时静默跳过——
        租约 TTL 兜底自动释放，不影响调用方结果（T-P1-14 fail-tolerant）。
        """
        if not member:
            return
        # fail-closed 语义下 release 失败可容忍（租约 TTL 兜底）
        with contextlib.suppress(aioredis.RedisError):
            await self._eval(_RELEASE_LUA, 1, f"cs.rl:conc:{host}", str(int(time.time() * 1000)), member)

    async def note_retry_after(self, host: str, seconds: float) -> None:
        """429/503 + Retry-After：写退避（上限 backoff_max_s）。"""
        capped = min(max(seconds, 0.0), float(self._backoff_max_s))
        await self._redis.set(f"cs.rl:backoff:{host}", str(capped), ex=max(1, int(capped)))

    async def _get_backoff(self, host: str) -> int | None:
        try:
            val: object = await self._redis.get(f"cs.rl:backoff:{host}")
        except aioredis.RedisError as exc:
            raise RateLimitUnavailable(str(exc)) from exc
        if val is None:
            return None
        try:
            return int(float(str(val)) * 1000)
        except (TypeError, ValueError):
            return None


class RateLimitUnavailable(Exception):
    """Redis 不可用：fail-closed，调用方暂停/退避重连。"""


class RateLimitWaitTimeout(Exception):
    """等待超时（Retry-After 后仍满）。"""


async def _sleep(seconds: float) -> None:
    import asyncio

    await asyncio.sleep(seconds)


__all__ = ["RateLimiter", "RateLimitPolicy", "AcquireResult", "RateLimitUnavailable", "RateLimitWaitTimeout"]
