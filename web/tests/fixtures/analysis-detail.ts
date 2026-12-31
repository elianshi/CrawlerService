/**
 * 契约 fixture：GET /v1/analyses/{analysis_id} 响应（docs/05 §2.2；结构对齐 AnalysisDetailResponse）。
 * 用途：T-P1-15/16/21 在契约冻结、后端未就绪时先行开发；后端就绪后由真实接口替换（见 src/api/analyses.ts）。
 * 注意：这是测试/开发数据，不含真实网页正文（AGENTS.md §6）。
 */
export const fixtureAnalysisDetail = {
  analysis_id: 'an_fixture0000000000000001',
  status: 'ready',
  input: { url: 'https://docs.example.com/', intent: '产品文档和定价页，中文优先，每周更新' },
  created_at: '2026-12-31T05:00:00Z',
  site_profile: {
    analysis_id: 'an_fixture0000000000000001',
    site_type: 'docs',
    languages: ['zh-CN', 'en'],
    hypothesis_only: false,
    signals: {
      robots_present: true,
      robots_allows_crawl: true,
      sitemap_urls_count: 1280,
      sitemap_indexed: false,
      llms_txt_present: true,
      framework: 'docusaurus',
      rendering: 'ssr',
      requires_js: false,
      estimated_pages: 1200,
    },
    sections: [
      {
        name: '产品文档',
        url_patterns: ['/docs/**'],
        value: 'high',
        evidence_ids: ['ev_1', 'ev_2'],
      },
      {
        name: '定价页',
        url_patterns: ['/pricing'],
        value: 'medium',
        evidence_ids: ['ev_3'],
      },
      {
        name: '博客',
        url_patterns: ['/blog/**'],
        value: 'low',
        evidence_ids: ['ev_4'],
      },
    ],
    risks: [
      {
        code: 'bot_blocking',
        severity: 'low',
        description: '文档侧栏存在反爬指纹，抽样未触发 403',
        mitigation: '按 host 1 rps 抓取，保留 browser_fallback',
      },
    ],
    unknowns: [
      {
        question: '是否存在需登录的私有文档？',
        suggested_probe: '检查 /docs 下 401 响应与 sitemap 覆盖差',
      },
    ],
    evidence: [
      {
        id: 'ev_1',
        claim: 'sitemap 声明 1280 个文档 URL',
        url: 'https://docs.example.com/sitemap.xml',
        observed: 'urlset 1280 entries, lastmod 2026-12-20',
        method: 'sitemap',
      },
      {
        id: 'ev_2',
        claim: '正文位于 main article',
        url: 'https://docs.example.com/docs/getting-started',
        observed: 'trafilatura yield 4,120 chars；main article 命中',
        method: 'sample_extract',
      },
      {
        id: 'ev_3',
        claim: '定价页为静态 HTML',
        url: 'https://docs.example.com/pricing',
        observed: 'http 200，含结构化价格表',
        method: 'html',
      },
      {
        id: 'ev_4',
        claim: '博客与文档混域',
        url: 'https://docs.example.com/blog',
        observed: 'robots 未禁止 /blog/',
        method: 'robots',
      },
    ],
  },
  latest_plan: { plan_id: 'pl_fixture0000000000000001', version: 1, status: 'validated' },
  error: null,
} as const
