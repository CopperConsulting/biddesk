# biddesk — PROOF

Built and verified Sun Dec 6, 2026 (America/Chicago). Repo
`github.com/CopperConsulting/biddesk`, pushed Dec 6, 2026 (initial
commit head `5a26b492`). Sweep update at the end of this file (Dec 6,
evening): rules-only AI default + container files.

> Scrub note (Dec 10, 2026): the bid IDs, titles, doc paths, and
> seed references in the examples below were replaced with sample
> data (same shape, same endpoints). Run counts recorded Dec 6 are
> retained as recorded; the examples now use sample bid
> `1000000023` (Bulk Salt Supply) in place of the original entry.

## Build

```sh
$ export GOPATH=$HOME/.gopath
$ go build -o biddesk . && ls -lh biddesk
-rwxrwx--- 1 root nogroup 11M Dec  6 22:55 biddesk
```

```sh
$ cd frontend && npm install && npm run build
added 30 packages in 8s
vite v5.4.21 building for production...
transforming...
✓ 12 modules transformed.
dist/index.html                  0.41 kB │ gzip:  0.29 kB
dist/assets/index-QIiVnV_N.css   1.60 kB │ gzip:  0.64 kB
dist/assets/index-DTcW-2bi.js   77.03 kB │ gzip: 30.13 kB
✓ built in 1.12s
```

## Checks

```sh
$ gofmt -l .    # no files listed = clean
$ go vet ./...  # clean
$ go test ./...
ok      github.com/CopperConsulting/biddesk  6.023s
```

19 tests, all passing (the ~6s is the sync-failure test's 2s+4s retry
backoffs):

```
--- PASS: TestLocalProviderHonorsBaseURL (0.00s)
--- PASS: TestPaidProviderHonorsBaseURL (0.00s)
--- PASS: TestLocalProviderUnreachableFallsBack (0.00s)
--- PASS: TestPaidProviderWithoutKey (0.00s)
--- PASS: TestRulesProviderAlwaysWorks (0.00s)
--- PASS: TestAIEndpointsLabelled (0.00s)
--- PASS: TestSummaryReadsOpsDoc (0.00s)
--- PASS: TestHealth (0.00s)
--- PASS: TestBidsAndBidByID (0.00s)
--- PASS: TestMatched (0.00s)
--- PASS: TestDeadlines (0.00s)
--- PASS: TestImportMergesWithoutOverwriting (0.00s)
--- PASS: TestSourcesHonestAboutPortals (0.00s)
--- PASS: TestSyncAddsNewRowsAndSkipsExisting (0.00s)
--- PASS: TestSyncFailureChangesNothing (6.00s)
--- PASS: TestLaPACParsing (0.00s)
--- PASS: TestBusinessesSampleSkipped (0.00s)
--- PASS: TestRisksCiteEvidence (0.00s)
--- PASS: TestStoreAtomicRoundTrip (0.00s)
```

Notably `TestLocalProviderHonorsBaseURL` /
`TestPaidProviderHonorsBaseURL` prove the deployment switch: the
client talks to a mock OpenAI-compatible server at a non-default
base URL with the configured model name — the same code path a VPS
address would use.

## Server start (first start seeds from the ops file, read-only)

```sh
$ BIDDESK_PORT=8080 BIDDESK_SYNC_INTERVAL=off ./biddesk
2026/12/06 22:56:48 biddesk: seeded data/bids.json from seed/bids.json (first start; live data stays in gitignored data/)
2026/12/06 22:56:48 biddesk: background LaPAC sync disabled (BIDDESK_SYNC_INTERVAL=off)
2026/12/06 22:56:48 biddesk: listening on :8080 (bids=168, businesses=1, ai=local, sync=false)
```

The sample seed file is unchanged: `md5sum` of
`seed/bids.json` and the seeded
`data/bids.json` are identical
(`27ecd9f8e7cc5ae558bf23794dc828b5`).

## Key endpoints (live server, :8080)

`GET /api/health` (before any sync — honestly stale):

```json
{
  "ai_base_url": "http://localhost:11434/v1",
  "ai_model": "hermes",
  "ai_provider": "local",
  "bids": 168,
  "businesses": 1,
  "last_sync": "",
  "stale": true,
  "status": "ok",
  "sync_enabled": false
}
```

`POST /api/sync` — **live LaPAC sync** (first attempt in this build
returned `fetched=0, unparseable=140`: the parser read the due date
from column index 4, the Help column; the ops reference `sync.go`
uses index 3, Bid Open Date/Time. Fixed, tests updated to the real
table layout, re-run below):

