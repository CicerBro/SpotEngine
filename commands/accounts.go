package commands

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os/user"

	laravel "go.laravel.com"
	"go.laravel.com/console"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/actions"
	"app/models"
	"app/services"
	"app/spotweb"
	"app/support/identity"
)

type CreateAdmin struct{}

func (*CreateAdmin) Name() string { return "spot:admin:create" }
func (*CreateAdmin) Description() string {
	return "Interactively create the first SpotEngine administrator"
}

func (*CreateAdmin) Run(ctx context.Context, c *console.Console) error {
	exists, err := db.Table("users").Exists(db.Writer(ctx))
	if err != nil {
		return err
	}
	if exists {
		return actions.ErrFirstAdminExists
	}

	username, err := c.Ask(ctx, "Username", console.Required())
	if err != nil {
		return err
	}
	displayName, err := c.Ask(ctx, "Display name", console.Required())
	if err != nil {
		return err
	}
	email, err := c.Ask(ctx, "Email address", console.Required())
	if err != nil {
		return err
	}
	password, err := c.Secret(ctx, "Password", console.Required())
	if err != nil {
		return err
	}
	confirmation, err := c.Secret(ctx, "Confirm password", console.Required())
	if err != nil {
		return err
	}
	if confirmation != password {
		return errors.New("password confirmation does not match")
	}

	created, err := actions.CreateUser(ctx, actions.NewUser{
		Username: username, DisplayName: displayName, Email: email, Password: password, Admin: true, FirstAdmin: true,
	})
	if err != nil {
		return err
	}
	c.Successf("Created administrator %q.", created.Username)
	return nil
}

type PromoteAdmin struct{}

func (*PromoteAdmin) Name() string { return "spot:admin:promote" }
func (*PromoteAdmin) Description() string {
	return "Promote an active SpotEngine account to administrator"
}

func (*PromoteAdmin) Arguments() []laravel.Argument {
	return []laravel.Argument{{Name: "username", Description: "The username of the account to promote", Required: true}}
}

func (*PromoteAdmin) Run(ctx context.Context, c *console.Console) error {
	target, err := accountTarget(ctx, c.Args[0])
	if err != nil {
		return err
	}
	if target.Admin {
		c.Infof("Account %q is already an administrator.", target.Username)
		return nil
	}

	confirmed, err := c.Confirm(ctx, fmt.Sprintf("Promote %q (%q) to administrator?", target.Username, target.Email), false)
	if err != nil {
		return err
	}
	if !confirmed {
		c.Info("Promotion cancelled.")
		return nil
	}
	operator, err := currentOperator()
	if err != nil {
		return err
	}
	promoted, err := actions.PromoteAdmin(ctx, target.ID, operator)
	if err != nil {
		return err
	}
	if promoted {
		c.Successf("Promoted %q to administrator.", target.Username)
	} else {
		c.Infof("Account %q is already an administrator.", target.Username)
	}
	return nil
}

type ResetUserTwoFactor struct{}

func (*ResetUserTwoFactor) Name() string { return "spot:user:reset-2fa" }
func (*ResetUserTwoFactor) Description() string {
	return "Reset a locked-out administrator's two-factor authentication after verifying their identity"
}

func (*ResetUserTwoFactor) Arguments() []laravel.Argument {
	return []laravel.Argument{{Name: "username", Description: "The administrator username to recover", Required: true}}
}

func (*ResetUserTwoFactor) Run(ctx context.Context, c *console.Console) error {
	target, err := accountTarget(ctx, c.Args[0])
	if err != nil {
		return err
	}
	if !target.Admin {
		return actions.ErrRecoveryTargetNotAdmin
	}

	confirmed, err := c.Confirm(ctx, fmt.Sprintf("Have you independently verified the identity of %q (%q) and want to reset their 2FA?", target.Username, target.Email), false)
	if err != nil {
		return err
	}
	if !confirmed {
		c.Info("2FA reset cancelled.")
		return nil
	}
	reason, err := c.Ask(ctx, "Recovery reason (omit credentials and identity documents)", console.Required())
	if err != nil {
		return err
	}
	operator, err := currentOperator()
	if err != nil {
		return err
	}
	if err := actions.ResetTwoFactor(ctx, actions.TwoFactorReset{TargetID: target.ID, Operator: operator, Reason: reason}); err != nil {
		return err
	}
	c.Successf("Reset 2FA for %q. They must enroll again on their next login.", target.Username)
	return nil
}

