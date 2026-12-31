package gateway

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIError_Construction(t *testing.T) {
	e := ErrInvalidRequest("bad url")
	assert.Equal(t, http.StatusBadRequest, e.Status)
	assert.Equal(t, CodeInvalidRequest, e.Code)
	assert.Contains(t, e.Error(), "invalid_request")

	e2 := ErrConflict("plan_not_validated", "未校验")
	assert.Equal(t, http.StatusConflict, e2.Status)
	assert.Equal(t, "plan_not_validated", e2.Code)

	e3 := ErrRateLimited("slow down")
	assert.Equal(t, http.StatusTooManyRequests, e3.Status)
	assert.Equal(t, CodeRateLimited, e3.Code)
}

func TestAPIError_WithDetail(t *testing.T) {
	e := ErrForbidden("no scope").WithDetail(Detail{"required_scope": "mcp:approve"})
	require.Len(t, e.Details, 1)
	assert.Equal(t, "mcp:approve", e.Details[0]["required_scope"])
}

func TestAsAPIError(t *testing.T) {
	wrapped := errors.New("wrap")
	inner := ErrNotFound("x")
	assert.Nil(t, AsAPIError(wrapped))
	assert.NotNil(t, AsAPIError(inner))
	assert.Equal(t, "not_found", AsAPIError(inner).Code)
}

func TestWriteJSON(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteJSON(rec, http.StatusOK, map[string]string{"status": "ok"})
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"status":"ok"`)
	assert.Equal(t, "application/json; charset=utf-8", rec.Header().Get("Content-Type"))
}
