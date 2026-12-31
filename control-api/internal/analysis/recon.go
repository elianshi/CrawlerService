// recon.go — 阶段 0 确定性侦察解析（T-P1-13；无 LLM）。
//
// 输入为 runtime fetch 返回的文本（robots.txt / sitemap(.xml/.xml.gz 解压后) /
// llms.txt / 首页 HTML）；解析纯 Go 实现，不依赖 runtime 内部。
// 产出 ReconOutput（落 analyses 用）+ URL 模板聚类 + 规模估算 + 框架信号。
package analysis

import (
	"compress/gzip"
	"encoding/xml"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

// ── robots（RFC 9309 简化解析：Allow 优先、最长匹配、`*`/`$`、4xx 允许）──

// robotsRule 是一条规则。
type robotsRule struct {
	Allow    bool
	Path     string
	Exact    bool // $ 锚定
	Wildcard bool // * 通配
	MaxLen   int
}

// RobotsParseResult 是 robots 解析产出。
type RobotsParseResult struct {
	Present  bool
	Sitemaps []string // Sitemap: 声明
	Rules    []robotsRule
	Allowed  bool // 入口路径默认判定（robots_allows_crawl）
}

// ParseRobots 解析 robots.txt（docs/06 §3；5xx/不可达由调用方按 unavailable 处理）。
// checkPath 对入口路径求值。
func ParseRobots(body string, checkPath string) RobotsParseResult {
	res := RobotsParseResult{Present: true}
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		field, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		field = strings.ToLower(strings.TrimSpace(field))
		val = strings.TrimSpace(val)
		switch field {
		case "sitemap":
			if val != "" {
				res.Sitemaps = append(res.Sitemaps, val)
			}
		case "allow", "disallow":
			res.Rules = append(res.Rules, robotsRule{
				Allow:    field == "allow",
				Path:     val,
				Exact:    strings.HasSuffix(val, "$"),
				Wildcard: strings.Contains(val, "*"),
				MaxLen:   len(val),
			})
		}
	}
	res.Allowed = robotsAllowed(res.Rules, checkPath)
	return res
}

func robotsAllowed(rules []robotsRule, path string) bool {
	best := -1
	allow := true
	for _, r := range rules {
		if !robotsMatch(r, path) {
			continue
		}
		if r.MaxLen > best || (r.MaxLen == best && r.Allow) {
			best = r.MaxLen
			allow = r.Allow
		}
	}
	return allow
}

func robotsMatch(r robotsRule, path string) bool {
	p := r.Path
	if r.Exact {
		return path == p || strings.TrimSuffix(path, "$") == p
	}
	if r.Wildcard {
		// RFC 9309：* 匹配任意字符（含 /）；*?sort= 为前缀语义（$ 仅显式时锚定）
		pattern := regexp.QuoteMeta(p)
		pattern = strings.ReplaceAll(pattern, `\*`, `.*`)
		if strings.HasSuffix(p, "$") {
			pattern = strings.TrimSuffix(pattern, `$`) + "$"
		}
		re, err := regexp.Compile("^" + pattern)
		if err != nil {
			return strings.HasPrefix(path, p)
		}
		return re.MatchString(path)
	}
	return strings.HasPrefix(path, p) || path == p
}

// ── sitemap（urlset / sitemapindex；gzip 由调用方解压后传入）──

// sitemapEntry 是一条 URL 条目。
type sitemapEntry struct {
	Loc     string
	Lastmod string
	IsIndex bool
}

// SitemapParseResult 是 sitemap 解析产出。
type SitemapParseResult struct {
	URLs      []sitemapEntry
	IsIndex   bool
	Lastmods  []string
	Truncated bool // 条目数达到上限（预算截断）
}

// maxSitemapEntries 单 sitemap 解析上限（侦察预算内）。
const maxSitemapEntries = 500

