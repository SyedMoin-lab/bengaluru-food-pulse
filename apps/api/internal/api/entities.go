package api

import (
	"errors"
	"net/http"
	"slices"

	"github.com/jackc/pgx/v5"

	"bengaluru-food-pulse/api/internal/db"
	"bengaluru-food-pulse/api/internal/match"
)

var (
	restaurantStatuses = []string{"candidate", "approved", "rejected"}
	mentionMethods     = []string{"alias", "trigram", "claude", "manual"}
	reviewStatuses     = []string{"approved", "review", "hidden", "rejected"}
)

func pageParams(r *http.Request) (limit, offset int, errs []FieldError) {
	q := r.URL.Query()
	limit, err := intParam(q.Get("limit"), 50, 1, 200)
	if err != nil {
		errs = append(errs, FieldError{"limit", err.Error()})
	}
	offset, err = intParam(q.Get("offset"), 0, 0, 1_000_000)
	if err != nil {
		errs = append(errs, FieldError{"offset", err.Error()})
	}
	return limit, offset, errs
}

func nextOffset(n, limit, offset int) *int {
	if n < limit {
		return nil
	}
	v := offset + n
	return &v
}

// GET /api/restaurants?region=&status=&q=&include_merged=&limit=&offset=
func (s *Server) handleListRestaurants(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, offset, errs := pageParams(r)
	f := db.RestaurantFilter{Status: q.Get("status"), IncludeMerged: q.Get("include_merged") == "true", Limit: limit, Offset: offset}
	var fe *FieldError
	if f.RegionID, fe = idParam(q.Get("region"), "region"); fe != nil {
		errs = append(errs, *fe)
	}
	if f.Status != "" && !slices.Contains(restaurantStatuses, f.Status) {
		errs = append(errs, FieldError{"status", "must be candidate, approved or rejected"})
	}
	if len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	if qs := q.Get("q"); qs != "" {
		f.QNorm = match.NormalizeName(qs)
	}
	rs, err := db.ListRestaurants(r.Context(), s.Pool, f)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"restaurants": rs, "next_offset": nextOffset(len(rs), limit, offset)})
}

type patchRestaurantBody struct {
	Action string `json:"action"`
	Into   *int64 `json:"into"`
}

// PATCH /api/restaurants/{id} {action: approve|reject|merge, into?}
func (s *Server) handlePatchRestaurant(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid restaurant id")
		return
	}
	var b patchRestaurantBody
	if err := decodeJSON(r, &b); err != nil {
		writeDecodeError(w, err)
		return
	}
	ctx := r.Context()
	switch b.Action {
	case "approve", "reject":
		if b.Into != nil {
			writeValidation(w, []FieldError{{"into", "only valid with action merge"}})
			return
		}
		status := map[string]string{"approve": "approved", "reject": "rejected"}[b.Action]
		if err := db.SetRestaurantStatus(ctx, s.Pool, id, status); err != nil {
			s.writeDBError(w, r, err)
			return
		}
		rest, err := db.GetRestaurant(ctx, s.Pool, id, false)
		if err != nil {
			s.writeDBError(w, r, err)
			return
		}
		s.Log.Info("restaurant reviewed", "restaurant_id", id, "status", status)
		writeJSON(w, http.StatusOK, map[string]any{"restaurant": rest})
	case "merge":
		if b.Into == nil || *b.Into <= 0 {
			writeValidation(w, []FieldError{{"into", "required for merge: the restaurant id to merge into"}})
			return
		}
		if *b.Into == id {
			writeValidation(w, []FieldError{{"into", "cannot merge a restaurant into itself"}})
			return
		}
		s.mergeRestaurant(w, r, id, *b.Into)
	default:
		writeValidation(w, []FieldError{{"action", "must be approve, reject or merge"}})
	}
}

var errMergeConflict = errors.New("merge conflict")

