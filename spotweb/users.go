package spotweb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	"go.laravel.com/date"
	"go.laravel.com/db"

	"app/support/identity"
)

var ErrImportBlocked = errors.New("resolve account conflicts and use an empty SpotEngine users table before importing")

type Conflict struct {
	SourceID int64
	Field    string
	Problem  string
}

type Report struct {
	Eligible       int
	SkippedBuiltIn int
	SkippedDeleted int
	ExistingUsers  int
	Imported       int
	Conflicts      []Conflict
}

type sourceUser struct {
	id          int64
	username    string
	displayName string
	email       string
	apiKey      string
}

func ImportUsers(ctx context.Context, dsn string, dryRun bool) (Report, error) {
	users, report, err := readUsers(ctx, strings.TrimSpace(dsn))
	if err != nil {
		return Report{}, err
	}

	if dryRun {
		err = checkDestination(db.Writer(ctx), users, &report)
	} else {
		err = db.Transaction(ctx, func(ctx context.Context) error {
			// Serialize the empty-table check with first-admin creation and other account writes.
			if _, err := db.Exec(ctx, "LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE"); err != nil {
				return err
			}
			if err := checkDestination(ctx, users, &report); err != nil {
				return err
			}
			now := date.Now(ctx)
			for batch := range slices.Chunk(users, 500) {
				rows := make([]db.Values, 0, len(batch))
				for _, user := range batch {
					rows = append(rows, db.Values{
						"username": user.username, "display_name": user.displayName, "email": user.email,
						"api_key": user.apiKey, "active": true, "admin": false,
						"created_at": now, "updated_at": now,
					})
				}
				if err := db.Table("users").Insert(ctx, rows...); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if err != nil && !errors.Is(err, ErrImportBlocked) {
		// A database error can include the value of a key in its message.
		if queryErr, ok := errors.AsType[*db.QueryError](err); ok && queryErr.Code != "" {
			return report, fmt.Errorf("could not import into SpotEngine (database code %s)", queryErr.Code)
		}
		return report, errors.New("could not import into the SpotEngine database")
	}
	if err == nil && !dryRun {
		report.Imported = len(users)
	}
	return report, err
}

func checkDestination(ctx context.Context, users []sourceUser, report *Report) error {
	existing, err := db.Select[struct {
		Username string
		Email    string
		APIKey   string `db:"api_key"`
	}](ctx, "SELECT username, email, api_key FROM users")
	if err != nil {
		return err
	}
	report.ExistingUsers = len(existing)
	localNames := make(map[string]bool, len(existing))
	localEmails := make(map[string]bool, len(existing))
	localKeys := make(map[string]bool, len(existing))
	for _, user := range existing {
		localNames[identity.Normalize(user.Username)] = true
		localEmails[identity.Normalize(user.Email)] = true
		localKeys[user.APIKey] = true
	}
	const localConflict = "already used by a SpotEngine account"
	for _, user := range users {
		if localNames[user.username] {
			report.Conflicts = append(report.Conflicts, Conflict{user.id, "username", localConflict})
		}
		if localEmails[user.email] {
			report.Conflicts = append(report.Conflicts, Conflict{user.id, "email", localConflict})
		}
		if localKeys[user.apiKey] {
			report.Conflicts = append(report.Conflicts, Conflict{user.id, "API key", localConflict})
		}
	}
	if report.ExistingUsers > 0 || len(report.Conflicts) > 0 {
		return ErrImportBlocked
	}
	return nil
}

func readUsers(ctx context.Context, dsn string) ([]sourceUser, Report, error) {
	if dsn == "" {
		return nil, Report{}, errors.New("set SPOTWEB_DB_DSN to the Spotweb database using read-only credentials")
	}
	driver := "mysql"
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		driver = "pgx"
	}
	source, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, Report{}, errors.New("SPOTWEB_DB_DSN is invalid")
	}
	defer source.Close()
	read, err := source.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, Report{}, errors.New("could not start a read-only transaction on the Spotweb database")
	}
	defer read.Rollback()

	rows, err := read.QueryContext(ctx, "SELECT id, username, firstname, lastname, mail, apikey, deleted FROM users ORDER BY id")
	if err != nil {
		return nil, Report{}, errors.New("could not read Spotweb users; check the source schema and permissions")
	}
	defer rows.Close()

	var users []sourceUser
	var report Report
	for rows.Next() {
		var id int64
		var username, first, last, email, key sql.NullString
		var deleted bool
		if err := rows.Scan(&id, &username, &first, &last, &email, &key, &deleted); err != nil {
			return nil, Report{}, errors.New("could not read a Spotweb user row; check the source schema")
		}
		switch {
		case id == 1 || id == 2:
			report.SkippedBuiltIn++
		case deleted:
			report.SkippedDeleted++
		default:
			name := identity.Normalize(username.String)
			displayName := strings.TrimSpace(strings.TrimSpace(first.String) + " " + strings.TrimSpace(last.String))
			if displayName == "" {
				displayName = name
			}
			users = append(users, sourceUser{id, name, displayName, identity.Normalize(email.String), key.String})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, Report{}, errors.New("could not finish reading Spotweb users")
	}
	report.Eligible = len(users)
	report.Conflicts = checkSource(users)
	return users, report, nil
}

func checkSource(users []sourceUser) []Conflict {
	var conflicts []Conflict
	seenNames := make(map[string]int64, len(users))
	seenEmails := make(map[string]int64, len(users))
	seenKeys := make(map[string]int64, len(users))
	for _, user := range users {
		if !validName(user.username, 255) {
			conflicts = append(conflicts, Conflict{user.id, "username", "missing or invalid"})
		} else if previous, exists := seenNames[user.username]; exists {
			conflicts = append(conflicts, duplicate(user.id, "username", previous))
		} else {
			seenNames[user.username] = user.id
		}
		// Spotweb stores each name component in a separate 128-character column.
		if !validName(user.displayName, 128+1+128) {
			conflicts = append(conflicts, Conflict{user.id, "display name", "missing or invalid"})
		}
		if !identity.ValidEmail(user.email) {
			conflicts = append(conflicts, Conflict{user.id, "email", "missing or invalid"})
		} else if previous, exists := seenEmails[user.email]; exists {
			conflicts = append(conflicts, duplicate(user.id, "email", previous))
		} else {
			seenEmails[user.email] = user.id
		}
		if !validText(user.apiKey) {
			conflicts = append(conflicts, Conflict{user.id, "API key", "missing or invalid"})
		} else if previous, exists := seenKeys[user.apiKey]; exists {
			conflicts = append(conflicts, duplicate(user.id, "API key", previous))
		} else {
			seenKeys[user.apiKey] = user.id
		}
	}
	return conflicts
}

func validName(value string, limit int) bool {
	return value != "" && utf8.ValidString(value) && utf8.RuneCountInString(value) <= limit && !strings.ContainsFunc(value, unicode.IsControl)
}

func validText(value string) bool {
	return strings.TrimSpace(value) != "" && utf8.ValidString(value) && !strings.ContainsRune(value, 0)
}

func duplicate(id int64, field string, previousID int64) Conflict {
	return Conflict{id, field, fmt.Sprintf("duplicates Spotweb row %d", previousID)}
}
