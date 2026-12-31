package retrieval

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"

	"go.laravel.com/date"

	"app/nntp"
	"app/spotnet"
	"app/spots"
	"app/support/usenet"
)

type checkpoint struct {
	boundary int64
	floor    int64
	forward  int64
	backfill int64
	upstream int64
}

type scanRange struct {
	first        int64
	last         int64
	backfill     bool
	overviewOnly bool
}

type scanItem struct {
	number     int64
	source     spots.Spot
	original   spots.Spot
	moderation *spots.Moderation
	result     spots.Result
	recheck    bool
}

func (s *Service) retrieve(ctx context.Context, run *commandRun, options RetrieveOptions) error {
	var state checkpoint
	err := run.conn.QueryRowContext(ctx, `SELECT initial_boundary, initial_floor, forward_article, backfill_article, upstream_article
		FROM usenet_states WHERE provider = $1 AND newsgroup = $2`, run.provider, run.group).
		Scan(&state.boundary, &state.floor, &state.forward, &state.backfill, &state.upstream)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("load retrieval checkpoints: %w", err)
	}
	if options.ReplayModeration && state.forward <= state.backfill {
		return errors.New("no previously scanned range to replay for this provider and group")
	}
	if options.ResetBackfill && state.boundary > 0 {
		state.backfill = state.boundary
		if err := state.save(ctx, run.conn, run); err != nil {
			return fmt.Errorf("reset backfill checkpoint: %w", err)
		}
	}

	ctx, cancel := context.WithCancel(ctx)
	batch := s.startScan(ctx, run, state, 0, 0, options)
	defer func() {
		cancel()
		if batch != nil {
			<-batch.done
			if batch.primary != nil {
				batch.primary.Close()
			}
		}
	}()

	for batch != nil {
		<-batch.planned
		if batch.planErr != nil {
			return batch.planErr
		}
		primary := batch.primary
		if options.Connections != nil {
			options.Connections(primary.Size(), primary.PipelineDepth())
		}
		if batch.window.first == 0 {
			if batch.state.boundary == 0 {
				run.summary.BackfillRemaining = new(int64)
				return nil
			}
			batch.report(run, options)
			return batch.state.save(ctx, run.conn, run)
		}
		batch.report(run, options)
		<-batch.done
		if batch.fetchErr != nil {
			return batch.fetchErr
		}

		started := date.Now(ctx)
		current := batch
		window := current.window
		count := window.last - window.first + 1
		processed := run.summary.Processed + count
		checkpointToSave := current.advance(options.ReplayModeration)

		// Only the next range is speculative. Its rows cannot reach the writer
		// until the current transaction and checkpoint have committed.
		startNext := func() *scanBatch {
			primary.Close()
			if !current.more(processed, options) {
				return nil
			}
			return s.startScan(ctx, run, current.state, current.passHigh, processed, options)
		}
		if window.overviewOnly {
			batch = startNext()
		}
		var headErr error
		var items []scanItem
		var reports reportTargets
		if options.Reports {
			reports, err = parseReports(current.parts)
		} else {
			items, err = parseOverview(s.parser(ctx), current.parts, window)
		}
		if err != nil {
			return fmt.Errorf("parse overview range %d-%d: %w", window.first, window.last, err)
		}
		if options.ReplayModeration {
			items, err = replayItems(ctx, run.conn, items)
			if err != nil {
				return fmt.Errorf("select replay targets: %w", err)
			}
		} else if !options.Reports {
			items = slices.DeleteFunc(items, func(item scanItem) bool { return item.result.Reason == spots.ReasonInvalidProof })
			current.timing.HeadRequests, headErr, err = s.prepareScanItems(ctx, run, primary, window, items)
			if err != nil {
				return err
			}
		}
		if !window.overviewOnly {
			batch = nil
			if headErr == nil {
				batch = startNext()
			} else {
				primary.Close()
			}
		}
		writeStarted := date.Now(ctx)
		stats, err := run.writeScan(ctx, items, reports, checkpointToSave)
		if err != nil {
			return fmt.Errorf("commit overview range %d-%d: %w", window.first, window.last, err)
		}
		current.timing.Processing = writeStarted.Sub(started)
		current.timing.Write = date.Now(ctx).Sub(writeStarted)
		s.evict(stats)
		run.committed(count, stats)
		if options.ReplayModeration {
			run.summary.Lag = new(max(0, primary.Group().Last-current.state.forward))
		}
		current.report(run, options)
		if options.Timing != nil {
			options.Timing(current.timing)
		}
		if headErr != nil {
			return fmt.Errorf("fetch HEADs for articles %d-%d: %w", window.first, window.last, headErr)
		}
	}
	return nil
}

