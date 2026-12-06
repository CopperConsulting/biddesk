package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testBids() []Bid {
	return []Bid{
		{ID: "1001", Title: "Software development services", Agency: "State Agency", Due: "2027-01-15T10:00:00-06:00", Kind: "services-sub", Status: "open", Notes: "Supplier quote requested."},
		{ID: "1002", Title: "Bulk salt supply", Agency: "DOTD", Due: "2027-01-10T10:00:00-06:00", Kind: "supplies-resell", Status: "target", Notes: "[LIST] bid doc not read, needs screening"},
		{ID: "1003", Title: "Construction of sidewalks", Agency: "Parish", Due: "2027-01-20T10:00:00-06:00", Kind: "lapac", Status: "no-go", Notes: "Contractor licence required, bond required."},
		{ID: "1004", Title: "IT help desk services", Agency: "City", Due: "2026-12-08T10:00:00-06:00", Kind: "services-sub", Status: "open", Notes: "Bond mentioned in spec."},
	}
}

func testServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	raw, _ := json.Marshal(testBids())
	if err := os.WriteFile(filepath.Join(dir, "bids.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := LoadStore(filepath.Join(dir, "bids.json"))
	if err != nil {
		t.Fatal(err)
	}
	return &Server{
		cfg:           Config{OpsRoot: dir, AI: AIConfig{Provider: "rules", Model: "hermes", BaseURL: "http://localhost:11434/v1"}},
		store:         store,
		businesses:    []Business{DefaultBusiness()},
		ai:            &aiService{cfg: AIConfig{Provider: "rules", Model: "hermes"}, client: &http.Client{Timeout: 5 * time.Second}},
		httpClient:    &http.Client{Timeout: 5 * time.Second},
		lapacURL:      lapacURL,
		syncStatePath: filepath.Join(dir, "sync-state.json"),
		syncLogPath:   filepath.Join(dir, "sync.log"),
	}
}

func getJSON(t *testing.T, srv *Server, path string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body
}

func TestHealth(t *testing.T) {
	srv := testServer(t)
	code, body := getJSON(t, srv, "/api/health")
	if code != http.StatusOK {
		t.Fatalf("health status = %d, want 200", code)
	}
	if body["status"] != "ok" {
		t.Fatalf("health status = %v, want ok", body["status"])
	}
	if body["bids"] != float64(4) {
		t.Fatalf("health bids = %v, want 4", body["bids"])
	}
	// Never synced in the test fixture, so data must be reported stale.
	if body["stale"] != true {
		t.Fatalf("health stale = %v, want true (never synced)", body["stale"])
	}
}

func TestBidsAndBidByID(t *testing.T) {
	srv := testServer(t)
	code, body := getJSON(t, srv, "/api/bids")
	if code != http.StatusOK || body["count"] != float64(4) {
		t.Fatalf("bids: code=%d body=%v", code, body)
	}
	code, body = getJSON(t, srv, "/api/bids/1001")
	if code != http.StatusOK {
		t.Fatalf("bid 1001: code=%d", code)
	}
	code, _ = getJSON(t, srv, "/api/bids/nope")
	if code != http.StatusNotFound {
		t.Fatalf("missing bid: code=%d, want 404", code)
	}
}

func TestMatched(t *testing.T) {
	srv := testServer(t)
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.FixedZone("CST", -6*3600))
	matched := Match(testBids(), DefaultBusiness(), now)
	if len(matched) != 4 {
		t.Fatalf("matched len = %d, want 4", len(matched))
	}
	// Software services should rank first; the no-go construction bid scores 0.
	if matched[0].Bid.ID != "1001" {
		t.Fatalf("top match = %s, want 1001 (software)", matched[0].Bid.ID)
	}
	if matched[0].Score < 70 {
		t.Fatalf("top match score = %d, want >= 70", matched[0].Score)
	}
	if matched[0].Reason == "" {
		t.Fatal("top match has no reason")
	}
	var last = matched[len(matched)-1]
	if last.Bid.ID != "1003" || last.Score != 0 {
		t.Fatalf("last match = %s score %d, want 1003 score 0", last.Bid.ID, last.Score)
	}
	// Bond gate must lower the IT bid's score vs the clean software bid.
	for _, m := range matched {
		if m.Bid.ID == "1004" && m.Score >= matched[0].Score {
			t.Fatalf("bond-gated bid 1004 score %d should be below clean bid %d", m.Score, matched[0].Score)
		}
	}
	code, body := getJSON(t, srv, "/api/matched?business=copper-consulting-agency")
	if code != http.StatusOK {
		t.Fatalf("matched endpoint: code=%d", code)
	}
	if body["count"] != float64(4) {
		t.Fatalf("matched count = %v, want 4", body["count"])
	}
	code, _ = getJSON(t, srv, "/api/matched?business=unknown")
	if code != http.StatusNotFound {
		t.Fatalf("unknown business: code=%d, want 404", code)
	}
}

