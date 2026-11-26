-- name: SearchTracks :many
SELECT t.id::text AS id, t.title, t.artist_id::text AS artist_id, a.name AS artist,
       t.album_id::text AS album_id, al.title AS album, t.genre, t.duration_seconds,
       t.explicit, t.created_at::text AS created_at
FROM tracks t
JOIN artists a ON a.id=t.artist_id
JOIN albums al ON al.id=t.album_id
WHERE (sqlc.arg('query')::text = '' OR
       t.search_document @@ plainto_tsquery('simple', sqlc.arg('query')))
  AND (sqlc.arg('artist_id')::text = '' OR t.artist_id::text=sqlc.arg('artist_id'))
  AND (sqlc.arg('album_id')::text = '' OR t.album_id::text=sqlc.arg('album_id'))
  AND (sqlc.arg('genre')::text = '' OR lower(t.genre)=lower(sqlc.arg('genre')))
  AND (sqlc.arg('cursor_id')::uuid='00000000-0000-0000-0000-000000000000' OR (t.title,t.id)>(sqlc.arg('cursor_title')::text,sqlc.arg('cursor_id')::uuid))
ORDER BY t.title,t.id LIMIT sqlc.arg('page_size');

-- name: CountTracks :one
SELECT count(*)::bigint
FROM tracks t
WHERE (sqlc.arg('query')::text = '' OR
       t.search_document @@ plainto_tsquery('simple', sqlc.arg('query')))
  AND (sqlc.arg('artist_id')::text = '' OR t.artist_id::text=sqlc.arg('artist_id'))
  AND (sqlc.arg('album_id')::text = '' OR t.album_id::text=sqlc.arg('album_id'))
  AND (sqlc.arg('genre')::text = '' OR lower(t.genre)=lower(sqlc.arg('genre')));

-- name: GetTrack :one
SELECT t.id::text AS id,t.title,t.artist_id::text AS artist_id,a.name AS artist,
       t.album_id::text AS album_id,al.title AS album,t.genre,t.duration_seconds,
       t.explicit,t.created_at::text AS created_at
FROM tracks t JOIN artists a ON a.id=t.artist_id JOIN albums al ON al.id=t.album_id
WHERE t.id=$1;

-- name: GetAlbum :one
SELECT al.id::text AS id,al.artist_id::text AS artist_id,ar.name AS artist,al.title,
       al.release_date::text AS release_date,al.genre,al.created_at::text AS created_at
FROM albums al JOIN artists ar ON ar.id=al.artist_id WHERE al.id=$1;

-- name: GetArtist :one
SELECT id::text AS id,name,biography,created_at::text AS created_at FROM artists WHERE id=$1;