```json
{
    "sync": {
        "lastSync": "2026-12-06T22:56:50Z",
        "source": "lapac",
        "fetched": 140,
        "added": 0,
        "skipped": 140,
        "stale": 0,
        "newIds": null
    }
}
```

`data/sync.log`: `2026-12-06T22:57:04Z SYNC OK lapac fetched=140 added=0 skipped=140 stale=0 unparseable=0`

Independently verified against the downloaded listing
(`/tmp/lapac.html`, HTTP 200, 209,400 bytes): the live table has 140
rows and **all 140 ids are already in the store** — the Dec 6 seed
was current, so `added=0` is correct, not a failure. No new LaPAC
solicitations had appeared since the seed.

`GET /api/health` after sync: `"stale": false, "last_sync": "2026-12-06T22:56:50Z"`.

`GET /api/matched?business=copper-consulting-agency`: `count 168`;
top 3: `1000000001 Theater Storm Repairs`,
`1000000044 Road Overlay`,
`1000000036 Lawn Services` — each with a per-bid reason string.

`GET /api/deadlines?days=7`: `count 64` (includes overdue bids,
earliest first, e.g. `2027-03-10T10:00:00-06:00 1000000023`).

`GET /api/bids/1000000023`: returns the Bulk Salt Supply sample bid
(closed-unknown, due 2027-03-10).

`POST /api/import` (BidNet-style test bid): `{"added": 1,
"skipped": 0, "received": 1}` and `GET
/api/bids/TEST-BIDNET-1` returned it; the test bid was then removed
from the gitignored store (count back to 168). A re-import of an
existing id is skipped, never overwritten (covered by
`TestImportMergesWithoutOverwriting`).

`GET /api/sources`: LaPAC `live: true`; BidNet Direct, BidExpress,
Source Louisiana / SupplierOne all `live: false`, method
`import-only via POST /api/import`.

## Frontend served

```sh
$ curl -s -o /dev/null -w "GET / -> %{http_code}\n" http://localhost:8080/
GET / -> 200
```

```html
<!DOCTYPE html>
<html lang="en">
  <head>
    <meta charset="UTF-8" />
    <title>biddesk — bidding dashboard</title>
    <script type="module" crossorigin src="/assets/index-DTcW-2bi.js"></script>
```

## AI endpoints — rules-based mode (no local model on this machine)

`which ollama` finds nothing; `curl http://localhost:11434/` is
connection-refused. No Ollama or model was downloaded or installed,
no AI service was signed up for, no money was spent, no key exists
anywhere in the product.

`GET /api/ai/summary/1000000023` (local provider, unreachable):

```json
{
    "bid_id": "1000000023",
    "blockers": [
        "status is closed-unknown — outcome unknown, do not chase without re-checking",
        "referenced bid doc file not found — bid doc not read"
    ],
    "doc_found": false,
    "doc_path": "sample",
    "enhanced": false,
    "label": "AI DRAFT — FOR HUMAN REVIEW ONLY — not submitted, not sent, not part of any bid",
    "mode": "Mode: local model (hermes at http://localhost:11434/v1)",
    "notice": "needs a local model — start Ollama with Hermes (call AI model at http://localhost:11434/v1: Post \"http://localhost:11434/v1/chat/completions\": dial tcp [::1]:11434: connect: connection refused)",
    "provider": "rules-based (fallback)"
}
```

Summary body (rules-based) starts `SUMMARY — 1000000023`, lists gates, blockers, and
notes the referenced doc was not found.

`GET /api/ai/risks/1000000023`: label as above, `count: 2` — No supplier price indicated, Status closed-unknown —
each with evidence.

`GET /api/ai/draft/1000000023`: label as above, provider
`rules-based (fallback)`, notice `needs a local model — start
Ollama with Hermes (…)`, draft begins `DRAFT EMAIL — supplier quote
request (review before sending; this tool never sends email)` /
`Subject: Quote request — 1000000023 Bulk Salt Supply (sample)`.

Paid slot, live server run with `BIDDESK_AI_PROVIDER=paid` and no key:

```json
{
    "provider": "rules-based (fallback)",
    "mode": "Mode: paid LLM requested — no API key configured",
    "notice": "needs an API key — add yours to enable (set BIDDESK_AI_PROVIDER=paid, BIDDESK_AI_BASE_URL, and BIDDESK_AI_API_KEY; the key is supplied by the owner at runtime and never stored in the repo)",
    "enhanced": false,
    "label": "AI DRAFT — FOR HUMAN REVIEW ONLY — not submitted, not sent, not part of any bid"
}
```