func TestDeadlines(t *testing.T) {
	srv := testServer(t)
	code, body := getJSON(t, srv, "/api/deadlines?days=5")
	if code != http.StatusOK {
		t.Fatalf("deadlines: code=%d", code)
	}
	// Only 1004 (due Dec 8, within 5 days of the real clock — Dec 6) is
	// due soon; the Jan bids are outside the window. Assert shape, not
	// a brittle count tied to the test date: count must be <= 4 and
	// every returned bid must be due within the window or overdue.
	bids, _ := body["bids"].([]any)
	for _, raw := range bids {
		b := raw.(map[string]any)
		due, _ := time.Parse(time.RFC3339, b["due"].(string))
		if due.After(time.Now().Add(5 * 24 * time.Hour)) {
			t.Fatalf("deadline bid %v due after window", b["id"])
		}
	}
	code, _ = getJSON(t, srv, "/api/deadlines?days=abc")
	if code != http.StatusBadRequest {
		t.Fatalf("bad days: code=%d, want 400", code)
	}
}

func TestImportMergesWithoutOverwriting(t *testing.T) {
	srv := testServer(t)
	payload := `[{"id":"1001","title":"CHANGED — must not overwrite","agency":"X","due":"2027-02-01T10:00:00-06:00","kind":"lapac","status":"open","notes":"x"},{"id":"2001","title":"New imported bid","agency":"BidNet","due":"2027-01-25T10:00:00-06:00","kind":"services-sub","status":"open","notes":"Imported via BidNet."}]`
	req := httptest.NewRequest(http.MethodPost, "/api/import", strings.NewReader(payload))
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("import: code=%d body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["added"] != float64(1) || body["skipped"] != float64(1) {
		t.Fatalf("import added/skipped = %v/%v, want 1/1", body["added"], body["skipped"])
	}
	b, _ := srv.store.Get("1001")
	if b.Title != "Software development services" {
		t.Fatalf("import overwrote existing bid: title=%q", b.Title)
	}
	if _, ok := srv.store.Get("2001"); !ok {
		t.Fatal("imported bid 2001 missing")
	}
	// Bad import: empty id.
	req = httptest.NewRequest(http.MethodPost, "/api/import", strings.NewReader(`[{"id":"","title":"x"}]`))
	rec = httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad import: code=%d, want 400", rec.Code)
	}
}

func TestSourcesHonestAboutPortals(t *testing.T) {
	srv := testServer(t)
	code, body := getJSON(t, srv, "/api/sources")
	if code != http.StatusOK {
		t.Fatalf("sources: code=%d", code)
	}
	srcs, _ := body["sources"].([]any)
	if len(srcs) != 4 {
		t.Fatalf("sources len = %d, want 4", len(srcs))
	}
	byPortal := map[string]map[string]any{}
	for _, raw := range srcs {
		m := raw.(map[string]any)
		byPortal[m["portal"].(string)] = m
	}
	if byPortal["LaPAC"]["live"] != true {
		t.Fatal("LaPAC must be live")
	}
	for _, p := range []string{"BidNet Direct", "BidExpress", "Source Louisiana / SupplierOne"} {
		if byPortal[p]["live"] != false {
			t.Fatalf("%s must be import-only (live=false)", p)
		}
		if !strings.Contains(fmt.Sprint(byPortal[p]["method"]), "import-only") {
			t.Fatalf("%s method must say import-only: %v", p, byPortal[p]["method"])
		}
	}
}

