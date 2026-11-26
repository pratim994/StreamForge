package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"StreamForge/internal/auth"
	"StreamForge/internal/catalog"
	"StreamForge/internal/entitlement"
	"StreamForge/internal/events"
	"StreamForge/internal/library"
	"StreamForge/internal/platform/cache"
	"StreamForge/internal/platform/config"
	"StreamForge/internal/platform/database"
	"StreamForge/internal/platform/httpx"
	"StreamForge/internal/platform/metrics"
	"StreamForge/internal/platform/tracing"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg, err := config.Load()
	if err != nil {
		log.Error("configuration", "error", err)
		os.Exit(1)
	}
	registry := metrics.New()
	shutdownTracing, traceErr := tracing.Configure(context.Background(), "streamforge-api")
	if traceErr != nil {
		log.Error("tracing setup", "error", traceErr)
		os.Exit(1)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if e := shutdownTracing(ctx); e != nil {
			log.Warn("tracing shutdown", "error", e)
		}
	}()
	var db *databasePool
	if cfg.DatabaseURL != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		pool, e := database.Open(ctx, cfg.DatabaseURL, registry)
		if e == nil {
			e = pool.Ping(ctx)
		}
		cancel()
		if e != nil {
			log.Error("database connection", "error", e)
			os.Exit(1)
		}
		db = &databasePool{pool: pool}
		defer pool.Close()
	}
	var redis cache.Cache
	if raw := os.Getenv("REDIS_URL"); raw != "" {
		client, e := cache.Open(raw)
		if e != nil {
			log.Warn("redis cache disabled", "error", e)
		} else {
			redis = client
			defer redis.Close()
		}
	}
	r := chi.NewRouter()
	apiLimiter := httpx.NewRateLimiter(120, time.Minute, 10000)
	authLimiter := httpx.NewRateLimiter(20, time.Minute, 10000)
	r.Use(httpx.RequestID)
	r.Use(registry.Middleware)
	r.Use(apiLimiter.Middleware)
	r.Use(func(next http.Handler) http.Handler { return httpx.AccessLog(log, next) })
	r.Handle("/docs", httpx.SwaggerHandler())
	r.Handle("/openapi.yaml", httpx.SwaggerHandler())
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		httpx.WriteJSON(w, 200, map[string]string{"status": "ok"})
	})
	r.Get("/readyz", func(w http.ResponseWriter, req *http.Request) {
		if db == nil {
			httpx.WriteError(w, 503, "not_ready", "database is not configured")
			return
		}
		ctx, cancel := context.WithTimeout(req.Context(), 2*time.Second)
		defer cancel()
		if err := db.pool.Ping(ctx); err != nil {
			httpx.WriteError(w, 503, "not_ready", "database unavailable")
			return
		}
		httpx.WriteJSON(w, 200, map[string]string{"status": "ready"})
	})
	r.Get("/metrics", func(w http.ResponseWriter, req *http.Request) {
		if db != nil {
			stats := db.pool.Stat()
			registry.SetGauge("db_pool_total_connections", float64(stats.TotalConns()))
			registry.SetGauge("db_pool_acquired_connections", float64(stats.AcquiredConns()))
			registry.SetGauge("db_pool_idle_connections", float64(stats.IdleConns()))
			registry.SetGauge("db_pool_acquire_count_total", float64(stats.AcquireCount()))
			registry.SetGauge("db_pool_acquire_duration_seconds_total", stats.AcquireDuration().Seconds())
			ctx, cancel := context.WithTimeout(req.Context(), 250*time.Millisecond)
			defer cancel()
			var pending int64
			if e := db.pool.QueryRow(ctx, "SELECT count(*) FROM outbox_events WHERE status='pending'").Scan(&pending); e == nil {
				registry.SetGauge("outbox_pending_events", float64(pending))
			}
		}
		registry.ServeHTTP(w, req)
	})
	if db != nil {
		var store catalog.Store = catalog.NewRepository(db.pool)
		if redis != nil {
			store = catalog.WithCacheMetrics(store, redis, registry)
		}
		h := catalog.Handler{Store: store}
		h.RegisterRoutes(r)
		r.Get("/v1/admin/outbox", events.NewInspector(db.pool, os.Getenv("OUTBOX_ADMIN_TOKEN")).ServeHTTP)
		key := []byte(os.Getenv("AUTH_SIGNING_KEY"))
		if len(key) >= 32 {
			service := auth.New(db.pool, auth.Config{SigningKey: key, Issuer: envOr("JWT_ISSUER", "streamforge"), Audience: envOr("JWT_AUDIENCE", "streamforge-api"), AccessTTL: 15 * time.Minute, RefreshTTL: 30 * 24 * time.Hour})
			auth.NewHandler(service).RegisterRoutes(r, authLimiter.Middleware)
			library.New(db.pool).RegisterRoutes(r, service.Middleware)
			library.New(db.pool).RegisterPlaylistRoutes(r, service.Middleware)
			entitlement.New(db.pool, os.Getenv("SUBSCRIPTION_ADMIN_TOKEN")).RegisterRoutes(r, service.Middleware)
		} else {
			r.Route("/v1/auth", func(a chi.Router) {
				a.HandleFunc("/*", func(w http.ResponseWriter, _ *http.Request) {
					httpx.WriteError(w, 503, "not_configured", "AUTH_SIGNING_KEY must contain at least 32 bytes")
				})
			})
		}
	} else {
		r.Route("/v1/catalog", func(c chi.Router) {
			c.HandleFunc("/*", func(w http.ResponseWriter, _ *http.Request) {
				httpx.WriteError(w, 503, "not_configured", "DATABASE_URL is required for catalog operations")
			})
		})
	}
	srv := &http.Server{Addr: cfg.Addr, Handler: httpx.CORS(cfg.CORSAllowedOrigins, otelhttp.NewHandler(r, "http.server")), ReadHeaderTimeout: cfg.ReadHeaderTimeout, ReadTimeout: cfg.ReadTimeout, WriteTimeout: cfg.WriteTimeout, IdleTimeout: cfg.IdleTimeout}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		log.Info("api listening", "addr", cfg.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server", "error", err)
			stop()
		}
	}()
	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil {
		log.Error("http shutdown", "error", err)
	}
}

func envOr(k, fallback string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return fallback
}

type databasePool struct{ pool *pgxpool.Pool }