// ParseSitemap 解析 sitemap（urlset 或 index；index 不展开，由调用方跟进子 sitemap）。
func ParseSitemap(body string) SitemapParseResult {
	var out SitemapParseResult
	var u struct {
		XMLName xml.Name `xml:"urlset"`
		URLs    []struct {
			Loc     string `xml:"loc"`
			Lastmod string `xml:"lastmod"`
		} `xml:"url"`
	}
	if err := xml.Unmarshal([]byte(body), &u); err == nil && (u.XMLName.Local == "urlset" || len(u.URLs) > 0) {
		for _, e := range u.URLs {
			if len(out.URLs) >= maxSitemapEntries {
				out.Truncated = true
				break
			}
			out.URLs = append(out.URLs, sitemapEntry{Loc: e.Loc, Lastmod: e.Lastmod})
			if e.Lastmod != "" {
				out.Lastmods = append(out.Lastmods, e.Lastmod)
			}
		}
		return out
	}
	var idx struct {
		XMLName  xml.Name `xml:"sitemapindex"`
		Sitemaps []struct {
			Loc string `xml:"loc"`
		} `xml:"sitemap"`
	}
	if err := xml.Unmarshal([]byte(body), &idx); err == nil && idx.XMLName.Local == "sitemapindex" {
		out.IsIndex = true
		for _, s := range idx.Sitemaps {
			if len(out.URLs) >= maxSitemapEntries {
				out.Truncated = true
				break
			}
			out.URLs = append(out.URLs, sitemapEntry{Loc: s.Loc, IsIndex: true})
		}
	}
	return out
}

// DecompressGzip 解压 gzip（sitemap.xml.gz；解压失败返回原串）。
func DecompressGzip(body []byte) []byte {
	r, err := gzip.NewReader(strings.NewReader(string(body)))
	if err != nil {
		return body
	}
	defer r.Close()
	out, err := io.ReadAll(io.LimitReader(r, maxSitemapEntries*8192))
	if err != nil {
		return body
	}
	return out
}

// ── llms.txt（H1 + 摘要 + 链接分组）──

// LLMSTextResult 是 llms.txt 解析产出。
type LLMSTextResult struct {
	Present  bool
	Title    string
	Summary  string
	Links    []string // markdown 链接目标（- [x](/path)）
	Headings int      // 非空非链接行计数（栏目概览线索）
}

var llmsLinkRE = regexp.MustCompile(`\[[^\]]*\]\(([^)]+)\)`)

// ParseLLMSText 解析 llms.txt。
func ParseLLMSText(body string) LLMSTextResult {
	res := LLMSTextResult{Present: true}
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "# ") {
			if res.Title == "" {
				res.Title = strings.TrimSpace(strings.TrimPrefix(line, "# "))
			}
			continue
		}
		if ms := llmsLinkRE.FindStringSubmatch(line); ms != nil {
			res.Links = append(res.Links, ms[1])
			continue
		}
		res.Headings++
		if res.Summary == "" {
			res.Summary = line
		}
	}
	return res
}

// ── 首页 HTML 信号（框架/渲染；与 crawl-runtime extract/signals 同口径的 Go 侧）──

// HomeSignals 是首页 HTML 的确定性信号（site-profile.signals 的侦察侧来源）。
type HomeSignals struct {
	Framework   string // vitepress|docusaurus|next|nuxt|wordpress|gitbook|…|unknown
	Rendering   string // ssr|ssg|csr|hybrid
	RequiresJS  bool
	HasNoscript bool
	ScriptCount int
	TextRatio   float64
	Title       string
	Lang        string
	Canonical   string
	HasMetaOG   bool
	HasAPIHint  bool
	Generator   string
}

var (
	metaGeneratorRE = regexp.MustCompile(`(?i)<meta[^>]+name=["']generator["'][^>]+content=["']([^"']+)["']`)
	metaLangRE      = regexp.MustCompile(`(?i)<html[^>]+lang=["']([^"']+)["']`)
	metaOGRE        = regexp.MustCompile(`(?i)<meta[^>]+property=["']og:`)
	linkCanonicalRE = regexp.MustCompile(`(?i)<link[^>]+rel=["']canonical["'][^>]+href=["']([^"']+)["']`)
	titleRE         = regexp.MustCompile(`(?i)<title[^>]*>([^<]*)</title>`)
	scriptRE        = regexp.MustCompile(`(?i)<script\b[^>]*>`)
	apiHintRE       = regexp.MustCompile(`(?i)(/api/|\.json["'])`)
)

