// Package gateway — 错误信封与 typed error（docs/05 §1.2、T-P1-04）。
//
// 错误信封：{error:{code,message,details,request_id}}；
// code 为 typed error 字符串（客户端不得比较 message）；details 为结构化明细数组。
package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// 通用错误码（docs/05 §1.2）。
const (
	CodeInvalidRequest = "invalid_request"
	CodeUnauthorized   = "unauthorized"
	CodeForbidden      = "forbidden"
	CodeNotFound       = "not_found"
	CodeConflict       = "conflict"
	CodeRateLimited    = "rate_limited"
	CodeInternalError  = "internal_error"
)

// Detail 错误明细项（如 plan_not_editable 的 allowed_fields、plan_validation_failed 的 checks）。
type Detail map[string]any

// APIError 是带 HTTP 状态与 typed code 的错误。
type APIError struct {
	Status  int
	Code    string
	Message string
	Details []Detail
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// NewError 构造 APIError。
func NewError(status int, code, message string, details ...Detail) *APIError {
	return &APIError{Status: status, Code: code, Message: message, Details: details}
}

// WithDetail 追加明细项。
func (e *APIError) WithDetail(d Detail) *APIError {
	e.Details = append(e.Details, d)
	return e
}

// ErrInvalidRequest 400。
func ErrInvalidRequest(message string, details ...Detail) *APIError {
	return NewError(http.StatusBadRequest, CodeInvalidRequest, message, details...)
}

// ErrUnauthorized 401。
func ErrUnauthorized(message string) *APIError {
	return NewError(http.StatusUnauthorized, CodeUnauthorized, message)
}

// ErrForbidden 403。
func ErrForbidden(message string, details ...Detail) *APIError {
	return NewError(http.StatusForbidden, CodeForbidden, message, details...)
}

// ErrNotFound 404。
func ErrNotFound(message string, details ...Detail) *APIError {
	return NewError(http.StatusNotFound, CodeNotFound, message, details...)
}

// ErrConflict 409。
func ErrConflict(code, message string, details ...Detail) *APIError {
	return NewError(http.StatusConflict, code, message, details...)
}

// ErrRateLimited 429。
func ErrRateLimited(message string) *APIError {
	return NewError(http.StatusTooManyRequests, CodeRateLimited, message)
}

// ErrInternal 500（message 不含内部细节；细节进日志）。
func ErrInternal(message string) *APIError {
	return NewError(http.StatusInternalServerError, CodeInternalError, message)
}

// AsAPIError 从 error 链中提取 APIError（无则 nil）。
func AsAPIError(err error) *APIError {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr
	}
	return nil
}

// ErrorEnvelope 是响应体（契约 components.ErrorEnvelope）。
type ErrorEnvelope struct {
	Error ErrorBody `json:"error"`
}

// ErrorBody 错误体。
type ErrorBody struct {
	Code      string   `json:"code"`
	Message   string   `json:"message"`
	Details   []Detail `json:"details,omitempty"`
	RequestID string   `json:"request_id,omitempty"`
}

// WriteError 以信封写错误响应；requestID 为空时省略。
func WriteError(w http.ResponseWriter, status int, e *APIError, requestID string) {
	body := ErrorEnvelope{Error: ErrorBody{
		Code:      e.Code,
		Message:   e.Message,
		Details:   e.Details,
		RequestID: requestID,
	}}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// WriteJSON 以 200/指定状态写 JSON 响应。
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