func (s *Server) mergeRestaurant(w http.ResponseWriter, r *http.Request, srcID, dstID int64) {
	ctx := r.Context()
	var moved, dropped int64
	var dst db.Restaurant
	var conflict string
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		// Lock in id order to avoid deadlocks between concurrent merges.
		first, second := min(srcID, dstID), max(srcID, dstID)
		a, err := db.GetRestaurant(ctx, tx, first, true)
		if err != nil {
			return err
		}
		b, err := db.GetRestaurant(ctx, tx, second, true)
		if err != nil {
			return err
		}
		src, d := a, b
		if src.ID != srcID {
			src, d = b, a
		}
		if src.MergedInto != nil {
			conflict = "restaurant is already merged"
			return errMergeConflict
		}
		if d.MergedInto != nil {
			conflict = "target restaurant is itself merged; merge into the surviving restaurant instead"
			return errMergeConflict
		}
		if moved, dropped, err = db.MergeRestaurant(ctx, tx, src, d); err != nil {
			return err
		}
		if _, err := match.RefreshRestaurant(ctx, tx, s.Cfg.Confidence, d.ID); err != nil {
			return err
		}
		if _, err := match.RefreshRestaurant(ctx, tx, s.Cfg.Confidence, src.ID); err != nil {
			return err
		}
		dst, err = db.GetRestaurant(ctx, tx, d.ID, false)
		return err
	})
	if errors.Is(err, errMergeConflict) {
		writeError(w, http.StatusConflict, conflict)
		return
	}
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	s.Log.Info("restaurant merged", "restaurant_id", srcID, "into", dstID, "mentions_moved", moved, "mentions_dropped", dropped)
	writeJSON(w, http.StatusOK, map[string]any{"restaurant": dst, "merged_id": srcID, "mentions_moved": moved, "mentions_dropped": dropped})
}

func (s *Server) mentionFilter(r *http.Request) (db.MentionFilter, []FieldError) {
	q := r.URL.Query()
	limit, offset, errs := pageParams(r)
	f := db.MentionFilter{Method: q.Get("method"), ReviewStatus: q.Get("review_status"), Limit: limit, Offset: offset}
	var fe *FieldError
	if f.RestaurantID, fe = idParam(q.Get("restaurant_id"), "restaurant_id"); fe != nil {
		errs = append(errs, *fe)
	}
	if f.ItemID, fe = idParam(q.Get("item_id"), "item_id"); fe != nil {
		errs = append(errs, *fe)
	}
	if f.MinConfidence, fe = floatParam(q.Get("min_confidence"), "min_confidence"); fe != nil {
		errs = append(errs, *fe)
	}
	if f.Method != "" && !slices.Contains(mentionMethods, f.Method) {
		errs = append(errs, FieldError{"method", "must be alias, trigram, claude or manual"})
	}
	if f.ReviewStatus != "" && !slices.Contains(reviewStatuses, f.ReviewStatus) {
		errs = append(errs, FieldError{"review_status", "must be approved, review, hidden or rejected"})
	}
	return f, errs
}

// GET /api/mentions?restaurant_id=&item_id=&method=&review_status=&min_confidence=&limit=&offset=
func (s *Server) handleListMentions(w http.ResponseWriter, r *http.Request) {
	f, errs := s.mentionFilter(r)
	if len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	ms, err := db.ListMentions(r.Context(), s.Pool, f)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"mentions": ms, "next_offset": nextOffset(len(ms), f.Limit, f.Offset)})
}

// GET /api/review-queue?limit=&offset=: mentions awaiting review, highest
// confidence first.
func (s *Server) handleReviewQueue(w http.ResponseWriter, r *http.Request) {
	limit, offset, errs := pageParams(r)
	if len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	ms, err := db.ListMentions(r.Context(), s.Pool, db.MentionFilter{ReviewStatus: "review", Limit: limit, Offset: offset})
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"mentions": ms, "next_offset": nextOffset(len(ms), limit, offset)})
}