// ParseHomeSignals 从首页 HTML 提取信号。
func ParseHomeSignals(html string) HomeSignals {
	h := HomeSignals{Framework: "unknown", Rendering: "ssr"}
	lower := strings.ToLower(html)
	h.HasNoscript = strings.Contains(lower, "<noscript")
	h.ScriptCount = len(scriptRE.FindAllString(html, -1))

	// 框架信号（generator 优先，其次特征串）
	if ms := metaGeneratorRE.FindStringSubmatch(html); ms != nil {
		gen := strings.ToLower(ms[1])
		h.Generator = gen
		switch {
		case strings.Contains(gen, "docusaurus"):
			h.Framework = "docusaurus"
		case strings.Contains(gen, "vitepress"):
			h.Framework = "vitepress"
		case strings.Contains(gen, "vuepress"):
			h.Framework = "vuepress"
		case strings.Contains(gen, "wordpress"):
			h.Framework = "wordpress"
		case strings.Contains(gen, "gitbook"):
			h.Framework = "gitbook"
		case strings.Contains(gen, "hugo"):
			h.Framework = "hugo"
		case strings.Contains(gen, "astro"):
			h.Framework = "astro"
		case strings.Contains(gen, "gatsby"):
			h.Framework = "gatsby"
		case strings.Contains(gen, "mkdocs"):
			h.Framework = "mkdocs"
		}
	}
	if h.Framework == "unknown" {
		switch {
		case strings.Contains(lower, "__next_data__"):
			h.Framework = "next"
		case strings.Contains(lower, "__nuxt__"):
			h.Framework = "nuxt"
		case strings.Contains(lower, "data-reactroot"):
			h.Framework = "react"
		case strings.Contains(lower, "ng-version"):
			h.Framework = "angular"
		case strings.Contains(lower, "docusaurus"):
			h.Framework = "docusaurus"
		case strings.Contains(lower, "vitepress"):
			h.Framework = "vitepress"
		case strings.Contains(lower, "vuepress"):
			h.Framework = "vuepress"
		case strings.Contains(lower, "gitbook"):
			h.Framework = "gitbook"
		case strings.Contains(lower, "wp-content"), strings.Contains(lower, "wp-json"):
			h.Framework = "wordpress"
		case strings.Contains(lower, "astro"):
			h.Framework = "astro"
		case strings.Contains(lower, "gatsby"):
			h.Framework = "gatsby"
		case strings.Contains(lower, "mkdocs"):
			h.Framework = "mkdocs"
		case strings.Contains(lower, "svelte"):
			h.Framework = "sveltekit"
		}
		if h.Framework == "react" || h.Framework == "angular" {
			// 非 site-profile 枚举成员 → unknown
			h.Framework = "unknown"
		}
	}

	// 文本占比（去标签 + 归一空白后；与 signals.py _text_ratio 对齐）。
	// <script>/<style> 内容先剥除——JS 壳页面的脚本/JSON 载荷不是正文文本，
	// 计入会虚高占比（spa 首页 __NEXT_DATA__ 曾因此把 ratio 推过阈值判成 ssr）。
	total := len(strings.TrimSpace(html))
	if total > 0 {
		visible := scriptRE.ReplaceAllString(stripTags(contentRE.ReplaceAllString(html, "")), " ")
		text := strings.TrimSpace(whitespaceRE.ReplaceAllString(visible, " "))
		h.TextRatio = float64(len(text)) / float64(total)
	}

	// 渲染判定（与 signals.py 无 rendered_text 分支对齐）：
	// 无脚本 → ssg；(noscript 且占比 < 5%) 或 (占比 < 8% 且脚本 ≥ 3) 或
	// (JS 壳特征且占比 < 10%) → csr；其余 → ssr。
	// JS 壳特征 = noscript 提示 / __NEXT_DATA__ / 外部 app 脚本（SPA 壳骨架，
	// 可见文本来自页面外壳而非正文，占比天然偏高，故放宽到 10%）。
	jsShellHint := h.HasNoscript ||
		strings.Contains(lower, "__next_data__") ||
		strings.Contains(lower, "app.js")
	if h.ScriptCount == 0 {
		h.Rendering = "ssg"
		h.RequiresJS = false
	} else if (h.HasNoscript && h.TextRatio < 0.05) ||
		(h.TextRatio < 0.08 && h.ScriptCount >= 3) ||
		(jsShellHint && h.TextRatio < 0.10) {
		h.Rendering = "csr"
		h.RequiresJS = true
	} else {
		h.Rendering = "ssr"
		h.RequiresJS = false
	}

	if ms := titleRE.FindStringSubmatch(html); ms != nil {
		h.Title = strings.TrimSpace(ms[1])
	}
	if ms := metaLangRE.FindStringSubmatch(html); ms != nil {
		h.Lang = ms[1]
	}
	if ms := linkCanonicalRE.FindStringSubmatch(html); ms != nil {
		h.Canonical = ms[1]
	}
	h.HasMetaOG = metaOGRE.MatchString(html)
	h.HasAPIHint = apiHintRE.MatchString(html)
	return h
}

