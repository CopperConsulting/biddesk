package main

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// Matching scores/ranks bids by kind/category fit, status, deadline
// feasibility, and licence/bond gates, with a short reason per bid.
// It never invents prices, past performance, or qualifications: the
// score comes only from the bid record and the business profile.

func lower(s string) string { return strings.ToLower(s) }

func containsAny(hay string, needles ...string) string {
	h := lower(hay)
	for _, n := range needles {
		if strings.Contains(h, lower(n)) {
			return n
		}
	}
	return ""
}

func snippet(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

// MatchResult is one bid ranked by fit, with the reason in words.
type MatchResult struct {
	Bid    Bid    `json:"bid"`
	Score  int    `json:"score"`
	Reason string `json:"reason"`
}

var strongFitWords = []string{"software", "computer", "information technology", "consulting", "advisory", "management", "technical services", "it service", "services-sub"}
var moderateFitWords = []string{"supplies", "equipment", "service", "meters", "pump", "materials"}

// Match ranks bids by fit against biz. Ruled-out bids score 0.
func Match(bids []Bid, biz Business, now time.Time) []MatchResult {
	out := make([]MatchResult, 0, len(bids))
	for _, b := range bids {
		score, reasons := matchScore(b, biz, now)
		out = append(out, MatchResult{Bid: b, Score: score, Reason: strings.Join(reasons, "; ")})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Bid.DueTime().Before(out[j].Bid.DueTime())
	})
	return out
}

func daysText(b Bid, now time.Time) string {
	d, ok := b.DaysLeft(now)
	if !ok {
		return "no due date on record"
	}
	switch {
	case d < 0:
		return fmt.Sprintf("%d days ago (past due)", -d)
	case d == 0:
		return "TODAY"
	case d == 1:
		return "in 1 day"
	default:
		return fmt.Sprintf("in %d days", d)
	}
}

func matchScore(b Bid, biz Business, now time.Time) (int, []string) {
	var reasons []string
	switch b.Status {
	case "no-go", "closed-unknown":
		return 0, []string{fmt.Sprintf("excluded: status %q", b.Status)}
	}
	score := 50
	reasons = append(reasons, fmt.Sprintf("status %q", b.Status))

	hay := b.Kind + " " + b.Title + " " + b.Agency
	if hit := containsAny(hay, strongFitWords...); hit != "" {
		score += 25
		reasons = append(reasons, fmt.Sprintf("kind/category fit: matches %q (services: %s)", hit, strings.Join(biz.Services, ", ")))
	} else if hit := containsAny(hay, moderateFitWords...); hit != "" {
		score += 10
		reasons = append(reasons, fmt.Sprintf("moderate fit: %q — deliverable via subcontractor as middleman", hit))
	} else {
		score += 5
		reasons = append(reasons, "no direct category match — middleman-only, so a sub could still deliver if the spec fits")
	}

	if d, ok := b.DaysLeft(now); ok {
		switch {
		case d < 0:
			return 0, []string{"excluded: due date has passed"}
		case d < 3:
			score -= 15
			reasons = append(reasons, fmt.Sprintf("tight deadline: due %s", daysText(b, now)))
		case d < 7:
			score -= 5
			reasons = append(reasons, fmt.Sprintf("short deadline: due %s", daysText(b, now)))
		default:
			reasons = append(reasons, fmt.Sprintf("deadline feasible: due %s", daysText(b, now)))
		}
	} else {
		reasons = append(reasons, "no due date on record — confirm the deadline before chasing")
	}

	if biz.NoContractorLicence {
		if hit := containsAny(b.Notes, "licen"); hit != "" {
			score -= 30
			reasons = append(reasons, "licence gate: record mentions a licence — no contractor licence held")
		}
	}
	if biz.ZeroCapitalOnly {
		if hit := containsAny(b.Notes, "bond"); hit != "" {
			score -= 20
			reasons = append(reasons, "bond gate: record mentions a bond — zero-capital entry only")
		}
		if hit := containsAny(b.Notes, "insurance"); hit != "" {
			score -= 10
			reasons = append(reasons, "insurance mentioned — confirm no insurance purchase is needed to qualify")
		}
		if hit := containsAny(b.Notes, "dealer letter"); hit != "" {
			score -= 15
			reasons = append(reasons, "dealer-letter gate mentioned")
		}
	}
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	return score, reasons
}

