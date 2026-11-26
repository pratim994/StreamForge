package library

import (
	"errors"
	"net/http"
	"strconv"

	"StreamForge/internal/auth"
	"StreamForge/internal/platform/httpx"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Handler struct{ db *pgxpool.Pool }

func New(db *pgxpool.Pool) *Handler { return &Handler{db: db} }

type Track struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Artist  string `json:"artist"`
	Album   string `json:"album"`
	Genre   string `json:"genre"`
	AddedAt string `json:"added_at"`
}

func (h *Handler) RegisterRoutes(r chi.Router, protected func(http.Handler) http.Handler) {
	r.With(protected).Get("/v1/me/library", h.list)
	r.With(protected).Put("/v1/me/library/tracks/{id}", h.add)
	r.With(protected).Delete("/v1/me/library/tracks/{id}", h.remove)
}
func page(r *http.Request) (int, int, error) {
	limit, offset := 50, 0
	var err error
	if v := r.URL.Query().Get("limit"); v != "" {
		limit, err = strconv.Atoi(v)
	}
	if err == nil {
		if v := r.URL.Query().Get("offset"); v != "" {
			offset, err = strconv.Atoi(v)
		}
	}
	if err != nil || limit < 1 || limit > 100 || offset < 0 {
		return 0, 0, errors.New("invalid pagination")
	}
	return limit, offset, nil
}
func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	limit, offset, err := page(r)
	if err != nil {
		httpx.WriteError(w, 400, "invalid_pagination", "limit must be 1..100 and offset non-negative")
		return
	}
	uid := auth.UserID(r.Context())
	var total int
	if err = h.db.QueryRow(r.Context(), "SELECT count(*) FROM user_library WHERE user_id=$1", uid).Scan(&total); err != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	rows, err := h.db.Query(r.Context(), "SELECT t.id::text,t.title,a.name,al.title,t.genre,l.added_at::text FROM user_library l JOIN tracks t ON t.id=l.track_id JOIN artists a ON a.id=t.artist_id JOIN albums al ON al.id=t.album_id WHERE l.user_id=$1 ORDER BY l.added_at DESC,t.id LIMIT $2 OFFSET $3", uid, limit, offset)
	if err != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	defer rows.Close()
	items := []Track{}
	for rows.Next() {
		var t Track
		if err = rows.Scan(&t.ID, &t.Title, &t.Artist, &t.Album, &t.Genre, &t.AddedAt); err != nil {
			httpx.WriteError(w, 500, "internal_error", "request failed")
			return
		}
		items = append(items, t)
	}
	if rows.Err() != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"items": items, "total": total, "limit": limit, "offset": offset})
}
func (h *Handler) add(w http.ResponseWriter, r *http.Request)    { h.mutate(w, r, true) }
func (h *Handler) remove(w http.ResponseWriter, r *http.Request) { h.mutate(w, r, false) }
func (h *Handler) mutate(w http.ResponseWriter, r *http.Request, add bool) {
	uid, id := auth.UserID(r.Context()), chi.URLParam(r, "id")
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	defer tx.Rollback(ctx)
	var changed bool
	if add {
		tag, e := tx.Exec(ctx, "INSERT INTO user_library(user_id,track_id) VALUES($1,$2) ON CONFLICT DO NOTHING", uid, id)
		if e != nil {
			if missingTrack(e) {
				httpx.WriteError(w, 404, "track_not_found", "track not found")
			} else {
				httpx.WriteError(w, 400, "invalid_track_id", "track id is invalid")
			}
			return
		}
		changed = tag.RowsAffected() > 0
	} else {
		tag, e := tx.Exec(ctx, "DELETE FROM user_library WHERE user_id=$1 AND track_id=$2", uid, id)
		if e != nil {
			httpx.WriteError(w, 400, "invalid_track_id", "track id is invalid")
			return
		}
		changed = tag.RowsAffected() > 0
		if !changed {
			var exists bool
			if e = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM tracks WHERE id=$1)", id).Scan(&exists); e != nil {
				httpx.WriteError(w, 400, "invalid_track_id", "track id is invalid")
				return
			}
			if !exists {
				httpx.WriteError(w, 404, "track_not_found", "track not found")
				return
			}
		}
	}
	if changed {
		event := "TrackAddedToLibrary"
		if !add {
			event = "TrackRemovedFromLibrary"
		}
		_, err = tx.Exec(ctx, "INSERT INTO outbox_events(event_type,aggregate_id,payload) VALUES($1,$2,jsonb_build_object('user_id',$3::text,'track_id',$4::text))", event, uid, uid, id)
		if err != nil {
			httpx.WriteError(w, 500, "internal_error", "request failed")
			return
		}
		_, err = tx.Exec(ctx, "INSERT INTO audit_log(user_id,action,resource_type,resource_id) VALUES($1,$2,'track',$3)", uid, event, id)
		if err != nil {
			httpx.WriteError(w, 500, "internal_error", "request failed")
			return
		}
	}
	if err = tx.Commit(ctx); err != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	w.WriteHeader(204)
}
func missingTrack(err error) bool {
	var e *pgconn.PgError
	if errors.As(err, &e) {
		return e.Code == "23503"
	}
	return false
}
