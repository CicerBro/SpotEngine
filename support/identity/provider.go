package identity

import (
	"context"

	"go.laravel.com/auth"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/models"
)

type UserProvider struct {
	auth.ModelUsers[models.User]
}

func (UserProvider) Find(ctx context.Context, id string) (*models.User, error) {
	user, err := model.Query[models.User]().WhereEq("active", true).WhereNotNull("password").Find(db.Writer(ctx), id)
	return auth.Found(&user, err)
}

func (UserProvider) FindForLogin(ctx context.Context, login string) (*models.User, error) {
	identity := Normalize(login)
	user, err := model.Query[models.User]().
		WhereGroup(func(q *model.Builder[models.User]) *model.Builder[models.User] {
			return q.WhereEq("email", identity).OrWhereEq("username", identity)
		}).
		OrderByRaw("CASE WHEN email = ? THEN 0 ELSE 1 END", identity).
		First(db.Writer(ctx))
	if err == nil && (!user.Active || user.AuthPassword() == "") {
		return nil, nil
	}
	return auth.Found(&user, err)
}

func (UserProvider) FindByEmail(ctx context.Context, email string) (*models.User, error) {
	user, err := model.Query[models.User]().WhereEq("active", true).
		WhereEq("email", Normalize(email)).First(db.Writer(ctx))
	return auth.Found(&user, err)
}

func (p UserProvider) UpdateTwoFactor(ctx context.Context, user *models.User, update auth.TwoFactorUpdate) (*models.User, error) {
	return db.TransactionValue(ctx, func(ctx context.Context) (*models.User, error) {
		current, err := model.Query[models.User]().LockForUpdate().Find(ctx, user.ID)
		if db.IsNotFound(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if !current.Active || current.MustReenrollTwoFactor != user.MustReenrollTwoFactor || current.AuthRememberToken() != user.AuthRememberToken() {
			return nil, nil
		}
		if current.MustReenrollTwoFactor && update.IsDisable() {
			return nil, nil
		}

		updated, err := p.ModelUsers.UpdateTwoFactor(ctx, user, update)
		if err != nil || updated == nil {
			return updated, err
		}
		if current.MustReenrollTwoFactor && auth.HasTwoFactor(updated) {
			if err := model.Update(ctx, updated, db.Values{"must_reenroll_two_factor": false}); err != nil {
				return nil, err
			}
		}
		return updated, nil
	})
}