var tagRE = regexp.MustCompile(`(?s)<[^>]+>`)
var whitespaceRE = regexp.MustCompile(`\s+`)

// contentRE 匹配 <script>/<style> 整块（含内容），用于文本占比时先剥除脚本载荷。
// Go regexp 无后向引用，script/style 分开两个块级模式。
var contentRE = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script>|<style\b[^>]*>.*?</style>`)

func stripTags(html string) string {
	return tagRE.ReplaceAllString(html, " ")
}

// ── URL 模板聚类与规模估算（docs/03 §3.1）──

// URLTemplate 是一个模板（占位符表示）。
type URLTemplate struct {
	Template   string   `json:"template"`
	SampleURLs []string `json:"sample_urls"`
	Count      int      `json:"count"`
}

var (
	numericSegRE = regexp.MustCompile(`^\d+$`)
	uuidSegRE    = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	yearSegRE    = regexp.MustCompile(`^(19|20)\d{2}$`)
	slugSegRE    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	langSegRE    = regexp.MustCompile(`^[a-z]{2}(-[a-z]{2})?$`)
)

// ClusterURLTemplates 对 URL 做路径段归一聚类（占位符：{id} 数字/UUID、{year}）。
func ClusterURLTemplates(urls []string, maxSamples int) []URLTemplate {
	if maxSamples <= 0 {
		maxSamples = 3
	}
	type tpl struct {
		Template string
		Samples  []string
		Count    int
	}
	order := []string{}
	m := map[string]*tpl{}
	for _, u := range urls {
		parsed, err := url.Parse(u)
		if err != nil {
			continue
		}
		key := templateOf(parsed.Path)
		t, ok := m[key]
		if !ok {
			t = &tpl{Template: key}
			m[key] = t
			order = append(order, key)
		}
		t.Count++
		if len(t.Samples) < maxSamples {
			t.Samples = append(t.Samples, u)
		}
	}
	out := make([]URLTemplate, 0, len(order))
	for _, k := range order {
		t := m[k]
		out = append(out, URLTemplate{Template: t.Template, SampleURLs: t.Samples, Count: t.Count})
	}
	return out
}

// templateOf 把路径归一为模板（docs/03 §3.1：数字 ID、UUID、年份、slug、语言前缀）。
// 规则：数字段→{id}、UUID→{id}、年份（19xx/20xx）→{year}、语言前缀保留；
// 尾部 slug 段占位化为 {slug}（如 /post/2026/hello → /post/{year}/{slug}）；
// 中间段与根段保留原样（模板前缀，如 /docs、/post）。
func templateOf(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	out := make([]string, 0, len(parts))
	for i, p := range parts {
		switch {
		case p == "":
			// 空段跳过
		case yearSegRE.MatchString(p):
			out = append(out, "{year}")
		case numericSegRE.MatchString(p), uuidSegRE.MatchString(p):
			out = append(out, "{id}")
		case langSegRE.MatchString(p):
			out = append(out, p)
		case i == len(parts)-1 && slugSegRE.MatchString(p):
			out = append(out, "{slug}")
		default:
			out = append(out, p)
		}
	}
	return "/" + strings.Join(out, "/")
}

// EstimatePages 由模板计数 + sitemap 总数做规模估算（点估计；上界）。
func EstimatePages(tpls []URLTemplate, sitemapCount int) int {
	if sitemapCount > 0 {
		return sitemapCount
	}
	total := 0
	for _, t := range tpls {
		total += t.Count
	}
	return total
}

// ── 排序/杂项工具（供 sampler 用）──

// SortByLastmodDesc 按 lastmod 降序（缺 lastmod 排后；同值按 URL 升序稳定）。
func SortByLastmodDesc(urls []sitemapEntry) {
	sort.SliceStable(urls, func(i, j int) bool {
		li, lj := urls[i].Lastmod, urls[j].Lastmod
		if li == lj {
			return urls[i].Loc < urls[j].Loc
		}
		if li == "" {
			return false
		}
		if lj == "" {
			return true
		}
		return li > lj
	})
}

// ParseDate 解析 lastmod（RFC3339 或 YYYY-MM-DD；失败 ok=false）。
func ParseDate(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// IsASCIIAlpha 供语言标签校验（字母 + -）。
func IsASCIIAlpha(s string) bool {
	for _, r := range s {
		if !unicode.IsLetter(r) && r != '-' {
			return false
		}
	}
	return len(s) > 0
}

var _ = langSegRE
