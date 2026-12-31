"""一次性冒烟辅助：起 3 个本地镜像站（docs/spa/blog 静态目录）。

用法（仓库根）：
    python tests/fixtures/mirror-site/serve.py &   # 或 run_in_background

端口 8081/8082/8083（与 manifest GUARD_TEST_ALLOWLIST 对齐）。
"""

from __future__ import annotations

import functools
import http.server
import socketserver
import sys
import threading

SITES = [
    ("tests/fixtures/mirror-site/docs", 8081),
    ("tests/fixtures/mirror-site/spa", 8082),
    ("tests/fixtures/mirror-site/blog", 8083),
]


class MirrorHandler(http.server.SimpleHTTPRequestHandler):
    """无扩展名路径补 .html（manifest URL 宇宙为无扩展名形式；
    /docs/getting-started → docs/getting-started.html）。"""

    def send_head(self):
        import os

        path = self.translate_path(self.path)
        if (
            "." not in os.path.basename(path)
            and os.path.exists(path + ".html")
            and not os.path.isdir(path)
        ):
            self.path = self.path + ".html"
        return super().send_head()


def main() -> None:
    servers: list[socketserver.ThreadingTCPServer] = []
    for root, port in SITES:
        handler = functools.partial(MirrorHandler, directory=root)
        srv = socketserver.ThreadingTCPServer(("127.0.0.1", port), handler)
        srv.allow_reuse_address = True
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        servers.append(srv)
        print(f"serving {root} on :{port}", file=sys.stderr, flush=True)
    try:
        threading.Event().wait()
    except KeyboardInterrupt:
        for s in servers:
            s.shutdown()


if __name__ == "__main__":
    main()