package catalog

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"
)

type fakeStore struct {
	tracks []Track
	err    error
}

func (f fakeStore) SearchTracks(context.Context, string, string, string, string, int, string) ([]Track, int, string, error) {
	return f.tracks, len(f.tracks), "", f.err
}
func (f fakeStore) Track(context.Context, string) (Track, error)   { return Track{}, f.err }
func (f fakeStore) Album(context.Context, string) (Album, error)   { return Album{}, f.err }
func (f fakeStore) Artist(context.Context, string) (Artist, error) { return Artist{}, f.err }

func TestSearchRejectsInvalidPageSize(t *testing.T) {
	h := Handler{Store: fakeStore{}}
	r := httptest.NewRequest("GET", "/tracks?limit=101", nil)
	w := httptest.NewRecorder()
	h.Routes().ServeHTTP(w, r)
	if w.Code != 400 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestDetailMapsMissingResourceTo404(t *testing.T) {
	h := Handler{Store: fakeStore{err: ErrNotFound}}
	r := httptest.NewRequest("GET", "/tracks/unknown", nil)
	w := httptest.NewRecorder()
	h.Routes().ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatalf("status=%d", w.Code)
	}
}

func TestDetailHidesInternalError(t *testing.T) {
	h := Handler{Store: fakeStore{err: errors.New("sensitive db detail")}}
	r := httptest.NewRequest("GET", "/tracks/unknown", nil)
	w := httptest.NewRecorder()
	h.Routes().ServeHTTP(w, r)
	if w.Code != 500 {
		t.Fatalf("status=%d", w.Code)
	}
	if w.Body.String() == "sensitive db detail" {
		t.Fatal("internal error leaked")
	}
}

func TestCursorEncodingRoundTripAndRejectsMalformed(t *testing.T) {
	p := cursorPosition{Title: "a title", ID: "92adfa77-ae4d-4d4d-a2c9-fc7b8c9f1a30"}
	raw := encodeCursor(p)
	got, err := decodeCursor(raw)
	if err != nil || got != p {
		t.Fatalf("got=%+v err=%v", got, err)
	}
	if _, err = decodeCursor("not-base64!"); err == nil {
		t.Fatal("expected malformed cursor error")
	}
	encoded, _ := json.Marshal(cursorPosition{Title: "x", ID: "bad"})
	if _, err = decodeCursor(base64.RawURLEncoding.EncodeToString(encoded)); err == nil {
		t.Fatal("expected invalid UUID error")
	}
}
