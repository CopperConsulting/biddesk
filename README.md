# biddesk

A business-grade, AI-powered bidding tool for the businesses Copper
Consulting Agency (Baton Rouge, LA) serves. One integrated system for
the real bidding workflow: live bid sync, matching bids to a
business's capabilities, deadline tracking, and labeled AI drafts
(summaries, risk flags, supplier quote-request emails).

**It never submits a bid, never sends an email, and never spends
money.** Every AI output is a labeled draft for human review only.

Repo: `github.com/CopperConsulting/biddesk` (CopperConsulting org —
never a personal account).

## Architecture

```
biddesk/
  main.go            server config, seeding, background sync loop
  handlers.go        HTTP API (all endpoints below)
  store.go           JSON file store (data/bids.json), atomic writes
  lapac.go           LaPAC live fetch + HTML table parsing (with retries)
  business.go        business profiles (default: Copper Consulting Agency)
  match.go           matching/ranking + within-spec risk flags
  ai.go              AI providers: paid slot, opt-in local model, rules-based default
  *_test.go          Go tests (handlers, parsing, matching, AI incl. mock server)
  businesses.example.json   shape for data/businesses.json (SAMPLE entry labeled)
  data/              LIVE DATA — gitignored (bids.json, sync-state.json, sync.log)
  frontend/          Vue 3 + Vite dashboard (served by the Go server when built)
  frontend/nginx.conf   nginx for the compose frontend service (serves dist, proxies /api)
  scripts/run.sh     build + start the server
  Dockerfile         multi-stage image (build frontend + backend, minimal final image) — Docker and Podman
  compose.yaml       backend + frontend services (Docker Compose / Podman Compose)
  .dockerignore      keeps live data, build output, and secrets out of the image
  seed/bids.json     Sample seed data (56 sample entries); live sync still appends new rows
```

- **Backend:** Go 1.27, stdlib only except `golang.org/x/net/html`
  (LaPAC has no API; the listing is an HTML table).
- **Frontend:** Vue 3 + Vite. It fetches the Go API; on API failure
  it shows a clear error state with a retry button — it never
  silently shows sample data. Bundled sample data exists only in an
  explicit demo mode (`?demo=1`), behind a visible SAMPLE DATA banner.
- **Storage:** local JSON file store, atomic writes (temp file +
  rename). Live data in `data/` is gitignored and never committed.
  On first start the server seeds `data/bids.json` from the ops file
  (`BIDDESK_SEED_FILE`, default
  `~/workspace/ops-seed/app/cli/data/bids.json`) — read-only, never
  modified, and the copy lands only in gitignored `data/`.

## Run it — containers first (Docker or Podman)

The Go server serves the API and the built Vue frontend from one
process, so one image runs the whole app. `compose.yaml` splits the
same build into two services — backend (Go API) + frontend (nginx
serving the dashboard, proxying `/api` to the backend).

```sh
# Build + start both services (frontend on http://localhost:8080):
docker compose up --build -d
# Podman, same commands:
podman compose up --build -d        # or: podman-compose up --build -d

# Single image instead (Go serves API + frontend on :8080):
docker build -t biddesk .
docker run -p 8080:8080 -v biddesk-data:/app/data biddesk
# Podman: podman build -t biddesk . && podman run -p 8080:8080 -v biddesk-data:/app/data biddesk
```

Open http://localhost:8080 — the dashboard, matched bids, deadlines,
and labeled AI drafts. First start seeds from the
Sample seed data (56 sample entries); live sync
still appends new rows; the background sync (every 6h) or
`POST /api/sync` fills in new rows from live LaPAC data. Live data persists in the `biddesk-data` volume
(`docker volume inspect biddesk-data`). Stop with
`docker compose down` (add `-v` to also delete the stored bids).

No secrets, no keys, no model in the image: it never downloads a
model and never requires Ollama at runtime. AI defaults to rules-only
(see AI setup below).

## Run it — native toolchain (alternative)

Backend (from this directory):

```sh
export GOPATH=$HOME/.gopath
go build -o biddesk . && ./biddesk
# or: ./scripts/run.sh
# Server on http://localhost:8080 (also serves the built frontend at /)
```

Frontend (development, with hot reload and an `/api` proxy to :8080):

