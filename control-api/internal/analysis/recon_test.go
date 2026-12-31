package analysis

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// ── robots ───────────────────────────────────────────────────────────

func TestParseRobots_AllowDisallow(t *testing.T) {
	rp := ParseRobots("User-agent: *\nAllow: /docs/\nDisallow: /blog/\nSitemap: /sitemap.xml", "/docs/getting-started")
	assert.True(t, rp.Present)
	assert.True(t, rp.Allowed)
	assert.Equal(t, []string{"/sitemap.xml"}, rp.Sitemaps)
	assert.False(t, ParseRobots("User-agent: *\nAllow: /docs/\nDisallow: /blog/", "/blog/x").Allowed)
}

func TestParseRobots_LongestMatchAndWildcard(t *testing.T) {
	// 最长匹配：Disallow /blog/ vs Allow /blog/2026/ → /blog/2026/ 允许
	assert.True(t, ParseRobots("Disallow: /blog/\nAllow: /blog/2026/", "/blog/2026/x").Allowed)
	assert.False(t, ParseRobots("Disallow: /blog/\nAllow: /blog/2026/", "/blog/2025/x").Allowed)
	// 通配
	assert.False(t, ParseRobots("Disallow: /*?sort=", "/docs/x?sort=views").Allowed)
	assert.True(t, ParseRobots("Disallow: /*?sort=", "/docs/x?page=2").Allowed)
	// 4xx 允许（调用方处理：解析层只看规则）
	assert.True(t, ParseRobots("", "/anything").Allowed)
}

// ── sitemap ──────────────────────────────────────────────────────────

func TestParseSitemap_Urlset(t *testing.T) {
	body := `<?xml version="1.0"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` +
		`<url><loc>https://x/docs/a</loc><lastmod>2026-12-01</lastmod></url>` +
		`<url><loc>https://x/docs/b</loc></url></urlset>`
	sp := ParseSitemap(body)
	assert.False(t, sp.IsIndex)
	assert.Len(t, sp.URLs, 2)
	assert.Equal(t, "2026-12-01", sp.Lastmods[0])
}

func TestParseSitemap_Index(t *testing.T) {
	body := `<?xml version="1.0"?><sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` +
		`<sitemap><loc>https://x/s1.xml</loc></sitemap><sitemap><loc>https://x/s2.xml</loc></sitemap></sitemapindex>`
	sp := ParseSitemap(body)
	assert.True(t, sp.IsIndex)
	assert.Len(t, sp.URLs, 2)
	assert.True(t, sp.URLs[0].IsIndex)
}

func TestDecompressGzip(t *testing.T) {
	assert.Equal(t, []byte("plain"), DecompressGzip([]byte("plain")))
}

// ── llms.txt ─────────────────────────────────────────────────────────

func TestParseLLMSText(t *testing.T) {
	lr := ParseLLMSText("# 文档索引\n\nVitePress 风格索引\n\n- [/docs/a](/docs/a)\n- [/docs/b](/docs/b)\n")
	assert.True(t, lr.Present)
	assert.Equal(t, "文档索引", lr.Title)
	assert.Equal(t, "VitePress 风格索引", lr.Summary)
	assert.Len(t, lr.Links, 2)
	assert.Equal(t, "/docs/a", lr.Links[0])
}

// ── 首页信号 ─────────────────────────────────────────────────────────

func TestParseHomeSignals_FrameworkAndRendering(t *testing.T) {
	// 无脚本（静态站）→ ssg
	html := `<html><head><meta name="generator" content="Docusaurus 3">` +
		`<title>Docs</title><meta property="og:title" content="x"></head><body><h1>Docs</h1><p>lots of text here to make ratio high enough</p></body></html>`
	h := ParseHomeSignals(html)
	assert.Equal(t, "docusaurus", h.Framework)
	assert.Equal(t, "ssg", h.Rendering)
	assert.False(t, h.RequiresJS)
	assert.Equal(t, "Docs", h.Title)
	assert.True(t, h.HasMetaOG)

	// 有脚本 + 文本占比高 → ssr
	html2 := `<html><head><script src="/a.js"></script></head><body><h1>Docs</h1>` +
		`<p>lots of text here to make the ratio high enough for ssr</p></body></html>`
	h2 := ParseHomeSignals(html2)
	assert.Equal(t, "ssr", h2.Rendering)
	assert.False(t, h2.RequiresJS)
}

func TestParseHomeSignals_ScriptPayloadNotCounted(t *testing.T) {
	// 大段 JSON 脚本载荷 + 大量空文本链接（spa 首页形态）：
	// 占比按可见文本计，脚本内容不推高 ratio → csr/requires_js。
	links := ""
	for i := range 20 {
		links += `<a href="/page-` + string(rune('a'+i)) + `"></a>`
	}
	html := `<html><head><script id="__NEXT_DATA__" type="application/json">` +
		`{"props":{"page":"/"},"large":"` + strings.Repeat("x", 400) + `"}</script>` +
		`<script src="/assets/app.js" defer></script></head><body><noscript>JS</noscript>` +
		`<nav>` + links + `</nav></body></html>`
	h := ParseHomeSignals(html)
	assert.Less(t, h.TextRatio, 0.08)
	assert.Equal(t, "csr", h.Rendering)
	assert.True(t, h.RequiresJS)
}

