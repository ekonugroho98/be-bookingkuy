package webhook

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHandleHotelbedsWebhook_Signature(t *testing.T) {
	const body = `{"event":"booking.confirmed"}`
	valid := NewHandler("secret").signPayload([]byte(body))

	tests := []struct {
		name      string
		secret    string
		signature string
		want      int
	}{
		{"valid", "secret", valid, http.StatusOK},
		{"missing", "secret", "", http.StatusUnauthorized},
		{"wrong", "secret", "deadbeef", http.StatusUnauthorized},
		{"no secret configured", "", NewHandler("").signPayload([]byte(body)), http.StatusUnauthorized},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/webhooks/hotelbeds", strings.NewReader(body))
			if tt.signature != "" {
				req.Header.Set("X-Signature", tt.signature)
			}
			rr := httptest.NewRecorder()

			NewHandler(tt.secret).HandleHotelbedsWebhook(rr, req)

			assert.Equal(t, tt.want, rr.Code)
		})
	}
}
