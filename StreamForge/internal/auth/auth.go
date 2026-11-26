package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"StreamForge/internal/platform/httpx"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/argon2"
)

var ErrInvalidCredentials = errors.New("invalid credentials")
var ErrRefreshReplay = errors.New("refresh token replay")
var ErrInvalidRegistration = errors.New("email or password does not meet requirements")
var ErrEmailRegistered = errors.New("email already registered")

type Config struct {
	SigningKey            []byte
	Issuer, Audience      string
	AccessTTL, RefreshTTL time.Duration
}
type Service struct {
	db  *pgxpool.Pool
	cfg Config
}

func New(db *pgxpool.Pool, cfg Config) *Service { return &Service{db: db, cfg: cfg} }

type TokenPair struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
}
type claims struct {
	Subject  string `json:"sub"`
	Issuer   string `json:"iss"`
	Audience string `json:"aud"`
	Expires  int64  `json:"exp"`
	Issued   int64  `json:"iat"`
}

func hashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	sum := argon2.IDKey([]byte(password), salt, 2, 64*1024, 2, 32)
	return fmt.Sprintf("$argon2id$v=19$m=65536,t=2,p=2$%s$%s", base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(sum)), nil
}
func verifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" || parts[2] != "v=19" {
		return false
	}
	salt, e1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, e2 := base64.RawStdEncoding.DecodeString(parts[5])
	if e1 != nil || e2 != nil || len(salt) < 16 || len(want) != 32 {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, 2, 64*1024, 2, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}
func (s *Service) issue(userID string) (TokenPair, string, error) {
	now := time.Now().UTC()
	c := claims{Subject: userID, Issuer: s.cfg.Issuer, Audience: s.cfg.Audience, Issued: now.Unix(), Expires: now.Add(s.cfg.AccessTTL).Unix()}
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	body, e := json.Marshal(c)
	if e != nil {
		return TokenPair{}, "", e
	}
	body64 := base64.RawURLEncoding.EncodeToString(body)
	unsigned := header + "." + body64
	signature := hmacSHA256(s.cfg.SigningKey, []byte(unsigned))
	access := unsigned + "." + base64.RawURLEncoding.EncodeToString(signature)
	refresh := make([]byte, 32)
	if _, e = rand.Read(refresh); e != nil {
		return TokenPair{}, "", e
	}
	token := base64.RawURLEncoding.EncodeToString(refresh)
	return TokenPair{AccessToken: access, RefreshToken: token, TokenType: "Bearer", ExpiresIn: int64(s.cfg.AccessTTL.Seconds())}, token, nil
}
func hmacSHA256(key, data []byte) []byte {
	h := hmac.New(sha256.New, key)
	_, _ = h.Write(data)
	return h.Sum(nil)
}

