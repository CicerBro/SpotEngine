package bootstrap

import (
	"context"
	"log/slog"
	"regexp"
	"strings"

	"go.laravel.com/config"
)

type safeHandler struct{ slog.Handler }

func redactLogs(next slog.Handler, _ *config.Env) (slog.Handler, error) {
	return safeHandler{next}, nil
}

var sensitiveURL = regexp.MustCompile(`(?i)(?:\?[^\s"']*|/(?:reset-password|password/reset)/[^\s"']+|\bapikey=[^\s"']+)`)

func cleanLogText(value string) string {
	return sensitiveURL.ReplaceAllString(value, "[redacted]")
}

func (h safeHandler) Handle(ctx context.Context, record slog.Record) error {
	clean := slog.NewRecord(record.Time, record.Level, cleanLogText(record.Message), record.PC)
	record.Attrs(func(a slog.Attr) bool {
		clean.AddAttrs(cleanAttr(a))
		return true
	})
	return h.Handler.Handle(ctx, clean)
}

func (h safeHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return safeHandler{h.Handler.WithAttrs(cleanAttrs(attrs))}
}

func (h safeHandler) WithGroup(name string) slog.Handler {
	return safeHandler{h.Handler.WithGroup(name)}
}

func cleanAttrs(attrs []slog.Attr) []slog.Attr {
	clean := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		clean[i] = cleanAttr(a)
	}
	return clean
}

func cleanAttr(a slog.Attr) slog.Attr {
	switch strings.ToLower(a.Key) {
	case "apikey", "api_key", "authorization", "password", "token", "cookie", "body", "payload", "bindings", "query_string":
		return slog.String(a.Key, "[redacted]")
	}
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindGroup:
		a.Value = slog.GroupValue(cleanAttrs(v.Group())...)
	case slog.KindString:
		a.Value = slog.StringValue(cleanLogText(v.String()))
	case slog.KindAny:
		if err, ok := v.Any().(error); ok {
			a.Value = slog.StringValue(cleanLogText(err.Error()))
		}
	}
	return a
}
