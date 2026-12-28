package registrations

import (
	"errors"
	"net/http"

	"go.laravel.com/auth"
	"go.laravel.com/event"
	"go.laravel.com/hash"
	"go.laravel.com/inertia"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/models"
	"app/services"
)

type Signup struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Password    string `json:"password"`
}

func (f *Signup) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Username, rule.Required, rule.Max(255)),
		rule.Field(&f.DisplayName, rule.Required, rule.Max(255)),
		rule.Field(&f.Email, rule.Required, rule.Email, rule.Max(255)),
		rule.Field(&f.Password, rule.Required, rule.Min(8), rule.Max(1024), hash.Password, rule.Confirmed),
	)
}

type Open struct{}

func (Open) Handle(r *web.Request, next web.Next) *web.Response {
	if !services.From(r).RegistrationOpen {
		return web.Abort(http.StatusNotFound)
	}
	return next(r)
}

func Create(*web.Request) *web.Response {
	return inertia.Render("auth/Register")
}

func Store(r *web.Request) *web.Response {
	form, err := r.Validate[Signup]()
	if err != nil {
		return web.Fail(err)
	}

	user, err := actions.CreateUser(r, actions.NewUser{
		Username:    form.Username,
		DisplayName: form.DisplayName,
		Email:       form.Email,
		Password:    form.Password,
	})
	switch {
	case errors.Is(err, actions.ErrDuplicateUsername), errors.Is(err, actions.ErrInvalidUsername):
		return web.Invalid("username", err.Error())
	case errors.Is(err, actions.ErrDuplicateEmail), errors.Is(err, actions.ErrInvalidEmail):
		return web.Invalid("email", err.Error())
	case errors.Is(err, actions.ErrInvalidDisplayName):
		return web.Invalid("display_name", err.Error())
	case errors.Is(err, actions.ErrInvalidPassword):
		return web.Invalid("password", err.Error())
	case err != nil:
		return web.Fail(err)
	}
	if err := event.Dispatch(r, auth.Registered[models.User]{User: user}); err != nil {
		return web.Fail(err)
	}
	if err := auth.Login(r, &user, false); err != nil {
		return web.Fail(err)
	}
	return web.RedirectRoute("spots.index")
}
