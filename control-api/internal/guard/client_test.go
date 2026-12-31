package guard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClient_Check_Allowed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/internal/v1/guard/check", r.URL.Path)
		assert.Equal(t, "tok", r.Header.Get("X-Service-Token"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"allowed":true,"ips":["93.184.216.34"],"host":"example.com","port":443}`))
	}))
	defer srv.Close()

	c := NewClient(Options{BaseURL: srv.URL, Token: "tok"})
	rej, res, err := c.Check(context.Background(), "https://example.com")
	require.NoError(t, err)
	assert.Nil(t, rej)
	require.NotNil(t, res)
	assert.Equal(t, "example.com", res.Host)
	assert.Equal(t, 443, res.Port)
	assert.Equal(t, []string{"93.184.216.34"}, res.IPs)
}

func TestClient_Check_Reject(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"url_blocked_private_address","message":"private address"}}`))
	}))
	defer srv.Close()

	c := NewClient(Options{BaseURL: srv.URL})
	rej, res, err := c.Check(context.Background(), "http://192.168.1.1")
	require.NoError(t, err)
	assert.Nil(t, res)
	require.NotNil(t, rej)
	assert.Equal(t, "url_blocked_private_address", rej.Code)
}

func TestClient_Check_RejectWrappedInDetail(t *testing.T) {
	// FastAPI HTTPException 信封：{"detail":{"error":{...}}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"detail":{"error":{"code":"url_blocked_private_address","message":"host 192.168.1.1 is forbidden"}}}`))
	}))
	defer srv.Close()

	c := NewClient(Options{BaseURL: srv.URL})
	rej, res, err := c.Check(context.Background(), "http://192.168.1.1")
	require.NoError(t, err)
	assert.Nil(t, res)
	require.NotNil(t, rej)
	assert.Equal(t, "url_blocked_private_address", rej.Code)
	assert.Contains(t, rej.Message, "forbidden")
}

func TestClient_Check_ServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`oops`))
	}))
	defer srv.Close()

	c := NewClient(Options{BaseURL: srv.URL})
	rej, res, err := c.Check(context.Background(), "https://example.com")
	assert.Error(t, err)
	assert.Nil(t, rej)
	assert.Nil(t, res)
}

func TestClient_Check_ConnectionError(t *testing.T) {
	// 无服务监听 → 连接错误 → 失败关闭
	c := NewClient(Options{BaseURL: "http://127.0.0.1:1", Timeout: 300000000})
	rej, res, err := c.Check(context.Background(), "https://example.com")
	assert.Error(t, err)
	assert.Nil(t, rej)
	assert.Nil(t, res)
}
