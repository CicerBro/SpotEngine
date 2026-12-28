package models

import (
	"context"

	"go.laravel.com/auth"
)

func AdminAccess() auth.Ability[User] {
	return func(_ context.Context, user *User) error {
		return auth.Allow(user.Active && user.Admin)
	}
}

func AdminDeleteUser(id int64) auth.Ability[User] {
	return manageOtherAccount(id, "You cannot delete your own account.")
}

func AdminRotateAPIKey(id int64) auth.Ability[User] {
	return manageOtherAccount(id, "Rotate your own API key from your profile.")
}

func AdminRecoverTwoFactor(id int64) auth.Ability[User] {
	return manageOtherAccount(id, "Ask another administrator or a server operator to reset your two-factor authentication.")
}

func manageOtherAccount(id int64, selfDenial string) auth.Ability[User] {
	return func(ctx context.Context, user *User) error {
		if err := AdminAccess()(ctx, user); err != nil {
			return err
		}
		if user.ID == id {
			return auth.Deny(selfDenial)
		}
		return nil
	}
}