// Risk is one flagged risk, with the evidence that triggered it.
type Risk struct {
	Flag     string `json:"flag"`
	Evidence string `json:"evidence"`
}

// Risks flags everything about b that fails (or may fail) the
// within-spec rule. Every flag cites the field or note that triggered
// it; no flag is raised without evidence. Deadline bands: under 7
// days is tight, under 3 days is critical.
func Risks(b Bid, now time.Time) []Risk {
	var out []Risk
	note := func() string { return snippet(b.Notes, 120) }
	if hit := containsAny(b.Notes, "licen"); hit != "" {
		out = append(out, Risk{"Licence bar — prime/dealer licence may be required", fmt.Sprintf("notes mention %q: %q", hit, note())})
	}
	if hit := containsAny(b.Notes, "bond"); hit != "" {
		out = append(out, Risk{"Bond gate — a bond may be required to qualify", fmt.Sprintf("notes mention %q: %q", hit, note())})
	}
	if hit := containsAny(b.Notes, "dbe"); hit != "" {
		out = append(out, Risk{"DBE gate", fmt.Sprintf("notes mention %q: %q", hit, note())})
	}
	if hit := containsAny(b.Notes, "faa"); hit != "" {
		out = append(out, Risk{"FAA gate", fmt.Sprintf("notes mention %q: %q", hit, note())})
	}
	if hit := containsAny(b.Notes, "dealer letter"); hit != "" {
		out = append(out, Risk{"Dealer-letter gate", fmt.Sprintf("notes mention %q: %q", hit, note())})
	}
	if hit := containsAny(b.Notes, "insurance"); hit != "" {
		out = append(out, Risk{"Insurance gate — confirm no insurance purchase is needed to qualify", fmt.Sprintf("notes mention %q: %q", hit, note())})
	}
	if b.File == "" {
		out = append(out, Risk{"Missing bid doc — no source file on the record", "file field is empty"})
	} else if strings.Contains(lower(b.Notes), "[list]") || strings.Contains(lower(b.Notes), "not read") {
		out = append(out, Risk{"Bid doc not read", fmt.Sprintf("notes say the doc is unread: %q", note())})
	}
	if d, ok := b.DaysLeft(now); ok {
		switch {
		case d < 0:
			out = append(out, Risk{"Past due", fmt.Sprintf("due %s (%d days ago)", b.Due, -d)})
		case d < 3:
			out = append(out, Risk{"Critical deadline — under 3 days", fmt.Sprintf("due %s (%s)", b.Due, daysText(b, now))})
		case d < 7:
			out = append(out, Risk{"Tight deadline — under 7 days", fmt.Sprintf("due %s (%s)", b.Due, daysText(b, now))})
		}
	} else {
		out = append(out, Risk{"No due date on record", "due field is empty or unparseable"})
	}
	if !strings.Contains(lower(b.Notes), "quote") && !strings.Contains(lower(b.Notes), "price") && !strings.Contains(lower(b.Notes), "supplier") {
		out = append(out, Risk{"No supplier price indicated", fmt.Sprintf("notes mention no quote, price, or supplier: %q", note())})
	}
	switch b.Status {
	case "no-go":
		out = append(out, Risk{"Status no-go", "status field is \"no-go\""})
	case "closed-unknown":
		out = append(out, Risk{"Status closed-unknown", "status field is \"closed-unknown\""})
	}
	if out == nil {
		out = []Risk{}
	}
	return out
}
