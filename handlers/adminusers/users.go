package adminusers

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"go.laravel.com/auth"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/models"
)

type filters struct {
	Search string `json:"search"`
}

type userRow struct {
	ID                    int64  `json:"id"`
	Username              string `json:"username"`
	DisplayName           string `json:"display_name"`
	Email                 string `json:"email"`
	Admin                 bool   `json:"admin"`
	Active                bool   `json:"active"`
	HasPassword           bool   `json:"has_password"`
	TwoFactorEnabled      bool   `json:"two_factor_enabled"`
	MustReenrollTwoFactor bool   `json:"must_reenroll_two_factor"`
	CanDelete             bool   `json:"can_delete"`
	CanRotateAPIKey       bool   `json:"can_rotate_api_key"`
	CanRecover            bool   `json:"can_recover"`
}

func Index(r *web.Request) *web.Response {
	filter, err := r.Query[filters]()
	if err != nil {
		return web.Fail(err)
	}
	search := strings.TrimSpace(filter.Search)
	if len(search) > 320*4 {
		return web.Abort(http.StatusBadRequest)
	}
	query := db.Table("users").
		Select("id", "username", "display_name", "email", "admin", "active", "must_reenroll_two_factor").
		SelectRaw("(password IS NOT NULL AND password <> '') AS has_password").
		SelectRaw("(two_factor IS NOT NULL) AS two_factor_enabled").
		OrderByDesc("id")
	if search != "" {
		query = query.WhereRaw("(strpos(lower(username), lower(?)) > 0 OR strpos(lower(email), lower(?)) > 0)", search, search)
	}
	page, err := query.CursorPaginate[userRow](r, r.Page(25))
	if err != nil {
		return web.Fail(err)
	}
	page = page.WithPath("/admin/users").Appends(url.Values{"search": {search}})
	users := page.Items()
	for i := range users {
		user := &users[i]
		user.CanDelete, err = auth.Can(r, models.AdminDeleteUser(user.ID))
		if err != nil {
			return web.Fail(err)
		}
		if user.Active && !user.MustReenrollTwoFactor {
			user.CanRotateAPIKey, err = auth.Can(r, models.AdminRotateAPIKey(user.ID))
			if err != nil {
				return web.Fail(err)
			}
		}
		if user.Active && user.HasPassword {
			user.CanRecover, err = auth.Can(r, models.AdminRecoverTwoFactor(user.ID))
			if err != nil {
				return web.Fail(err)
			}
		}
	}
	return inertia.Render("admin/users", inertia.Props{
		"users": users, "search": search, "previous": page.PreviousPageURL(), "next": page.NextPageURL(),
	})
}

type newUser struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Password    string `json:"password"`
	Admin       bool   `json:"admin"`
}

func (f *newUser) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Username, rule.Required),
		rule.Field(&f.DisplayName, rule.Required),
		rule.Field(&f.Email, rule.Required),
	)
}

func Store(r *web.Request) *web.Response {
	form, err := r.Validate[newUser]()
	if err != nil {
		return web.Fail(err)
	}
	if _, err := actions.CreateUser(r, actions.NewUser{
		Username: form.Username, DisplayName: form.DisplayName, Email: form.Email, Password: form.Password, Admin: form.Admin,
	}); err != nil {
		switch {
		case errors.Is(err, actions.ErrDuplicateUsername):
			return web.Invalid("username", "This username is already in use.")
		case errors.Is(err, actions.ErrDuplicateEmail):
			return web.Invalid("email", "This email is already in use.")
		case errors.Is(err, actions.ErrInvalidUsername):
			return web.Invalid("username", err.Error())
		case errors.Is(err, actions.ErrInvalidDisplayName):
			return web.Invalid("display_name", err.Error())
		case errors.Is(err, actions.ErrInvalidEmail):
			return web.Invalid("email", err.Error())
		case errors.Is(err, actions.ErrInvalidPassword):
			return web.Invalid("password", err.Error())
		default:
			return web.Fail(err)
		}
	}
	inertia.Flash(r, "admin_notice", "User created.")
	return web.RedirectRoute("admin.users")
}

func Destroy(r *web.Request) *web.Response {
	id, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
	if err != nil || id < 1 {
		return web.Abort(http.StatusNotFound)
	}
	if err := auth.Authorize(r, models.AdminDeleteUser(id)); err != nil {
		return web.Fail(err)
	}
	if err := actions.DeleteUser(r, id); err != nil {
		return web.Fail(err)
	}
	inertia.Flash(r, "admin_notice", "User deleted.")
	return web.RedirectRoute("admin.users")
}
