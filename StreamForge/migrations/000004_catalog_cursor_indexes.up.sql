-- Supports the stable global keyset order and case-insensitive genre equality.
CREATE INDEX tracks_title_id_idx ON tracks(title, id);
CREATE INDEX tracks_genre_lower_idx ON tracks(lower(genre));
