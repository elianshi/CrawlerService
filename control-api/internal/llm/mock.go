// mock.go — LLM_PROVIDER=mock 实现（T-P1-17；CI/本地无网可用）。
//
// fixtures 按 task_kind 回放固定输出（site_profile / plan_draft / plan_repair），
// 成本 0（usage 为 nil，CostMicros 返回 0）；可注入非法 Schema 输出
// （InvalidSchemaCalls 次）验证修复重试路径。
// 确定性：同 task_kind 同输出（无随机）。
package llm

import (
	"context"
	"sync"
)

// MockProvider 是 mock 实现（fixtures 回放）。
type MockProvider struct {
	mu sync.Mutex

	// InvalidSchemaCalls 前 N 次调用返回非法 Schema 输出（触发修复重试）。
	InvalidSchemaCalls int
	calls              int

	// EndpointErr 按 task_kind 回放调用错误（端点超时/连接失败模拟）。
	EndpointErr map[string]error

	fixtures map[string]string // task_kind → 输出 JSON（默认 fixture 兜底）
}

// NewMockProvider 构造（fixtures 为 nil 时用内置默认 fixture）。
func NewMockProvider(fixtures map[string]string) *MockProvider {
	return &MockProvider{fixtures: fixtures}
}

// Calls 返回累计调用次数（含修复重试；断言用）。
func (m *MockProvider) Calls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// Chat 回放 fixture。
func (m *MockProvider) Chat(_ context.Context, req ChatRequest) (*ChatResponse, error) {
	m.mu.Lock()
	m.calls++
	n := m.calls
	m.mu.Unlock()

	if err := m.EndpointErr[req.TaskKind]; err != nil {
		return nil, err
	}
	if n <= m.InvalidSchemaCalls {
		return &ChatResponse{
			Content:      `{"broken": true}`,
			FinishReason: "stop",
		}, nil
	}
	if m.fixtures != nil {
		if out, ok := m.fixtures[req.TaskKind]; ok {
			return &ChatResponse{Content: out, FinishReason: "stop"}, nil
		}
	}
	out, ok := defaultFixtures[req.TaskKind]
	if !ok {
		return nil, &APIError{Status: 0, Code: "unknown_task", Message: "mock fixture 缺失: " + req.TaskKind}
	}
	return &ChatResponse{Content: out, FinishReason: "stop"}, nil
}

