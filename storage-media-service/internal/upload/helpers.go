package upload

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/yourorg/storage-media-service/internal/model"
	pkgerrors "github.com/yourorg/storage-media-service/pkg/errors"
)

func decodeJSON(r *http.Request, v interface{}) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return pkgerrors.New(pkgerrors.CodeInvalidInput, "invalid JSON: "+err.Error())
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, err error) {
	code := pkgerrors.GetCode(err)
	status := codeToHTTPStatus(code)

	reqID := ""
	// chi middleware injects request ID into context — fetch via header
	if w.Header().Get("X-Request-Id") != "" {
		reqID = w.Header().Get("X-Request-Id")
	}

	writeJSON(w, status, model.APIResponse{
		Success: false,
		Error: &model.APIError{
			Code:    string(code),
			Message: err.Error(),
		},
		Meta: &model.APIMeta{
			RequestID: reqID,
		},
	})
}

// requestIDFromContext extracts chi request ID.
func requestIDFromContext(r *http.Request) string {
	return middleware.GetReqID(r.Context())
}

func codeToHTTPStatus(code pkgerrors.ErrorCode) int {
	switch code {
	case pkgerrors.CodeInvalidInput:
		return http.StatusBadRequest
	case pkgerrors.CodeNotFound:
		return http.StatusNotFound
	case pkgerrors.CodeUnauthorized:
		return http.StatusUnauthorized
	case pkgerrors.CodeForbidden:
		return http.StatusForbidden
	case pkgerrors.CodeConflict:
		return http.StatusConflict
	case pkgerrors.CodeRateLimited:
		return http.StatusTooManyRequests
	default:
		return http.StatusInternalServerError
	}
}
