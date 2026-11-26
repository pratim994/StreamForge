package catalog

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"StreamForge/internal/database/dbgen"
	"StreamForge/internal/platform/httpx"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
)

var ErrNotFound = errors.New("not found")

type Track struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	ArtistID        string `json:"artist_id"`
	Artist          string `json:"artist"`
	AlbumID         string `json:"album_id"`
	Album           string `json:"album"`
	Genre           string `json:"genre"`
	DurationSeconds int    `json:"duration_seconds"`
	Explicit        bool   `json:"explicit"`
	CreatedAt       string `json:"created_at"`
}
type Artist struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Biography string `json:"biography"`
	CreatedAt string `json:"created_at"`
}
type Album struct {
	ID          string `json:"id"`
	ArtistID    string `json:"artist_id"`
	Artist      string `json:"artist"`
	Title       string `json:"title"`
	ReleaseDate string `json:"release_date"`
	Genre       string `json:"genre"`
	CreatedAt   string `json:"created_at"`
}
type Store interface {
	SearchTracks(context.Context, string, string, string, string, int, string) ([]Track, int, string, error)
	Track(context.Context, string) (Track, error)
	Album(context.Context, string) (Album, error)
	Artist(context.Context, string) (Artist, error)
}

// Repository uses sqlc-generated queries and keeps database details out of handlers.
type Repository struct{ Queries *dbgen.Queries }

func NewRepository(db dbgen.DBTX) Repository { return Repository{Queries: dbgen.New(db)} }

func (r Repository) SearchTracks(ctx context.Context, q, artist, album, genre string, limit int, cursor string) ([]Track, int, string, error) {
	ctx, span := otel.Tracer("streamforge/catalog").Start(ctx, "catalog.search_tracks")
	defer span.End()
	span.SetAttributes(attribute.Int("page.limit", limit))
	position, err := decodeCursor(cursor)
	if err != nil {
		return nil, 0, "", err
	}
	cursorID, _ := parseUUID("00000000-0000-0000-0000-000000000000")
	if position.ID != "" {
		cursorID, _ = parseUUID(position.ID)
	}
	params := dbgen.SearchTracksParams{Query: q, ArtistID: artist, AlbumID: album, Genre: genre, PageSize: int32(limit + 1), CursorID: cursorID, CursorTitle: position.Title}
	rows, err := r.Queries.SearchTracks(ctx, params)
	if err != nil {
		return nil, 0, "", err
	}
	count, err := r.Queries.CountTracks(ctx, dbgen.CountTracksParams{Query: q, ArtistID: artist, AlbumID: album, Genre: genre})
	if err != nil {
		return nil, 0, "", err
	}
	items := make([]Track, 0, len(rows))
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	for _, v := range rows {
		items = append(items, Track{ID: v.ID, Title: v.Title, ArtistID: v.ArtistID, Artist: v.Artist, AlbumID: v.AlbumID, Album: v.Album, Genre: v.Genre, DurationSeconds: int(v.DurationSeconds), Explicit: v.Explicit, CreatedAt: v.CreatedAt})
	}
	next := ""
	if hasMore && len(items) > 0 {
		next = encodeCursor(cursorPosition{Title: items[len(items)-1].Title, ID: items[len(items)-1].ID})
	}
	return items, int(count), next, nil
}

type cursorPosition struct {
	Title string `json:"t"`
	ID    string `json:"i"`
}

func encodeCursor(p cursorPosition) string {
	b, _ := json.Marshal(p)
	return base64.RawURLEncoding.EncodeToString(b)
}
func decodeCursor(raw string) (cursorPosition, error) {
	if raw == "" {
		return cursorPosition{}, nil
	}
	b, e := base64.RawURLEncoding.DecodeString(raw)
	if e != nil {
		return cursorPosition{}, e
	}
	var p cursorPosition
	e = json.Unmarshal(b, &p)
	if e == nil {
		_, e = parseUUID(p.ID)
	}
	return p, e
}

