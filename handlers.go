package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Handlers. All endpoints are read-only except POST /api/sync and
// POST /api/import, which only fetch/import bid data — nothing ever
// submits a bid, sends an email, or spends money.

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg, "status": status})
}

// withCORS allows the Vue dev server / any dashboard origin to call
// the API. The API carries no credentials, so a permissive CORS
// policy is appropriate here.
func withCORS(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next(w, r)
	}
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", withCORS(s.handleHealth))
	mux.HandleFunc("/api/bids", withCORS(s.handleBids))
	mux.HandleFunc("/api/bids/", withCORS(s.handleBidByID))
	mux.HandleFunc("/api/businesses", withCORS(s.handleBusinesses))
	mux.HandleFunc("/api/matched", withCORS(s.handleMatched))
	mux.HandleFunc("/api/deadlines", withCORS(s.handleDeadlines))
	mux.HandleFunc("/api/sync", withCORS(s.handleSync))
	mux.HandleFunc("/api/import", withCORS(s.handleImport))
	mux.HandleFunc("/api/ai/summary/", withCORS(s.handleAISummary))
	mux.HandleFunc("/api/ai/risks/", withCORS(s.handleAIRisks))
	mux.HandleFunc("/api/ai/draft/", withCORS(s.handleAIDraft))
	mux.HandleFunc("/api/sources", withCORS(s.handleSources))
	// Serve the built Vue frontend when it exists (frontend/dist).
	mux.Handle("/", http.FileServer(http.Dir("frontend/dist")))
	return mux
}

func (s *Server) staleFields() (bool, string) { return s.isStale() }

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	stale, lastSync := s.staleFields()
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok", "bids": s.store.Count(),
		"businesses": len(s.businesses),
		"stale":      stale, "last_sync": lastSync,
		"ai_provider":  s.cfg.AI.Provider,
		"ai_model":     s.cfg.AI.Model,
		"ai_base_url":  s.cfg.AI.BaseURL,
		"sync_enabled": s.cfg.SyncEnabled,
	})
}

func (s *Server) handleBids(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	stale, lastSync := s.staleFields()
	bids := s.store.All()
	if bids == nil {
		bids = []Bid{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bids": bids, "count": len(bids), "stale": stale, "last_sync": lastSync,
	})
}

func (s *Server) handleBidByID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/bids/")
	id = strings.Trim(id, "/")
	if id == "" {
		writeError(w, http.StatusBadRequest, "missing bid id")
		return
	}
	b, ok := s.store.Get(id)
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("no bid with id %q", id))
		return
	}
	stale, lastSync := s.staleFields()
	writeJSON(w, http.StatusOK, map[string]any{"bid": b, "stale": stale, "last_sync": lastSync})
}

func (s *Server) handleBusinesses(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"businesses": s.businesses, "count": len(s.businesses)})
}

func (s *Server) findBusiness(id string) (Business, bool) {
	if id == "" {
		return s.businesses[0], true
	}
	for _, b := range s.businesses {
		if b.ID == id {
			return b, true
		}
	}
	return Business{}, false
}

func (s *Server) handleMatched(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	biz, ok := s.findBusiness(r.URL.Query().Get("business"))
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("no business with id %q", r.URL.Query().Get("business")))
		return
	}
	now := time.Now()
	matched := Match(s.store.All(), biz, now)
	stale, lastSync := s.staleFields()
	writeJSON(w, http.StatusOK, map[string]any{
		"business": biz, "matched": matched, "count": len(matched),
		"stale": stale, "last_sync": lastSync,
	})
}

func (s *Server) handleDeadlines(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	days := 14
	if raw := r.URL.Query().Get("days"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "days must be a non-negative integer")
			return
		}
		days = n
	}
	now := time.Now()
	cutoff := now.Add(time.Duration(days) * 24 * time.Hour)
	var out []Bid
	for _, b := range s.store.All() {
		due := b.DueTime()
		if due.IsZero() {
			continue
		}
		if due.After(cutoff) {
			continue
		}
		// Include overdue bids too (they need attention), earliest first.
		out = append(out, b)
	}
	if out == nil {
		out = []Bid{}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].DueTime().Before(out[j].DueTime()) })
	stale, lastSync := s.staleFields()
	writeJSON(w, http.StatusOK, map[string]any{
		"bids": out, "count": len(out), "days": days,
		"stale": stale, "last_sync": lastSync,
	})
}

func (s *Server) handleSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed — use POST /api/sync")
		return
	}
	st, err := s.syncLaPAC()
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error": fmt.Sprintf("LaPAC sync failed: %v", err),
			"sync":  st,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sync": st})
}

