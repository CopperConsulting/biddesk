package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// mockOpenAI returns a fake OpenAI-compatible /v1/chat/completions
// server. hit records whether it was called, and lastModel records
// the model name the client sent — proving the client talks to the
// configured base URL with the configured model.
func mockOpenAI(t *testing.T, reply string) (*httptest.Server, *bool, *string) {
	t.Helper()
	hit := false
	var lastModel string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("mock AI got path %s, want /v1/chat/completions", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		lastModel = req.Model
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%s}}]}`, mustJSON(reply))
	}))
	return ts, &hit, &lastModel
}

func mustJSON(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

var aiTestBid = Bid{ID: "1001", Title: "Software development services", Agency: "State Agency", Due: "2027-01-15T10:00:00-06:00", Kind: "services-sub", Status: "open", Notes: "Supplier quote requested."}
var aiTestNow = time.Date(2026, 12, 6, 12, 0, 0, 0, time.FixedZone("CST", -6*3600))

// TestLoadAIConfigDefaults proves the standing rule: out of the box
// the tool is rules-only — no model provider, no model name, no local
// AI, and no Ollama base URL default.
func TestLoadAIConfigDefaults(t *testing.T) {
	t.Setenv("BIDDESK_AI_PROVIDER", "")
	t.Setenv("BIDDESK_AI_BASE_URL", "")
	t.Setenv("BIDDESK_AI_MODEL", "")
	t.Setenv("BIDDESK_AI_API_KEY", "")
	c := loadAIConfig()
	if c.Provider != "rules" {
		t.Fatalf("default provider = %q, want rules", c.Provider)
	}
	if c.BaseURL != "" {
		t.Fatalf("default base URL = %q, want empty (no model configured)", c.BaseURL)
	}
	if c.Model != "" {
		t.Fatalf("default model = %q, want empty (no model configured)", c.Model)
	}
	if c.keySet {
		t.Fatal("no key must be set by default")
	}
}

// TestLocalProviderWithoutBaseURLFallsBack proves the local slot is
// opt-in: provider=local with no base URL falls back to rules with
// the opt-in notice, never dialing a default localhost:11434.
func TestLocalProviderWithoutBaseURLFallsBack(t *testing.T) {
	svc := &aiService{
		cfg:    AIConfig{Provider: "local", Model: "hermes"},
		client: &http.Client{Timeout: 2 * time.Second},
	}
	res, text, _, _, _ := svc.Summary(aiTestBid, aiTestNow, t.TempDir())
	if res.Enhanced {
		t.Fatal("local provider with no base URL must not be marked enhanced")
	}
	if !strings.Contains(res.Notice, NeedsLocalMessage) {
		t.Fatalf("notice = %q, want %q", res.Notice, NeedsLocalMessage)
	}
	if !strings.Contains(text, "SUMMARY — 1001") {
		t.Fatalf("fallback text must be the rules-based summary, got %q", text)
	}
	if res.Label != ReviewLabel {
		t.Fatalf("label = %q, want review label", res.Label)
	}
}

// TestLocalProviderHonorsBaseURL proves the deployment switch: the
// client talks to a mock OpenAI-compatible server at a NON-DEFAULT
// base URL (the httptest server's URL, not localhost:11434), with
// the configured model name. Pointing BIDDESK_AI_BASE_URL at a VPS
// address works the same way — only the URL changes.
func TestLocalProviderHonorsBaseURL(t *testing.T) {
	ts, hit, lastModel := mockOpenAI(t, "Mock model summary: software services, due Jan 15, 2027.")
	defer ts.Close()
	svc := &aiService{
		cfg:    AIConfig{Provider: "local", BaseURL: ts.URL + "/v1", Model: "hermes-test-model"},
		client: &http.Client{Timeout: 5 * time.Second},
	}
	res, text, _, _, _ := svc.Summary(aiTestBid, aiTestNow, t.TempDir())
	if !*hit {
		t.Fatal("mock AI server was never called — base URL not honored")
	}
	if *lastModel != "hermes-test-model" {
		t.Fatalf("model sent = %q, want hermes-test-model", *lastModel)
	}
	if !res.Enhanced {
		t.Fatal("result must be marked enhanced when the model answered")
	}
	if !strings.Contains(text, "Mock model summary") {
		t.Fatalf("summary text = %q, want mock model text", text)
	}
	if res.Label != ReviewLabel {
		t.Fatalf("label = %q, want review label", res.Label)
	}
}

// TestPaidProviderHonorsBaseURL proves the same URL switch for the
// paid slot: a key + a non-default base URL reach the mock server,
// and the key is sent as a Bearer token (checked only for presence
// of the header, never logged or echoed).
func TestPaidProviderHonorsBaseURL(t *testing.T) {
	var sawAuth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"Paid mock draft."}}]}`)
	}))
	defer ts.Close()
	svc := &aiService{
		cfg:    AIConfig{Provider: "paid", BaseURL: ts.URL + "/v1", Model: "paid-model", key: "test-key-value", keySet: true},
		client: &http.Client{Timeout: 5 * time.Second},
	}
	res, text := svc.Draft(aiTestBid, aiTestNow)
	if !res.Enhanced || !strings.Contains(text, "Paid mock draft") {
		t.Fatalf("paid draft: enhanced=%v text=%q", res.Enhanced, text)
	}
	if sawAuth != "Bearer test-key-value" {
		t.Fatalf("Authorization header = %q, want Bearer token sent", sawAuth)
	}
	if strings.Contains(text, "test-key-value") {
		t.Fatal("key value leaked into AI output")
	}
}

