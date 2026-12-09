package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/match"
	"bengaluru-food-pulse/api/internal/model"
)

func floatParam(v, field string) (*float64, *FieldError) {
	if v == "" {
		return nil, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0 || f > 1 {
		return nil, &FieldError{field, "must be a number between 0 and 1"}
	}
	return &f, nil
}

func idParam(v, field string) (int64, *FieldError) {
	if v == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		return 0, &FieldError{field, "must be a positive integer"}
	}
	return n, nil
}

func encodeCursor(c *db.ItemCursor) *string {
	if c == nil {
		return nil
	}
	b, _ := json.Marshal(c)
	s := base64.RawURLEncoding.EncodeToString(b)
	return &s
}

func decodeCursor(s string) (*db.ItemCursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}
	var c db.ItemCursor
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, err
	}
	if c.ID <= 0 {
		return nil, errors.New("bad id")
	}
	if _, err := strconv.ParseFloat(c.Rank, 64); err != nil {
		return nil, errors.New("bad rank")
	}
	return &c, nil
}

// GET /api/items?platform=&region=&q=&min_confidence=&include_duplicates=&limit=&cursor=
func (s *Server) handleListItems(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var errs []FieldError
	f := db.ItemFilter{Platform: q.Get("platform"), Q: strings.TrimSpace(q.Get("q")), IncludeDuplicates: q.Get("include_duplicates") == "true"}
	if f.Platform != "" {
		if !model.ValidPlatform(f.Platform) {
			errs = append(errs, FieldError{"platform", "must be youtube, instagram or reddit"})
		}
	}
	var fe *FieldError
	if f.RegionID, fe = idParam(q.Get("region"), "region"); fe != nil {
		errs = append(errs, *fe)
	}
	if f.MinConfidence, fe = floatParam(q.Get("min_confidence"), "min_confidence"); fe != nil {
		errs = append(errs, *fe)
	}
	limit, err := intParam(q.Get("limit"), 50, 1, 200)
	if err != nil {
		errs = append(errs, FieldError{"limit", err.Error()})
	}
	f.Limit = limit
	if c := q.Get("cursor"); c != "" {
		if f.After, err = decodeCursor(c); err != nil {
			errs = append(errs, FieldError{"cursor", "invalid cursor"})
		}
	}
	if len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	items, next, err := db.ListItems(r.Context(), s.Pool, f)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": encodeCursor(next)})
}

// GET /api/items/{id}?view=structured|rendered|sources|raw
func (s *Server) handleGetItem(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid item id")
		return
	}
	view := r.URL.Query().Get("view")
	if view == "" {
		view = "structured"
	}
	ctx := r.Context()
	switch view {
	case "structured":
		d, err := db.GetItemDetail(ctx, s.Pool, id)
		if err != nil {
			s.writeDBError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"view": view, "item": d})
	case "rendered":
		d, err := db.GetItemDetail(ctx, s.Pool, id)
		if err != nil {
			s.writeDBError(w, r, err)
			return
		}
		spans, err := match.ItemHighlights(ctx, s.Pool, id)
		if err != nil {
			s.writeDBError(w, r, err)
			return
		}
		if spans == nil {
			spans = []match.Span{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"view": view, "item_id": id, "title": d.Title, "url": d.URL,
			"body_md": d.BodyMD, "body_md_bytes": len(d.BodyMD), "body_md_runes": utf8.RuneCountInString(d.BodyMD),
			"highlights": spans})
	case "sources":
		if ok, err := db.ItemExists(ctx, s.Pool, id); err != nil || !ok {
			if err == nil {
				err = db.ErrNotFound
			}
			s.writeDBError(w, r, err)
			return
		}
		srcs, err := db.ListItemSources(ctx, s.Pool, id)
		if err != nil {
			s.writeDBError(w, r, err)
			return
		}
		for i := range srcs {
			srcs[i].Label = "Source " + strconv.Itoa(i+1)
		}
		writeJSON(w, http.StatusOK, map[string]any{"view": view, "item_id": id, "sources": srcs})
	case "raw":
		if ok, err := db.ItemExists(ctx, s.Pool, id); err != nil || !ok {
			if err == nil {
				err = db.ErrNotFound
			}
			s.writeDBError(w, r, err)
			return
		}
		snapID, err := db.LatestItemSnapshotID(ctx, s.Pool, id)
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "no snapshot recorded for this item")
			return
		}
		if err != nil {
			s.writeDBError(w, r, err)
			return
		}
		snap, err := db.GetSnapshot(ctx, s.Pool, snapID)
		if err != nil {
			s.writeDBError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"view": view, "item_id": id, "snapshot": rawSnapshot(snap)})
	default:
		writeValidation(w, []FieldError{{"view", "must be structured, rendered, sources or raw"}})
	}
}

// rawSnapshot renders a snapshot body as JSON when it parses, else as text
// when it is valid UTF-8, else base64.
func rawSnapshot(s db.APISnapshot) map[string]any {
	out := map[string]any{"id": s.ID, "sha256": s.SHA256, "url": s.URL, "mime": s.Mime, "fetched_at": s.FetchedAt,
		"http_status": s.HTTPStatus, "size_bytes": len(s.Raw)}
	switch {
	case json.Valid(s.Raw):
		out["body_encoding"], out["body"] = "json", json.RawMessage(s.Raw)
	case utf8.Valid(s.Raw):
		out["body_encoding"], out["body"] = "text", string(s.Raw)
	default:
		out["body_encoding"], out["body"] = "base64", base64.StdEncoding.EncodeToString(s.Raw)
	}
	return out
}

// GET /api/snapshots/{id}
func (s *Server) handleGetSnapshot(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid snapshot id")
		return
	}
	snap, err := db.GetSnapshot(r.Context(), s.Pool, id)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rawSnapshot(snap))
}