type scanBatch struct {
	planned, done     chan struct{}
	primary           *usenet.Batch
	state             checkpoint
	passHigh          int64
	window            scanRange
	replayTotal       int64
	parts             []overviewPart
	timing            ScanTiming
	planErr, fetchErr error
}

func (s *Service) startScan(ctx context.Context, run *commandRun, state checkpoint, passHigh, processed int64, options RetrieveOptions) *scanBatch {
	b := &scanBatch{planned: make(chan struct{}), done: make(chan struct{}), state: state, passHigh: passHigh}
	go func() {
		defer close(b.done)
		started := date.Now(ctx)
		b.primary, b.planErr = s.providers.BeginBatch(ctx, run.command, run.provider, run.group)
		if b.planErr == nil {
			b.planErr = b.plan(ctx, run, processed, options)
		}
		close(b.planned)
		if b.planErr != nil || b.window.first == 0 {
			return
		}
		fetchStarted := date.Now(ctx)
		b.timing.Setup = fetchStarted.Sub(started)
		b.timing.GroupChecks = b.primary.GroupChecks()
		b.timing.Workers = int(min(int64(b.primary.Size()), b.window.last-b.window.first+1))
		b.parts, b.fetchErr = fetchOverview(ctx, b.primary, b.window, b.timing.Workers)
		b.timing.XOver = date.Now(ctx).Sub(fetchStarted)
		if b.fetchErr != nil {
			b.fetchErr = fmt.Errorf("read overview range %d-%d: %w", b.window.first, b.window.last, b.fetchErr)
		}
	}()
	return b
}

func (b *scanBatch) plan(ctx context.Context, run *commandRun, processed int64, options RetrieveOptions) error {
	config := run.config
	group := b.primary.Group()
	state := &b.state
	if group.First < 1 || group.Last < group.First {
		if state.boundary > 0 {
			return errCoverage
		}
		return nil
	}
	if b.passHigh == 0 {
		b.passHigh = group.Last
	}
	if state.boundary == 0 {
		state.boundary = group.Last
		state.floor = group.Last - min(config.InitialArticles-1, group.Last-group.First)
		if options.Reports {
			state.floor = 1
		}
		state.forward = group.Last
		state.backfill = group.Last
		state.upstream = group.Last
		if err := state.save(ctx, run.conn, run); err != nil {
			return fmt.Errorf("establish initial scan boundary: %w", err)
		}
	}
	width := int64(options.BatchSize)
	if width == 0 {
		width = int64(config.BatchSize)
		if options.InitialScan || options.ReplayModeration || !options.manualBackfill() && state.backfill >= max(group.First, state.floor) {
			width = int64(config.OverviewBatchSize)
		}
	}
	if options.Limit > 0 {
		width = min(width, options.Limit-processed)
	}
	if options.ReplayModeration {
		floor := max(group.First, state.backfill+1)
		last := state.forward - processed
		if last < floor || last > group.Last {
			return errCoverage
		}
		b.window = scanRange{first: last - min(width-1, last-floor), last: last, backfill: true, overviewOnly: true}
		b.replayTotal = state.forward - floor + 1
		if options.Limit > 0 {
			b.replayTotal = min(b.replayTotal, options.Limit)
		}
		return nil
	}
	state.upstream = max(state.upstream, group.Last, b.primary.Freshest())
	window, err := state.next(group, b.passHigh, width, options)
	b.window = window
	return err
}

func (b *scanBatch) advance(replay bool) *checkpoint {
	if replay {
		return nil
	}
	if b.window.backfill {
		b.state.backfill = b.window.first - 1
	} else {
		b.state.forward = b.window.last
	}
	return &b.state
}

func (b *scanBatch) more(processed int64, options RetrieveOptions) bool {
	if options.Limit > 0 && processed >= options.Limit {
		return false
	}
	if options.ReplayModeration {
		return processed < b.replayTotal
	}
	low := b.primary.Group().First
	state := b.state
	if options.manualBackfill() {
		return state.backfill >= low
	}
	return state.forward < b.passHigh || state.backfill >= max(state.floor, low)
}

func (b *scanBatch) report(run *commandRun, options RetrieveOptions) {
	if !options.ReplayModeration {
		run.reportProgress(b.state, b.primary.Group().First, b.passHigh, b.window, options)
	} else if options.Progress != nil {
		options.Progress(ScanProgress{First: b.window.first, Last: b.window.last, Processed: run.summary.Processed, Total: b.replayTotal})
	}
}