// defaultFixtures 是内置 fixtures（任务卡 DoD：3 个 prompt 的结构化输出）。
// 与 contracts/site-profile.schema.json、crawl-plan.schema.json 对齐。
var defaultFixtures = map[string]string{
	TaskSiteProfile: `{
  "analysis_id": "an_test",
  "site_type": "docs",
  "languages": ["en"],
  "signals": {
    "robots_present": true,
    "robots_allows_crawl": true,
    "sitemap_urls_count": 2,
    "sitemap_indexed": false,
    "llms_txt_present": false,
    "framework": "docusaurus",
    "rendering": "ssg",
    "requires_js": false,
    "has_api_endpoints": false,
    "estimated_pages": 2,
    "navigation_depth": 1
  },
  "sections": [
    {"name": "docs", "url_patterns": ["/docs/"], "value": "high", "evidence_ids": ["ev_1"]}
  ],
  "evidence": [
    {"id": "ev_1", "claim": "首页含 /docs/ 导航链接", "url": "http://mirror.local/", "observed": "<a href=\"/docs/a\">", "method": "html"}
  ],
  "risks": [
    {"code": "other", "severity": "low", "description": "mock 站点", "mitigation": null}
  ],
  "unknowns": [
    {"question": "分页深度未确认", "suggested_probe": null}
  ],
  "hypothesis_only": true
}`,
	TaskPlanDraft: `{
  "plan_schema_version": "1.0",
  "scope": {
    "seeds": ["http://mirror.local/"],
    "allowed_hosts": ["mirror.local"],
    "include_patterns": [{"pattern": "/docs/", "reason": "核心内容"}],
    "exclude_patterns": [],
    "url_templates": [{"template": "/docs/{slug}", "archetype_id": "doc_page", "estimated_count": 2, "sample_urls": ["http://mirror.local/docs/a"], "confidence": 0.9}],
    "max_depth": 2,
    "max_pages": 20,
    "max_bytes": 10485760,
    "content_types": ["text/html"],
    "languages": ["en"],
    "respect_robots": true,
    "include_attachments": false
  },
  "strategy": {
    "default_fetch": {"mode": "http", "browser_fallback": false},
    "per_host": {"concurrency": 2, "delay_ms": 1000, "max_rps": 1},
    "timeouts": {"connect_ms": 5000, "read_ms": 15000, "total_ms": 30000},
    "retries": {"max_attempts": 3, "backoff_base_ms": 500, "max_backoff_ms": 8000, "retry_statuses": [429, 500, 502, 503, 504], "respect_retry_after": true},
    "pagination": {"enabled": false, "patterns": []},
    "extraction": {"default_engine": "trafilatura", "llm_fallback": {"enabled": true, "max_page_ratio": 0.1, "max_cost_ratio": 0.2}},
    "dedup": {"near_dup_threshold": 0.8, "simhash_bits": 64},
    "change_detection": {"etag": true, "last_modified": true, "content_hash": true, "sitemap_lastmod": true}
  },
  "page_archetypes": [
    {
      "id": "doc_page",
      "name": "文档页",
      "match": {"url_patterns": ["/docs/"]},
      "sample_urls": ["http://mirror.local/docs/a"],
      "fetch": {"mode": "http", "browser_fallback": false},
      "extract": {"engine": "trafilatura", "selectors": {"content": null, "title": null, "breadcrumbs": null, "date": null, "author": null}, "remove_selectors": [], "markdown": null},
      "expected_yield": {"min_chars": 200, "quality_floor": 0.6},
      "priority_weight": 1,
      "confidence": 0.9
    }
  ],
  "knowledge": {
    "document_grouping": "page",
    "chunking": {"strategy": "structure", "max_tokens": 500, "overlap_tokens": 50, "parent_child": true, "keep_tables_whole": true, "keep_code_whole": true},
    "contextualization": {"enabled": true, "mode": "template", "max_prefix_tokens": 100},
    "enrichment": {"summary": true, "keywords": true, "qa": true, "entities": true}
  },
  "budget": {"max_pages": 20, "max_bytes": 10485760, "max_duration_sec": 300, "max_llm_cost_micros": 100000, "max_llm_calls": 10},
  "stopping": {
    "rules": [{"metric": "empty_content_rate", "op": "gt", "threshold": 0.3, "min_samples": 5, "action": "pause_replan"}],
    "saturation": {"metric": "novelty", "window_pages": 20, "threshold": 0.05, "min_pages": 10}
  },
  "recrawl": {
    "enabled": true,
    "default_interval_hours": 168,
    "min_interval_hours": 24,
    "max_interval_hours": 720,
    "change_signals": ["etag", "last_modified"],
    "max_pages_per_round_ratio": 0.2
  },
  "rationale": "docs 站点：http 抓取 + trafilatura 抽取",
  "confidence": 0.9,
  "evidence": [
    {"claim": "robots 允许 /docs/", "observed": "Allow: /docs/", "method": "robots"}
  ],
  "risks": [],
  "unknowns": []
}`,
	TaskPlanRepair: `{
  "plan_schema_version": "1.0",
  "scope": {
    "seeds": [
      "http://mirror-blog.local:8083/"
    ],
    "allowed_hosts": [
      "mirror-blog.local"
    ],
    "include_patterns": [
      {
        "pattern": "^http://mirror-blog.local:8083/",
        "reason": "博客正文"
      }
    ],
    "exclude_patterns": [],
    "url_templates": [
      {
        "template": "/post/{slug}",
        "archetype_id": "doc_page",
        "estimated_count": 4,
        "sample_urls": [
          "http://mirror-blog.local:8083/post/2026/frontier-priority"
        ],
        "confidence": 0.9
      }
    ],
    "max_depth": 2,
    "max_pages": 20,
    "max_bytes": 10485760,
    "content_types": [
      "text/html"
    ],
    "languages": [
      "en"
    ],
    "respect_robots": true,
    "include_attachments": false
  },
  "strategy": {
    "default_fetch": {
      "mode": "http",
      "browser_fallback": false
    },
    "per_host": {
      "concurrency": 2,
      "delay_ms": 1000,
      "max_rps": 1
    },
    "timeouts": {
      "connect_ms": 5000,
      "read_ms": 15000,
      "total_ms": 30000
    },
    "retries": {
      "max_attempts": 3,
      "backoff_base_ms": 500,
      "max_backoff_ms": 8000,
      "retry_statuses": [
        429,
        500,
        502,
        503,
        504
      ],
      "respect_retry_after": true
    },
    "pagination": {
      "enabled": false,
      "patterns": []
    },
    "extraction": {
      "default_engine": "trafilatura",
      "llm_fallback": {
        "enabled": true,
        "max_page_ratio": 0.1,
        "max_cost_ratio": 0.2
      }
    },
    "dedup": {
      "near_dup_threshold": 0.8,
      "simhash_bits": 64
    },
    "change_detection": {
      "etag": true,
      "last_modified": true,
      "content_hash": true,
      "sitemap_lastmod": true
    }
  },
  "page_archetypes": [
    {
      "id": "doc_page",
      "name": "文档页",
      "match": {
        "url_patterns": [
          "/post/",
          "/tag/",
          "/archive/"
        ]
      },
      "sample_urls": [
        "http://mirror-blog.local:8083/post/2026/frontier-priority"
      ],
      "fetch": {
        "mode": "http",
        "browser_fallback": false
      },
      "extract": {
        "engine": "trafilatura",
        "selectors": {
          "content": null,
          "title": null,
          "breadcrumbs": null,
          "date": null,
          "author": null
        },
        "remove_selectors": [],
        "markdown": null
      },
      "expected_yield": {
        "min_chars": 200,
        "quality_floor": 0.6
      },
      "priority_weight": 1,
      "confidence": 0.9
    }
  ],
  "knowledge": {
    "document_grouping": "page",
    "chunking": {
      "strategy": "structure",
      "max_tokens": 500,
      "overlap_tokens": 50,
      "parent_child": true,
      "keep_tables_whole": true,
      "keep_code_whole": true
    },
    "contextualization": {
      "enabled": true,
      "mode": "template",
      "max_prefix_tokens": 100
    },
    "enrichment": {
      "summary": true,
      "keywords": true,
      "qa": true,
      "entities": true
    }
  },
  "budget": {
    "max_pages": 20,
    "max_bytes": 10485760,
    "max_duration_sec": 300,
    "max_llm_cost_micros": 100000,
    "max_llm_calls": 10
  },
  "stopping": {
    "rules": [
      {
        "metric": "empty_content_rate",
        "op": "gt",
        "threshold": 0.3,
        "min_samples": 5,
        "action": "pause_replan"
      }
    ],
    "saturation": {
      "metric": "novelty",
      "window_pages": 20,
      "threshold": 0.05,
      "min_pages": 10
    }
  },
  "recrawl": {
    "enabled": true,
    "default_interval_hours": 168,
    "min_interval_hours": 24,
    "max_interval_hours": 720,
    "change_signals": [
      "etag",
      "last_modified"
    ],
    "max_pages_per_round_ratio": 0.2
  },
  "rationale": "docs 站点：http 抓取 + trafilatura 抽取（修复版；T-P1-24 blog 冒烟：include_patterns 匹配样本 URL）",
  "confidence": 0.85,
  "evidence": [
    {
      "claim": "robots 允许 /docs/",
      "observed": "Allow: /docs/",
      "method": "robots"
    }
  ],
  "risks": [],
  "unknowns": []
}`,
}

