package spots

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"app/spotnet"
)

type ListKind string

const (
	Blacklist ListKind = "blacklist"
	Whitelist ListKind = "whitelist"

	maxListBytes = 8 << 20
)

type PosterList struct {
	entries []listEntry
	total   int
}

type listEntry struct {
	Value string `json:"value"`
	Name  string `json:"name"`
}

type ImportCounts struct {
	Total    int
	Imported int
	Skipped  int
}

func FetchList(ctx context.Context, client *http.Client, source string) (PosterList, error) {
	location, err := url.Parse(source)
	if err != nil || location == nil || location.User != nil || location.Hostname() == "" ||
		(location.Scheme != "http" && location.Scheme != "https") {
		return PosterList{}, errors.New("invalid Spotweb list URL")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, location.String(), nil)
	if err != nil {
		return PosterList{}, errors.New("invalid Spotweb list request")
	}
	request.Header.Set("User-Agent", "SpotEngine/1.0")

	response, err := client.Do(request)
	if err != nil {
		var requestError *url.Error
		if errors.As(err, &requestError) {
			err = requestError.Err
		}
		return PosterList{}, fmt.Errorf("fetch Spotweb list: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return PosterList{}, fmt.Errorf("fetch Spotweb list: HTTP %d", response.StatusCode)
	}
	return ParseList(response.Body)
}

func ParseList(input io.Reader) (PosterList, error) {
	data, err := io.ReadAll(io.LimitReader(input, maxListBytes+1))
	if err != nil {
		return PosterList{}, fmt.Errorf("read Spotweb list: %w", err)
	}
	if len(data) > maxListBytes {
		return PosterList{}, errors.New("Spotweb list exceeds its size limit")
	}

	var document struct {
		XMLName xml.Name `xml:"Keys"`
		Keys    []struct {
			Modulus string `xml:",chardata"`
			Name    string `xml:"Name,attr"`
		} `xml:"Key"`
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&document); err != nil {
		return PosterList{}, fmt.Errorf("parse Spotweb list XML: %w", err)
	}
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return PosterList{}, fmt.Errorf("parse Spotweb list XML: %w", err)
		}
		switch value := token.(type) {
		case xml.Comment, xml.ProcInst:
			continue
		case xml.CharData:
			if len(bytes.TrimSpace(value)) == 0 {
				continue
			}
		}
		return PosterList{}, errors.New("unexpected content after Spotweb list XML")
	}

	seen := make(map[string]bool, len(document.Keys))
	list := PosterList{total: len(document.Keys)}
	for _, key := range document.Keys {
		value, err := spotnet.SpotterID(key.Modulus)
		if err != nil || seen[value] {
			continue
		}
		seen[value] = true
		name := []rune(strings.TrimSpace(cleanText(key.Name)))
		list.entries = append(list.entries, listEntry{Value: value, Name: string(name[:min(255, len(name))])})
	}
	return list, nil
}

// ImportList adds poster-key entries and refreshes nonempty names in the caller's transaction.
func ImportList(ctx context.Context, tx Queryer, kind ListKind, list PosterList) (ImportCounts, error) {
	if kind != Blacklist && kind != Whitelist {
		return ImportCounts{}, errors.New("invalid Spotweb list kind")
	}
	counts := ImportCounts{Total: list.total, Skipped: list.total}
	if len(list.entries) == 0 {
		return counts, nil
	}
	// The removal sweep must see catalog writes that used the previous lists.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(1936748403, 1)`); err != nil {
		return ImportCounts{}, err
	}

	entries := slices.Clone(list.entries)
	slices.SortFunc(entries, func(a, b listEntry) int { return strings.Compare(a.Value, b.Value) })
	encoded, err := json.Marshal(entries)
	if err != nil {
		return ImportCounts{}, err
	}
	err = tx.QueryRowContext(ctx, `WITH imported AS (
		INSERT INTO spot_bans (kind, type, value, name)
		SELECT $1, 'poster_key_id', entry.value, entry.name
		FROM jsonb_to_recordset($2::jsonb) AS entry(value text, name text) ORDER BY entry.value
		ON CONFLICT DO NOTHING RETURNING 1
	) SELECT count(*) FROM imported`, kind, string(encoded)).Scan(&counts.Imported)
	if err != nil {
		return ImportCounts{}, err
	}

	_, err = tx.ExecContext(ctx, `UPDATE spot_bans AS ban SET name=entry.name
		FROM jsonb_to_recordset($2::jsonb) AS entry(value text, name text)
		WHERE ban.kind=$1 AND ban.type='poster_key_id' AND ban.value=entry.value AND entry.name<>'' AND ban.name<>entry.name`,
		kind, string(encoded))
	if err != nil {
		return ImportCounts{}, err
	}
	counts.Skipped -= counts.Imported
	return counts, nil
}

