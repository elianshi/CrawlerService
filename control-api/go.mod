module github.com/elianshi/CrawlerService/control-api

go 1.24

require (
	github.com/go-chi/chi/v5 v5.2.3
	github.com/go-chi/httprate v0.12.2
	github.com/jackc/pgx/v5 v5.7.2
	github.com/minio/minio-go/v7 v7.0.87
	github.com/oklog/ulid/v2 v2.1.0
	github.com/pressly/goose/v3 v3.24.1
	github.com/prometheus/client_golang v1.22.0
	github.com/redis/go-redis/v9 v9.10.0
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.1
	github.com/stretchr/testify v1.10.0
	go.opentelemetry.io/otel v1.35.0
	go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp v1.35.0
	go.opentelemetry.io/otel/sdk v1.35.0
	go.opentelemetry.io/otel/trace v1.35.0
)