type ImportSpotwebUsers struct {
	dryRun bool
}

func (*ImportSpotwebUsers) Name() string { return "spotweb:import-users" }
func (*ImportSpotwebUsers) Description() string {
	return "Copy active Spotweb accounts and their API keys"
}

func (i *ImportSpotwebUsers) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&i.dryRun, "dry-run", false, "Check both databases and print conflicts without importing")
}

func (i *ImportSpotwebUsers) Run(ctx context.Context, c *console.Console) error {
	report, err := spotweb.ImportUsers(ctx, services.From(ctx).SpotwebDSN, i.dryRun)
	if err != nil && !errors.Is(err, spotweb.ErrImportBlocked) {
		return err
	}
	c.Linef("Eligible Spotweb accounts: %d. Built-in skipped: %d. Deleted skipped: %d.",
		report.Eligible, report.SkippedBuiltIn, report.SkippedDeleted)
	c.Linef("Existing SpotEngine accounts: %d. Conflicts: %d.", report.ExistingUsers, len(report.Conflicts))
	for _, conflict := range report.Conflicts {
		c.Linef("Spotweb row %d has a conflict with its %s (%s).", conflict.SourceID, conflict.Field, conflict.Problem)
	}
	if err != nil {
		c.Error(err.Error())
		return console.Exit(1)
	}
	if i.dryRun {
		c.Successf("Dry run complete (%d eligible to import).", report.Eligible)
	} else {
		c.Successf("Finished importing Spotweb accounts (%d imported).", report.Imported)
	}
	return nil
}

type LinkExternalUser struct{}

func (*LinkExternalUser) Name() string { return "spot:user:link" }
func (*LinkExternalUser) Description() string {
	return "Link an existing account to an external provisioning ID"
}

func (*LinkExternalUser) Arguments() []laravel.Argument {
	return []laravel.Argument{
		{Name: "username", Description: "SpotEngine username", Required: true},
		{Name: "external-id", Description: "Stable ID in the external system", Required: true},
	}
}

func (*LinkExternalUser) Run(ctx context.Context, c *console.Console) error {
	externalID := c.Args[1]
	if !identity.ValidExternalID(externalID) {
		return errors.New("invalid provisioning ID")
	}
	target, err := findAccount(ctx, c.Args[0])
	if err != nil {
		return err
	}
	if target.Admin && !services.From(ctx).ProvisionAdminCredentials {
		return actions.ErrProvisioningAdmin
	}
	if target.ExternalID != nil {
		return errors.New("this account already has an external ID")
	}
	prompt := fmt.Sprintf("Allow provisioning ID %q to manage %q (%q)?", externalID, target.Username, target.Email)
	if target.Admin {
		prompt = fmt.Sprintf("Allow provisioning ID %q to read and rotate the API key and reset the password for administrator %q (%q)?", externalID, target.Username, target.Email)
	}
	ok, err := c.Confirm(ctx, prompt, false)
	if err != nil {
		return err
	}
	if !ok {
		c.Info("Link cancelled.")
		return nil
	}
	operator, err := currentOperator()
	if err != nil {
		return err
	}
	if err := actions.LinkExternalUser(ctx, target, externalID, operator); err != nil {
		return err
	}
	c.Successf("Linked %q to provisioning ID %q.", target.Username, externalID)
	return nil
}

func findAccount(ctx context.Context, username string) (models.User, error) {
	target, err := model.Query[models.User]().WhereEq("username", identity.Normalize(username)).First(db.Writer(ctx))
	if db.IsNotFound(err) {
		return target, errors.New("no SpotEngine account matches that username")
	}
	return target, err
}

func accountTarget(ctx context.Context, username string) (models.User, error) {
	target, err := findAccount(ctx, username)
	if err != nil {
		return target, err
	}
	if !target.Active {
		return target, actions.ErrInactiveAccount
	}
	if target.AuthPassword() == "" {
		return target, actions.ErrPasswordSetupRequired
	}
	return target, nil
}

func currentOperator() (string, error) {
	operator, err := user.Current()
	if err != nil {
		return "", errors.New("could not identify the current server operator")
	}
	return fmt.Sprintf("%s (uid %s)", operator.Username, operator.Uid), nil
}