// prepareScanItems leaves spots pending when a provider fails to settle their
// HEADs. The caller can commit those rows before reporting headErr.
func (s *Service) prepareScanItems(ctx context.Context, run *commandRun, primary *usenet.Batch, window scanRange, items []scanItem) (count int, headErr, err error) {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		if item.moderation == nil {
			ids = append(ids, item.source.MessageID)
		}
	}
	existing, err := spots.GetByMessageIDs(ctx, run.conn, ids)
	if err != nil {
		return 0, nil, fmt.Errorf("read existing overview rows: %w", err)
	}
	var indices []int
	var requests []nntp.HeadRequest
	if !window.overviewOnly {
		indices = make([]int, 0, len(items))
		requests = make([]nntp.HeadRequest, 0, len(items))
	}
	for index := range items {
		item := &items[index]
		if item.moderation != nil {
			item.moderation.Backfilled = window.backfill
			continue
		}
		item.original = existing[item.source.MessageID]
		item.result = spots.Result{State: spots.Pending, At: date.Now(ctx)}
		if !window.overviewOnly && (item.original.ID == 0 || item.original.EnrichmentState == spots.Pending) {
			indices = append(indices, index)
			requests = append(requests, nntp.HeadRequest{Number: item.number, MessageID: item.source.MessageID})
		}
	}
	if len(requests) == 0 {
		return 0, nil, nil
	}
	outcomes, headErr := fetchHeads(ctx, primary, requests, headOptions{depth: primary.PipelineDepth()})
	if outcomes == nil {
		return 0, nil, headErr
	}
	headErr = cmp.Or(headErr, s.checkMissing(ctx, primary, outcomes, nil))
	primary.Close()
	headErr = cmp.Or(headErr, s.resolveMissing(ctx, usenet.Retrieve, requests, outcomes, nil))
	results, err := s.parseHeads(ctx, requests, outcomes)
	if err != nil {
		return 0, nil, err
	}
	for index, result := range results {
		items[indices[index]].result = result
	}
	return len(requests), headErr, nil
}

func (options RetrieveOptions) manualBackfill() bool {
	return options.Backfill || options.ResetBackfill
}

func (run *commandRun) reportProgress(state checkpoint, low, passHigh int64, window scanRange, options RetrieveOptions) {
	history := max(0, state.backfill-low+1)
	run.summary.BackfillRemaining = &history
	run.summary.Lag = new(max(0, state.upstream-state.forward))
	if options.Progress == nil || window.first == 0 {
		return
	}

	remaining := history
	if !options.manualBackfill() {
		recent := max(0, state.backfill-max(low, state.floor)+1)
		remaining = recent + max(0, passHigh-state.forward)
	}
	total := run.summary.Processed + remaining
	if options.Limit > 0 {
		total = min(total, options.Limit)
	}
	options.Progress(ScanProgress{
		First: window.first, Last: window.last,
		Processed: run.summary.Processed, Total: total, BackfillRemaining: history,
	})
}

func (state checkpoint) next(group nntp.Group, passHigh, width int64, options RetrieveOptions) (scanRange, error) {
	manualBackfill := options.manualBackfill()
	recentBackfill := state.backfill >= state.floor && state.backfill >= group.First
	// Keep new reports current while the scheduler works through older history.
	if manualBackfill || recentBackfill && (!options.Reports || state.forward >= passHigh) {
		if state.backfill < group.First {
			return scanRange{}, nil
		}
		if state.backfill > group.Last {
			return scanRange{}, errCoverage
		}
		floor := group.First
		if !manualBackfill {
			floor = max(floor, state.floor)
		}
		first := state.backfill - min(width-1, state.backfill-floor)
		return scanRange{first: first, last: state.backfill, backfill: true, overviewOnly: options.InitialScan || recentBackfill && !manualBackfill}, nil
	}

	upper := min(passHigh, group.Last)
	if state.forward >= upper {
		return scanRange{}, nil
	}
	first := state.forward + 1
	if first < group.First {
		return scanRange{}, errCoverage
	}
	last := first + min(width-1, upper-first)
	return scanRange{first: first, last: last, overviewOnly: options.InitialScan}, nil
}

func (state checkpoint) save(ctx context.Context, q spots.Queryer, run *commandRun) error {
	_, err := q.ExecContext(ctx, `INSERT INTO usenet_states
		(provider, newsgroup, initial_boundary, initial_floor, forward_article, backfill_article, upstream_article, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (provider, newsgroup) DO UPDATE SET
		forward_article = EXCLUDED.forward_article, backfill_article = EXCLUDED.backfill_article,
		upstream_article = EXCLUDED.upstream_article, updated_at = EXCLUDED.updated_at`,
		run.provider, run.group, state.boundary, state.floor, state.forward, state.backfill, state.upstream, date.Now(ctx))
	return err
}

