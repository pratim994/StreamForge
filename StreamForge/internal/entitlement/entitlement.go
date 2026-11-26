package entitlement

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"StreamForge/internal/auth"
	"StreamForge/internal/platform/httpx"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Decision struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason"`
}

func Decide(premiumOnly bool, tier, status string, expires *time.Time, now time.Time) Decision {
	if !premiumOnly {
		return Decision{true, "available"}
	}
	if tier != "premium" || status != "active" {
		return Decision{false, "premium_subscription_required"}
	}
	if expires != nil && !expires.After(now) {
		return Decision{false, "subscription_expired"}
	}
	return Decision{true, "premium_subscription_active"}
}

type Handler struct {
	db         *pgxpool.Pool
	adminToken string
}

func New(db *pgxpool.Pool, adminToken string) *Handler {
	return &Handler{db: db, adminToken: adminToken}
}
func (h *Handler) RegisterRoutes(r chi.Router, protected func(http.Handler) http.Handler) {
	r.With(protected).Get("/v1/me/tracks/{id}/access", h.access)
	r.Put("/v1/admin/users/{id}/subscription", h.setSubscription)
}
func (h *Handler) access(w http.ResponseWriter, r *http.Request) {
	uid, tid := auth.UserID(r.Context()), chi.URLParam(r, "id")
	var premiumOnly bool
	e := h.db.QueryRow(r.Context(), "SELECT premium_only FROM tracks WHERE id=$1", tid).Scan(&premiumOnly)
	if errors.Is(e, pgx.ErrNoRows) {
		httpx.WriteError(w, 404, "track_not_found", "track not found")
		return
	}
	if e != nil {
		httpx.WriteError(w, 400, "invalid_track_id", "track ID is invalid")
		return
	}
	var tier, status string
	var expires *time.Time
	e = h.db.QueryRow(r.Context(), "SELECT tier,status,expires_at FROM subscriptions WHERE user_id=$1", uid).Scan(&tier, &status, &expires)
	if errors.Is(e, pgx.ErrNoRows) {
		tier, status = "free", "active"
	} else if e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	httpx.WriteJSON(w, 200, Decide(premiumOnly, tier, status, expires, time.Now().UTC()))
}

type subscriptionInput struct {
	Tier      string     `json:"tier"`
	Status    string     `json:"status"`
	ExpiresAt *time.Time `json:"expires_at"`
}

func (h *Handler) setSubscription(w http.ResponseWriter, r *http.Request) {
	if !tokenMatches(r.Header.Get("Authorization"), h.adminToken) {
		httpx.WriteError(w, 404, "not_found", "resource not found")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	var in subscriptionInput
	if d.Decode(&in) != nil || in.Tier != "free" && in.Tier != "premium" || in.Status != "active" && in.Status != "canceled" && in.Status != "expired" {
		httpx.WriteError(w, 400, "invalid_subscription", "tier or status is invalid")
		return
	}
	uid := chi.URLParam(r, "id")
	ctx := r.Context()
	tx, e := h.db.Begin(ctx)
	if e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	defer tx.Rollback(ctx)
	_, e = tx.Exec(ctx, "INSERT INTO subscriptions(user_id,tier,status,expires_at,updated_at) VALUES($1,$2,$3,$4,now()) ON CONFLICT(user_id) DO UPDATE SET tier=EXCLUDED.tier,status=EXCLUDED.status,expires_at=EXCLUDED.expires_at,updated_at=now()", uid, in.Tier, in.Status, in.ExpiresAt)
	if e != nil {
		httpx.WriteError(w, 400, "invalid_user_id", "user ID is invalid")
		return
	}
	_, e = tx.Exec(ctx, "INSERT INTO outbox_events(event_type,aggregate_id,payload) VALUES('SubscriptionChanged',$1,jsonb_build_object('user_id',$2::text,'tier',$3::text,'status',$4::text))", uid, uid, in.Tier, in.Status)
	if e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	_, e = tx.Exec(ctx, "INSERT INTO audit_log(action,resource_type,resource_id,metadata) VALUES('subscription.changed','user',$1,jsonb_build_object('tier',$2::text,'status',$3::text))", uid, in.Tier, in.Status)
	if e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	if e = tx.Commit(ctx); e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"user_id": uid, "tier": in.Tier, "status": in.Status, "expires_at": in.ExpiresAt})
}
func tokenMatches(value, token string) bool {
	expected := "Bearer " + token
	return token != "" && len(value) == len(expected) && subtle.ConstantTimeCompare([]byte(value), []byte(expected)) == 1
}
