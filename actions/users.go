package actions

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
	"go.laravel.com/config"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/hash"
	"go.laravel.com/model"
	"go.laravel.com/session"
	"go.laravel.com/str"
	"go.laravel.com/validation"

	"app/models"
	"app/support/identity"
)

var (
	ErrDuplicateUsername     = errors.New("that username is already in use")
	ErrDuplicateEmail        = errors.New("that email address is already in use")
	ErrFirstAdminExists      = errors.New("first administrator creation requires an empty users table")
	ErrInactiveAccount       = errors.New("the account is inactive")
	ErrInvalidUsername       = errors.New("enter a username of up to 255 characters without spaces or @")
	ErrInvalidDisplayName    = errors.New("enter a display name of up to 255 characters")
	ErrInvalidEmail          = errors.New("enter a valid email address")
	ErrInvalidPassword       = errors.New("enter a password of 8 to 1024 characters")
	ErrPasswordSetupRequired = errors.New("the account must set a password first")
	ErrEnrollmentRequired    = errors.New("the account must re-enroll two-factor authentication first")
	ErrActorNotAdmin         = errors.New("this action requires an active administrator")

	ErrAdminDeletionUnconfirmed = errors.New("deleting an administrator requires a confirmed password")
)

// InvalidField returns the form field that caused the error and a message for it.
func InvalidField(err error) (field, message string, ok bool) {
	for _, rejected := range []struct {
		cause error
		field string
	}{
		{ErrDuplicateUsername, "username"}, {ErrInvalidUsername, "username"},
		{ErrDuplicateEmail, "email"}, {ErrInvalidEmail, "email"},
		{ErrInvalidDisplayName, "display_name"}, {ErrInvalidPassword, "password"},
	} {
		if errors.Is(err, rejected.cause) {
			return rejected.field, str.UpperFirst(rejected.cause.Error()) + ".", true
		}
	}
	return "", "", false
}

const (
	apiKeyLength   = 40
	apiKeyAttempts = 5
)

type NewUser struct {
	Username    string
	DisplayName string
	Email       string
	Password    string
	Admin       bool
	FirstAdmin  bool
}

func (input NewUser) account() (models.User, error) {
	user := models.User{
		Username:    identity.Normalize(input.Username),
		DisplayName: strings.TrimSpace(input.DisplayName),
		Email:       identity.Normalize(input.Email),
		Active:      true,
		Admin:       input.Admin || input.FirstAdmin,
	}
	if !identity.ValidName(user.Username, 255) || strings.ContainsRune(user.Username, '@') || strings.ContainsFunc(user.Username, unicode.IsSpace) {
		return models.User{}, ErrInvalidUsername
	}
	if !identity.ValidName(user.DisplayName, 255) {
		return models.User{}, ErrInvalidDisplayName
	}
	if !identity.ValidEmail(user.Email) {
		return models.User{}, ErrInvalidEmail
	}
	return user, nil
}

func CreateUser(ctx context.Context, input NewUser) (models.User, error) {
	user, err := input.account()
	if err != nil {
		return models.User{}, err
	}
	if input.Password != "" || input.FirstAdmin {
		count := utf8.RuneCountInString(input.Password)
		if count < 8 || count > 1024 || strings.TrimSpace(input.Password) == "" {
			return models.User{}, ErrInvalidPassword
		}
		password, err := hash.Make(ctx, input.Password)
		if err != nil {
			return models.User{}, fmt.Errorf("hash account password: %w", err)
		}
		user.Password = &password
	}
	return insertUser(ctx, user, input.FirstAdmin)
}

func insertUser(ctx context.Context, user models.User, firstAdmin bool) (models.User, error) {
	for range apiKeyAttempts {
		created, err := db.TransactionValue(ctx, func(ctx context.Context) (models.User, error) {
			if firstAdmin {
				if _, err := db.Exec(ctx, "LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE"); err != nil {
					return models.User{}, err
				}
				present, err := db.Table("users").Exists(ctx)
				if err != nil {
					return models.User{}, err
				}
				if present {
					return models.User{}, ErrFirstAdminExists
				}
			}

			candidate := user
			candidate.APIKey = str.Random(apiKeyLength)
			err := model.Create(ctx, &candidate)
			return candidate, err
		})
		switch constraintName(err) {
		case "users_username_unique":
			return models.User{}, ErrDuplicateUsername
		case "users_email_unique":
			return models.User{}, ErrDuplicateEmail
		case "users_api_key_unique":
			continue
		}
		if err != nil {
			return models.User{}, fmt.Errorf("create account: %w", err)
		}
		return created, nil
	}

	return models.User{}, errors.New("could not issue a unique API key")
}

type ProfileChanges struct {
	DisplayName string
	TimeZone    validation.Sometimes[*string]
	// Email stays as it is when empty.
	Email string
}

