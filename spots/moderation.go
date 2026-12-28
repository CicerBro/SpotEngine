package spots

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type Moderation struct {
	CommandMessageID  string
	TargetMessageID   string
	SignerID          string
	SignerFingerprint string
	CommandAt         time.Time
	Verified          bool
	TrustedGlobal     bool
	Backfilled        bool
}

const personalRemovalWindow = 5 * 24 * time.Hour

func Moderate(ctx context.Context, tx Queryer, command Moderation) (Change, error) {
	if !command.Verified {
		return Change{}, nil
	}
	if !validMessageID(command.CommandMessageID) || command.CommandMessageID == command.TargetMessageID || command.CommandAt.IsZero() {
		return Change{}, errors.New("invalid moderation command")
	}
	if err := lockMessage(ctx, tx, command.TargetMessageID); err != nil {
		return Change{}, err
	}

	inserted, err := tx.ExecContext(ctx, `INSERT INTO spot_moderations (
		command_message_id, target_message_id, signer_id, signer_fingerprint, command_at, trusted_global, backfilled
	) VALUES ($1, $2, $3, $4, $5, $6, $7)
	ON CONFLICT (command_message_id) DO UPDATE SET backfilled=true, disposition='pending', decided_at=NULL
	WHERE excluded.backfilled AND NOT spot_moderations.backfilled
		AND spot_moderations.disposition IN ('pending','late')
		AND spot_moderations.target_message_id=excluded.target_message_id
		AND spot_moderations.signer_fingerprint=excluded.signer_fingerprint
		AND spot_moderations.trusted_global=excluded.trusted_global
		AND spot_moderations.command_at=excluded.command_at`, command.CommandMessageID, command.TargetMessageID,
		cleanText(command.SignerID), cleanText(command.SignerFingerprint), command.CommandAt.UTC(), command.TrustedGlobal, command.Backfilled)
	if err != nil {
		return Change{}, err
	}
	count, err := inserted.RowsAffected()
	if err != nil || count == 0 {
		return Change{}, err
	}

	return moderateTarget(ctx, tx, command.TargetMessageID)
}

// RecheckLateGlobals reopens only verified global commands rejected by the old time limit.
func RecheckLateGlobals(ctx context.Context, tx Queryer, targets []string) (int64, []Change, error) {
	if err := LockMessages(ctx, tx, targets); err != nil {
		return 0, nil, err
	}
	rows, err := tx.QueryContext(ctx, `WITH reopened AS (
		UPDATE spot_moderations SET disposition='pending', decided_at=NULL
		WHERE trusted_global AND disposition='late' AND target_message_id=ANY($1::text[])
		RETURNING target_message_id
	) SELECT target_message_id, count(*) FROM reopened GROUP BY target_message_id`, targets)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	var processed int64
	var reopened []string
	for rows.Next() {
		var id string
		var count int64
		if err := rows.Scan(&id, &count); err != nil {
			return 0, nil, err
		}
		processed += count
		reopened = append(reopened, id)
	}
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}

	var changes []Change
	for _, id := range reopened {
		change, err := moderateTarget(ctx, tx, id)
		if err != nil {
			return 0, nil, err
		}
		if change.Deleted {
			changes = append(changes, change)
		}
	}
	return processed, changes, nil
}

func moderateTarget(ctx context.Context, tx Queryer, targetID string) (Change, error) {
	spot, err := GetByMessageID(ctx, tx, targetID)
	if errors.Is(err, sql.ErrNoRows) {
		removed, err := permanentlyRemoved(ctx, tx, targetID)
		if err != nil || !removed {
			return Change{}, err
		}
		return Change{}, markAlreadyRemoved(ctx, tx, targetID)
	}
	if err != nil {
		return Change{}, err
	}
	applied, err := evaluateModerations(ctx, tx, spot)
	if err != nil || !applied {
		return Change{}, err
	}
	return deleteSpot(ctx, tx, spot, spot.EnrichmentVersion, ReasonAuthorizedModeration)
}

