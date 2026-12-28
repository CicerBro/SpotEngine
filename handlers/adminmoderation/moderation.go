package adminmoderation

import (
	"time"

	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/web"
)

type decision struct {
	CommandMessageID string     `json:"command_message_id"`
	TargetMessageID  string     `json:"target_message_id"`
	SignerID         string     `json:"signer_id"`
	TrustedGlobal    bool       `json:"trusted_global"`
	Disposition      string     `json:"disposition"`
	CommandAt        time.Time  `json:"command_at"`
	RecordedAt       time.Time  `json:"recorded_at"`
	DecidedAt        *time.Time `json:"decided_at"`
}

func Index(r *web.Request) *web.Response {
	page, err := db.Table("spot_moderations").
		Select("command_message_id", "target_message_id", "signer_id", "trusted_global", "disposition", "command_at", "recorded_at", "decided_at").
		OrderByDesc("recorded_at").OrderByDesc("command_message_id").CursorPaginate[decision](r, r.Page(50))
	if err != nil {
		return web.Fail(err)
	}
	page = page.WithPath("/admin/moderation")
	return inertia.Render("admin/moderation", inertia.Props{
		"decisions": page.Items(), "previous": page.PreviousPageURL(), "next": page.NextPageURL(),
	})
}
