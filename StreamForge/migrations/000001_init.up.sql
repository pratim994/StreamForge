CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE users (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(), email text NOT NULL UNIQUE,
  password_hash text NOT NULL, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT users_email_format CHECK (position('@' in email) > 1)
);
CREATE TABLE refresh_tokens (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(), user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  token_hash bytea NOT NULL UNIQUE, expires_at timestamptz NOT NULL, revoked_at timestamptz,
  replaced_by uuid REFERENCES refresh_tokens(id), created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX refresh_tokens_user_idx ON refresh_tokens(user_id, expires_at);
CREATE TABLE artists (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(), name text NOT NULL UNIQUE, biography text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(), CHECK (length(name) BETWEEN 1 AND 200)
);
CREATE TABLE albums (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(), artist_id uuid NOT NULL REFERENCES artists(id), title text NOT NULL,
  release_date date NOT NULL, genre text NOT NULL, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE(artist_id,title), CHECK(length(title) BETWEEN 1 AND 250)
);
CREATE INDEX albums_artist_idx ON albums(artist_id, release_date DESC);
CREATE TABLE tracks (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(), album_id uuid NOT NULL REFERENCES albums(id), artist_id uuid NOT NULL REFERENCES artists(id),
  title text NOT NULL, genre text NOT NULL, duration_seconds integer NOT NULL CHECK(duration_seconds BETWEEN 1 AND 86400),
  explicit boolean NOT NULL DEFAULT false, premium_only boolean NOT NULL DEFAULT false,
  search_document tsvector GENERATED ALWAYS AS (to_tsvector('simple', title || ' ' || genre)) STORED,
  created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE(album_id,title), CHECK(length(title) BETWEEN 1 AND 250)
);
CREATE INDEX tracks_search_idx ON tracks USING GIN(search_document);
CREATE INDEX tracks_album_idx ON tracks(album_id,title,id);
CREATE INDEX tracks_artist_idx ON tracks(artist_id,title,id);
CREATE INDEX tracks_genre_idx ON tracks(genre);
CREATE TABLE subscriptions (
  user_id uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE, tier text NOT NULL DEFAULT 'free' CHECK(tier IN ('free','premium')),
  status text NOT NULL DEFAULT 'active' CHECK(status IN ('active','canceled','expired')), expires_at timestamptz,
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE playlists (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(), user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name text NOT NULL, description text NOT NULL DEFAULT '', version bigint NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK(length(name) BETWEEN 1 AND 100), UNIQUE(user_id,name)
);
CREATE INDEX playlists_owner_idx ON playlists(user_id,updated_at DESC,id);
CREATE TABLE playlist_tracks (
  playlist_id uuid NOT NULL REFERENCES playlists(id) ON DELETE CASCADE, track_id uuid NOT NULL REFERENCES tracks(id),
  position integer NOT NULL CHECK(position >= 0), added_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY(playlist_id,track_id), UNIQUE(playlist_id,position)
);
CREATE INDEX playlist_tracks_order_idx ON playlist_tracks(playlist_id,position);
CREATE TABLE user_library (
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE, track_id uuid NOT NULL REFERENCES tracks(id),
  added_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(user_id,track_id)
);
CREATE INDEX user_library_page_idx ON user_library(user_id,added_at DESC,track_id);
CREATE TABLE outbox_events (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(), event_type text NOT NULL, aggregate_id uuid NOT NULL,
  payload jsonb NOT NULL, status text NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','processing','delivered','failed')),
  attempts integer NOT NULL DEFAULT 0 CHECK(attempts >= 0), available_at timestamptz NOT NULL DEFAULT now(),
  locked_at timestamptz, delivered_at timestamptz, last_error text, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX outbox_pending_idx ON outbox_events(available_at,created_at) WHERE status IN ('pending','processing');
CREATE TABLE audit_log (
  id bigserial PRIMARY KEY, user_id uuid REFERENCES users(id) ON DELETE SET NULL, action text NOT NULL,
  resource_type text NOT NULL, resource_id uuid, metadata jsonb NOT NULL DEFAULT '{}', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_log_user_idx ON audit_log(user_id,created_at DESC);