type ListRemovalBatch struct {
	LastID    int64
	PublicIDs []string
}

// RemoveListedSpots applies imported key blocks to a bounded batch of existing spots.
func RemoveListedSpots(ctx context.Context, tx Queryer, afterID int64, limit int) (ListRemovalBatch, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+spotColumns+` FROM spots
		WHERE id > $1 AND poster_key_id <> ''
		AND EXISTS (SELECT 1 FROM spot_bans WHERE kind='blacklist' AND type='poster_key_id' AND value=spots.poster_key_id)
		AND NOT (is_verified AND EXISTS (
			SELECT 1 FROM spot_bans WHERE kind='whitelist' AND type='poster_key_id' AND value=spots.poster_key_id
		)) ORDER BY id LIMIT $2`, afterID, limit)
	if err != nil {
		return ListRemovalBatch{}, err
	}
	defer rows.Close()

	var candidates []Spot
	var messages []string
	for rows.Next() {
		spot, err := scanSpot(rows)
		if err != nil {
			return ListRemovalBatch{}, err
		}
		candidates = append(candidates, spot)
		messages = append(messages, spot.MessageID)
	}
	if err := rows.Err(); err != nil {
		return ListRemovalBatch{}, err
	}
	if err := rows.Close(); err != nil {
		return ListRemovalBatch{}, err
	}
	if err := LockMessages(ctx, tx, messages); err != nil {
		return ListRemovalBatch{}, err
	}

	var batch ListRemovalBatch
	for _, candidate := range candidates {
		batch.LastID = candidate.ID
		change, err := Apply(ctx, tx, candidate, Result{State: Pending})
		if err != nil {
			return ListRemovalBatch{}, err
		}
		if change.Deleted {
			batch.PublicIDs = append(batch.PublicIDs, change.PublicID)
		}
	}
	return batch, nil
}

func isBanned(ctx context.Context, tx Queryer, spot Spot) (bool, error) {
	poster := strings.ToLower(strings.TrimSpace(spot.Poster))
	tag := strings.ToLower(strings.TrimSpace(spot.Tag))
	key := strings.TrimSpace(spot.PosterKeyID)
	var allowed, blocked, allowlist bool
	err := tx.QueryRowContext(ctx, `SELECT
		$1 AND EXISTS (SELECT 1 FROM spot_bans WHERE kind='whitelist' AND type='poster_key_id' AND value=$2),
		EXISTS (SELECT 1 FROM spot_bans WHERE kind='blacklist' AND ((type='poster_key_id' AND value=$2)
			OR (type='poster' AND value=$3) OR (type='tag' AND value=$4))),
		EXISTS (SELECT 1 FROM spot_bans WHERE kind='whitelist' AND type='poster_key_id')`,
		spot.Verified, key, poster, tag).Scan(&allowed, &blocked, &allowlist)
	if err != nil || allowed || !blocked {
		return false, err
	}
	// Only verified XML qualifies for an allowlist exception.
	return spot.EnrichmentState == Enriched || !allowlist, nil
}
