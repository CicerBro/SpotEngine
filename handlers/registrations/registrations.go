package registrations

import (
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
	if field, message, ok := actions.InvalidField(err); ok {
		return web.Invalid(field, message)
	}
	if err != nil {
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