// BlogSmokeFixture 是 compose 冒烟（T-P1-24 blog 场景）fixture：与
// TaskPlanRepair 同形的 blog 版计划（include_patterns 匹配样本 URL、
// page_archetypes 匹配 /post/ /tag/ /archive/）。冒烟脚本读取本常量
// 生成 plan_repair fixture（导出：lint unused 不报警）。
var BlogSmokeFixture = `{
  "plan_schema_version": "1.0",
  "scope": {
    "seeds": [
      "http://mirror-blog.local:8083/"
    ],
    "allowed_hosts": [
      "mirror-blog.local"
    ],
    "include_patterns": [
      {
        "pattern": "^http://mirror-blog.local:8083/",
        "reason": "博客正文"
      }
    ],
    "exclude_patterns": [],
    "url_templates": [
      {
        "template": "/post/{slug}",
        "archetype_id": "doc_page",
        "estimated_count": 4,
        "sample_urls": [
          "http://mirror-blog.local:8083/post/2026/frontier-priority"
        ],
        "confidence": 0.9
      }
    ],
    "max_depth": 2,
    "max_pages": 20,
    "max_bytes": 10485760,
    "content_types": [
      "text/html"
    ],
    "languages": [
      "en"
    ],
    "respect_robots": true,
    "include_attachments": false
  },
  "strategy": {
    "default_fetch": {
      "mode": "http",
      "browser_fallback": false
    },
    "per_host": {
      "concurrency": 2,
      "delay_ms": 1000,
      "max_rps": 1
    },
    "timeouts": {
      "connect_ms": 5000,
      "read_ms": 15000,
      "total_ms": 30000
    },
    "retries": {
      "max_attempts": 3,
      "backoff_base_ms": 500,
      "max_backoff_ms": 8000,
      "retry_statuses": [
        429,
        500,
        502,
        503,
        504
      ],
      "respect_retry_after": true
    },
    "pagination": {
      "enabled": false,
      "patterns": []
    },
    "extraction": {
      "default_engine": "trafilatura",
      "llm_fallback": {
        "enabled": true,
        "max_page_ratio": 0.1,
        "max_cost_ratio": 0.2
      }
    },
    "dedup": {
      "near_dup_threshold": 0.8,
      "simhash_bits": 64
    },
    "change_detection": {
      "etag": true,
      "last_modified": true,
      "content_hash": true,
      "sitemap_lastmod": true
    }
  },
  "page_archetypes": [
    {
      "id": "doc_page",
      "name": "文档页",
      "match": {
        "url_patterns": [
          "/post/",
          "/tag/",
          "/archive/"
        ]
      },
      "sample_urls": [
        "http://mirror-blog.local:8083/post/2026/frontier-priority"
      ],
      "fetch": {
        "mode": "http",
        "browser_fallback": false
      },
      "extract": {
        "engine": "trafilatura",
        "selectors": {
          "content": null,
          "title": null,
          "breadcrumbs": null,
          "date": null,
          "author": null
        },
        "remove_selectors": [],
        "markdown": null
      },
      "expected_yield": {
        "min_chars": 200,
        "quality_floor": 0.6
      },
      "priority_weight": 1,
      "confidence": 0.9
    }
  ],
  "knowledge": {
    "document_grouping": "page",
    "chunking": {
      "strategy": "structure",
      "max_tokens": 500,
      "overlap_tokens": 50,
      "parent_child": true,
      "keep_tables_whole": true,
      "keep_code_whole": true
    },
    "contextualization": {
      "enabled": true,
      "mode": "template",
      "max_prefix_tokens": 100
    },
    "enrichment": {
      "summary": true,
      "keywords": true,
      "qa": true,
      "entities": true
    }
  },
  "budget": {
    "max_pages": 20,
    "max_bytes": 10485760,
    "max_duration_sec": 300,
    "max_llm_cost_micros": 100000,
    "max_llm_calls": 10
  },
  "stopping": {
    "rules": [
      {
        "metric": "empty_content_rate",
        "op": "gt",
        "threshold": 0.3,
        "min_samples": 5,
        "action": "pause_replan"
      }
    ],
    "saturation": {
      "metric": "novelty",
      "window_pages": 20,
      "threshold": 0.05,
      "min_pages": 10
    }
  },
  "recrawl": {
    "enabled": true,
    "default_interval_hours": 168,
    "min_interval_hours": 24,
    "max_interval_hours": 720,
    "change_signals": [
      "etag",
      "last_modified"
    ],
    "max_pages_per_round_ratio": 0.2
  },
  "rationale": "docs 站点：http 抓取 + trafilatura 抽取（修复版；T-P1-24 blog 冒烟：include_patterns 匹配样本 URL）",
  "confidence": 0.85,
  "evidence": [
    {
      "claim": "robots 允许 /docs/",
      "observed": "Allow: /docs/",
      "method": "robots"
    }
  ],
  "risks": [],
  "unknowns": []
}`