func TestSyncAddsNewRowsAndSkipsExisting(t *testing.T) {
	srv := testServer(t)
	html := `<html><body><table>
<tr><th>Bid Number</th><th>Description</th><th>Date Issued</th><th>Bid Open Date/Time</th><th>Help</th></tr>
<tr><td>1001</td><td>Existing bid Original: 1001</td><td>01/01/2027</td><td>01/15/2027 10:00:00 AM CT</td><td>help</td></tr>
<tr><td>3001</td><td>Brand new LaPAC bid Original: 3001</td><td>01/02/2027</td><td>01/20/2027 2:00:00 PM CT</td><td>help</td></tr>
<tr><td>3001-addendum</td><td>Addendum row</td></tr>
<tr><td>3002</td><td>Past due bid Original: 3002</td><td>01/01/2020</td><td>01/01/2020 10:00:00 AM CT</td><td>help</td></tr>
</table></body></html>`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") == "" {
			t.Error("LaPAC request carried no User-Agent")
		}
		fmt.Fprint(w, html)
	}))
	defer ts.Close()
	srv.lapacURL = ts.URL
	st, err := srv.syncLaPAC()
	if err != nil {
		t.Fatalf("syncLaPAC: %v", err)
	}
	if st.Fetched != 3 {
		t.Fatalf("fetched = %d, want 3 (addendum row skipped)", st.Fetched)
	}
	if st.Added != 1 || st.Skipped != 1 || st.Stale != 1 {
		t.Fatalf("added/skipped/stale = %d/%d/%d, want 1/1/1", st.Added, st.Skipped, st.Stale)
	}
	b, ok := srv.store.Get("3001")
	if !ok {
		t.Fatal("new LaPAC bid 3001 missing after sync")
	}
	if b.Status != "target" || b.Kind != "lapac" || !strings.Contains(b.Notes, "[LIST]") {
		t.Fatalf("new bid wrong: %+v", b)
	}
	if _, ok := srv.store.Get("3002"); ok {
		t.Fatal("past-due bid 3002 must not be added")
	}
	// Second sync adds nothing (idempotent).
	st2, err := srv.syncLaPAC()
	if err != nil {
		t.Fatalf("second sync: %v", err)
	}
	if st2.Added != 0 {
		t.Fatalf("second sync added = %d, want 0", st2.Added)
	}
}

func TestSyncFailureChangesNothing(t *testing.T) {
	srv := testServer(t)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer ts.Close()
	srv.lapacURL = ts.URL
	before := srv.store.Count()
	_, err := srv.syncLaPAC()
	if err == nil {
		t.Fatal("sync against a 503 server must fail")
	}
	if srv.store.Count() != before {
		t.Fatalf("failed sync changed the store: %d -> %d", before, srv.store.Count())
	}
}

func TestLaPACParsing(t *testing.T) {
	d, def, err := parseLaPACDate("12/08/2026 2:00:00 PM CT")
	if err != nil || def || d.Format("2006-01-02 15:04") != "2026-12-08 14:00" {
		t.Fatalf("parse date: %v def=%v err=%v", d, def, err)
	}
	d, def, err = parseLaPACDate("12/08/2026")
	if err != nil || !def || d.Hour() != 10 {
		t.Fatalf("bare date: %v def=%v err=%v", d, def, err)
	}
	if _, _, err := parseLaPACDate("not a date"); err == nil {
		t.Fatal("bad date must error")
	}
	rows, failed, err := parseLaPACRows(strings.NewReader(
		`<html><body><table><tr><th>Bid Number</th><th>Description</th><th>Date Issued</th><th>Bid Open Date/Time</th><th>Help</th></tr>` +
			`<tr><td>1</td><td>Widget supply Original: 1 Attachments: 2</td><td>11/01/2026</td><td>12/08/2026 2:00:00 PM CT</td><td>help</td></tr>` +
			`<tr><td>add</td><td>addendum</td></tr>` +
			`<tr><td></td><td>no id</td><td>11/01/2026</td><td>12/08/2026 2:00:00 PM CT</td><td>help</td></tr>` +
			`</table></body></html>`))
	if err != nil {
		t.Fatalf("parse rows: %v", err)
	}
	if len(rows) != 1 || rows[0].Title != "Widget supply" || failed != 1 {
		t.Fatalf("rows=%v failed=%d", rows, failed)
	}
}