func evaluateModerations(ctx context.Context, tx Queryer, spot Spot) (bool, error) {
	commands, err := pendingModerations(ctx, tx, spot.MessageID)
	if err != nil {
		return false, err
	}

	for _, command := range commands {
		decision := moderationDecision(spot, command)
		if decision == "pending" {
			continue
		}
		if err := decideCommand(ctx, tx, command.CommandMessageID, decision); err != nil {
			return false, err
		}
		if decision == "applied" {
			err := markAlreadyRemoved(ctx, tx, spot.MessageID)
			return err == nil, err
		}
	}
	return false, nil
}

func markAlreadyRemoved(ctx context.Context, tx Queryer, targetID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE spot_moderations SET disposition='already_removed', decided_at=now()
		WHERE target_message_id=$1 AND disposition='pending'`, targetID)
	return err
}

func pendingModerations(ctx context.Context, tx Queryer, targetID string) ([]Moderation, error) {
	rows, err := tx.QueryContext(ctx, `SELECT command_message_id, signer_fingerprint, command_at, trusted_global, backfilled
		FROM spot_moderations WHERE target_message_id=$1 AND disposition='pending'
		ORDER BY command_at, command_message_id`, targetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var commands []Moderation
	for rows.Next() {
		var command Moderation
		if err := rows.Scan(&command.CommandMessageID, &command.SignerFingerprint, &command.CommandAt, &command.TrustedGlobal, &command.Backfilled); err != nil {
			return nil, err
		}
		commands = append(commands, command)
	}
	return commands, rows.Err()
}

func moderationDecision(spot Spot, command Moderation) string {
	if command.TrustedGlobal {
		return "applied"
	}
	if !command.Backfilled && command.CommandAt.Sub(spot.PostedAt) > personalRemovalWindow {
		return "late"
	}
	if command.SignerFingerprint == "" {
		return "unauthorized"
	}
	if spot.OwnerFingerprint == command.SignerFingerprint {
		return "applied"
	}
	if spot.EnrichmentState != Enriched {
		return "pending"
	}
	return "unauthorized"
}

// ReplayOverview rechecks the original post under the same lock as its commands.
// Never replace a verified XML owner or reopen an applied or late decision.
func ReplayOverview(ctx context.Context, tx Queryer, source Spot, invalidProof bool) (Change, error) {
	if err := lockMessage(ctx, tx, source.MessageID); err != nil {
		return Change{}, err
	}
	current, err := GetByMessageID(ctx, tx, source.MessageID)
	if errors.Is(err, sql.ErrNoRows) {
		return Change{}, nil
	}
	if err != nil || !current.SourceMatches(source) {
		return Change{}, err
	}
	if invalidProof {
		return deleteSpot(ctx, tx, current, current.EnrichmentVersion, ReasonInvalidProof)
	}
	if source.OwnerFingerprint == "" || current.Verified ||
		(current.OwnerFingerprint != "" && current.OwnerFingerprint != source.OwnerFingerprint) {
		return Change{}, nil
	}
	current.OwnerFingerprint = source.OwnerFingerprint
	_, err = tx.ExecContext(ctx, `UPDATE spot_moderations SET disposition='pending', decided_at=NULL
		WHERE target_message_id=$1 AND disposition='unauthorized' AND NOT trusted_global
		AND signer_fingerprint=$2`, current.MessageID, current.OwnerFingerprint)
	if err != nil {
		return Change{}, err
	}
	applied, err := evaluateModerations(ctx, tx, current)
	if err != nil || !applied {
		return Change{}, err
	}
	return deleteSpot(ctx, tx, current, current.EnrichmentVersion, ReasonAuthorizedModeration)
}

func decideCommand(ctx context.Context, tx Queryer, messageID, decision string) error {
	_, err := tx.ExecContext(ctx, `UPDATE spot_moderations SET disposition=$1, decided_at=now()
		WHERE command_message_id=$2 AND disposition='pending'`, decision, messageID)
	return err
}
