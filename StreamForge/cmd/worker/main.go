package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"StreamForge/internal/events"
	"StreamForge/internal/platform/database"
	"StreamForge/internal/platform/metrics"
	"StreamForge/internal/platform/tracing"
	"github.com/segmentio/kafka-go"
	"net/http"
)

type kafkaPublisher struct{ writer *kafka.Writer }
type envelope struct {
	ID          string          `json:"id"`
	Type        string          `json:"type"`
	AggregateID string          `json:"aggregate_id"`
	Payload     json.RawMessage `json:"payload"`
}

func (p *kafkaPublisher) Publish(ctx context.Context, e events.Event) error {
	data, err := json.Marshal(envelope{ID: e.ID, Type: e.Type, AggregateID: e.AggregateID, Payload: e.Payload})
	if err != nil {
		return err
	}
	return p.writer.WriteMessages(ctx, kafka.Message{Key: []byte(e.ID), Value: data})
}
func (p *kafkaPublisher) Close() error { return p.writer.Close() }

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	registry := metrics.New()
	shutdownTracing, traceErr := tracing.Configure(context.Background(), "streamforge-worker")
	if traceErr != nil {
		log.Error("tracing setup", "error", traceErr)
		os.Exit(1)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdownTracing(ctx)
	}()
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		log.Error("DATABASE_URL is required")
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	db, err := database.Open(ctx, databaseURL, registry)
	if err == nil {
		err = db.Ping(ctx)
	}
	cancel()
	if err != nil {
		log.Error("database connection failed", "error", err)
		os.Exit(1)
	}
	defer db.Close()
	var publisher events.Publisher
	if brokers := strings.TrimSpace(os.Getenv("KAFKA_BROKERS")); brokers != "" {
		publisher = &kafkaPublisher{writer: &kafka.Writer{Addr: kafka.TCP(strings.Split(brokers, ",")...), Topic: env("KAFKA_TOPIC", "streamforge.events"), Balancer: &kafka.Hash{}, RequiredAcks: kafka.RequireAll, AllowAutoTopicCreation: true, Async: false, WriteTimeout: 5 * time.Second}}
	} else {
		log.Info("Kafka not configured; writing idempotent local event history")
		publisher = events.NewLocalPublisher(db)
	}
	defer publisher.Close()
	worker := events.NewWorker(db, publisher, log)
	worker.SetMetrics(registry)
	metricsAddr := env("WORKER_METRICS_ADDR", ":9090")
	metricsServer := &http.Server{Addr: metricsAddr, Handler: http.HandlerFunc(registry.ServeHTTP), ReadHeaderTimeout: 2 * time.Second}
	go func() {
		if e := metricsServer.ListenAndServe(); e != nil && !errors.Is(e, http.ErrServerClosed) {
			log.Warn("worker metrics server", "error", e)
		}
	}()
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = metricsServer.Shutdown(c)
	}()
	runCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Info("outbox worker started")
	if err := worker.Run(runCtx); err != nil && !errors.Is(err, context.Canceled) {
		log.Error("worker stopped", "error", err)
		os.Exit(1)
	}
}
func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
