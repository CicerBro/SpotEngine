package migrations

import (
	"context"

	"go.laravel.com/db"
)

func reextractIMDbIdentifiers(ctx context.Context) error {
	// The old values lost their leading zeroes, so only the original metadata can restore them.
	const pattern = `\m(?:tt|imdb[:/])([0-9]{7,18})\M`
	_, err := db.Exec(ctx, `
		UPDATE spots SET external_identifiers = to_jsonb(ARRAY(
			SELECT value FROM jsonb_array_elements_text(external_identifiers)
			WHERE value NOT LIKE 'imdb:%'
			UNION
			SELECT 'imdb:tt' || m[1]
			FROM regexp_matches(concat_ws(' ', title, tag, description, website) COLLATE "C", ?, 'gi') AS m
			WHERE m[1] !~ '^0+$'
			ORDER BY 1
		))
		WHERE external_identifiers::text LIKE '%"imdb:%'
		   OR concat_ws(' ', title, tag, description, website) COLLATE "C" ~* ?`, pattern, pattern)
	return err
}
