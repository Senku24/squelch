package entitlements

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Producer publishes one message to the event bus (Redpanda). Implementations must be safe to
// call repeatedly for the same message: delivery is at least once.
type Producer interface {
	Produce(ctx context.Context, topic, key string, value []byte) error
}

const (
	outboxBatch      = 100
	outboxPoll       = 500 * time.Millisecond
	outboxMinBackoff = 500 * time.Millisecond
	outboxMaxBackoff = 30 * time.Second
)

// outboxOpts lets tests run the loop fast and on their own rows.
type outboxOpts struct {
	poll, minBackoff, maxBackoff time.Duration
	lockKey                      int64
	topics                       []string // nil: all topics
}

var defaultOutboxOpts = outboxOpts{poll: outboxPoll, minBackoff: outboxMinBackoff, maxBackoff: outboxMaxBackoff, lockKey: outboxLockKey}

// RunOutbox drains unsent outbox rows (all topics) to p in id order until ctx is done. A
// transaction-scoped advisory lock keeps one drainer active across replicas so per-key order
// holds; rows are claimed with FOR UPDATE SKIP LOCKED. On a producer error the rows already
// sent in the batch are marked, the rest wait, and the loop backs off exponentially.
func RunOutbox(ctx context.Context, pool *pgxpool.Pool, p Producer, log *slog.Logger) {
	runOutbox(ctx, pool, p, log, defaultOutboxOpts)
}

func runOutbox(ctx context.Context, pool *pgxpool.Pool, p Producer, log *slog.Logger, tm outboxOpts) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	log = log.With("component", "outbox")
	backoff := tm.minBackoff
	for {
		n, err := drainOutboxOnce(ctx, pool, p, tm)
		var wait time.Duration
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			outboxErrorsTotal.Inc()
			log.Warn("outbox publish failed; backing off", "err", err, "backoff_ms", backoff.Milliseconds())
			wait = backoff
			backoff = min(backoff*2, tm.maxBackoff)
		case n == outboxBatch:
			backoff = tm.minBackoff
			continue // more waiting; go again now
		default:
			backoff = tm.minBackoff
			wait = tm.poll
		}
		if !sleepCtx(ctx, wait) {
			return
		}
	}
}

type outboxRow struct {
	ID      int64
	Topic   string
	Key     string
	Payload []byte
}

// drainOutboxOnce publishes up to one batch and returns how many rows it marked sent.
func drainOutboxOnce(ctx context.Context, pool *pgxpool.Pool, p Producer, o outboxOpts) (int, error) {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return 0, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	var locked bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, o.lockKey).Scan(&locked); err != nil {
		return 0, fmt.Errorf("outbox lock: %w", err)
	}
	if !locked {
		return 0, nil // another replica is draining
	}
	rows, err := tx.Query(ctx, `
		SELECT id, topic, key, payload::text
		FROM outbox
		WHERE sent_at IS NULL AND ($2::text[] IS NULL OR topic = ANY($2::text[]))
		ORDER BY id
		LIMIT $1
		FOR UPDATE SKIP LOCKED`, outboxBatch, o.topics)
	if err != nil {
		return 0, fmt.Errorf("claim outbox: %w", err)
	}
	batch, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (outboxRow, error) {
		var row outboxRow
		var payload string
		err := r.Scan(&row.ID, &row.Topic, &row.Key, &payload)
		row.Payload = []byte(payload)
		return row, err
	})
	if err != nil {
		return 0, fmt.Errorf("claim outbox: %w", err)
	}
	if len(batch) == 0 {
		return 0, nil
	}

	sent := make([]int64, 0, len(batch))
	var produceErr error
	for _, r := range batch {
		if err := p.Produce(ctx, r.Topic, r.Key, r.Payload); err != nil {
			produceErr = fmt.Errorf("produce outbox %d to %s: %w", r.ID, r.Topic, err)
			break // keep order: nothing after a failed row goes out
		}
		sent = append(sent, r.ID)
		outboxSentTotal.WithLabelValues(r.Topic).Inc()
	}
	if len(sent) > 0 {
		// Mark with a fresh context so a shutdown mid-batch does not re-send what went out.
		mctx := context.WithoutCancel(ctx)
		if _, err := tx.Exec(mctx, `UPDATE outbox SET sent_at = now() WHERE id = ANY($1)`, sent); err != nil {
			return 0, fmt.Errorf("mark outbox sent: %w", err)
		}
		if err := tx.Commit(mctx); err != nil {
			return 0, fmt.Errorf("commit outbox: %w", err)
		}
	}
	return len(sent), produceErr
}
