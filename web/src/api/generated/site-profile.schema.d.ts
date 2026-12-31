/** 由 contracts/site-profile.schema.json 生成（scripts/gen-api.mjs）；勿手改。 */


export type SiteProfile = {
    analysis_id: string,
    site_type: "docs" | "help_center" | "blog" | "news" | "product_marketing" | "pricing" | "ecommerce_catalog" | "wiki" | "forum" | "academic" | "government" | "api_reference" | "mixed" | "unknown",
    languages: Array<string>,
    signals: {
    robots_present: boolean,
    robots_allows_crawl?: boolean,
    sitemap_urls_count: number,
    sitemap_indexed?: boolean,
    llms_txt_present: boolean,
    framework: "vitepress" | "vuepress" | "docusaurus" | "next" | "nuxt" | "astro" | "hugo" | "gatsby" | "wordpress" | "gitbook" | "mkdocs" | "sveltekit" | "unknown",
    rendering: "ssr" | "ssg" | "csr" | "hybrid",
    requires_js: boolean,
    has_api_endpoints?: boolean,
    estimated_pages?: number | null,
    navigation_depth?: number | null
  },
    sections: Array<{
    name: string,
    url_patterns: Array<string>,
    value: "high" | "medium" | "low",
    evidence_ids: Array<string>
  }>,
    risks: Array<{
    code: "robots_restricted" | "bot_blocking" | "login_required" | "paywall_suspected" | "copyright_sensitive" | "pii_suspected" | "infinite_pagination" | "locale_mix" | "api_endpoint_fragile" | "terms_restricted" | "other",
    severity: "low" | "medium" | "high",
    description: string,
    mitigation?: string | null
  }>,
    unknowns: Array<{
    question: string,
    suggested_probe?: string | null
  }>,
    evidence: Array<{
    id: string,
    claim: string,
    url?: string | null,
    observed: string,
    method: "robots" | "sitemap" | "llms_txt" | "html" | "http_headers" | "rendered_dom" | "network_log" | "sample_extract" | "human_input",
    captured_at?: string
  }>,
    hypothesis_only?: true
  }
