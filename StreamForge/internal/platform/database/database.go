package database

import (
	"context"
	"time"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type operationMetrics interface {
	Inc(string)
	Observe(string, float64)
}
type queryStartKey struct{}
type queryTracer struct {
	*otelpgx.Tracer
	metrics operationMetrics
}

func (t *queryTracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	ctx = t.Tracer.TraceQueryStart(ctx, conn, data)
	return context.WithValue(ctx, queryStartKey{}, time.Now())
}
func (t *queryTracer) TraceQueryEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryEndData) {
	if started, ok := ctx.Value(queryStartKey{}).(time.Time); ok {
		t.metrics.Observe("database_operation_duration_seconds", time.Since(started).Seconds())
	}
	if data.Err != nil {
		t.metrics.Inc("database_operation_errors")
	}
	t.Tracer.TraceQueryEnd(ctx, conn, data)
}

func Open(ctx context.Context, url string, metric ...operationMetrics) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = 12
	cfg.MinConns = 1
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.MaxConnIdleTime = 5 * time.Minute
	tracer := otelpgx.NewTracer()
	if len(metric) > 0 && metric[0] != nil {
		cfg.ConnConfig.Tracer = &queryTracer{Tracer: tracer, metrics: metric[0]}
	} else {
		cfg.ConnConfig.Tracer = tracer
	}
	return pgxpool.NewWithConfig(ctx, cfg)
}
