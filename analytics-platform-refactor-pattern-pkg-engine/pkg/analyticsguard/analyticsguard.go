package analyticsguard

import (
	"bytes"
	"net/http"

	"analytics/pkg/apperror"
)

const MaxIngestBytes int64 = 4 << 20

func ValidateIngestPayload(body []byte) error {
	if len(bytes.TrimSpace(body)) == 0 {
		return apperror.New("empty_payload", http.StatusBadRequest, "ingest payload is required")
	}
	if int64(len(body)) > MaxIngestBytes {
		return apperror.New("payload_too_large", http.StatusRequestEntityTooLarge, "ingest payload is too large")
	}
	return nil
}
