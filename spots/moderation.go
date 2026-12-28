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
}

const moderationWindow = 5 * 24 * time.Hour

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
		command_message_id, target_message_id, signer_id, signer_fingerprint, command_at, trusted_global
	) VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING`, command.CommandMessageID, command.TargetMessageID,
		cleanText(command.SignerID), cleanText(command.SignerFingerprint), command.CommandAt.UTC(), command.TrustedGlobal)
	if err != nil {
		return Change{}, err
	}
	count, err := inserted.RowsAffected()
	if err != nil || count == 0 {
		return Change{}, err
	}

	spot, err := GetByMessageID(ctx, tx, command.TargetMessageID)
	if errors.Is(err, sql.ErrNoRows) {
		removed, err := permanentlyRemoved(ctx, tx, command.TargetMessageID)
		if err != nil || !removed {
			return Change{}, err
		}
		return Change{}, decideCommand(ctx, tx, command.CommandMessageID, "already_removed")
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
			_, err := tx.ExecContext(ctx, `UPDATE spot_moderations SET disposition='already_removed', decided_at=now()
				WHERE target_message_id=$1 AND disposition='pending'`, spot.MessageID)
			return err == nil, err
		}
	}
	return false, nil
}

func pendingModerations(ctx context.Context, tx Queryer, targetID string) ([]Moderation, error) {
	rows, err := tx.QueryContext(ctx, `SELECT command_message_id, signer_fingerprint, command_at, trusted_global
		FROM spot_moderations WHERE target_message_id=$1 AND disposition='pending'
		ORDER BY command_at, command_message_id`, targetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var commands []Moderation
	for rows.Next() {
		var command Moderation
		if err := rows.Scan(&command.CommandMessageID, &command.SignerFingerprint, &command.CommandAt, &command.TrustedGlobal); err != nil {
			return nil, err
		}
		commands = append(commands, command)
	}
	return commands, rows.Err()
}

func moderationDecision(spot Spot, command Moderation) string {
	if command.CommandAt.Sub(spot.PostedAt) > moderationWindow {
		return "late"
	}
	if command.TrustedGlobal {
		return "applied"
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
