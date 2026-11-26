package events

import (
	"context"
	"encoding/json"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Run against a migrated disposable PostgreSQL database with TEST_DATABASE_URL set.
func TestConcurrentWorkersAndDuplicateLocalDelivery(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const aggregate = "30000000-0000-4000-8000-000000000001"
	var id string
	if err = db.QueryRow(ctx, "INSERT INTO outbox_events(event_type,aggregate_id,payload,available_at,created_at) VALUES('IntegrationProbe',$1,'{}','2000-01-01','2000-01-01') RETURNING id::text", aggregate).Scan(&id); err != nil {
		t.Fatal(err)
	}
	publisher := NewLocalPublisher(db)
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := NewWorker(db, publisher, nil)
			w.batchSize = 1
			if e := w.processBatch(ctx); e != nil {
				errs <- e
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}
	var status string
	var attempts int
	if err = db.QueryRow(ctx, "SELECT status,attempts FROM outbox_events WHERE id=$1", id).Scan(&status, &attempts); err != nil {
		t.Fatal(err)
	}
	if status != "delivered" || attempts != 1 {
		t.Fatalf("status=%s attempts=%d", status, attempts)
	}
	event := Event{ID: id, Type: "IntegrationProbe", Payload: json.RawMessage(`{}`)}
	if err = publisher.Publish(ctx, event); err != nil {
		t.Fatal(err)
	}
	if err = publisher.Publish(ctx, event); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = db.QueryRow(ctx, "SELECT count(*) FROM event_history WHERE event_id=$1", id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("event history rows=%d, want one", n)
	}
	if _, err = db.Exec(ctx, "DELETE FROM outbox_events WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
}
