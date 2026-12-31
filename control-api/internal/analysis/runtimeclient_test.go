package analysis

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRuntimeClient_Fetch_OK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/internal/v1/fetch", r.URL.Path)
		assert.Equal(t, "tok", r.Header.Get("X-Service-Token"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"url":"http://x/","http_status":200,"content_type":"text/html","bytes_received":100,"outcome":"success","robots_decision":"allowed"}`))
	}))
	defer srv.Close()

	c := NewRuntimeClient(RuntimeOptions{BaseURL: srv.URL, Token: "tok"})
	resp, rerr, err := c.Fetch(context.Background(), FetchRequest{URL: "http://x/", Mode: "http", RespectRobots: true})
	require.NoError(t, err)
	assert.Nil(t, rerr)
	assert.Equal(t, "success", resp.Outcome)
	assert.Equal(t, 200, resp.HTTPStatus)
	assert.Equal(t, 100, resp.BytesRecv)
}

func TestRuntimeClient_Fetch_GuardReject(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"detail":{"error":{"code":"url_blocked_private_address","message":"private"}}}`))
	}))
	defer srv.Close()

	c := NewRuntimeClient(RuntimeOptions{BaseURL: srv.URL, Token: "tok"})
	resp, rerr, err := c.Fetch(context.Background(), FetchRequest{URL: "http://192.168.1.1/", Mode: "http", RespectRobots: true})
	require.NoError(t, err)
	require.NotNil(t, rerr)
	assert.Equal(t, "url_blocked_private_address", rerr.Code)
	assert.Equal(t, 400, rerr.Status)
	assert.Nil(t, resp)
}

func TestRuntimeClient_RenderSample_OK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/internal/v1/render-sample", r.URL.Path)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"url":"http://x/","rendered":{"text_chars":500,"title":"x","http_status":200},"js_shell":false,"network":[{"method":"GET","path":"/api/data","content_type":"application/json","size":120}]}`))
	}))
	defer srv.Close()

	c := NewRuntimeClient(RuntimeOptions{BaseURL: srv.URL, Token: "tok"})
	resp, rerr, err := c.RenderSample(context.Background(), RenderSampleRequest{URL: "http://x/", TimeoutMs: 30000})
	require.NoError(t, err)
	assert.Nil(t, rerr)
	assert.False(t, resp.JSShell)
	assert.Equal(t, 500, resp.Rendered.TextChars)
	assert.Len(t, resp.Network, 1)
	assert.Equal(t, "/api/data", resp.Network[0].Path)
}

func TestRuntimeClient_ConnectionError(t *testing.T) {
	c := NewRuntimeClient(RuntimeOptions{BaseURL: "http://127.0.0.1:1"})
	resp, rerr, err := c.Fetch(context.Background(), FetchRequest{URL: "http://x/", Mode: "http", RespectRobots: true})
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Nil(t, rerr) // 网络错误 → 第三返回值
}
