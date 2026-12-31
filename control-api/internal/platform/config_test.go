package platform

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func withEnv(t *testing.T, env map[string]string) {
	t.Helper()
	for k, v := range env {
		t.Setenv(k, v)
	}
}

func TestLoad_Defaults(t *testing.T) {
	withEnv(t, map[string]string{
		"APP_ENV":                "development",
		"CONTROL_DATABASE_URL":   "postgres://x@y/z",
		"MIGRATION_DATABASE_URL": "postgres://mig@x/y",
		"REDIS_URL":              "redis://x",
		"S3_ENDPOINT":            "http://minio:9000",
		"S3_ACCESS_KEY_ID":       "k",
		"S3_SECRET_ACCESS_KEY":   "s",
		"BOOTSTRAP_API_KEY":      "key",
	})
	e, err := Load()
	require.NoError(t, err)
	assert.Equal(t, "development", e.AppEnv)
	assert.Equal(t, 8080, e.HTTPPort)
	assert.Equal(t, 9090, e.AdminPort)
	assert.Equal(t, "crawler-snapshots", e.S3BucketSnapshots)
	assert.Equal(t, "us-east-1", e.S3Region)
	assert.True(t, e.S3ForcePathStyle)
	assert.Equal(t, "t_local", e.BootstrapTenantID)
	assert.Equal(t, 60, e.LLMTimeoutSeconds)
	assert.Equal(t, 2, e.LLMMaxRetries)
	assert.InDelta(t, 0.10, e.AnalysisLLMBudget, 1e-9)
	assert.NoError(t, e.ValidateForServe())
	require.NoError(t, e.ValidateForMigrate())
}

func TestLoad_MissingRequired(t *testing.T) {
	withEnv(t, map[string]string{"APP_ENV": "development"})
	e, err := Load()
	require.NoError(t, err)
	err = e.ValidateForServe()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "CONTROL_DATABASE_URL")
	assert.Contains(t, err.Error(), "BOOTSTRAP_API_KEY")
}

func TestLoad_MigrateAlias(t *testing.T) {
	withEnv(t, map[string]string{
		"APP_ENV":      "test",
		"DATABASE_URL": "postgres://mig@x/y",
	})
	e, err := Load()
	require.NoError(t, err)
	assert.Equal(t, "postgres://mig@x/y", e.MigrationDatabaseURL)
	assert.NoError(t, e.ValidateForMigrate())
}

func TestLoad_InvalidAppEnv(t *testing.T) {
	withEnv(t, map[string]string{"APP_ENV": "staging"})
	_, err := Load()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "APP_ENV")
}

func TestLoad_InvalidPorts(t *testing.T) {
	withEnv(t, map[string]string{"APP_ENV": "development", "HTTP_PORT": "0"})
	_, err := Load()
	require.Error(t, err)
}

func TestLoad_SamePorts(t *testing.T) {
	withEnv(t, map[string]string{"APP_ENV": "development", "HTTP_PORT": "8080", "ADMIN_PORT": "8080"})
	_, err := Load()
	require.Error(t, err)
}

func TestEnv_IsDevOrTest(t *testing.T) {
	e := &Env{AppEnv: "production"}
	assert.False(t, e.IsDevOrTest())
	e.AppEnv = "test"
	assert.True(t, e.IsDevOrTest())
	e.AppEnv = "development"
	assert.True(t, e.IsDevOrTest())
}

func TestEnv_LLMTimeout(t *testing.T) {
	e := &Env{LLMTimeoutSeconds: 30}
	assert.Equal(t, 30_000_000_000, int(e.LLMTimeout().Seconds()*1e9))
}