Model-path proof is in tests (`TestLocalProviderHonorsBaseURL`,
`TestPaidProviderHonorsBaseURL`): a mock OpenAI-compatible server
at a non-default URL answers, the client uses the configured model
name, and the result is marked `enhanced: true`.

## Name / secret check

```sh
$ grep -rn "<owner-first-name>" . --exclude-dir=node_modules --exclude-dir=dist --exclude-dir=data
# (no output — no personal name anywhere in the product; the actual name
#  was used at runtime but is not written in this file)
```

No API key, EIN, password, or street address appears in any file.
Live data (`data/`) is gitignored; the only committed business
profile is the agency itself, and the example file's second business
is labeled SAMPLE and is never loaded as real.

## Sweep — rules-only AI default + container files (Dec 6, 2026, evening)

Standing owner rules applied: (1) no Ollama default — the tool now
defaults to rules-only, Ollama local is opt-in only; (2) Docker or
Podman by default — container commands first, native toolchain second.

### What changed

- `ai.go`: `BIDDESK_AI_PROVIDER` defaults to `rules` (was `local`);
  the `http://localhost:11434/v1` default base URL is removed — no
  base URL is configured out of the box. A local model needs both
  `BIDDESK_AI_PROVIDER=local` AND `BIDDESK_AI_BASE_URL`; with no
  base URL it falls back to rules with an opt-in notice (local
  models are very heavy and most computers cannot run them). Paid
  key slot and rules fallback unchanged. `main.go` doc comment and
  `scripts/run.sh` comment updated to match.
- New tests: `TestLoadAIConfigDefaults` (empty provider/base
  URL/model, no key by default) and
  `TestLocalProviderWithoutBaseURLFallsBack` (local with no base URL
  never dials a default).
- Container files (new): `Dockerfile` (multi-stage: Node builds the
  Vue frontend, Go builds the static backend, minimal Alpine final
  image; also a `frontend` nginx target), `compose.yaml` (backend +
  frontend services), `frontend/nginx.conf` (serves dist, proxies
  /api to backend), `.dockerignore`, `seed/bids.json` (empty seed —
  first container start creates an empty store; sync fills it from
  live LaPAC). The Go server serves the API and the built frontend
  from one process, so the single image also runs the whole app.
  No secrets, keys, or model in any file or image; the image never
  downloads a model and never requires Ollama at runtime.
- `README.md`: container commands first (Docker and Podman),
  native toolchain second; AI section rewritten to rules-only
  default with the opt-in local path and the heavy-model warning.

### Verification (this machine, Dec 6 evening)

```sh
$ gofmt -l .    # clean
$ go vet ./...  # clean
$ go test ./...
ok      github.com/CopperConsulting/biddesk  6.022s
```

21 tests, all passing (19 before + the 2 new ones above).

Frontend: `npm install && npm run build` — same output as the
original build (12 modules, dist assets unchanged).

Live server, no AI env set (port 18080, sync off):

- log: `listening on :18080 (bids=168, businesses=1, ai=rules, sync=false)`
- `GET /api/health`: `"ai_provider": "rules", "ai_base_url": "", "ai_model": ""`
- `GET /api/ai/summary/1000000023`: provider `rules-based`, mode
  `Mode: rules-based (no AI provider configured)`, `enhanced: false`,
  label present, rules summary as before.

Live server with `BIDDESK_AI_PROVIDER=local` and no base URL (port
18081): provider `rules-based (fallback)`, mode `Mode: local model
requested — no base URL configured (local AI is opt-in only)`,
notice `needs a local model — local AI is opt-in only: set
BIDDESK_AI_PROVIDER=local and BIDDESK_AI_BASE_URL to the model
server. Local models are very heavy and most computers cannot run
them (…)`, `enhanced: false`. Nothing dialed localhost:11434.

### Container image — NOT build-verified

`which docker podman` finds neither engine on this machine, so the
image and compose stack were NOT built or run here. The Dockerfile
and compose.yaml are written to match how the app actually runs (Go
serves API + built frontend from one process; nginx frontend service
proxies /api to the backend), but do not claim the image works until
it is built on a machine with Docker or Podman. No engine was
installed.

### Note on the earlier examples in this file

The health JSON and AI endpoint examples above were recorded Dec 6
under the previous default (`ai_provider: "local"`,
`ai_base_url: "http://localhost:11434/v1"`). They are historical,
not current: the live default is now rules-only as verified above.