```sh
cd frontend
npm install
npm run dev      # http://localhost:5173
npm run build    # builds frontend/dist, served by the Go server at /
```

Tests / checks:

```sh
export GOPATH=$HOME/.gopath
gofmt -l . && go vet ./... && go test ./...
```

## Configuration (all env, all optional)

| Variable | Default | Meaning |
|---|---|---|
| `BIDDESK_PORT` | `8080` | Port to listen on |
| `BIDDESK_DATA_DIR` | `data` | Data dir (bids, sync state, log) |
| `BIDDESK_SEED_FILE` | `~/workspace/ops-seed/app/cli/data/bids.json` | Ops-shape JSON to seed from on first start |
| `BIDDESK_OPS_ROOT` | `~/workspace/ops-seed` | Read-only ops root for bid docs referenced by a bid's `file` field |
| `BIDDESK_SYNC_INTERVAL` | `6h` | Background LaPAC sync interval; `0` or `off` disables it |
| `BIDDESK_LAPAC_URL` | (LaPAC listing URL) | Override for tests only |
| `BIDDESK_AI_PROVIDER` | `rules` | `rules` (default), `local` (opt-in), or `paid` — out of the box the tool is rules-only: no key, no model, no local AI |
| `BIDDESK_AI_BASE_URL` | (unset) | Model server base URL, **only when a model provider is chosen** — local Ollama or a VPS (see AI setup). Unset by default: no model is configured |
| `BIDDESK_AI_MODEL` | `hermes` | Model name, only when a model provider is chosen |
| `BIDDESK_AI_API_KEY` | (unset) | Paid-provider key, owner-supplied at runtime only; never stored, never logged |

## API

All responses are JSON. All endpoints are read-only except
`POST /api/sync` and `POST /api/import`, which only fetch/import bid
data. Responses carry `stale: true` + `last_sync` when live data is
older than 24h or never synced.

| Endpoint | Description |
|---|---|
| `GET /api/health` | Status, bid/business counts, staleness, AI provider/model/base URL |
| `GET /api/bids` | All bids (due-date order), with `stale`/`last_sync` |
| `GET /api/bids/:id` | One bid |
| `GET /api/businesses` | Configured businesses |
| `GET /api/matched?business=<id>` | Bids ranked by fit for a business, with a reason per bid (default: Copper Consulting Agency) |
| `GET /api/deadlines?days=N` | Bids due within N days (default 14), earliest first |
| `POST /api/sync` | Live LaPAC sync now (retries transient failures up to 3x with backoff; on persistent failure changes nothing and logs it) |
| `POST /api/import` | Merge an ops-shape JSON file (bare array or `{"bids": [...]}`); existing entries are never overwritten |
| `GET /api/ai/summary/:id` | AI bid summary (requirements, gates, blockers, doc status) |
| `GET /api/ai/risks/:id` | Within-spec risk flags, each citing its evidence |
| `GET /api/ai/draft/:id` | Supplier quote-request email draft (review only — never sent) |
| `GET /api/sources` | Portal coverage (honest: what is live, what is import-only) |

Every AI response carries:

```
AI DRAFT — FOR HUMAN REVIEW ONLY — not submitted, not sent, not part of any bid
```

plus `provider`, `mode`, `notice` (when degraded), and `enhanced`
(true only when a model actually produced the text).

## Portal coverage — honest

| Portal | Status | How its bids reach biddesk |
|---|---|---|
| **LaPAC** | Live | `POST /api/sync` + background sync loop (default every 6h). Public, no login. New rows arrive as status `target`, kind `lapac`, with a `[LIST]` "bid doc not read, needs screening" note; existing entries are never overwritten; past-due rows are skipped. Verified live Dec 6, 2026: fetched 140 rows, 0 unparseable, all 140 already in the store (seed was current), 0 added. |
| **BidNet Direct** | Login-gated — import-only | `POST /api/import` of an ops-shape JSON file. No live fetch, no credentials, no faking. Needs a logged-in BidNet Direct account to export from. |
| **BidExpress** | Login-gated — import-only | Same import route. Needs a logged-in BidExpress vendor account. |
| **Source Louisiana / SupplierOne** | Login-gated — import-only | Same import route. Needs a logged-in Source Louisiana (SupplierOne) account. |

## Matching