type overviewPart struct {
	first, last int64
	lines       [][]byte
}

func fetchOverview(ctx context.Context, batch *usenet.Batch, window scanRange, workers int) ([]overviewPart, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	parts := make([]overviewPart, workers)
	count := window.last - window.first + 1
	first := window.first
	var pending sync.WaitGroup
	for i := range parts {
		width := count / int64(workers)
		if int64(i) < count%int64(workers) {
			width++
		}
		part := &parts[i]
		part.first, part.last = first, first+(width-1)
		first = part.last + 1
		pending.Go(func() {
			lines, err := readOverview(ctx, batch, part.first, part.last, workers)
			if err != nil {
				cancel(fmt.Errorf("XOVER %d-%d: %w", part.first, part.last, err))
				return
			}
			part.lines = lines
		})
	}
	pending.Wait()
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	return parts, nil
}

func readOverview(ctx context.Context, batch *usenet.Batch, first, last int64, workers int) ([][]byte, error) {
	var lastErr error
	acquire := batch.Acquire
	for attempt := 0; attempt < 3; attempt++ {
		lease, err := acquire(ctx)
		if err != nil {
			return nil, err
		}
		acquire = batch.AcquireFresh
		lines, err := lease.Conn.XOver(ctx, first, last, workers)
		if err == nil {
			lease.Release()
			return lines, nil
		}
		if errors.Is(err, nntp.ErrProtocol) && lease.Conn.Compressed() {
			batch.DisableCompression()
		}
		lease.Discard()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, nntp.ErrQuota) || errors.Is(err, nntp.ErrLimit) {
			return nil, err
		}
		lastErr = err
	}
	return nil, lastErr
}

func parseOverview(parser spotnet.Parser, parts []overviewPart, window scanRange) ([]scanItem, error) {
	count := 0
	for _, part := range parts {
		count += len(part.lines)
	}
	items := make([]scanItem, 0, count)
	for _, part := range parts {
		var err error
		items, err = part.parse(parser, items)
		if err != nil {
			return nil, err
		}
	}
	slices.SortFunc(items, func(left, right scanItem) int {
		if window.backfill {
			return cmp.Compare(right.number, left.number)
		}
		return cmp.Compare(left.number, right.number)
	})
	messages := make(map[string]bool, len(items))
	items = slices.DeleteFunc(items, func(item scanItem) bool {
		if item.moderation != nil {
			return false
		}
		if messages[item.source.MessageID] {
			return true
		}
		messages[item.source.MessageID] = true
		return false
	})
	return items, nil
}

