package actions

import (
	"context"
	"errors"

	"go.laravel.com/cache"
	"go.laravel.com/db"
	"go.laravel.com/hash"
	"go.laravel.com/model"
	"go.laravel.com/str"

	"app/models"
	"app/services"
)

var (
	ErrProvisioningAdmin        = errors.New("provisioning cannot manage administrators")
	ErrProvisioningUserNotFound = errors.New("provisioning user not found")
)

func LinkExternalUser(ctx context.Context, target models.User, externalID, operator string) error {
	if target.Admin && !services.From(ctx).ProvisionAdminCredentials {
		return ErrProvisioningAdmin
	}
	return db.Transaction(ctx, func(ctx context.Context) error {
		// Check the identity again after the operator confirms the link.
		changed, err := model.Query[models.User]().WhereEq("id", target.ID).
			WhereEq("username", target.Username).WhereEq("email", target.Email).
			WhereEq("admin", target.Admin).WhereNull("external_id").
			Update(ctx, db.Values{"external_id": externalID})
		if db.IsUniqueViolation(err) {
			return errors.New("that external ID is already linked to another account")
		}
		if err != nil {
			return err
		}
		if changed != 1 {
			return errors.New("the account changed before confirmation")
		}
		return recordSecurityEvent(ctx, securityEvent{
			TargetID: target.ID, Operator: operator, Reason: "Linked external provisioning ID",
		}, "account_linked", "succeeded")
	})
}

type ProvisionedUser struct {
	ExternalID  string
	Username    string
	DisplayName string
	Email       string
	Active      *bool
}

func ProvisionUser(ctx context.Context, input ProvisionedUser) (models.User, bool, error) {
	account, err := (NewUser{Username: input.Username, DisplayName: input.DisplayName, Email: input.Email}).account()
	if err != nil {
		return models.User{}, false, err
	}
	var created bool
	user, err := db.TransactionValue(ctx, func(ctx context.Context) (models.User, error) {
		// Concurrent first deliveries have no user row to lock yet.
		if _, err := db.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "provision:"+input.ExternalID); err != nil {
			return models.User{}, err
		}
		user, err := lockProvisionedUser(ctx, input.ExternalID, false)
		if errors.Is(err, ErrProvisioningUserNotFound) {
			account.ExternalID = &input.ExternalID
			if input.Active != nil {
				account.Active = *input.Active
			}
			user, err = insertUser(ctx, account, false)
			if err != nil {
				return models.User{}, err
			}
			created = true
			return user, provisioningEvent(ctx, user.ID, "account_created")
		}
		if err != nil {
			return models.User{}, err
		}
		err = syncProvisionedUser(ctx, &user, account, input.Active)
		return user, err
	})
	switch constraintName(err) {
	case "users_username_unique":
		err = ErrDuplicateUsername
	case "users_email_unique":
		err = ErrDuplicateEmail
	}
	return user, created, err
}

func syncProvisionedUser(ctx context.Context, user *models.User, account models.User, active *bool) error {
	emailChanged := user.Email != account.Email
	if emailChanged || user.Username != account.Username || user.DisplayName != account.DisplayName {
		if err := model.Update(ctx, user, db.Values{
			"username": account.Username, "display_name": account.DisplayName, "email": account.Email,
		}); err != nil {
			return err
		}
		if emailChanged {
			if err := forgetResetLink(ctx, *user); err != nil {
				return err
			}
		}
		if err := provisioningEvent(ctx, user.ID, "account_updated"); err != nil {
			return err
		}
	}
	if active != nil {
		return setProvisionedAccess(ctx, user, *active)
	}
	return nil
}

func lockProvisionedUser(ctx context.Context, externalID string, allowAdmin bool) (models.User, error) {
	user, err := model.Query[models.User]().WhereEq("external_id", externalID).LockForUpdate().First(ctx)
	if db.IsNotFound(err) {
		return models.User{}, ErrProvisioningUserNotFound
	}
	if err != nil {
		return models.User{}, err
	}
	if user.Admin && !allowAdmin {
		return models.User{}, ErrProvisioningAdmin
	}
	return user, nil
}

