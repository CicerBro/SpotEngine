package mails

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/mail"
)

func TestMailtrapDelivery(t *testing.T) {
	tests := []struct {
		name      string
		env       config.Environment
		sandboxID string
		endpoint  string
		status    int
		permanent bool
	}{
		{name: "production delivery", env: config.Production, endpoint: mailtrapLiveURL, status: http.StatusOK},
		{name: "staging sandbox", env: config.Staging, sandboxID: "123", endpoint: mailtrapSandboxURL + "123", status: http.StatusOK},
		{name: "retryable rate limit", env: config.Local, sandboxID: "123", endpoint: mailtrapSandboxURL + "123", status: http.StatusTooManyRequests},
		{name: "permanent rejection", env: config.Local, sandboxID: "123", endpoint: mailtrapSandboxURL + "123", status: http.StatusUnauthorized, permanent: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := mailtrapClient(t)
			const fakeKey = "synthetic-mail-api-key"
			const fakeLink = "https://spotengine.test/reset-password/synthetic-token"
			httpFake := httpclienttest.New(client).PreventStrayRequests().
				Respond(test.endpoint, httpclienttest.Text(fakeLink+" "+fakeKey).WithStatus(test.status))
			message := &mail.Email{
				From:    mail.Addr("help@spotengine.test", "SpotEngine"),
				To:      []mail.Address{mail.Addr("reader@spotengine.test", "Reader")},
				Subject: "Reset your password",
				Text:    "Visit " + fakeLink,
				HTML:    "<p>Visit " + fakeLink + "</p>",
			}

			err := newMailtrap(test.env, fakeKey, test.sandboxID).Send(client.Context(), message)

			if test.status == http.StatusOK && err != nil {
				t.Fatalf("delivery failed: %v", err)
			}
			if test.status != http.StatusOK {
				var failure interface{ Permanent() bool }
				if !errors.As(err, &failure) || failure.Permanent() != test.permanent {
					t.Fatalf("unexpected delivery error: %v", err)
				}
				if strings.Contains(err.Error(), fakeLink) || strings.Contains(err.Error(), fakeKey) {
					t.Fatal("delivery error exposed sensitive data")
				}
			}
			httpFake.AssertSentCount(1)
			httpFake.AssertSent(func(req *httpclienttest.Request) bool {
				var body mailtrapMessage
				if err := json.Unmarshal(req.Body, &body); err != nil {
					return false
				}
				return req.URL == test.endpoint && req.Method == http.MethodPost &&
					req.HasHeader("Authorization", "Bearer "+fakeKey) &&
					body.From == (mailtrapAddress{Name: "SpotEngine", Email: "help@spotengine.test"}) &&
					len(body.To) == 1 && body.To[0] == (mailtrapAddress{Name: "Reader", Email: "reader@spotengine.test"}) &&
					body.Subject == message.Subject && body.Text == message.Text && body.HTML == message.HTML
			})
		})
	}
}

func TestMailtrapRejectsIncompleteSandboxConfiguration(t *testing.T) {
	client := mailtrapClient(t)
	httpFake := httpclienttest.New(client).PreventStrayRequests()

	for _, sandboxID := range []string{"", "0", "123/../../send"} {
		transport := newMailtrap(config.Staging, "synthetic-mail-api-key", sandboxID)
		if err := transport.Send(client.Context(), &mail.Email{}); err == nil {
			t.Fatal("expected sandbox configuration error")
		}
	}
	httpFake.AssertNothingSent()
}

func mailtrapClient(t *testing.T) *laraveltest.Client {
	t.Helper()
	return laraveltest.New(t, laravel.Options{}, laraveltest.Env(map[string]string{
		"DATABASE_URL":     "",
		"DB_READ_URL":      "",
		"DB_WRITE_URL":     "",
		"CACHE_STORE":      "memory",
		"SESSION_DRIVER":   "memory",
		"QUEUE_CONNECTION": "sync",
		"MAIL_MAILER":      "log",
	}))
}