// TestLocalProviderUnreachableFallsBack proves graceful degradation:
// no model listening -> rules-based text plus the "needs a local
// model" notice, never a cryptic failure and never fake output.
func TestLocalProviderUnreachableFallsBack(t *testing.T) {
	svc := &aiService{
		cfg:    AIConfig{Provider: "local", BaseURL: "http://127.0.0.1:1/v1", Model: "hermes"},
		client: &http.Client{Timeout: 2 * time.Second},
	}
	res, text, _, docFound, _ := svc.Summary(aiTestBid, aiTestNow, t.TempDir())
	if res.Enhanced {
		t.Fatal("unreachable model must not be marked enhanced")
	}
	if !strings.Contains(res.Notice, NeedsLocalMessage) {
		t.Fatalf("notice = %q, want %q", res.Notice, NeedsLocalMessage)
	}
	if !strings.Contains(text, "SUMMARY — 1001") {
		t.Fatalf("fallback text must be the rules-based summary, got %q", text)
	}
	if res.Label != ReviewLabel {
		t.Fatalf("label = %q, want review label", res.Label)
	}
	if docFound {
		t.Fatal("docFound must be false for a missing ops doc")
	}
	// A bid whose record references a doc that is not on disk must say
	// so explicitly (that is itself a finding).
	missing := aiTestBid
	missing.File = "bids/1001-missing/README.md"
	_, missingText, _, missingFound, _ := svc.Summary(missing, aiTestNow, t.TempDir())
	if missingFound {
		t.Fatal("docFound must be false for a referenced-but-missing doc")
	}
	if !strings.Contains(missingText, "REFERENCED FILE NOT FOUND") {
		t.Fatalf("summary must state the missing doc explicitly: %q", missingText)
	}
}

// TestPaidProviderWithoutKey proves the paid slot without a key
// reports "needs an API key" and falls back to rules-based output.
func TestPaidProviderWithoutKey(t *testing.T) {
	svc := &aiService{
		cfg:    AIConfig{Provider: "paid", BaseURL: "http://127.0.0.1:1/v1", Model: "paid-model"},
		client: &http.Client{Timeout: 2 * time.Second},
	}
	res, text := svc.Draft(aiTestBid, aiTestNow)
	if res.Enhanced {
		t.Fatal("no-key paid provider must not be marked enhanced")
	}
	if !strings.Contains(res.Notice, NeedsKeyMessage) {
		t.Fatalf("notice = %q, want %q", res.Notice, NeedsKeyMessage)
	}
	if !strings.Contains(text, "DRAFT EMAIL") {
		t.Fatalf("fallback draft must be the rules-based template, got %q", text)
	}
	if res.Label != ReviewLabel {
		t.Fatalf("label = %q, want review label", res.Label)
	}
}