func TestParseHomeSignals_JSShell(t *testing.T) {
	html := `<html><head><script src="/a.js"></script><script src="/b.js"></script><script src="/c.js"></script></head>` +
		`<body><noscript>Enable JS</noscript><div id="root"></div></body></html>`
	h := ParseHomeSignals(html)
	assert.True(t, h.RequiresJS)
	assert.Equal(t, "csr", h.Rendering)
	assert.True(t, h.HasNoscript)
	assert.Equal(t, 3, h.ScriptCount)
}

func TestParseHomeSignals_FrameworkHints(t *testing.T) {
	h := ParseHomeSignals(`<html><body><div id="__next_data__">x</div><p>text</p><script>1</script><script>2</script></body></html>`)
	assert.Equal(t, "next", h.Framework)
	h2 := ParseHomeSignals(`<html><body><div ng-version="17"></div><p>text</p><script>1</script><script>2</script></body></html>`)
	assert.Equal(t, "unknown", h2.Framework) // angular 非枚举成员
	h3 := ParseHomeSignals(`<html><body><script src="/api/data"></script></body></html>`)
	assert.True(t, h3.HasAPIHint)
}

// ── 模板聚类 ─────────────────────────────────────────────────────────

func TestClusterURLTemplates(t *testing.T) {
	urls := []string{
		"https://x/docs/a", "https://x/docs/b", "https://x/docs/c",
		"https://x/post/2026/hello", "https://x/post/2026/world",
		"https://x/post/12345/x",
	}
	tpls := ClusterURLTemplates(urls, 2)
	byTpl := map[string]URLTemplate{}
	for _, t := range tpls {
		byTpl[t.Template] = t
	}
	assert.Contains(t, byTpl, "/docs/{slug}")
	assert.Equal(t, 3, byTpl["/docs/{slug}"].Count)
	assert.Len(t, byTpl["/docs/{slug}"].SampleURLs, 2)
	assert.Contains(t, byTpl, "/post/{year}/{slug}")
	assert.Equal(t, 2, byTpl["/post/{year}/{slug}"].Count)
	assert.Contains(t, byTpl, "/post/{id}/{slug}")
	assert.Equal(t, 1, byTpl["/post/{id}/{slug}"].Count)
}

func TestEstimatePages(t *testing.T) {
	tpls := []URLTemplate{{Count: 3}, {Count: 2}}
	assert.Equal(t, 5, EstimatePages(tpls, 0))
	assert.Equal(t, 100, EstimatePages(tpls, 100)) // sitemap 优先
}

func TestSortByLastmodDesc(t *testing.T) {
	urls := []sitemapEntry{
		{Loc: "/a", Lastmod: "2026-01-01"},
		{Loc: "/b", Lastmod: "2026-12-01"},
		{Loc: "/c", Lastmod: ""},
	}
	SortByLastmodDesc(urls)
	assert.Equal(t, "/b", urls[0].Loc)
	assert.Equal(t, "/a", urls[1].Loc)
	assert.Equal(t, "/c", urls[2].Loc)
}

func TestParseDate(t *testing.T) {
	_, ok := ParseDate("2026-12-01")
	assert.True(t, ok)
	_, ok = ParseDate("2026-12-01T00:00:00Z")
	assert.True(t, ok)
	_, ok = ParseDate("not-a-date")
	assert.False(t, ok)
}

func TestIsASCIIAlpha(t *testing.T) {
	assert.True(t, IsASCIIAlpha("zh-CN"))
	assert.False(t, IsASCIIAlpha("zh CN"))
	assert.False(t, IsASCIIAlpha(""))
}

// ── 预算 ─────────────────────────────────────────────────────────────

func TestBudgetExhausted(t *testing.T) {
	b := Budget{MaxRequests: 5, MaxBytes: 100, MaxDurationSec: 10, MaxLLMCostMicro: 1000, MaxLLMCalls: 3}
	u := Usage{}
	assert.Equal(t, "", u.BudgetExhausted(b))
	u.Requests = 5
	assert.Equal(t, "budget_requests", u.BudgetExhausted(b))
	u.Requests = 0
	u.Bytes = 100
	assert.Equal(t, "budget_bytes", u.BudgetExhausted(b))
	u.Bytes = 0
	u.DurationSec = 10
	assert.Equal(t, "budget_duration", u.BudgetExhausted(b))
	u.DurationSec = 0
	u.LLMCostMicros = 1000
	assert.Equal(t, "budget_llm_cost", u.BudgetExhausted(b))
	u.LLMCostMicros = 0
	u.LLMCalls = 3
	assert.Equal(t, "budget_llm_calls", u.BudgetExhausted(b))
}

func TestCanReserve(t *testing.T) {
	b := Budget{MaxRequests: 3, MaxBytes: 10}
	u := Usage{Requests: 2, Bytes: 8}
	assert.True(t, u.CanReserve(b, 1, 0))
	assert.False(t, u.CanReserve(b, 2, 0))
	assert.True(t, u.CanReserve(b, 0, 2))
	assert.False(t, u.CanReserve(b, 0, 3))
}

func TestAddUsage(t *testing.T) {
	u := &Usage{}
	u.AddUsage(2, 100)
	u.AddUsage(1, 50)
	assert.Equal(t, 3, u.Requests)
	assert.Equal(t, int64(150), u.Bytes)
}

func TestElapsedSeconds(t *testing.T) {
	start := time.Now()
	assert.Equal(t, int64(0), ElapsedSeconds(nil, start.Add(5*time.Second)))
	assert.Equal(t, int64(3), ElapsedSeconds(&start, start.Add(3500*time.Millisecond)))
	assert.Equal(t, int64(0), ElapsedSeconds(&start, start.Add(-2*time.Second))) // 时钟回拨兜底
}
