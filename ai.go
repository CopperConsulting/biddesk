package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AI layer.
//
// The product's AI is a MODEL behind an API — a free/open model
// (Hermes-style) served behind an OpenAI-compatible interface, or
// the paid-provider slot, or the deterministic rules-based provider.
// Kilo Code and OpenCode are AI coding agents (dev tools that write
// code), NOT inference engines: they are not embedded, called, or
// presented as this product's AI.
//
// DEFAULT IS RULES-ONLY: out of the box the tool works on rules with
// no key, no model, and no local AI. A local model (Ollama) is
// OPT-IN ONLY: local models are very heavy and most computers cannot
// run them. To opt in, set BIDDESK_AI_PROVIDER=local and
// BIDDESK_AI_BASE_URL to the model server's OpenAI-compatible base
// URL. The image and the container setup never download a model and
// never require Ollama at runtime.
//
// Providers:
//   - "rules" (default): deterministic rules-based provider, always
//     available. No network, no key, no model.
//   - "local" (opt-in): OpenAI-compatible HTTP client
//     (POST {base}/chat/completions) against a model server the
//     owner points at with BIDDESK_AI_BASE_URL, e.g. a local Ollama
//     or a VPS address; model via BIDDESK_AI_MODEL (default
//     "hermes" when this provider is chosen).
//   - "paid": same OpenAI-compatible client, but against the
//     provider the owner configures with BIDDESK_AI_PROVIDER=paid,
//     BIDDESK_AI_BASE_URL, and BIDDESK_AI_API_KEY (owner adds a key
//     later for a stronger model). The key value is never logged,
//     printed, stored in a file, or included in any response — it is
//     only checked for emptiness and sent as a Bearer token to the
//     configured base URL.
//
// Graceful degradation: when no model is reachable and no key is
// set, AI features run in rules-based mode and every AI response
// says so. AI features never fail cryptically and never fake output.
//
// Guardrail (hard): EVERY AI output carries the review label, in the
// API response and in the UI. AI output never auto-submits,
// auto-sends, or enters a bid without the owner checking it. No
// prices, past performance, or qualifications are ever invented.

// ReviewLabel heads every AI output. It must be the first line.
const ReviewLabel = "AI DRAFT — FOR HUMAN REVIEW ONLY — not submitted, not sent, not part of any bid"

// NeedsKeyMessage is shown when the paid slot is requested but no key is set.
const NeedsKeyMessage = "needs an API key — add yours to enable"

// NeedsLocalMessage is shown when the local slot is requested but no
// local model is configured or reachable. Local AI is opt-in only:
// local models are very heavy and most computers cannot run them.
const NeedsLocalMessage = "needs a local model — local AI is opt-in only: set BIDDESK_AI_PROVIDER=local and BIDDESK_AI_BASE_URL to the model server. Local models are very heavy and most computers cannot run them"

// AIConfig is the AI configuration, read from the environment.
type AIConfig struct {
	Provider string // "rules" (default), "local" (opt-in), "paid"
	BaseURL  string // model server base URL; unset by default — no model configured
	Model    string // model name; default "hermes" when a model provider is chosen
	// keySet records only whether a key was supplied; the key value
	// itself is held in key and never logged or printed.
	key    string
	keySet bool
}

func loadAIConfig() AIConfig {
	c := AIConfig{
		Provider: strings.TrimSpace(os.Getenv("BIDDESK_AI_PROVIDER")),
		BaseURL:  strings.TrimSpace(os.Getenv("BIDDESK_AI_BASE_URL")),
		Model:    strings.TrimSpace(os.Getenv("BIDDESK_AI_MODEL")),
	}
	if c.Provider == "" {
		c.Provider = "rules"
	}
	// No default base URL: there is no model configured out of the
	// box. A local model is opt-in only (BIDDESK_AI_PROVIDER=local
	// plus BIDDESK_AI_BASE_URL); see the package comment above.
	if (c.Provider == "local" || c.Provider == "paid") && c.Model == "" {
		c.Model = "hermes"
	}
	if v := strings.TrimSpace(os.Getenv("BIDDESK_AI_API_KEY")); v != "" {
		c.key = v
		c.keySet = true
	}
	return c
}

// openAIClient is the OpenAI-compatible HTTP client shared by the
// local and paid providers.
type openAIClient struct {
	baseURL string
	model   string
	key     string // empty for local; never logged
	client  *http.Client
}

type chatRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// Complete calls POST {baseURL}/chat/completions and returns the
// first choice's text, or an error explaining what failed (without
// ever including a key value).
func (c *openAIClient) Complete(prompt string) (string, error) {
	body, err := json.Marshal(chatRequest{
		Model: c.model,
		Messages: []chatMessage{
			{Role: "system", Content: "You are a bidding assistant for a prime-and-subcontractor middleman agency. Summarize and draft only from the bid record supplied. Never invent prices, past performance, qualifications, or supplier names. Label everything as a draft for human review."},
			{Role: "user", Content: prompt},
		},
	})
	if err != nil {
		return "", fmt.Errorf("encode AI request: %w", err)
	}
	url := strings.TrimSuffix(c.baseURL, "/") + "/chat/completions"
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("build AI request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("call AI model at %s: %w", c.baseURL, err)
	}
	defer resp.Body.Close()
	var out chatResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("decode AI response (HTTP %d): %w", resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK {
		msg := ""
		if out.Error != nil {
			msg = out.Error.Message
		}
		return "", fmt.Errorf("AI model returned HTTP %d: %s", resp.StatusCode, msg)
	}
	if len(out.Choices) == 0 {
		return "", fmt.Errorf("AI model returned no choices")
	}
	text := strings.TrimSpace(out.Choices[0].Message.Content)
	if text == "" {
		return "", fmt.Errorf("AI model returned empty text")
	}
	return text, nil
}

// aiResult is one AI feature's output, always labeled.
type aiResult struct {
	Label    string `json:"label"`
	Provider string `json:"provider"`
	Mode     string `json:"mode"`
	Notice   string `json:"notice,omitempty"`
	Enhanced bool   `json:"enhanced"` // true only when a model actually produced the text
}

// aiService resolves the configured provider, tries it, and falls
// back to the deterministic rules-based output with a plain-words
// notice when the model is unreachable or unconfigured.
type aiService struct {
	cfg    AIConfig
	client *http.Client
}

// modeLine describes the provider that produced (or was asked for).
func (a *aiService) modeLine() string {
	switch a.cfg.Provider {
	case "paid":
		if !a.cfg.keySet {
			return "Mode: paid LLM requested — no API key configured"
		}
		return "Mode: paid LLM (owner-supplied key)"
	case "rules":
		return "Mode: rules-based (no AI provider configured)"
	default: // local
		if a.cfg.BaseURL == "" {
			return "Mode: local model requested — no base URL configured (local AI is opt-in only)"
		}
		return fmt.Sprintf("Mode: local model (%s at %s)", a.cfg.Model, a.cfg.BaseURL)
	}
}

// tryModel attempts the configured model provider. It returns
// (text, true, nil) on success, ("", false, nil) when no model
// provider is configured (rules mode), and ("", false, err) when a
// model was requested but could not be used.
func (a *aiService) tryModel(prompt string) (string, bool, error) {
	switch a.cfg.Provider {
	case "rules":
		return "", false, nil
	case "paid":
		if !a.cfg.keySet {
			return "", false, fmt.Errorf("%s (set BIDDESK_AI_PROVIDER=paid, BIDDESK_AI_BASE_URL, and BIDDESK_AI_API_KEY; the key is supplied by the owner at runtime and never stored in the repo)", NeedsKeyMessage)
		}
		if a.cfg.BaseURL == "" {
			return "", false, fmt.Errorf("paid provider requested but BIDDESK_AI_BASE_URL is not set — set it to the provider's OpenAI-compatible base URL")
		}
		c := &openAIClient{baseURL: a.cfg.BaseURL, model: a.cfg.Model, key: a.cfg.key, client: a.client}
		text, err := c.Complete(prompt)
		if err != nil {
			return "", false, err
		}
		return text, true, nil
	default: // local
		if a.cfg.BaseURL == "" {
			return "", false, fmt.Errorf("%s (set BIDDESK_AI_BASE_URL to the OpenAI-compatible base URL of the model server)", NeedsLocalMessage)
		}
		c := &openAIClient{baseURL: a.cfg.BaseURL, model: a.cfg.Model, client: a.client}
		text, err := c.Complete(prompt)
		if err != nil {
			return "", false, fmt.Errorf("%s (%v)", NeedsLocalMessage, err)
		}
		return text, true, nil
	}
}

// resolve runs prompt against the configured model when possible and
// otherwise returns rulesText with a notice. providerName reports
// what actually produced the text.
func (a *aiService) resolve(prompt, rulesText string) (text, providerName, notice string, enhanced bool) {
	text, ok, err := a.tryModel(prompt)
	if err != nil {
		return rulesText, "rules-based (fallback)", err.Error(), false
	}
	if !ok {
		return rulesText, "rules-based", "", false
	}
	return text, a.cfg.Provider + ":" + a.cfg.Model, "", true
}

// readOpsDoc reads the bid doc referenced by b.File, read-only, under
// opsRoot. It returns (text, found, displayPath). A missing file is
// stated explicitly by callers — that is itself a finding. Paths
// escaping opsRoot are refused.
func readOpsDoc(opsRoot string, b Bid) (string, bool, string) {
	if strings.TrimSpace(b.File) == "" {
		return "", false, ""
	}
	clean := filepath.Clean("/" + b.File)
	full := filepath.Join(opsRoot, clean)
	rel, err := filepath.Rel(opsRoot, full)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", false, b.File
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return "", false, b.File
	}
	return string(raw), true, b.File
}