Businesses are owner-configured in `data/businesses.json`
(gitignored if it holds real client data); see
`businesses.example.json` for the shape. Any entry marked
`sample: true` is never loaded as real. The server ships with the
agency's own profile as the default business:

- **Copper Consulting Agency** — Professional/Scientific/Technical
  Services; NAICS 541990; LaGov categories Computer Services
  81110000, IT Service Delivery 81160000, Management Advisory
  Services 80100000, Software 43230000; 1 full-time employee;
  prime-and-sub middleman only; no contractor licence held;
  zero-capital entry only (no bond, deposit, paid registration, or
  insurance purchase to qualify); prefers small purchases,
  especially $25,000–$30,000, up to $60,000.

Matching scores/ranks bids by kind/category fit, status, deadline
feasibility, and licence/bond gates, with a short reason per bid.
It never invents prices, past performance, or qualifications.

## AI layer

The product's AI is a **model behind an API** — a free/open model
(Hermes-style) served behind an OpenAI-compatible interface, or the
paid-provider slot, or the deterministic rules-based provider. Kilo
Code and OpenCode are AI coding agents (dev tools that write code),
**not** inference engines: they are not embedded, called, or
presented as this product's AI.

**Default is rules-only.** Out of the box the tool works on rules
with no key, no model, and no local AI. A local model is **opt-in
only**: local models are very heavy and most computers cannot run
them. The container image never downloads a model and never requires
Ollama at runtime.

Providers (`BIDDESK_AI_PROVIDER`):

- **`rules` (default):** deterministic rules-based provider —
  summaries from the bid record, gate-keyword detection,
  within-spec risk flags, template supplier-draft emails. No
  network, no key, always works.
- **`local` (opt-in):** OpenAI-compatible HTTP client
  (`POST {base}/chat/completions`) against a model server the owner
  points at with `BIDDESK_AI_BASE_URL`. Model name via
  `BIDDESK_AI_MODEL` (default `hermes` when this provider is
  chosen). No base URL is configured by default — setting
  `BIDDESK_AI_PROVIDER=local` alone is not enough; the base URL
  must be set too, so nothing ever dials a model by accident.
- **`paid`:** same OpenAI-compatible client, against the provider
  the owner configures with `BIDDESK_AI_BASE_URL` and
  `BIDDESK_AI_API_KEY` (owner adds a key later for a stronger
  model). The key value is never logged, printed, stored in a file,
  or included in any response.

**Graceful degradation:** when no model is reachable and no key is
set, AI features run in rules-based mode and every AI response says
so — `needs a local model — local AI is opt-in only…` (local slot)
or `needs an API key — add yours to enable` (paid slot). AI features
never fail cryptically and never fake output.

**AI features:** (1) summarize a bid doc + attachments in plain
language — what is required, due when, qualification/bond/licence/
insurance gates, what would block a bid (reads the bid record plus
the ops research file referenced by its `file` field when findable
read-only under `BIDDESK_OPS_ROOT`; says explicitly when the file is
missing); (2) match/rank bids to a business's capabilities;
(3) flag risks against the within-spec rule (licence bar, bond/DBE/
FAA/dealer-letter/insurance gate, missing/unread attachments, tight
deadlines — under 7 days tight, under 3 days critical — no supplier
price indicated, status `no-go`/`closed-unknown`), each flag citing
its evidence; (4) draft supplier quote-request emails for review.

**Guardrails (hard):** every AI output — API response and UI view —
carries `AI DRAFT — FOR HUMAN REVIEW ONLY — not submitted, not sent,
not part of any bid`. AI output never auto-submits, auto-sends, or
enters a bid without the owner checking it. Never invent prices,
past performance, or qualifications.

### AI setup — one config setting picks where the model lives

When a model provider is chosen (`local` or `paid`), the model base
URL (`BIDDESK_AI_BASE_URL`) is the **single switch**. Point it at a
local Ollama and the model runs on the same machine; point it at a
VPS address (e.g. `http://<vps-ip>:11434/v1`) and the model runs on
the VPS. The tool talks to it through the same OpenAI-compatible
interface either way, so **nothing in the app logic changes between
the two** — only the URL changes. `BIDDESK_AI_MODEL` still names the
model. Tests prove the base URL is honored: the client talks to a
mock OpenAI-compatible server at a non-default URL
(`TestLocalProviderHonorsBaseURL`, `TestPaidProviderHonorsBaseURL`).
Tests also prove the default: with no AI env set the tool is
rules-only with no base URL configured
(`TestLoadAIConfigDefaults`), and `local` with no base URL falls
back to rules instead of dialing a default
(`TestLocalProviderWithoutBaseURLFallsBack`).

