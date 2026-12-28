package actions

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/str"

	"app/support/identity"
)

var (
	ErrInvalidRecovery        = errors.New("two-factor recovery requires a target, an actor and a verified recovery reason")
	ErrRecoveryTargetNotAdmin = errors.New("operator recovery requires an administrator target")
)

type TwoFactorReset struct {
	TargetID int64
	ActorID  *int64
	Operator string
	Reason   string
}

func ResetTwoFactor(ctx context.Context, input TwoFactorReset) error {
	input.Reason = strings.TrimSpace(input.Reason)
	input.Operator = strings.TrimSpace(input.Operator)
	if input.TargetID < 1 || !identity.ValidName(input.Reason, 500) {
		return ErrInvalidRecovery
	}
	operatorRecovery := input.ActorID == nil
	if operatorRecovery && !identity.ValidName(input.Operator, 255) {
		return ErrInvalidRecovery
	}
	if !operatorRecovery && (input.Operator != "" || *input.ActorID < 1 || *input.ActorID == input.TargetID) {
		return ErrInvalidRecovery
	}

	var denied error
	err := db.Transaction(ctx, func(ctx context.Context) error {
		ids := []int64{input.TargetID}
		if !operatorRecovery {
			ids = append(ids, *input.ActorID)
		}
		users, err := lockUsers(ctx, ids...)
		if err != nil {
			return err
		}
		target := users[input.TargetID]
		event := securityEvent(input)

		switch {
		case !operatorRecovery && !canAdminister(users[*input.ActorID]):
			denied = ErrActorNotAdmin
		case target == nil:
			denied = &db.NotFoundError{}
		case !target.Active:
			denied = ErrInactiveAccount
		case operatorRecovery && !target.Admin:
			denied = ErrRecoveryTargetNotAdmin
		case target.AuthPassword() == "":
			denied = ErrPasswordSetupRequired
		}
		if denied != nil {
			return recordSecurityEvent(ctx, event, "two_factor_reset", "denied")
		}

		// Laravel uses the 20-character prefix as the factor-free session generation.
		rememberToken := str.Random(20) + ":" + str.Random(39)
		if err := model.Update(ctx, target, db.Values{
			"two_factor":               nil,
			"remember_token":           rememberToken,
			"must_reenroll_two_factor": true,
		}); err != nil {
			return err
		}
		if err := revokeSessions(ctx, target.ID); err != nil {
			return err
		}
		return recordSecurityEvent(ctx, event, "two_factor_reset", "succeeded")
	})
	if err != nil {
		return fmt.Errorf("reset two-factor authentication: %w", err)
	}
	return denied
}

type securityEvent struct {
	TargetID int64
	ActorID  *int64
	Operator string
	Reason   string
}

func recordSecurityEvent(ctx context.Context, input securityEvent, action, outcome string) error {
	var operator *string
	if input.Operator != "" {
		operator = &input.Operator
	}
	return db.Table("account_security_events").Insert(ctx, db.Values{
		"actor_id":   input.ActorID,
		"operator":   operator,
		"target_id":  input.TargetID,
		"action":     action,
		"reason":     input.Reason,
		"outcome":    outcome,
		"created_at": date.Now(ctx).UTC(),
	})
}