func (s *Service) Register(ctx context.Context, email, password string) (TokenPair, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if !validEmail(email) || len(password) < 12 || len(password) > 256 {
		return TokenPair{}, ErrInvalidRegistration
	}
	hash, err := hashPassword(password)
	if err != nil {
		return TokenPair{}, fmt.Errorf("hash password: %w", err)
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return TokenPair{}, fmt.Errorf("begin registration: %w", err)
	}
	defer tx.Rollback(ctx)
	var id string
	err = tx.QueryRow(ctx, "INSERT INTO users(email,password_hash) VALUES($1,$2) RETURNING id::text", email, hash).Scan(&id)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return TokenPair{}, ErrEmailRegistered
		}
		return TokenPair{}, fmt.Errorf("insert user: %w", err)
	}
	_, err = tx.Exec(ctx, "INSERT INTO subscriptions(user_id,tier,status) VALUES($1,'free','active')", id)
	if err != nil {
		return TokenPair{}, fmt.Errorf("create free subscription: %w", err)
	}
	pair, refresh, err := s.issue(id)
	if err != nil {
		return TokenPair{}, fmt.Errorf("issue token pair: %w", err)
	}
	digest := sha256.Sum256([]byte(refresh))
	_, err = tx.Exec(ctx, "INSERT INTO refresh_tokens(user_id,token_hash,expires_at) VALUES($1,$2,$3)", id, digest[:], time.Now().Add(s.cfg.RefreshTTL))
	if err != nil {
		return TokenPair{}, fmt.Errorf("insert refresh token: %w", err)
	}
	_, err = tx.Exec(ctx, "INSERT INTO outbox_events(event_type,aggregate_id,payload) VALUES('UserRegistered',$1,jsonb_build_object('user_id',$2::text))", id, id)
	if err != nil {
		return TokenPair{}, fmt.Errorf("insert registration event: %w", err)
	}
	_, err = tx.Exec(ctx, "INSERT INTO audit_log(user_id,action,resource_type,resource_id) VALUES($1,'user.registered','user',$1)", id)
	if err != nil {
		return TokenPair{}, fmt.Errorf("insert audit record: %w", err)
	}
	if err = tx.Commit(ctx); err != nil {
		return TokenPair{}, fmt.Errorf("commit registration: %w", err)
	}
	return pair, nil
}
func (s *Service) Login(ctx context.Context, email, password string) (TokenPair, error) {
	var id, hash string
	err := s.db.QueryRow(ctx, "SELECT id::text,password_hash FROM users WHERE email=$1", strings.ToLower(strings.TrimSpace(email))).Scan(&id, &hash)
	if err != nil || !verifyPassword(hash, password) {
		return TokenPair{}, ErrInvalidCredentials
	}
	return s.newRefreshSession(ctx, id)
}
func (s *Service) newRefreshSession(ctx context.Context, id string) (TokenPair, error) {
	pair, refresh, err := s.issue(id)
	if err != nil {
		return TokenPair{}, err
	}
	digest := sha256.Sum256([]byte(refresh))
	_, err = s.db.Exec(ctx, "INSERT INTO refresh_tokens(user_id,token_hash,expires_at) VALUES($1,$2,$3)", id, digest[:], time.Now().Add(s.cfg.RefreshTTL))
	return pair, err
}
func (s *Service) Refresh(ctx context.Context, token string) (TokenPair, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(decoded) != 32 {
		return TokenPair{}, ErrInvalidCredentials
	}
	digest := sha256.Sum256([]byte(token))
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return TokenPair{}, err
	}
	defer tx.Rollback(ctx)
	var id string
	var expires time.Time
	var revoked *time.Time
	err = tx.QueryRow(ctx, "SELECT user_id::text,expires_at,revoked_at FROM refresh_tokens WHERE token_hash=$1 FOR UPDATE", digest[:]).Scan(&id, &expires, &revoked)
	if errors.Is(err, pgx.ErrNoRows) {
		return TokenPair{}, ErrInvalidCredentials
	}
	if err != nil {
		return TokenPair{}, err
	}
	if revoked != nil {
		_, e := tx.Exec(ctx, "UPDATE refresh_tokens SET revoked_at=COALESCE(revoked_at,now()) WHERE user_id=$1", id)
		if e != nil {
			return TokenPair{}, e
		}
		if e = tx.Commit(ctx); e != nil {
			return TokenPair{}, e
		}
		return TokenPair{}, ErrRefreshReplay
	}
	if !expires.After(time.Now()) {
		return TokenPair{}, ErrInvalidCredentials
	}
	pair, next, err := s.issue(id)
	if err != nil {
		return TokenPair{}, err
	}
	nextHash := sha256.Sum256([]byte(next))
	var nextID string
	err = tx.QueryRow(ctx, "INSERT INTO refresh_tokens(user_id,token_hash,expires_at) VALUES($1,$2,$3) RETURNING id::text", id, nextHash[:], time.Now().Add(s.cfg.RefreshTTL)).Scan(&nextID)
	if err != nil {
		return TokenPair{}, err
	}
	_, err = tx.Exec(ctx, "UPDATE refresh_tokens SET revoked_at=now(),replaced_by=$2 WHERE token_hash=$1", digest[:], nextID)
	if err != nil {
		return TokenPair{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return TokenPair{}, err
	}
	return pair, nil
}
func (s *Service) Logout(ctx context.Context, token string) error {
	digest := sha256.Sum256([]byte(token))
	_, err := s.db.Exec(ctx, "UPDATE refresh_tokens SET revoked_at=COALESCE(revoked_at,now()) WHERE token_hash=$1", digest[:])
	return err
}
func (s *Service) ValidateAccess(token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", ErrInvalidCredentials
	}
	head, e := base64.RawURLEncoding.DecodeString(parts[0])
	if e != nil || string(head) != `{"alg":"HS256","typ":"JWT"}` {
		return "", ErrInvalidCredentials
	}
	got, e := base64.RawURLEncoding.DecodeString(parts[2])
	if e != nil {
		return "", ErrInvalidCredentials
	}
	want := hmacSHA256(s.cfg.SigningKey, []byte(parts[0]+"."+parts[1]))
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return "", ErrInvalidCredentials
	}
	payload, e := base64.RawURLEncoding.DecodeString(parts[1])
	if e != nil {
		return "", ErrInvalidCredentials
	}
	var c claims
	if json.Unmarshal(payload, &c) != nil || c.Subject == "" || c.Issuer != s.cfg.Issuer || c.Audience != s.cfg.Audience || c.Expires <= time.Now().Unix() {
		return "", ErrInvalidCredentials
	}
	return c.Subject, nil
}
func validEmail(email string) bool {
	at := strings.LastIndexByte(email, '@')
	return at > 0 && at < len(email)-3 && len(email) <= 254 && !strings.ContainsAny(email, " \t\r\n")
}