func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed — use POST /api/import")
		return
	}
	var payload struct {
		Bids []Bid `json:"bids"`
	}
	// Accept either a bare array or {"bids": [...]}.
	raw, err := readBody(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("read request body: %v", err))
		return
	}
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal(raw, &payload.Bids); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("parse import JSON: %v", err))
			return
		}
	} else {
		if err := json.Unmarshal(raw, &payload); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("parse import JSON: %v", err))
			return
		}
	}
	if len(payload.Bids) == 0 {
		writeError(w, http.StatusBadRequest, "import JSON contains no bids")
		return
	}
	for i, b := range payload.Bids {
		if strings.TrimSpace(b.ID) == "" {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("import bid %d has an empty id", i))
			return
		}
		if strings.TrimSpace(b.Title) == "" {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("import bid %q has an empty title", b.ID))
			return
		}
		if strings.TrimSpace(b.Due) != "" {
			if _, err := time.Parse(time.RFC3339, b.Due); err != nil {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("import bid %q has an unparseable due date %q (use RFC3339)", b.ID, b.Due))
				return
			}
		}
		if strings.TrimSpace(b.Status) == "" {
			payload.Bids[i].Status = "target"
		}
	}
	added, skipped, err := s.store.AddMany(payload.Bids)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("import failed: %v", err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"added": added, "skipped": skipped, "received": len(payload.Bids),
		"note": "imported bids are merged only; existing entries are never overwritten",
	})
}

func readBody(r *http.Request) ([]byte, error) {
	defer r.Body.Close()
	const maxImport = 10 << 20
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxImport+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxImport {
		return nil, fmt.Errorf("import body exceeds 10 MB")
	}
	return raw, nil
}

// Source describes one portal's coverage honestly.
type Source struct {
	Portal   string `json:"portal"`
	Live     bool   `json:"live"`
	Method   string `json:"method"`
	Needs    string `json:"needs"`
	Coverage string `json:"coverage"`
}

func (s *Server) handleSources(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sources": []Source{
		{Portal: "LaPAC", Live: true, Method: "live via POST /api/sync and the background sync loop", Needs: "nothing — public, no login", Coverage: "Louisiana state, parish, city, and university open solicitations"},
		{Portal: "BidNet Direct", Live: false, Method: "import-only via POST /api/import of an ops-shape JSON file", Needs: "a logged-in BidNet Direct account; no live fetch is attempted and no credentials are stored", Coverage: "Louisiana Purchasing Group and other BidNet agencies, via manual export/import"},
		{Portal: "BidExpress", Live: false, Method: "import-only via POST /api/import of an ops-shape JSON file", Needs: "a logged-in BidExpress vendor account; no live fetch is attempted and no credentials are stored", Coverage: "agency bids posted on BidExpress, via manual export/import"},
		{Portal: "Source Louisiana / SupplierOne", Live: false, Method: "import-only via POST /api/import of an ops-shape JSON file", Needs: "a logged-in Source Louisiana (SupplierOne) account; no live fetch is attempted and no credentials are stored", Coverage: "Louisiana supplier-network bids, via manual export/import"},
	}})
}

func (s *Server) aiBidID(r *http.Request, prefix string) (Bid, bool, string) {
	id := strings.TrimPrefix(r.URL.Path, prefix)
	id = strings.Trim(id, "/")
	if id == "" {
		return Bid{}, false, ""
	}
	b, ok := s.store.Get(id)
	return b, ok, id
}

func (s *Server) handleAISummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	b, ok, id := s.aiBidID(r, "/api/ai/summary/")
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("no bid with id %q", id))
		return
	}
	res, text, bl, docFound, docPath := s.ai.Summary(b, time.Now(), s.cfg.OpsRoot)
	writeJSON(w, http.StatusOK, map[string]any{
		"label": res.Label, "provider": res.Provider, "mode": res.Mode,
		"notice": res.Notice, "enhanced": res.Enhanced,
		"bid_id": b.ID, "summary": text, "blockers": bl,
		"doc_found": docFound, "doc_path": docPath,
	})
}

func (s *Server) handleAIRisks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	b, ok, id := s.aiBidID(r, "/api/ai/risks/")
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("no bid with id %q", id))
		return
	}
	risks := Risks(b, time.Now())
	writeJSON(w, http.StatusOK, map[string]any{
		"label": ReviewLabel, "provider": "rules-based",
		"mode":   "Mode: rules-based risk flags against the within-spec rule (no AI provider needed)",
		"bid_id": b.ID, "risks": risks, "count": len(risks),
	})
}

func (s *Server) handleAIDraft(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	b, ok, id := s.aiBidID(r, "/api/ai/draft/")
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("no bid with id %q", id))
		return
	}
	res, text := s.ai.Draft(b, time.Now())
	writeJSON(w, http.StatusOK, map[string]any{
		"label": res.Label, "provider": res.Provider, "mode": res.Mode,
		"notice": res.Notice, "enhanced": res.Enhanced,
		"bid_id": b.ID, "draft": text,
		"subject": fmt.Sprintf("Quote request — %s %s", b.ID, b.Title),
	})
}
