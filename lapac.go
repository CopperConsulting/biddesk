package main

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// LaPAC (Louisiana Procurement and Contract Network) is public, no
// login. Its open-solicitations listing is fetched and parsed here.
// The URL, browser User-Agent, 30s timeout, and table/date parsing
// (including addendum-row skipping) match the ops CLI sync.go, which
// is the verified reference implementation.

const lapacURL = "https://wwwcfprd.doa.louisiana.gov/osp/lapac/srchopen.cfm?comparedate=O&datestart=&keywordscheck=all&catno=all&deptno=all&keywords=&dateend=&order=descending&sort=opendate"

const lapacUserAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"

const maxLaPACBody = 10 << 20 // 10 MB; the live page is ~200 KB

// lapacRow is one solicitation row from the LaPAC results table.
type lapacRow struct {
	ID        string
	Title     string
	Due       time.Time
	Defaulted bool // true when the listing gave a date with no time
}

// cleanDescription strips the " Original: <bid id>" trailer LaPAC
// appends to every description (and any " Attachments: ..." trailer).
func cleanDescription(s string) string {
	if i := strings.Index(s, " Original:"); i >= 0 {
		s = s[:i]
	}
	if i := strings.Index(s, " Attachments:"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// parseLaPACDate parses LaPAC open dates like "12/08/2026 2:00:00 PM CT".
// A bare date ("12/08/2026") defaults to 10:00 AM CT and reports
// defaulted=true so the caller can flag it in the note.
func parseLaPACDate(s string) (time.Time, bool, error) {
	loc, err := time.LoadLocation("America/Chicago")
	if err != nil {
		return time.Time{}, false, err
	}
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(s, " CT")
	if t, err := time.ParseInLocation("01/02/2006 3:04:05 PM", s, loc); err == nil {
		return t, false, nil
	}
	if t, err := time.ParseInLocation("01/02/2006", s, loc); err == nil {
		return time.Date(t.Year(), t.Month(), t.Day(), 10, 0, 0, 0, loc), true, nil
	}
	return time.Time{}, false, fmt.Errorf("unparseable LaPAC date %q", s)
}

// cellText returns the concatenated text of n and its descendants.
func cellText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.TextNode {
			b.WriteString(node.Data)
		}
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

func isElement(n *html.Node, tag string) bool {
	return n != nil && n.Type == html.ElementNode && n.Data == tag
}

// rowsOfTable returns the <tr> elements of table in document order.
func rowsOfTable(table *html.Node) []*html.Node {
	var rows []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if isElement(c, "table") {
				continue // nested table: not this table's rows
			}
			if isElement(c, "tr") {
				rows = append(rows, c)
			}
			walk(c)
		}
	}
	walk(table)
	return rows
}

