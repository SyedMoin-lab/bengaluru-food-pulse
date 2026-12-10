package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"food-pulse/api/internal/db"
	"food-pulse/api/internal/model"
)

var kindsByPlatform = map[string][]string{
	string(model.YouTube):   {model.KindChannel, model.KindQuery},
	string(model.Instagram): {model.KindIGAccount, model.KindHashtag},
	string(model.Reddit):    {model.KindSubreddit},
}

func validKind(platform, kind string) bool {
	for _, k := range kindsByPlatform[platform] {
		if k == kind {
			return true
		}
	}
	return false
}

// GET /api/targets?platform=&enabled=true
func (s *Server) handleListTargets(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	platform := q.Get("platform")
	if platform != "" {
		if _, ok := kindsByPlatform[platform]; !ok {
			writeValidation(w, []FieldError{{"platform", "must be youtube, instagram or reddit"}})
			return
		}
	}
	ts, err := db.ListTargets(r.Context(), s.Pool, db.TargetFilter{Platform: platform, EnabledOnly: q.Get("enabled") == "true"})
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	if ts == nil {
		ts = []model.Target{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"targets": ts})
}

type createTargetBody struct {
	Platform    string `json:"platform"`
	Kind        string `json:"kind"`
	Value       string `json:"value"`
	RegionID    *int64 `json:"region_id"`
	Enabled     *bool  `json:"enabled"`
	Cadence     string `json:"cadence"`
	BudgetItems *int   `json:"budget_items"`
	BudgetPages *int   `json:"budget_pages"`
}

func validateBudgets(items, pages *int) []FieldError {
	var errs []FieldError
	if items != nil && (*items < 1 || *items > 10000) {
		errs = append(errs, FieldError{"budget_items", "must be between 1 and 10000"})
	}
	if pages != nil && (*pages < 1 || *pages > 100) {
		errs = append(errs, FieldError{"budget_pages", "must be between 1 and 100"})
	}
	return errs
}

// POST /api/targets: 201 when created, 200 when the (platform, kind, value)
// already exists (the existing row is returned unchanged).
func (s *Server) handleCreateTarget(w http.ResponseWriter, r *http.Request) {
	var b createTargetBody
	if err := decodeJSON(r, &b); err != nil {
		writeDecodeError(w, err)
		return
	}
	b.Value = strings.TrimSpace(b.Value)
	var errs []FieldError
	if _, ok := kindsByPlatform[b.Platform]; !ok {
		errs = append(errs, FieldError{"platform", "must be youtube, instagram or reddit"})
	} else if !validKind(b.Platform, b.Kind) {
		errs = append(errs, FieldError{"kind", "must be one of " + strings.Join(kindsByPlatform[b.Platform], ", ") + " for " + b.Platform})
	}
	if b.Value == "" {
		errs = append(errs, FieldError{"value", "required"})
	}
	if b.Platform == string(model.Reddit) {
		b.Value = normalizeSubreddit(b.Value)
	}
	errs = append(errs, validateBudgets(b.BudgetItems, b.BudgetPages)...)
	if b.RegionID != nil {
		if ok, err := db.RegionExists(r.Context(), s.Pool, *b.RegionID); err != nil {
			s.writeDBError(w, r, err)
			return
		} else if !ok {
			errs = append(errs, FieldError{"region_id", "unknown region"})
		}
	}
	if len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	t, created, err := db.CreateTarget(r.Context(), s.Pool, db.NewTarget{
		Platform: b.Platform, Kind: b.Kind, Value: b.Value, RegionID: b.RegionID, Enabled: b.Enabled,
		Cadence: b.Cadence, BudgetItems: b.BudgetItems, BudgetPages: b.BudgetPages,
	})
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
		s.Log.Info("target created", "target_id", t.ID, "platform", t.Platform, "kind", t.Kind)
	}
	writeJSON(w, status, map[string]any{"target": t, "created": created})
}

type patchTargetBody struct {
	RegionID    json.RawMessage `json:"region_id"` // number, or null to clear
	Enabled     *bool           `json:"enabled"`
	Cadence     *string         `json:"cadence"`
	BudgetItems *int            `json:"budget_items"`
	BudgetPages *int            `json:"budget_pages"`
}

// PATCH /api/targets/{id}
func (s *Server) handlePatchTarget(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid target id")
		return
	}
	var b patchTargetBody
	if err := decodeJSON(r, &b); err != nil {
		writeDecodeError(w, err)
		return
	}
	p := db.TargetPatch{Enabled: b.Enabled, BudgetItems: b.BudgetItems, BudgetPages: b.BudgetPages}
	errs := validateBudgets(b.BudgetItems, b.BudgetPages)
	if b.Cadence != nil {
		c := strings.TrimSpace(*b.Cadence)
		if c == "" {
			errs = append(errs, FieldError{"cadence", "must not be empty"})
		}
		p.Cadence = &c
	}
	if len(b.RegionID) > 0 {
		if string(b.RegionID) == "null" {
			p.ClearRegion = true
		} else {
			var rid int64
			if err := json.Unmarshal(b.RegionID, &rid); err != nil || rid <= 0 {
				errs = append(errs, FieldError{"region_id", "must be a region id or null"})
			} else if ok, err := db.RegionExists(r.Context(), s.Pool, rid); err != nil {
				s.writeDBError(w, r, err)
				return
			} else if !ok {
				errs = append(errs, FieldError{"region_id", "unknown region"})
			} else {
				p.RegionID = &rid
			}
		}
	}
	if len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	t, err := db.PatchTarget(r.Context(), s.Pool, id, p)
	if err != nil {
		s.writeDBError(w, r, err)
		return
	}
	s.Log.Info("target updated", "target_id", t.ID, "platform", t.Platform, "enabled", t.Enabled)
	writeJSON(w, http.StatusOK, map[string]any{"target": t})
}

// normalizeSubreddit strips r/ and /r/ prefixes and lowercases.
func normalizeSubreddit(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "/")
	if len(v) >= 2 && strings.EqualFold(v[:2], "r/") {
		v = v[2:]
	}
	return strings.ToLower(strings.Trim(v, "/ "))
}
