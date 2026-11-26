package events

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

type Event struct {
	ID          string
	Type        string
	AggregateID string
	Payload     json.RawMessage
	Attempts    int
}
type Publisher interface {
	Publish(context.Context, Event) error
	Close() error
}
type Worker struct {
	db           *pgxpool.Pool
	publisher    Publisher
	log          *slog.Logger
	batchSize    int
	pollInterval time.Duration
	metrics      interface {
		Inc(string)
		Observe(string, float64)
	}
}

func (w *Worker) SetMetrics(m interface {
	Inc(string)
	Observe(string, float64)
}) {
	w.metrics = m
}

func NewWorker(db *pgxpool.Pool, p Publisher, log *slog.Logger) *Worker {
	return &Worker{db: db, publisher: p, log: log, batchSize: 10, pollInterval: time.Second}
}

func (w *Worker) Run(ctx context.Context) error {
	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()
	for {
		if err := w.processBatch(ctx); err != nil && !errors.Is(err, context.Canceled) {
			w.log.Error("outbox batch failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
func (w *Worker) processBatch(ctx context.Context) error {
	ctx, span := otel.Tracer("streamforge/outbox").Start(ctx, "outbox.process_batch")
	defer span.End()
	start := time.Now()
	defer func() {
		if w.metrics != nil {
			w.metrics.Observe("outbox_worker_processing_seconds", time.Since(start).Seconds())
		}
	}()
	tx, err := w.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `WITH claimed AS (
 SELECT id FROM outbox_events
 WHERE (status='pending' AND available_at<=now()) OR (status='processing' AND locked_at<now()-interval '2 minutes')
 ORDER BY available_at,created_at FOR UPDATE SKIP LOCKED LIMIT $1
) UPDATE outbox_events e SET status='processing',locked_at=now(),attempts=e.attempts+1
FROM claimed c WHERE e.id=c.id
RETURNING e.id::text,e.event_type,e.aggregate_id::text,e.payload,e.attempts`, w.batchSize)
	if err != nil {
		return err
	}
	batch := make([]Event, 0, w.batchSize)
	for rows.Next() {
		var e Event
		if err = rows.Scan(&e.ID, &e.Type, &e.AggregateID, &e.Payload, &e.Attempts); err != nil {
			rows.Close()
			return err
		}
		batch = append(batch, e)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	for _, event := range batch {
		if w.metrics != nil {
			w.metrics.Inc("outbox_worker_attempts")
		}
		publishCtx, eventSpan := otel.Tracer("streamforge/outbox").Start(ctx, "outbox.publish")
		eventSpan.SetAttributes(attribute.String("messaging.message.id", event.ID), attribute.String("messaging.destination_kind", "topic"))
		publishCtx, cancel := context.WithTimeout(publishCtx, 5*time.Second)
		err = w.publisher.Publish(publishCtx, event)
		cancel()
		if err != nil {
			eventSpan.RecordError(err)
			eventSpan.SetStatus(codes.Error, "publish failed")
			if w.metrics != nil {
				w.metrics.Inc("outbox_worker_failures")
			}
			if e := w.retry(ctx, event, err); e != nil {
				eventSpan.End()
				return errors.Join(err, e)
			}
			w.log.Warn("outbox event publish failed", "event_id", event.ID, "attempt", event.Attempts, "error", err)
			eventSpan.End()
			continue
		}
		if w.metrics != nil {
			w.metrics.Inc("outbox_worker_deliveries")
		}
		if _, err = w.db.Exec(ctx, "UPDATE outbox_events SET status='delivered',delivered_at=now(),locked_at=NULL,last_error=NULL WHERE id=$1 AND status='processing'", event.ID); err != nil {
			eventSpan.RecordError(err)
			eventSpan.SetStatus(codes.Error, "delivery state update failed")
			eventSpan.End()
			return fmt.Errorf("mark event delivered: %w", err)
		}
		eventSpan.End()
	}
	return nil
}
func (w *Worker) retry(ctx context.Context, e Event, cause error) error {
	status := deliveryStatus(e.Attempts)
	delay := retryDelay(e.Attempts)
	message := cause.Error()
	if len(message) > 1000 {
		message = message[:1000]
	}
	_, err := w.db.Exec(ctx, "UPDATE outbox_events SET status=$2,locked_at=NULL,available_at=now()+($3*interval '1 second'),last_error=$4 WHERE id=$1", e.ID, status, delay, message)
	return err
}
func deliveryStatus(attempts int) string {
	if attempts >= 10 {
		return "failed"
	}
	return "pending"
}
func retryDelay(attempts int) float64 { return math.Min(math.Pow(2, float64(attempts)), 300) }

// LocalPublisher writes an idempotent delivery receipt for environments without Kafka.
type LocalPublisher struct{ db *pgxpool.Pool }

func NewLocalPublisher(db *pgxpool.Pool) *LocalPublisher { return &LocalPublisher{db: db} }
func (p *LocalPublisher) Publish(ctx context.Context, e Event) error {
	_, err := p.db.Exec(ctx, "INSERT INTO event_history(event_id,event_type,payload) VALUES($1,$2,$3) ON CONFLICT(event_id) DO NOTHING", e.ID, e.Type, []byte(e.Payload))
	return err
}
func (*LocalPublisher) Close() error { return nil }

// Outbox inspection is read-only and requires a separate configured bearer secret.
type Inspector struct {
	db    *pgxpool.Pool
	token string
}

func NewInspector(db *pgxpool.Pool, token string) *Inspector { return &Inspector{db: db, token: token} }
func (i *Inspector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if i.token == "" || !secureEqual(r.Header.Get("Authorization"), "Bearer "+i.token) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if _, err := fmt.Sscanf(v, "%d", &limit); err != nil || limit < 1 || limit > 100 {
			http.Error(w, "invalid limit", http.StatusBadRequest)
			return
		}
	}
	rows, err := i.db.Query(r.Context(), "SELECT id::text,event_type,aggregate_id::text,payload,status,attempts,created_at::text,delivered_at::text FROM outbox_events ORDER BY created_at DESC,id LIMIT $1", limit)
	if err != nil {
		http.Error(w, "request failed", http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	type item struct {
		ID          string          `json:"id"`
		Type        string          `json:"type"`
		AggregateID string          `json:"aggregate_id"`
		Payload     json.RawMessage `json:"payload"`
		Status      string          `json:"status"`
		Attempts    int             `json:"attempts"`
		CreatedAt   string          `json:"created_at"`
		DeliveredAt *string         `json:"delivered_at"`
	}
	items := []item{}
	for rows.Next() {
		var x item
		if err = rows.Scan(&x.ID, &x.Type, &x.AggregateID, &x.Payload, &x.Status, &x.Attempts, &x.CreatedAt, &x.DeliveredAt); err != nil {
			http.Error(w, "request failed", http.StatusInternalServerError)
			return
		}
		items = append(items, x)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
}
func secureEqual(a, b string) bool   { return len(a) == len(b) && subtleCompare(a, b) }
func subtleCompare(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
