import {
  defineConfig,
  presetAttributify,
  presetIcons,
  presetTypography,
  presetWind3,
  transformerDirectives,
  transformerVariantGroup,
} from 'unocss'

/**
 * UnoCSS 配置：原子类为主，设计令牌走 CSS 变量（src/styles/tokens.css，由 uiux design-tokens.css 提供）。
 * 约定：颜色/间距/圆角/阴影只引用令牌（text-fg、bg-surface、radius-md、shadow-card …），
 * 不写魔法色值与像素；暗色主题用 `dark:` 变体 + data-theme 属性。
 */
export default defineConfig({
  presets: [
    presetWind3({
      dark: {
        dark: '[data-theme="dark"]',
        light: '[data-theme="light"]',
      },
      // 令牌映射：把 CSS 变量接进原子类命名空间
      theme: {
        colors: {
          bg: 'var(--cs-bg)',
          surface: 'var(--cs-surface)',
          'surface-alt': 'var(--cs-surface-alt)',
          border: 'var(--cs-border)',
          fg: 'var(--cs-fg)',
          'fg-muted': 'var(--cs-fg-muted)',
          'fg-subtle': 'var(--cs-fg-subtle)',
          accent: 'var(--cs-accent)',
          'accent-fg': 'var(--cs-accent-fg)',
          success: 'var(--cs-success)',
          warning: 'var(--cs-warning)',
          danger: 'var(--cs-danger)',
          info: 'var(--cs-info)',
        },
        radius: {
          sm: 'var(--cs-radius-sm)',
          md: 'var(--cs-radius-md)',
          lg: 'var(--cs-radius-lg)',
          full: '9999px',
        },
        spacing: {
          cs: 'var(--cs-space-4)',
        },
      },
    }),
    presetAttributify(),
    presetIcons({ scale: 1.2, warn: true }),
    presetTypography(),
  ],
  transformers: [transformerDirectives(), transformerVariantGroup()],
  shortcuts: {
    'cs-card': 'rounded-md border border-border bg-surface p-4 shadow-card',
    'cs-focus':
      'outline-none focus-visible:ring-2 focus-visible:ring-accent focus-visible:ring-offset-2 focus-visible:ring-offset-bg',
    'cs-muted': 'text-fg-muted',
    'cs-label': 'block text-sm font-medium text-fg',
    'cs-input':
      'w-full rounded-md border border-border bg-surface px-3 py-2 text-fg placeholder:text-fg-subtle cs-focus disabled:opacity-60',
  },
})