func SetProvisionedAccess(ctx context.Context, externalID string, active bool) error {
	return db.Transaction(ctx, func(ctx context.Context) error {
		user, err := lockProvisionedUser(ctx, externalID, false)
		if err != nil {
			return err
		}
		return setProvisionedAccess(ctx, &user, active)
	})
}

func setProvisionedAccess(ctx context.Context, user *models.User, active bool) error {
	if user.Active == active {
		return nil
	}
	values := db.Values{"active": active}
	action := "account_enabled"
	if !active {
		action = "account_disabled"
		values["remember_token"] = newSessionGeneration()
		if err := revokeAccountAccess(ctx, *user); err != nil {
			return err
		}
	}
	if err := model.Update(ctx, user, values); err != nil {
		return err
	}
	return provisioningEvent(ctx, user.ID, action)
}

func DeleteProvisionedUser(ctx context.Context, externalID string) error {
	return db.Transaction(ctx, func(ctx context.Context) error {
		user, err := lockProvisionedUser(ctx, externalID, false)
		if err != nil {
			return err
		}
		if err := deleteAccount(ctx, user.ID); err != nil {
			return err
		}
		return provisioningEvent(ctx, user.ID, "account_deleted")
	})
}

func lockProvisionedCredentials(ctx context.Context, externalID string) (models.User, error) {
	user, err := lockProvisionedUser(ctx, externalID, services.From(ctx).ProvisionAdminCredentials)
	if err != nil {
		return models.User{}, err
	}
	if !user.Active {
		return models.User{}, ErrInactiveAccount
	}
	return user, nil
}

func ProvisionedAPIKey(ctx context.Context, externalID string, rotate bool) (string, error) {
	return db.TransactionValue(ctx, func(ctx context.Context) (string, error) {
		user, err := lockProvisionedCredentials(ctx, externalID)
		if err != nil {
			return "", err
		}
		if user.MustReenrollTwoFactor {
			return "", ErrEnrollmentRequired
		}
		action := "api_key_read"
		key := user.APIKey
		if rotate {
			action = "api_key_rotated"
			key, err = RotateAPIKey(ctx, user.ID)
			if err != nil {
				return "", err
			}
		}
		return key, provisioningEvent(ctx, user.ID, action)
	})
}

func GenerateProvisionedPassword(ctx context.Context, externalID string) (string, error) {
	return db.TransactionValue(ctx, func(ctx context.Context) (string, error) {
		user, err := lockProvisionedCredentials(ctx, externalID)
		if err != nil {
			return "", err
		}
		password := str.Password(24)
		hashed, err := hash.Make(ctx, password)
		if err != nil {
			return "", err
		}
		if err := model.Update(ctx, &user, db.Values{
			"password": hashed, "remember_token": newSessionGeneration(),
		}); err != nil {
			return "", err
		}
		if err := revokeAccountAccess(ctx, user); err != nil {
			return "", err
		}
		return password, provisioningEvent(ctx, user.ID, "password_generated")
	})
}

func revokeAccountAccess(ctx context.Context, user models.User) error {
	if err := forgetResetLink(ctx, user); err != nil {
		return err
	}
	return revokeSessions(ctx, user.ID)
}

func forgetResetLink(ctx context.Context, user models.User) error {
	// Laravel keys pending links by web guard and user ID, independently of the password hash.
	return cache.Forget(ctx, "password_reset:web:"+user.AuthIdentifier())
}

func provisioningEvent(ctx context.Context, id int64, action string) error {
	return recordSecurityEvent(ctx, securityEvent{
		TargetID: id, Operator: "provisioning", Reason: "Provisioning API",
	}, action, "succeeded")
}