// --- Rules-based generators (deterministic, no network, no key) ---

var gateKeywords = []struct{ key, gate string }{
	{"bond", "bond"},
	{"licen", "contractor/dealer licence"},
	{"insurance", "insurance"},
	{"dbe", "DBE requirement"},
	{"faa", "FAA requirement"},
	{"dealer letter", "dealer letter"},
	{"mandatory pre-bid", "mandatory pre-bid / site visit"},
	{"prebid", "mandatory pre-bid / site visit"},
	{"site visit", "mandatory pre-bid / site visit"},
}

// blockers lists, in words, what would block bidding on b.
func blockers(b Bid, docFound bool, now time.Time) []string {
	var out []string
	switch b.Status {
	case "no-go":
		out = append(out, "status is no-go — ruled out on the record")
	case "closed-unknown":
		out = append(out, "status is closed-unknown — outcome unknown, do not chase without re-checking")
	}
	if d, ok := b.DaysLeft(now); ok && d < 0 {
		out = append(out, "due date has passed")
	}
	if b.File == "" {
		out = append(out, "no source file on the record — bid doc not filed")
	} else if !docFound {
		out = append(out, "referenced bid doc file not found — bid doc not read")
	}
	if hit := containsAny(b.Notes, "licen"); hit != "" {
		out = append(out, "licence mentioned in the record — verify no prime/dealer licence is required")
	}
	if hit := containsAny(b.Notes, "bond"); hit != "" {
		out = append(out, "bond mentioned in the record — zero-capital rule: no bond purchase to qualify")
	}
	if out == nil {
		out = []string{}
	}
	return out
}

// rulesSummary renders a plain-language summary from the bid record
// plus the referenced bid doc when it was found.
func rulesSummary(b Bid, docText string, docFound bool, docPath string, now time.Time) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "SUMMARY — %s\n", b.ID)
	fmt.Fprintf(&sb, "  Title: %s\n", b.Title)
	fmt.Fprintf(&sb, "  Agency: %s\n", b.Agency)
	fmt.Fprintf(&sb, "  Kind: %s   Status: %s\n", b.Kind, b.Status)
	if _, ok := b.DaysLeft(now); ok {
		fmt.Fprintf(&sb, "  Due: %s (%s)\n", b.Due, daysText(b, now))
	} else {
		fmt.Fprintf(&sb, "  Due: no due date on record\n")
	}
	if b.Priority {
		fmt.Fprintf(&sb, "  Priority: flagged priority bid\n")
	}
	fmt.Fprintf(&sb, "  What is required:\n")
	notes := strings.TrimSpace(b.Notes)
	if notes == "" {
		fmt.Fprintf(&sb, "    (no notes on the bid record — read the bid doc before deciding)\n")
	} else {
		fmt.Fprintf(&sb, "    %s\n", snippet(notes, 400))
	}
	fmt.Fprintf(&sb, "  Qualification / bond / licence / insurance gates:\n")
	hay := b.Notes + "\n" + b.Title + "\n" + docText
	seen := map[string]bool{}
	foundGate := false
	for _, g := range gateKeywords {
		if seen[g.gate] {
			continue
		}
		if hit := containsAny(hay, g.key); hit != "" {
			seen[g.gate] = true
			foundGate = true
			fmt.Fprintf(&sb, "    - %s (mentions %q in the record/doc)\n", g.gate, hit)
		}
	}
	if !foundGate {
		fmt.Fprintf(&sb, "    - none stated in the bid record or the referenced doc — verify in the bid doc before chasing\n")
	}
	fmt.Fprintf(&sb, "  What would block this bid:\n")
	for _, bl := range blockers(b, docFound, now) {
		fmt.Fprintf(&sb, "    - %s\n", bl)
	}
	if len(blockers(b, docFound, now)) == 0 {
		fmt.Fprintf(&sb, "    - nothing flagged by the rules check — still verify the bid doc and a supplier price before chasing\n")
	}
	fmt.Fprintf(&sb, "  Source file:\n")
	if b.File == "" {
		fmt.Fprintf(&sb, "    - no source file on the bid record (file field empty) — the bid doc has not been filed for this bid\n")
	} else if docFound {
		fmt.Fprintf(&sb, "    - %s — read (%d bytes)\n", docPath, len(docText))
		fmt.Fprintf(&sb, "      excerpt: %s\n", snippet(docText, 300))
	} else {
		fmt.Fprintf(&sb, "    - %s — REFERENCED FILE NOT FOUND (read-only lookup under the ops root). The bid doc has not been read for this bid.\n", docPath)
	}
	return sb.String()
}