// findResultsTable returns the first <table> whose header row contains
// a cell reading "Bid Number".
func findResultsTable(doc *html.Node) *html.Node {
	var found *html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if found != nil {
			return
		}
		if isElement(n, "table") {
			if rows := rowsOfTable(n); len(rows) > 0 {
				for c := rows[0].FirstChild; c != nil; c = c.NextSibling {
					if (isElement(c, "th") || isElement(c, "td")) && cellText(c) == "Bid Number" {
						found = n
						return
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return found
}

// parseLaPACRows parses the open-solicitations table from r. Rows with
// fewer than 5 cells are addendum rows nested under a bid and are
// skipped, not counted. failed counts rows that looked like
// solicitations but could not be parsed (empty id or bad date).
func parseLaPACRows(r io.Reader) ([]lapacRow, int, error) {
	doc, err := html.Parse(r)
	if err != nil {
		return nil, 0, fmt.Errorf("parse LaPAC page: %w", err)
	}
	table := findResultsTable(doc)
	if table == nil {
		return nil, 0, fmt.Errorf("LaPAC results table not found (page layout may have changed)")
	}
	var rows []lapacRow
	failed := 0
	for _, tr := range rowsOfTable(table) {
		var cells []string
		for c := tr.FirstChild; c != nil; c = c.NextSibling {
			if isElement(c, "td") || isElement(c, "th") {
				cells = append(cells, cellText(c))
			}
		}
		if len(cells) == 0 || cells[0] == "Bid Number" {
			continue // header row
		}
		if len(cells) != 5 {
			continue // addendum row (2 cells) — belongs to the bid above
		}
		id := strings.TrimSpace(cells[0])
		if id == "" {
			failed++
			continue
		}
		// Columns: 0 Bid Number, 1 Description, 2 Date Issued,
		// 3 Bid Open Date/Time, 4 Help. The due date is cells[3].
		due, defaulted, err := parseLaPACDate(cells[3])
		if err != nil {
			failed++
			continue
		}
		rows = append(rows, lapacRow{
			ID:        id,
			Title:     cleanDescription(cells[1]),
			Due:       due,
			Defaulted: defaulted,
		})
	}
	return rows, failed, nil
}

// fetchLaPAC fetches the listing once with a browser User-Agent and a
// 30s timeout, and parses it. It returns the rows, the number of
// unparseable rows, and any error.
func fetchLaPAC(client *http.Client, url string) ([]lapacRow, int, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("build LaPAC request: %w", err)
	}
	req.Header.Set("User-Agent", lapacUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("fetch LaPAC: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("fetch LaPAC: unexpected HTTP %d", resp.StatusCode)
	}
	rows, failed, err := parseLaPACRows(io.LimitReader(resp.Body, maxLaPACBody))
	if err != nil {
		return nil, 0, err
	}
	return rows, failed, nil
}

// syncLaPAC runs one sync: fetch (up to 3 attempts with backoff),
// then add genuinely new, not-yet-past-due rows as status "target",
// kind "lapac", with a [LIST] note. Existing entries are never
// overwritten. On persistent fetch failure it changes nothing and
// returns the error; the caller records the failure in sync state.
func (s *Server) syncLaPAC() (SyncState, error) {
	now := time.Now()
	var rows []lapacRow
	var failed int
	var lastErr error
	backoffs := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second}
	for attempt := 0; attempt < 3; attempt++ {
		rows, failed, lastErr = fetchLaPAC(s.httpClient, s.lapacURL)
		if lastErr == nil {
			break
		}
		if attempt < 2 {
			time.Sleep(backoffs[attempt])
		}
	}
	st := SyncState{Source: "lapac", LastSync: now.Format(time.RFC3339)}
	if lastErr != nil {
		st.LastError = lastErr.Error()
		appendSyncLog(s.syncLogPath, fmt.Sprintf("SYNC FAILED lapac: %v", lastErr))
		return st, lastErr
	}
	st.Fetched = len(rows)
	var newIDs []string
	for _, r := range rows {
		if r.Due.Before(now) {
			st.Stale++
			continue
		}
		if _, exists := s.store.Get(r.ID); exists {
			st.Skipped++
			continue
		}
		note := "[LIST] bid doc not read, needs screening"
		if r.Defaulted {
			note += " (listing gave a date with no time; due time defaulted to 10:00 AM CT — verify)"
		}
		added, err := s.store.Add(Bid{
			ID: r.ID, Title: r.Title, Agency: "LaPAC / Louisiana OSP",
			Due: r.Due.Format(time.RFC3339), Kind: "lapac",
			Status: "target", Notes: note,
		})
		if err != nil {
			return st, fmt.Errorf("add LaPAC bid %s: %w", r.ID, err)
		}
		if added {
			st.Added++
			newIDs = append(newIDs, r.ID)
		} else {
			st.Skipped++
		}
	}
	st.NewIDs = newIDs
	_ = failed // unparseable rows are counted in the log line, not state
	appendSyncLog(s.syncLogPath, fmt.Sprintf("SYNC OK lapac fetched=%d added=%d skipped=%d stale=%d unparseable=%d", st.Fetched, st.Added, st.Skipped, st.Stale, failed))
	if err := saveSyncState(s.syncStatePath, st); err != nil {
		return st, err
	}
	s.mu.Lock()
	s.lastSync = st
	s.mu.Unlock()
	return st, nil
}
