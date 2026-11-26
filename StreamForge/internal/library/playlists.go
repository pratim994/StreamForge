package library

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"StreamForge/internal/auth"
	"StreamForge/internal/platform/httpx"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type Playlist struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     int64  `json:"version"`
	TrackCount  int    `json:"track_count,omitempty"`
	CreatedAt   string `json:"created_at,omitempty"`
	UpdatedAt   string `json:"updated_at,omitempty"`
}
type PlaylistTrack struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Artist   string `json:"artist"`
	Position int    `json:"position"`
}
type playlistInput struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
}

func (h *Handler) RegisterPlaylistRoutes(r chi.Router, protected func(http.Handler) http.Handler) {
	r.With(protected).Post("/v1/me/playlists", h.createPlaylist)
	r.With(protected).Get("/v1/me/playlists", h.listPlaylists)
	r.With(protected).Get("/v1/me/playlists/{id}", h.getPlaylist)
	r.With(protected).Patch("/v1/me/playlists/{id}", h.updatePlaylist)
	r.With(protected).Delete("/v1/me/playlists/{id}", h.deletePlaylist)
	r.With(protected).Post("/v1/me/playlists/{id}/tracks", h.addPlaylistTrack)
	r.With(protected).Delete("/v1/me/playlists/{id}/tracks/{trackId}", h.removePlaylistTrack)
}
func decodePlaylist(w http.ResponseWriter, r *http.Request, in *playlistInput) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if d.Decode(in) != nil {
		httpx.WriteError(w, 400, "invalid_request", "invalid JSON request")
		return false
	}
	return true
}
func versionHeader(r *http.Request) (int64, bool) {
	v := strings.Trim(strings.TrimSpace(r.Header.Get("If-Match")), "\"")
	if v == "" || v == "*" {
		return 0, false
	}
	n, e := strconv.ParseInt(v, 10, 64)
	return n, e == nil && n > 0
}
func setETag(w http.ResponseWriter, version int64) {
	w.Header().Set("ETag", fmt.Sprintf("\"%d\"", version))
}
func validPlaylistInput(in playlistInput, creating bool) bool {
	if in.Name != nil && (len(strings.TrimSpace(*in.Name)) < 1 || len(*in.Name) > 100) {
		return false
	}
	if in.Description != nil && len(*in.Description) > 2000 {
		return false
	}
	if creating && in.Name == nil {
		return false
	}
	return true
}
func (h *Handler) createPlaylist(w http.ResponseWriter, r *http.Request) {
	var in playlistInput
	if !decodePlaylist(w, r, &in) {
		return
	}
	if !validPlaylistInput(in, true) {
		httpx.WriteError(w, 400, "invalid_playlist", "name is required (1..100 chars); description must be at most 2000 chars")
		return
	}
	uid := auth.UserID(r.Context())
	tx, e := h.db.Begin(r.Context())
	if e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	defer tx.Rollback(r.Context())
	var p Playlist
	e = tx.QueryRow(r.Context(), "INSERT INTO playlists(user_id,name,description) VALUES($1,$2,$3) RETURNING id::text,name,description,version,created_at::text,updated_at::text", uid, strings.TrimSpace(*in.Name), value(in.Description)).Scan(&p.ID, &p.Name, &p.Description, &p.Version, &p.CreatedAt, &p.UpdatedAt)
	if e != nil {
		var pe *pgconn.PgError
		if errors.As(e, &pe) && pe.Code == "23505" {
			httpx.WriteError(w, 409, "playlist_exists", "playlist name already exists")
		} else {
			httpx.WriteError(w, 500, "internal_error", "request failed")
		}
		return
	}
	if e = playlistEvent(r, tx, "PlaylistCreated", uid, p.ID); e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	if e = tx.Commit(r.Context()); e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	setETag(w, p.Version)
	httpx.WriteJSON(w, 201, p)
}
func (h *Handler) listPlaylists(w http.ResponseWriter, r *http.Request) {
	limit, offset, e := page(r)
	if e != nil {
		httpx.WriteError(w, 400, "invalid_pagination", "limit must be 1..100 and offset non-negative")
		return
	}
	uid := auth.UserID(r.Context())
	var total int
	if e = h.db.QueryRow(r.Context(), "SELECT count(*) FROM playlists WHERE user_id=$1", uid).Scan(&total); e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	rows, e := h.db.Query(r.Context(), "SELECT p.id::text,p.name,p.description,p.version,count(pt.track_id)::int,p.created_at::text,p.updated_at::text FROM playlists p LEFT JOIN playlist_tracks pt ON pt.playlist_id=p.id WHERE p.user_id=$1 GROUP BY p.id ORDER BY p.updated_at DESC,p.id LIMIT $2 OFFSET $3", uid, limit, offset)
	if e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	defer rows.Close()
	items := []Playlist{}
	for rows.Next() {
		var p Playlist
		if e = rows.Scan(&p.ID, &p.Name, &p.Description, &p.Version, &p.TrackCount, &p.CreatedAt, &p.UpdatedAt); e != nil {
			httpx.WriteError(w, 500, "internal_error", "request failed")
			return
		}
		items = append(items, p)
	}
	if rows.Err() != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"items": items, "total": total, "limit": limit, "offset": offset})
}
func (h *Handler) getPlaylist(w http.ResponseWriter, r *http.Request) {
	uid, id := auth.UserID(r.Context()), chi.URLParam(r, "id")
	var p Playlist
	e := h.db.QueryRow(r.Context(), "SELECT id::text,name,description,version,created_at::text,updated_at::text FROM playlists WHERE id=$1 AND user_id=$2", id, uid).Scan(&p.ID, &p.Name, &p.Description, &p.Version, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(e, pgx.ErrNoRows) {
		httpx.WriteError(w, 404, "not_found", "playlist not found")
		return
	}
	if e != nil {
		httpx.WriteError(w, 400, "invalid_id", "playlist ID is invalid")
		return
	}
	rows, e := h.db.Query(r.Context(), "SELECT t.id::text,t.title,a.name,pt.position FROM playlist_tracks pt JOIN tracks t ON t.id=pt.track_id JOIN artists a ON a.id=t.artist_id WHERE pt.playlist_id=$1 ORDER BY pt.position", id)
	if e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	defer rows.Close()
	tracks := []PlaylistTrack{}
	for rows.Next() {
		var t PlaylistTrack
		if e = rows.Scan(&t.ID, &t.Title, &t.Artist, &t.Position); e != nil {
			httpx.WriteError(w, 500, "internal_error", "request failed")
			return
		}
		tracks = append(tracks, t)
	}
	if rows.Err() != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	p.TrackCount = len(tracks)
	setETag(w, p.Version)
	httpx.WriteJSON(w, 200, map[string]any{"playlist": p, "tracks": tracks})
}
func (h *Handler) updatePlaylist(w http.ResponseWriter, r *http.Request) {
	expected, ok := versionHeader(r)
	if !ok {
		httpx.WriteError(w, 428, "precondition_required", "If-Match with the current playlist version is required")
		return
	}
	var in playlistInput
	if !decodePlaylist(w, r, &in) {
		return
	}
	if !validPlaylistInput(in, false) || in.Name == nil && in.Description == nil {
		httpx.WriteError(w, 400, "invalid_playlist", "provide a valid name or description")
		return
	}
	uid, id := auth.UserID(r.Context()), chi.URLParam(r, "id")
	tx, e := h.db.Begin(r.Context())
	if e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	defer tx.Rollback(r.Context())
	var p Playlist
	e = tx.QueryRow(r.Context(), "UPDATE playlists SET name=COALESCE($4,name),description=COALESCE($5,description),version=version+1,updated_at=now() WHERE id=$1 AND user_id=$2 AND version=$3 RETURNING id::text,name,description,version,created_at::text,updated_at::text", id, uid, expected, trimPtr(in.Name), in.Description).Scan(&p.ID, &p.Name, &p.Description, &p.Version, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(e, pgx.ErrNoRows) {
		_ = tx.Rollback(r.Context())
		h.preconditionFailure(w, r, id, uid)
		return
	}
	if e != nil {
		var pe *pgconn.PgError
		if errors.As(e, &pe) && pe.Code == "23505" {
			httpx.WriteError(w, 409, "playlist_exists", "playlist name already exists")
		} else {
			httpx.WriteError(w, 400, "invalid_request", "playlist update failed")
		}
		return
	}
	if e = playlistEvent(r, tx, "PlaylistUpdated", uid, id); e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	if e = tx.Commit(r.Context()); e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	setETag(w, p.Version)
	httpx.WriteJSON(w, 200, p)
}
func (h *Handler) preconditionFailure(w http.ResponseWriter, r *http.Request, id, uid string) {
	var exists bool
	e := h.db.QueryRow(r.Context(), "SELECT EXISTS(SELECT 1 FROM playlists WHERE id=$1 AND user_id=$2)", id, uid).Scan(&exists)
	if e != nil || !exists {
		httpx.WriteError(w, 404, "not_found", "playlist not found")
		return
	}
	httpx.WriteError(w, 409, "version_conflict", "playlist changed; reload it and retry with its current ETag")
}
func (h *Handler) deletePlaylist(w http.ResponseWriter, r *http.Request) {
	expected, ok := versionHeader(r)
	if !ok {
		httpx.WriteError(w, 428, "precondition_required", "If-Match with the current playlist version is required")
		return
	}
	uid, id := auth.UserID(r.Context()), chi.URLParam(r, "id")
	tx, e := h.db.Begin(r.Context())
	if e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	defer tx.Rollback(r.Context())
	tag, e := tx.Exec(r.Context(), "DELETE FROM playlists WHERE id=$1 AND user_id=$2 AND version=$3", id, uid, expected)
	if e != nil {
		httpx.WriteError(w, 400, "invalid_id", "playlist ID is invalid")
		return
	}
	if tag.RowsAffected() == 0 {
		tx.Rollback(r.Context())
		h.preconditionFailure(w, r, id, uid)
		return
	}
	if e = playlistEvent(r, tx, "PlaylistDeleted", uid, id); e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	if e = tx.Commit(r.Context()); e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	w.WriteHeader(204)
}
func (h *Handler) addPlaylistTrack(w http.ResponseWriter, r *http.Request) {
	var in struct {
		TrackID string `json:"track_id"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || in.TrackID == "" {
		httpx.WriteError(w, 400, "invalid_request", "track_id is required")
		return
	}
	h.changePlaylistTrack(w, r, true, in.TrackID)
}
func (h *Handler) removePlaylistTrack(w http.ResponseWriter, r *http.Request) {
	h.changePlaylistTrack(w, r, false, chi.URLParam(r, "trackId"))
}
func (h *Handler) changePlaylistTrack(w http.ResponseWriter, r *http.Request, add bool, tid string) {
	expected, ok := versionHeader(r)
	if !ok {
		httpx.WriteError(w, 428, "precondition_required", "If-Match with the current playlist version is required")
		return
	}
	uid, pid := auth.UserID(r.Context()), chi.URLParam(r, "id")
	ctx := r.Context()
	tx, e := h.db.Begin(ctx)
	if e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	defer tx.Rollback(ctx)
	var version int64
	e = tx.QueryRow(ctx, "SELECT version FROM playlists WHERE id=$1 AND user_id=$2 FOR UPDATE", pid, uid).Scan(&version)
	if errors.Is(e, pgx.ErrNoRows) {
		httpx.WriteError(w, 404, "not_found", "playlist not found")
		return
	}
	if e != nil {
		httpx.WriteError(w, 400, "invalid_id", "playlist ID is invalid")
		return
	}
	if version != expected {
		httpx.WriteError(w, 409, "version_conflict", "playlist changed; reload it and retry with its current ETag")
		return
	}
	changed := false
	if add {
		var position int
		e = tx.QueryRow(ctx, "SELECT COALESCE(max(position)+1,0) FROM playlist_tracks WHERE playlist_id=$1", pid).Scan(&position)
		if e == nil {
			_, e = tx.Exec(ctx, "INSERT INTO playlist_tracks(playlist_id,track_id,position) VALUES($1,$2,$3)", pid, tid, position)
		}
		if e != nil {
			var pe *pgconn.PgError
			if errors.As(e, &pe) && pe.Code == "23505" {
				httpx.WriteError(w, 409, "duplicate_track", "track is already in playlist")
			} else if errors.As(e, &pe) && pe.Code == "23503" {
				httpx.WriteError(w, 404, "track_not_found", "track not found")
			} else {
				httpx.WriteError(w, 400, "invalid_request", "playlist track could not be added")
			}
			return
		}
		changed = true
	} else {
		tag, e := tx.Exec(ctx, "DELETE FROM playlist_tracks WHERE playlist_id=$1 AND track_id=$2", pid, tid)
		if e != nil {
			httpx.WriteError(w, 400, "invalid_request", "playlist track could not be removed")
			return
		}
		changed = tag.RowsAffected() > 0
		if !changed {
			var exists bool
			if e = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM tracks WHERE id=$1)", tid).Scan(&exists); e != nil {
				httpx.WriteError(w, 400, "invalid_track_id", "track ID is invalid")
				return
			}
			if !exists {
				httpx.WriteError(w, 404, "track_not_found", "track not found")
				return
			}
		}
	}
	if changed {
		var next int64
		e = tx.QueryRow(ctx, "UPDATE playlists SET version=version+1,updated_at=now() WHERE id=$1 AND user_id=$2 AND version=$3 RETURNING version", pid, uid, version).Scan(&next)
		if e != nil {
			httpx.WriteError(w, 409, "version_conflict", "playlist changed; reload and retry")
			return
		}
		event := "PlaylistTrackAdded"
		if !add {
			event = "PlaylistTrackRemoved"
		}
		if e = playlistEvent(r, tx, event, uid, pid); e != nil {
			httpx.WriteError(w, 500, "internal_error", "request failed")
			return
		}
		if e = playlistTrackEvent(r, tx, event, uid, pid, tid); e != nil {
			httpx.WriteError(w, 500, "internal_error", "request failed")
			return
		}
		version = next
	}
	if e = tx.Commit(ctx); e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	setETag(w, version)
	w.WriteHeader(204)
}
func playlistEvent(r *http.Request, tx pgx.Tx, event, uid, pid string) error {
	_, e := tx.Exec(r.Context(), "INSERT INTO outbox_events(event_type,aggregate_id,payload) VALUES($1,$2,jsonb_build_object('user_id',$3::text,'playlist_id',$4::text))", event, pid, uid, pid)
	if e != nil {
		return e
	}
	_, e = tx.Exec(r.Context(), "INSERT INTO audit_log(user_id,action,resource_type,resource_id) VALUES($1,$2,'playlist',$3)", uid, event, pid)
	return e
}
func playlistTrackEvent(r *http.Request, tx pgx.Tx, event, uid, pid, tid string) error {
	_, e := tx.Exec(r.Context(), "UPDATE outbox_events SET payload=jsonb_set(payload,'{track_id}',to_jsonb($2::text)) WHERE aggregate_id=$1 AND event_type=$3 AND created_at=(SELECT max(created_at) FROM outbox_events WHERE aggregate_id=$1 AND event_type=$3)", pid, tid, event)
	return e
}
func value(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
func trimPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := strings.TrimSpace(*p)
	return &v
}
