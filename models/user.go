package models

import (
	"context"
	"strconv"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/crypt"
	"go.laravel.com/mail"
	"go.laravel.com/model"
)

type User struct {
	model.Model

	ID                    int64                                       `json:"id"`
	ExternalID            *string                                     `json:"-"`
	Username              string                                      `json:"username"`
	DisplayName           string                                      `json:"display_name"`
	TimeZone              *string                                     `json:"time_zone"`
	Email                 string                                      `json:"email"`
	Password              *string                                     `json:"-"`
	RememberToken         *string                                     `json:"-"`
	APIKey                string                                      `json:"-" db:"api_key"`
	Active                bool                                        `json:"active"`
	Admin                 bool                                        `json:"admin"`
	TwoFactor             *crypt.Encrypted[auth.TwoFactorCredentials] `json:"-"`
	MustReenrollTwoFactor bool                                        `json:"must_reenroll_two_factor"`
	ReadWatermark         *time.Time                                  `json:"read_watermark"`
	LastLoginAt           *time.Time                                  `json:"last_login_at"`
	CreatedAt             time.Time                                   `json:"created_at"`
	UpdatedAt             time.Time                                   `json:"updated_at"`
}

var _ auth.TwoFactorAuthenticatable = User{}

func (u User) AuthIdentifier() string {
	return strconv.FormatInt(u.ID, 10)
}

func (u User) AuthPassword() string {
	if u.Password == nil {
		return ""
	}

	return *u.Password
}

func (u User) AuthRememberToken() string {
	if u.RememberToken == nil {
		return ""
	}

	return *u.RememberToken
}

func (u User) TwoFactorAccount() string {
	return u.Email
}

func (u User) TwoFactorCredentials() *auth.TwoFactorCredentials {
	if u.TwoFactor == nil {
		return nil
	}

	return &u.TwoFactor.Value
}

func (u User) MailAddress() mail.Address {
	return mail.Addr(u.Email, u.DisplayName)
}

func CurrentUser(ctx context.Context) *User {
	return auth.User[User](ctx)
}
