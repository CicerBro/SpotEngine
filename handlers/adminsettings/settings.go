package adminsettings

import (
	"time"

	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/models"
	"app/services"
	"app/support/settings"
)

type change struct {
	ID        int64     `json:"id"`
	Username  string    `json:"username"`
	Setting   string    `json:"setting"`
	OldValue  int       `json:"old_value"`
	NewValue  int       `json:"new_value"`
	Reset     bool      `json:"reset"`
	CreatedAt time.Time `json:"created_at"`
}

func Edit(r *web.Request) *web.Response {
	overrides, err := settings.Load(r)
	if err != nil {
		return web.Fail(err)
	}
	page, err := db.Table("app_setting_changes").OrderByDesc("id").CursorPaginate[change](r, r.Page(20))
	if err != nil {
		return web.Fail(err)
	}
	page = page.WithPath("/admin/settings")
	return inertia.Render("admin/settings", inertia.Props{
		"defaults": services.From(r).Defaults, "overrides": overrides,
		"changes": page.Items(), "previous": page.PreviousPageURL(), "next": page.NextPageURL(),
	})
}

type settingsForm settings.Values[validation.Sometimes[*int]]

func (f *settingsForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.BatchSize, rule.Between(1, 10_000)),
		rule.Field(&f.OverviewBatchSize, rule.Between(1, 50_000)),
		rule.Field(&f.EnrichLimit, rule.Between(1, 100_000)),
		rule.Field(&f.RetryLimit, rule.Between(1, 100_000)),
		rule.Field(&f.NZBDays, rule.Between(1, 36_500)),
		rule.Field(&f.ImageDays, rule.Between(1, 36_500)),
		rule.Field(&f.DownloadDays, rule.Between(1, 36_500)),
		rule.Field(&f.RunDays, rule.Between(1, 36_500)),
	)
}

func Update(r *web.Request) *web.Response {
	form, err := r.Validate[settingsForm]()
	if err != nil {
		return web.Fail(err)
	}
	patch := settings.Values[validation.Sometimes[*int]](form)
	if err := actions.UpdateSettings(r, models.CurrentUser(r), services.From(r).Defaults, patch); err != nil {
		return web.Fail(err)
	}
	inertia.Flash(r, "admin_notice", "Settings saved. Changes apply on the next run.")
	return web.RedirectRoute("admin.settings")
}