type userKey struct{}

func UserID(ctx context.Context) string { id, _ := ctx.Value(userKey{}).(string); return id }
func (s *Service) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") {
			httpx.WriteError(w, 401, "unauthorized", "authentication required")
			return
		}
		id, err := s.ValidateAccess(strings.TrimPrefix(header, "Bearer "))
		if err != nil {
			httpx.WriteError(w, 401, "unauthorized", "invalid access token")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, id)))
	})
}

type Handler struct{ service *Service }

func NewHandler(s *Service) *Handler { return &Handler{service: s} }
func (h *Handler) Routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("POST /register", h.register)
	m.HandleFunc("POST /login", h.login)
	m.HandleFunc("POST /refresh", h.refresh)
	m.HandleFunc("POST /logout", h.logout)
	return m
}
func (h *Handler) RegisterRoutes(r chi.Router, rateLimit func(http.Handler) http.Handler) {
	r.With(rateLimit).Post("/v1/auth/register", h.register)
	r.With(rateLimit).Post("/v1/auth/login", h.login)
	r.With(rateLimit).Post("/v1/auth/refresh", h.refresh)
	r.With(rateLimit).Post("/v1/auth/logout", h.logout)
}

type credentials struct {
	Email        string `json:"email"`
	Password     string `json:"password"`
	RefreshToken string `json:"refresh_token"`
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if d.Decode(v) != nil {
		httpx.WriteError(w, 400, "invalid_request", "invalid JSON request")
		return false
	}
	return true
}
func (h *Handler) register(w http.ResponseWriter, r *http.Request) {
	var in credentials
	if !decode(w, r, &in) {
		return
	}
	pair, e := h.service.Register(r.Context(), in.Email, in.Password)
	if e != nil {
		if errors.Is(e, ErrInvalidRegistration) {
			httpx.WriteError(w, 400, "invalid_registration", "email or password does not meet requirements")
			return
		}
		if errors.Is(e, ErrEmailRegistered) {
			httpx.WriteError(w, 409, "email_registered", "email is already registered")
			return
		}
		slog.Error("registration database operation failed", "request_id", r.Context().Value(httpx.RequestIDKey), "operation", errorOperation(e), "sql_state", sqlState(e))
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	httpx.WriteJSON(w, 201, pair)
}
func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return "unknown"
}
func errorOperation(err error) string {
	message := err.Error()
	if i := strings.IndexByte(message, ':'); i > 0 {
		return message[:i]
	}
	return "registration"
}
func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	var in credentials
	if !decode(w, r, &in) {
		return
	}
	pair, e := h.service.Login(r.Context(), in.Email, in.Password)
	if e != nil {
		httpx.WriteError(w, 401, "invalid_credentials", "email or password is incorrect")
		return
	}
	httpx.WriteJSON(w, 200, pair)
}
func (h *Handler) refresh(w http.ResponseWriter, r *http.Request) {
	var in credentials
	if !decode(w, r, &in) {
		return
	}
	pair, e := h.service.Refresh(r.Context(), in.RefreshToken)
	if e != nil {
		httpx.WriteError(w, 401, "invalid_refresh_token", "refresh token is invalid or expired")
		return
	}
	httpx.WriteJSON(w, 200, pair)
}
func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	var in credentials
	if !decode(w, r, &in) {
		return
	}
	if in.RefreshToken == "" {
		httpx.WriteError(w, 400, "invalid_request", "refresh_token is required")
		return
	}
	if e := h.service.Logout(r.Context(), in.RefreshToken); e != nil {
		httpx.WriteError(w, 500, "internal_error", "request failed")
		return
	}
	w.WriteHeader(204)
}