// rulesDraft renders a supplier quote-request email draft for human
// review. It contains no sending code and no invented prices.
// Supplier identity is left as placeholders for the owner to fill in.
func rulesDraft(b Bid, now time.Time) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "DRAFT EMAIL — supplier quote request (review before sending; this tool never sends email)\n")
	fmt.Fprintf(&sb, "Subject: Quote request — %s %s\n", b.ID, b.Title)
	fmt.Fprintf(&sb, "To: [supplier name] <[supplier email]>\n\n")
	fmt.Fprintf(&sb, "Hello [supplier name],\n\n")
	fmt.Fprintf(&sb, "Copper Consulting Agency is preparing a bid for the following solicitation and would like your written quote:\n\n")
	fmt.Fprintf(&sb, "  Bid: %s — %s\n", b.ID, b.Title)
	fmt.Fprintf(&sb, "  Agency: %s\n", b.Agency)
	if _, ok := b.DaysLeft(now); ok {
		fmt.Fprintf(&sb, "  Bid due: %s (%s)\n", b.Due, daysText(b, now))
	} else {
		fmt.Fprintf(&sb, "  Bid due: no due date on record — please confirm the deadline\n")
	}
	fmt.Fprintf(&sb, "  Spec (from the bid record): %s\n\n", snippet(b.Notes, 300))
	if d, ok := b.DaysLeft(now); ok && d >= 3 {
		fmt.Fprintf(&sb, "Please send your written quote by [quote due date — suggested 3 days before the bid due date, i.e. %d days from today].\n\n", d-3)
	} else {
		fmt.Fprintf(&sb, "Please send your written quote by [quote due date — before the bid due date above].\n\n")
	}
	fmt.Fprintf(&sb, "Terms (please confirm in writing): the quote is for supply/delivery as specified; payment is on agency payment — we pay you after the agency pays us (about 30 days); you hold your own insurance for the work. No price is agreed until we confirm in writing.\n\n")
	fmt.Fprintf(&sb, "Thank you,\nCopper Consulting Agency, Baton Rouge, LA\n")
	return sb.String()
}

// Summary produces the AI summary for one bid.
func (a *aiService) Summary(b Bid, now time.Time, opsRoot string) (aiResult, string, []string, bool, string) {
	docText, docFound, docPath := readOpsDoc(opsRoot, b)
	rulesText := rulesSummary(b, docText, docFound, docPath, now)
	prompt := fmt.Sprintf("Summarize this bid in plain language: what is required, due when, qualification/bond/licence/insurance gates, and what would block a bid. Bid: %s — %s, agency %s, due %s, status %s, kind %s. Notes: %s. Referenced doc %s (found=%v): %s",
		b.ID, b.Title, b.Agency, b.Due, b.Status, b.Kind, b.Notes, docPath, docFound, snippet(docText, 2000))
	text, provider, notice, enhanced := a.resolve(prompt, rulesText)
	res := aiResult{Label: ReviewLabel, Provider: provider, Mode: a.modeLine(), Notice: notice, Enhanced: enhanced}
	return res, text, blockers(b, docFound, now), docFound, docPath
}

// Draft produces the AI supplier-draft email for one bid.
func (a *aiService) Draft(b Bid, now time.Time) (aiResult, string) {
	rulesText := rulesDraft(b, now)
	prompt := fmt.Sprintf("Draft a supplier quote-request email for this bid, for human review. Do not invent prices or supplier names; leave placeholders. Bid: %s — %s, agency %s, due %s. Notes: %s",
		b.ID, b.Title, b.Agency, b.Due, b.Notes)
	text, provider, notice, enhanced := a.resolve(prompt, rulesText)
	return aiResult{Label: ReviewLabel, Provider: provider, Mode: a.modeLine(), Notice: notice, Enhanced: enhanced}, text
}