func UpdateProfile(ctx context.Context, userID int64, changes ProfileChanges) error {
	name := strings.TrimSpace(changes.DisplayName)
	if !identity.ValidName(name, 257) {
		return ErrInvalidDisplayName
	}
	values := db.Values{"display_name": name, "time_zone": changes.TimeZone, "updated_at": date.Now(ctx)}
	if changes.Email != "" {
		email := identity.Normalize(changes.Email)
		if !identity.ValidEmail(email) {
			return ErrInvalidEmail
		}
		values["email"] = email
	}
	affected, err := db.TransactionValue(ctx, func(ctx context.Context) (int64, error) {
		return db.Table("users").WhereEq("id", userID).WhereEq("active", true).
			WhereEq("must_reenroll_two_factor", false).Update(ctx, values)
	})
	if constraintName(err) == "users_email_unique" {
		return ErrDuplicateEmail
	}
	if err != nil {
		return fmt.Errorf("update profile: %w", err)
	}
	if affected == 0 {
		return ErrInactiveAccount
	}
	return nil
}

func RotateAPIKey(ctx context.Context, userID int64) (string, error) {
	for range apiKeyAttempts {
		candidate, err := db.TransactionValue(ctx, func(ctx context.Context) (string, error) {
			user, err := model.Query[models.User]().LockForUpdate().Find(ctx, userID)
			if err != nil {
				return "", err
			}
			if !user.Active {
				return "", ErrInactiveAccount
			}
			if user.MustReenrollTwoFactor {
				return "", ErrEnrollmentRequired
			}
			key := str.Random(apiKeyLength)
			for key == user.APIKey {
				key = str.Random(apiKeyLength)
			}
			if err := model.Update(ctx, &user, db.Values{"api_key": key}); err != nil {
				return "", err
			}
			return key, nil
		})
		if constraintName(err) == "users_api_key_unique" {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("rotate API key: %w", err)
		}
		return candidate, nil
	}

	return "", errors.New("could not issue a unique API key")
}

func PromoteAdmin(ctx context.Context, targetID int64, operator string) (bool, error) {
	operator = strings.TrimSpace(operator)
	if !identity.ValidName(operator, 255) {
		return false, errors.New("a server operator name is required")
	}

	return db.TransactionValue(ctx, func(ctx context.Context) (bool, error) {
		user, err := model.Query[models.User]().LockForUpdate().Find(ctx, targetID)
		if err != nil {
			return false, err
		}
		if !user.Active {
			return false, ErrInactiveAccount
		}
		if user.AuthPassword() == "" {
			return false, ErrPasswordSetupRequired
		}
		if user.Admin {
			return false, nil
		}
		if _, err := db.Table("users").WhereEq("id", user.ID).Update(ctx, db.Values{"admin": true}); err != nil {
			return false, err
		}
		return true, recordSecurityEvent(ctx, securityEvent{TargetID: targetID, Operator: operator, Reason: "Operator promotion"}, "admin_promoted", "succeeded")
	})
}

type UserDeletion struct {
	TargetID int64
	ActorID  int64
	// AllowAdmin permits removing another administrator. Callers must have
	// confirmed the actor's password.
	AllowAdmin bool
}

func DeleteUser(ctx context.Context, input UserDeletion) error {
	return db.Transaction(ctx, func(ctx context.Context) error {
		// Locking both accounts keeps two administrators from deleting each other.
		users, err := lockUsers(ctx, input.TargetID, input.ActorID)
		if err != nil {
			return err
		}
		if !canAdminister(users[input.ActorID]) {
			return ErrActorNotAdmin
		}
		target := users[input.TargetID]
		if target == nil {
			return &db.NotFoundError{}
		}
		if target.Admin && !input.AllowAdmin {
			return ErrAdminDeletionUnconfirmed
		}
		if err := deleteAccount(ctx, target.ID); err != nil {
			return err
		}
		if !target.Admin {
			return nil
		}
		return recordSecurityEvent(ctx, securityEvent{
			TargetID: target.ID, ActorID: &input.ActorID, Reason: "Deleted administrator " + target.Username,
		}, "admin_deleted", "succeeded")
	})
}

func deleteAccount(ctx context.Context, id int64) error {
	if _, err := db.Table("users").WhereEq("id", id).Delete(ctx); err != nil {
		return err
	}
	return revokeSessions(ctx, id)
}

func lockUsers(ctx context.Context, ids ...int64) (map[int64]*models.User, error) {
	users, err := model.Query[models.User]().WhereIn("id", ids).OrderBy("id").LockForUpdate().Get(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]*models.User, len(users))
	for i := range users {
		byID[users[i].ID] = &users[i]
	}
	return byID, nil
}

func canAdminister(user *models.User) bool {
	return user != nil && user.Active && user.Admin && !user.MustReenrollTwoFactor
}

func newSessionGeneration() string {
	// Laravel uses the 20-character prefix as the factor-free session generation.
	return str.Random(20) + ":" + str.Random(39)
}

func revokeSessions(ctx context.Context, id int64) error {
	cfg := config.From(ctx).Session
	if cfg.Driver != "database" {
		return nil
	}
	if cfg.Connection != "" {
		ctx = db.Connection(ctx, cfg.Connection)
	}
	store := session.NewDatabaseStore(db.From(ctx), cfg.Table, cfg.Lifetime)
	return store.DestroyOthers(ctx, strconv.FormatInt(id, 10), "")
}

func constraintName(err error) string {
	if postgresError, ok := errors.AsType[*pgconn.PgError](err); ok && db.IsUniqueViolation(err) {
		return postgresError.ConstraintName
	}
	return ""
}