**No VPS is rented, set up, or paid for now** — this is the option
built in (config + client + docs + tests), not a deployment.

#### Option 1 — Local Ollama on the same machine as the tool (opt-in only)

**Local models are very heavy and most computers cannot run them.**
Only opt in on a machine with the RAM to run the model.

```sh
# Install Ollama (https://ollama.com), then pull a Hermes-style open model:
ollama pull hermes3
ollama serve          # listens on http://localhost:11434
# Opt in explicitly — provider AND base URL, neither is a default:
BIDDESK_AI_PROVIDER=local BIDDESK_AI_BASE_URL=http://localhost:11434/v1 BIDDESK_AI_MODEL=hermes ./biddesk
```

#### Option 2 — Ollama on a VPS the tool points at (opt-in only)

```sh
# On the VPS: install Ollama, pull the model, start it (same as above).
# On the machine running biddesk — provider AND base URL, only the URL changes:
BIDDESK_AI_PROVIDER=local BIDDESK_AI_BASE_URL=http://<vps-ip>:11434/v1 BIDDESK_AI_MODEL=hermes ./biddesk
```

#### Trade-offs (honest)

| | Local (same machine) | VPS |
|---|---|---|
| **Bid data** | Stays on his machine — bid text never leaves it | Bid text is sent to the VPS with every AI call |
| **Cost** | Nothing per call (after the machine he already has) | He pays for the server, month after month |
| **Hardware** | Needs the RAM on that machine to run the model | A lighter machine can use it — the heavy lifting is on the VPS |
| **Sharing** | One machine, one user | Can serve other users / other tools from the same model |

#### Security note — VPS route

**Do not expose the Ollama endpoint openly to the internet.**
Ollama's default listener has no authentication: anyone who can
reach it can use the model (and see the prompts sent to it, which
here include bid text). Keep it behind a firewall that allows only
the biddesk machine's IP, or a VPN (e.g. Tailscale/WireGuard), or an
authenticated reverse proxy (e.g. Caddy/nginx with a password or
client certificate) in front of it. The same warning applies to any
paid-provider key: it lives only in the environment of the machine
running biddesk, never in the repo, never in a file, never in logs.

#### Paid key slot (later, owner only)

```sh
BIDDESK_AI_PROVIDER=paid \
BIDDESK_AI_BASE_URL=<provider OpenAI-compatible base URL> \
BIDDESK_AI_API_KEY=<your-api-key-here> \
BIDDESK_AI_MODEL=<model name> ./biddesk
```

No key is set now. Do not sign up for any AI service, spend
anything, or embed any key to enable this — the owner adds a key
later if wanted. Until then the paid slot reports `needs an API key
— add yours to enable` and falls back to rules-based output.

#### Current status (Dec 6, 2026, this machine)

AI defaults to rules-only: no key, no model, no local AI out of the
box, and no base URL is configured by default. No local model is
running here: `which ollama` finds nothing and
`curl http://localhost:11434/` is connection-refused. So live runs
prove the AI layer in rules-based mode (see PROOF.md), and the model
path is proven in tests against a mock OpenAI-compatible server. To
opt into the local model, set `BIDDESK_AI_PROVIDER=local` and
`BIDDESK_AI_BASE_URL` as above (local models are very heavy — most
computers cannot run them); to enable the paid slot, set the three
env vars above.

## Business rules the tool enforces

- Within-spec only: chase a bid only when it is completely within
  spec — prime-and-sub middleman only, full bid doc + all
  attachments read, no prime/dealer licence bar, no bond/DBE/FAA/
  dealer-letter/insurance gate that cannot be met in writing before
  the bid, written supplier/sub price with pay-on-agency-payment and
  sub insurance confirmed, a doable submission method, no invented
  claims. Anything short of that stays on watch.
- Zero capital: no bid bond, performance bond, deposit, paid
  registration, or insurance purchase to qualify.
- No personal name, street address, EIN, password, or key appears in
  any file in this product.