func parseUUID(id string) (pgtype.UUID, error) { var v pgtype.UUID; err := v.Scan(id); return v, err }
func (r Repository) Track(ctx context.Context, id string) (Track, error) {
	ctx, span := otel.Tracer("streamforge/catalog").Start(ctx, "catalog.get_track")
	defer span.End()
	uid, err := parseUUID(id)
	if err != nil {
		return Track{}, err
	}
	v, err := r.Queries.GetTrack(ctx, uid)
	if err != nil {
		return Track{}, notFound(err)
	}
	return Track{ID: v.ID, Title: v.Title, ArtistID: v.ArtistID, Artist: v.Artist, AlbumID: v.AlbumID, Album: v.Album, Genre: v.Genre, DurationSeconds: int(v.DurationSeconds), Explicit: v.Explicit, CreatedAt: v.CreatedAt}, nil
}
func (r Repository) Album(ctx context.Context, id string) (Album, error) {
	ctx, span := otel.Tracer("streamforge/catalog").Start(ctx, "catalog.get_album")
	defer span.End()
	uid, err := parseUUID(id)
	if err != nil {
		return Album{}, err
	}
	v, err := r.Queries.GetAlbum(ctx, uid)
	if err != nil {
		return Album{}, notFound(err)
	}
	return Album{ID: v.ID, ArtistID: v.ArtistID, Artist: v.Artist, Title: v.Title, ReleaseDate: v.ReleaseDate, Genre: v.Genre, CreatedAt: v.CreatedAt}, nil
}
func (r Repository) Artist(ctx context.Context, id string) (Artist, error) {
	ctx, span := otel.Tracer("streamforge/catalog").Start(ctx, "catalog.get_artist")
	defer span.End()
	uid, err := parseUUID(id)
	if err != nil {
		return Artist{}, err
	}
	v, err := r.Queries.GetArtist(ctx, uid)
	if err != nil {
		return Artist{}, notFound(err)
	}
	return Artist{ID: v.ID, Name: v.Name, Biography: v.Biography, CreatedAt: v.CreatedAt}, nil
}
func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

type Handler struct{ Store Store }

func (h Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /tracks", h.search)
	mux.HandleFunc("GET /tracks/{id}", h.track)
	mux.HandleFunc("GET /albums/{id}", h.album)
	mux.HandleFunc("GET /artists/{id}", h.artist)
	return mux
}
func (h Handler) RegisterRoutes(r chi.Router) {
	r.Get("/v1/catalog/tracks", h.search)
	r.Get("/v1/catalog/tracks/{id}", h.track)
	r.Get("/v1/catalog/albums/{id}", h.album)
	r.Get("/v1/catalog/artists/{id}", h.artist)
}
func (h Handler) search(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 50
	cursor := q.Get("cursor")
	var err error
	if q.Get("limit") != "" {
		limit, err = strconv.Atoi(q.Get("limit"))
	}
	if err != nil || limit < 1 || limit > 100 {
		httpx.WriteError(w, 400, "invalid_pagination", "limit must be 1..100")
		return
	}
	if _, err = decodeCursor(cursor); err != nil {
		httpx.WriteError(w, 400, "invalid_cursor", "cursor is invalid")
		return
	}
	items, total, next, err := h.Store.SearchTracks(r.Context(), q.Get("q"), q.Get("artist_id"), q.Get("album_id"), q.Get("genre"), limit, cursor)
	if err != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"items": items, "total": total, "limit": limit, "next_cursor": next})
}
func (h Handler) track(w http.ResponseWriter, r *http.Request) {
	v, e := h.Store.Track(r.Context(), r.PathValue("id"))
	writeResult(w, v, e)
}
func (h Handler) album(w http.ResponseWriter, r *http.Request) {
	v, e := h.Store.Album(r.Context(), r.PathValue("id"))
	writeResult(w, v, e)
}
func (h Handler) artist(w http.ResponseWriter, r *http.Request) {
	v, e := h.Store.Artist(r.Context(), r.PathValue("id"))
	writeResult(w, v, e)
}
func writeResult(w http.ResponseWriter, v any, e error) {
	if errors.Is(e, ErrNotFound) {
		httpx.WriteError(w, 404, "not_found", "resource not found")
		return
	}
	if e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	httpx.WriteJSON(w, 200, v)
}