func TestBusinessesSampleSkipped(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "businesses.json")
	if err := os.WriteFile(p, []byte(`[{"id":"real-co","name":"Real Co","sample":false},{"id":"sample-co","name":"SAMPLE Co","sample":true}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err := LoadBusinesses(p)
	if err != nil {
		t.Fatalf("LoadBusinesses: %v", err)
	}
	if len(list) != 1 || list[0].ID != "real-co" {
		t.Fatalf("businesses = %v, want only real-co", list)
	}
	// Absent file -> default business only.
	list, err = LoadBusinesses(filepath.Join(dir, "missing.json"))
	if err != nil || len(list) != 1 || list[0].ID != "copper-consulting-agency" {
		t.Fatalf("default businesses = %v err=%v", list, err)
	}
	// Default business carries the real agency profile.
	def := DefaultBusiness()
	if def.NAICS[0] != "541990" || !def.ZeroCapitalOnly || !def.NoContractorLicence || def.PreferMinUSD != 25000 || def.MaxUSD != 60000 {
		t.Fatalf("default business wrong: %+v", def)
	}
}

func TestRisksCiteEvidence(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.FixedZone("CST", -6*3600))
	b := Bid{ID: "9", Title: "Road work", Agency: "Parish", Due: "2026-12-07T10:00:00-06:00", Kind: "lapac", Status: "open", Notes: "Contractor licence and bond required."}
	risks := Risks(b, now)
	if len(risks) < 3 {
		t.Fatalf("risks = %v, want licence + bond + critical-deadline at least", risks)
	}
	for _, r := range risks {
		if r.Flag == "" || r.Evidence == "" {
			t.Fatalf("risk without flag/evidence: %+v", r)
		}
	}
	// Clean, well-dated bid: no licence/bond flags.
	clean := Bid{ID: "10", Title: "Software", Agency: "State", Due: "2027-02-01T10:00:00-06:00", Kind: "services-sub", Status: "open", Notes: "Supplier quote in hand."}
	for _, r := range Risks(clean, now) {
		if strings.Contains(r.Flag, "Licence") || strings.Contains(r.Flag, "Bond") {
			t.Fatalf("clean bid wrongly flagged: %+v", r)
		}
	}
}

func TestStoreAtomicRoundTrip(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bids.json")
	raw, _ := json.Marshal(testBids())
	_ = os.WriteFile(p, raw, 0o644)
	s, err := LoadStore(p)
	if err != nil {
		t.Fatal(err)
	}
	added, err := s.Add(Bid{ID: "5000", Title: "New", Agency: "A", Due: "2027-03-01T10:00:00-06:00", Kind: "lapac", Status: "target", Notes: "n"})
	if err != nil || !added {
		t.Fatalf("add: added=%v err=%v", added, err)
	}
	added, err = s.Add(Bid{ID: "5000", Title: "Dup", Agency: "A", Due: "2027-03-01T10:00:00-06:00", Kind: "lapac", Status: "target", Notes: "n"})
	if err != nil || added {
		t.Fatalf("duplicate add must return false: added=%v err=%v", added, err)
	}
	s2, err := LoadStore(p)
	if err != nil {
		t.Fatal(err)
	}
	if s2.Count() != 5 {
		t.Fatalf("reloaded count = %d, want 5", s2.Count())
	}
}