// TestRulesProviderAlwaysWorks proves the rules-based provider needs
// no network and no key, and still carries the label.
func TestRulesProviderAlwaysWorks(t *testing.T) {
	svc := &aiService{
		cfg:    AIConfig{Provider: "rules", Model: "hermes"},
		client: &http.Client{Timeout: 2 * time.Second},
	}
	res, text, _, _, _ := svc.Summary(aiTestBid, aiTestNow, t.TempDir())
	if res.Enhanced {
		t.Fatal("rules provider must not claim enhancement")
	}
	if res.Provider != "rules-based" {
		t.Fatalf("provider = %q, want rules-based", res.Provider)
	}
	if !strings.Contains(text, "SUMMARY — 1001") || !strings.Contains(text, "What would block this bid") {
		t.Fatalf("rules summary incomplete: %q", text)
	}
	if res.Label != ReviewLabel {
		t.Fatalf("label = %q, want review label", res.Label)
	}
	// Draft endpoint also labeled.
	res2, draft := svc.Draft(aiTestBid, aiTestNow)
	if res2.Label != ReviewLabel || !strings.Contains(draft, "payment is on agency payment") {
		t.Fatalf("rules draft wrong: label=%q draft=%q", res2.Label, draft)
	}
}

// TestAIEndpointsLabelled checks the HTTP AI endpoints carry the
// label in their JSON and never invent a supplier price.
func TestAIEndpointsLabelled(t *testing.T) {
	srv := testServer(t)
	for _, path := range []string{"/api/ai/summary/1001", "/api/ai/risks/1001", "/api/ai/draft/1001"} {
		code, body := getJSON(t, srv, path)
		if code != http.StatusOK {
			t.Fatalf("%s: code=%d", path, code)
		}
		if body["label"] != ReviewLabel {
			t.Fatalf("%s: label=%v, want review label", path, body["label"])
		}
	}
	code, body := getJSON(t, srv, "/api/ai/summary/1001")
	if !strings.Contains(fmt.Sprint(body["summary"]), "SUMMARY — 1001") {
		t.Fatalf("summary endpoint text wrong: %v", body["summary"])
	}
	// Rules-based mode must say so in the notice/mode, not pretend a model ran.
	if body["enhanced"] != false {
		t.Fatalf("rules-mode summary must not be enhanced: %v", body)
	}
	code, _ = getJSON(t, srv, "/api/ai/summary/nope")
	if code != http.StatusNotFound {
		t.Fatalf("missing bid AI: code=%d, want 404", code)
	}
}

// TestSummaryReadsOpsDoc proves the summary reads the referenced bid
// doc (read-only) when it exists under the ops root, and says so.
func TestSummaryReadsOpsDoc(t *testing.T) {
	dir := t.TempDir()
	docDir := dir + "/bids/1001-x"
	if err := os.MkdirAll(docDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(docDir+"/README.md", []byte("# Bid 1001\nRequires a performance bond and a contractor licence.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	svc := &aiService{
		cfg:    AIConfig{Provider: "rules", Model: "hermes"},
		client: &http.Client{Timeout: 2 * time.Second},
	}
	b := aiTestBid
	b.File = "bids/1001-x/README.md"
	_, text, _, docFound, _ := svc.Summary(b, aiTestNow, dir)
	if !docFound {
		t.Fatal("doc should be found under the ops root")
	}
	if !strings.Contains(text, "bond") || !strings.Contains(text, "licence") {
		t.Fatalf("summary must surface gates from the doc: %q", text)
	}
	// Path traversal must be refused.
	b.File = "../../etc/passwd"
	_, _, _, docFound, _ = svc.Summary(b, aiTestNow, dir)
	if docFound {
		t.Fatal("path-traversal doc reference must not be read")
	}
}
