import { registerHooks } from 'node:module'
import { pathToFileURL } from 'node:url'

/**
 * Windows 下 Node ESM loader 的补丁：
 *
 * Node 22 原生支持 `import('./x.ts')`（type stripping），但 unconfig（unocss 的配置加载器）
 * 在 findUp 之后把 `D:\...` 形式的绝对路径直接交给 `import()`，
 * loader 把 `D:` 当成 URL scheme 而抛 ERR_UNSUPPORTED_ESM_URL_SCHEME。
 *
 * 这里注册一个 resolve hook：凡解析结果仍是盘符路径（`d:/...`、`d:\...`）的，
 * 一律转成 `file:///d:/...`。vite.config.ts 顶部 import 本文件即可全局生效。
 */
registerHooks({
  resolve(specifier, context, nextResolve) {
    const resolved = nextResolve(specifier, context)
    if (resolved && typeof resolved.url === 'string' && /^[a-z]:[/\\]/i.test(resolved.url)) {
      return {
        ...resolved,
        url: pathToFileURL(resolved.url.replace(/\\/g, '/')).href,
        shortCircuit: true,
      }
    }
    return resolved
  },
})
