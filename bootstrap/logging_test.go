package bootstrap

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestRedactsEndpointsAndNestedLogFields(t *testing.T) {
	var output bytes.Buffer
	h, _ := redactLogs(slog.NewJSONHandler(&output, nil), nil)
	logger := slog.New(h).With("api_key", "SENSITIVE").WithGroup("request")
	logger.Error("GET /reset-password/SENSITIVE 400", "error", errors.New("GET /api?t=get&apikey=SENSITIVE"),
		slog.Group("details", "url", "/password/reset/SENSITIVE?email=private", "token", "SENSITIVE", "status", 400))
	if strings.Contains(output.String(), "SENSITIVE") || strings.Contains(output.String(), "private") || !strings.Contains(output.String(), "400") {
		t.Fatal("expected credentials to be redacted and HTTP status retained")
	}
}
