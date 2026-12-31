package mails

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/httpclient"
	laravelmail "go.laravel.com/mail"
)

const (
	mailtrapLiveURL    = "https://send.api.mailtrap.io/api/send"
	mailtrapSandboxURL = "https://sandbox.api.mailtrap.io/api/send/"
)

type Mailtrap struct {
	key      string
	endpoint string
	setupErr error
}

func Register(app *laravel.Registrar, passwordResetsEnabled bool) error {
	cfg := app.Config()
	if cfg.App.Env != config.Local && cfg.App.Env != config.Testing {
		publicURL, err := url.Parse(cfg.App.URL)
		if err != nil || publicURL.Scheme != "https" || publicURL.Hostname() == "" || publicURL.User != nil ||
			(publicURL.Path != "" && publicURL.Path != "/") || publicURL.RawQuery != "" || publicURL.Fragment != "" {
			return errors.New("APP_URL must be the public HTTPS origin")
		}
	}
	if !passwordResetsEnabled {
		// Workers can still receive reset emails queued before the flag changed.
		app.Mailer("mailtrap", disabledMailer{})
		return nil
	}
	env := app.Env()
	transport := newMailtrap(cfg.App.Env, env.String("MAILTRAP_API_KEY"), env.String("MAILTRAP_SANDBOX_ID"))

	if cfg.App.Env != config.Testing && cfg.Mail.Mailer != "mailtrap" {
		return errors.New("password reset email requires MAIL_MAILER=mailtrap")
	}
	if cfg.App.Env == config.Production {
		if transport.setupErr != nil {
			return transport.setupErr
		}
		sender, err := mail.ParseAddress(cfg.Mail.FromAddress)
		if err != nil || sender.Address != cfg.Mail.FromAddress {
			return errors.New("Mailtrap requires a valid MAIL_FROM_ADDRESS")
		}
	}

	app.Mailer("mailtrap", transport)
	return nil
}

type disabledMailer struct{}

func (disabledMailer) Send(context.Context, *laravelmail.Email) error { return nil }

func newMailtrap(env config.Environment, key, sandboxID string) Mailtrap {
	key = strings.TrimSpace(key)
	if key == "" {
		return Mailtrap{setupErr: errors.New("Mailtrap requires MAILTRAP_API_KEY")}
	}
	if env == config.Production {
		return Mailtrap{key: key, endpoint: mailtrapLiveURL}
	}

	id, err := strconv.ParseUint(strings.TrimSpace(sandboxID), 10, 64)
	if err != nil || id == 0 {
		return Mailtrap{setupErr: errors.New("Mailtrap requires a valid MAILTRAP_SANDBOX_ID outside production")}
	}
	return Mailtrap{key: key, endpoint: mailtrapSandboxURL + strconv.FormatUint(id, 10)}
}

func (m Mailtrap) Send(ctx context.Context, email *laravelmail.Email) error {
	if m.setupErr != nil {
		return m.setupErr
	}
	if m.endpoint == "" {
		return errors.New("Mailtrap is unconfigured")
	}

	message := mailtrapMessage{
		From:    address(email.From),
		To:      addresses(email.To),
		CC:      addresses(email.CC),
		BCC:     addresses(email.BCC),
		Subject: email.Subject,
		Text:    email.Text,
		HTML:    email.HTML,
		Headers: maps.Clone(email.Headers),
	}
	if len(email.ReplyTo) != 0 {
		replyTo := make([]string, 0, len(email.ReplyTo))
		for _, recipient := range email.ReplyTo {
			replyTo = append(replyTo, recipient.String())
		}
		if message.Headers == nil {
			message.Headers = make(map[string]string)
		}
		message.Headers["Reply-To"] = strings.Join(replyTo, ", ")
	}
	for _, attachment := range email.Attachments {
		content, err := attachment.Read(ctx)
		if err != nil {
			return errors.New("Mailtrap could not read an email attachment")
		}
		part := mailtrapAttachment{
			Content:     content,
			Type:        attachment.ContentType(),
			Filename:    attachment.Name(),
			ContentID:   attachment.ContentID(),
			Disposition: "attachment",
		}
		if part.ContentID != "" {
			part.Disposition = "inline"
		}
		message.Attachments = append(message.Attachments, part)
	}

	response, err := httpclient.Timeout(15*time.Second).
		Token(m.key).
		CheckRedirect(func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }).
		JSON(message).
		Stream(ctx, http.MethodPost, m.endpoint)
	if err != nil {
		return errors.New("Mailtrap delivery request failed")
	}
	defer response.Body.Close()

	// Mailtrap error responses may echo parts of the rejected message.
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return deliveryError{status: response.StatusCode}
	}

	return nil
}

type deliveryError struct{ status int }

func (e deliveryError) Error() string {
	return fmt.Sprintf("Mailtrap delivery returned HTTP %d", e.status)
}

func (e deliveryError) Permanent() bool { return httpclient.PermanentStatus(e.status) }

type mailtrapMessage struct {
	From        mailtrapAddress      `json:"from"`
	To          []mailtrapAddress    `json:"to"`
	CC          []mailtrapAddress    `json:"cc,omitempty"`
	BCC         []mailtrapAddress    `json:"bcc,omitempty"`
	Subject     string               `json:"subject"`
	Text        string               `json:"text,omitempty"`
	HTML        string               `json:"html,omitempty"`
	Headers     map[string]string    `json:"headers,omitempty"`
	Attachments []mailtrapAttachment `json:"attachments,omitempty"`
}

type mailtrapAddress struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email"`
}

func address(a laravelmail.Address) mailtrapAddress {
	return mailtrapAddress{Name: a.Name, Email: a.Email}
}

func addresses(source []laravelmail.Address) []mailtrapAddress {
	result := make([]mailtrapAddress, 0, len(source))
	for _, recipient := range source {
		result = append(result, address(recipient))
	}

	return result
}

type mailtrapAttachment struct {
	Content     []byte `json:"content"`
	Type        string `json:"type,omitempty"`
	Filename    string `json:"filename"`
	ContentID   string `json:"content_id,omitempty"`
	Disposition string `json:"disposition"`
}