func replayItems(ctx context.Context, q spots.Queryer, items []scanItem) ([]scanItem, error) {
	// Authenticate commands before reconsidering their targets in the same range.
	var replay []scanItem
	targets := make(map[string]bool)
	var signed []string
	for _, item := range items {
		if item.moderation != nil {
			replay = append(replay, item)
			targets[item.moderation.TargetMessageID] = true
		} else if item.source.OwnerFingerprint != "" {
			signed = append(signed, item.source.MessageID)
		}
	}
	if len(signed) > 0 {
		rows, err := q.QueryContext(ctx, `SELECT DISTINCT target_message_id FROM spot_moderations
			WHERE disposition IN ('pending','unauthorized') AND target_message_id = ANY($1::text[])`, signed)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			targets[id] = true
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	for _, item := range items {
		if item.result.Reason == spots.ReasonInvalidProof || (item.source.OwnerFingerprint != "" && targets[item.source.MessageID]) {
			item.recheck = true
			replay = append(replay, item)
		}
	}
	return replay, nil
}

func (part overviewPart) each(visit func(number int64, fields [][]byte) error) error {
	articles := make(map[int64]bool, len(part.lines))
	for _, line := range part.lines {
		fields := bytes.SplitN(line, []byte{'\t'}, 9)
		if len(fields) < 8 {
			return errors.New("malformed XOVER row")
		}
		number, err := strconv.ParseInt(string(fields[0]), 10, 64)
		if err != nil || number < part.first || number > part.last || articles[number] {
			return errors.New("unexpected XOVER article number")
		}
		articles[number] = true
		if err := visit(number, fields); err != nil {
			return err
		}
	}
	return nil
}

func (part overviewPart) parse(parser spotnet.Parser, items []scanItem) ([]scanItem, error) {
	err := part.each(func(number int64, fields [][]byte) error {
		parsed, err := parser.ParseOverview(string(fields[1]), string(fields[2]), string(fields[3]), string(fields[4]))
		var result spots.Result
		switch {
		case errors.Is(err, spotnet.ErrInvalidProof):
			result.Reason = spots.ReasonInvalidProof
		case errors.Is(err, spotnet.ErrNotSpot), errors.Is(err, spotnet.ErrInvalidMessageID):
			return nil
		case err != nil:
			return err
		}
		if command := parsed.Moderation; command != nil {
			items = append(items, scanItem{number: number, moderation: &spots.Moderation{
				CommandMessageID: command.MessageID, TargetMessageID: command.TargetMessageID,
				SignerID: command.SignerID, SignerFingerprint: command.SignerFingerprint,
				CommandAt: command.PostedAt, Verified: true, TrustedGlobal: command.GlobalModerator,
			}})
			return nil
		}
		value := parsed.Spot
		items = append(items, scanItem{number: number, result: result, source: spots.Spot{
			OwnerFingerprint: value.OwnerFingerprint,
			MessageID:        value.MessageID, PostedAt: value.PostedAt, Title: value.Title, Poster: value.Poster,
			Tag: value.Tag, Size: value.FileSize, CategoryCode: value.CategoryCode, Subcategories: value.Subcategories,
		}})
		return nil
	})
	return items, err
}

func (run *commandRun) writeScan(ctx context.Context, items []scanItem, reports reportTargets, state *checkpoint) (batchStats, error) {
	var stats batchStats
	err := run.transaction(ctx, func(tx *sql.Tx) error {
		if run.command == usenet.Reports {
			if err := reports.increment(ctx, tx, &stats); err != nil {
				return err
			}
		} else if err := writeScanItems(ctx, tx, items, &stats); err != nil {
			return err
		}
		if state != nil {
			if err := state.save(ctx, tx, run); err != nil {
				return err
			}
		}
		return run.record(ctx, tx, stats)
	})
	return stats, err
}

func writeScanItems(ctx context.Context, tx *sql.Tx, items []scanItem, stats *batchStats) error {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		if item.moderation != nil {
			ids = append(ids, item.moderation.TargetMessageID)
		} else {
			ids = append(ids, item.source.MessageID)
		}
	}
	if err := spots.LockMessages(ctx, tx, ids); err != nil {
		return err
	}

	// Flush in scan order before each moderation command or existing row.
	sources := make([]spots.Spot, 0, len(items))
	for len(items) > 0 {
		sources = sources[:0]
		for _, item := range items {
			if item.moderation != nil || item.original.ID != 0 || item.result.State != spots.Pending || item.result.Reason != "" {
				break
			}
			sources = append(sources, item.source)
		}
		var inserted map[string]bool
		if len(sources) > 0 {
			var err error
			inserted, err = spots.InsertLockedOverviews(ctx, tx, sources)
			if err != nil {
				return err
			}
			stats.added += int64(len(inserted))
		}
		n := max(1, len(sources))
		for _, item := range items[:n] {
			if inserted[item.source.MessageID] {
				continue
			}
			change, err := writeScanItem(ctx, tx, item)
			if err != nil {
				return err
			}
			stats.add(change)
		}
		items = items[n:]
	}
	return nil
}

func writeScanItem(ctx context.Context, q spots.Queryer, item scanItem) (spots.Change, error) {
	if item.recheck {
		return spots.ReplayOverview(ctx, q, item.source, item.result.Reason == spots.ReasonInvalidProof)
	}
	if command := item.moderation; command != nil {
		return spots.Moderate(ctx, q, *command)
	}

	original := item.original
	if original.ID == 0 {
		change, err := spots.Store(ctx, q, item.source, item.result)
		if err != nil || !change.Stale || item.result.Reason != "" || item.result.State != spots.Enriched {
			return change, err
		}
		current, err := spots.GetByMessageID(ctx, q, item.source.MessageID)
		if errors.Is(err, sql.ErrNoRows) {
			return change, nil
		}
		if err != nil || current.EnrichmentState == spots.Enriched || !current.SourceMatches(item.source) {
			return change, err
		}
		return spots.Apply(ctx, q, current, item.result)
	}

	if original.EnrichmentState != spots.Enriched && !original.SourceMatches(item.source) {
		current, err := spots.RefreshOverview(ctx, q, original, item.source)
		if errors.Is(err, sql.ErrNoRows) {
			return spots.Change{Stale: true}, nil
		}
		if err != nil {
			return spots.Change{}, err
		}
		original = current
	}
	return applyResult(ctx, q, original, item.result)
}
