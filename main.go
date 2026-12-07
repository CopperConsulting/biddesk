// Command biddesk is the biddesk API server: live bid sync, matching,
// storage, deadline tracking, and a labeled AI layer — for Copper
// Consulting Agency and the other businesses it serves.
//
// It never submits a bid, never sends an email, and never spends
// money. Run it from this directory:
//
//	BIDDESK_PORT=8080 go run .            # or: go build -o biddesk . && ./biddesk
//
// Configuration (all env, all optional):
//
//	BIDDESK_PORT            port to listen on (default 8080)
//	BIDDESK_DATA_DIR        data dir (default "data" under the working dir)
//	BIDDESK_SEED_FILE       ops-shape JSON to seed data/bids.json from on
//	                        first start (default ~/workspace/ops-seed/app/cli/data/bids.json)
//	BIDDESK_OPS_ROOT        read-only ops root for bid docs (default ~/workspace/ops-seed)
//	BIDDESK_SYNC_INTERVAL   background LaPAC sync interval, e.g. "6h"
//	                        (default 6h; "0" or "off" disables it)
//	BIDDESK_LAPAC_URL       LaPAC listing URL override (tests only)
//	BIDDESK_AI_PROVIDER     "rules" (default), "local" (opt-in), or
//	                        "paid". Default is rules-only: no key, no
//	                        model, no local AI out of the box.
//	BIDDESK_AI_BASE_URL     model base URL — ONE setting picks where the
//	                        model lives: point it at a local Ollama
//	                        (e.g. http://localhost:11434/v1) or at a
//	                        VPS (e.g. http://<vps-ip>:11434/v1). Unset
//	                        by default — no model is configured. The
//	                        tool talks to it through the same
//	                        OpenAI-compatible interface either way;
//	                        nothing in the app logic changes. Local
//	                        models are very heavy and most computers
//	                        cannot run them — local AI is opt-in only.
//	BIDDESK_AI_MODEL        model name (default "hermes" when a model
//	                        provider is chosen)
//	BIDDESK_AI_API_KEY      paid-provider key, owner-supplied at runtime
//	                        only; never stored in the repo, never logged.
package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Config holds the server configuration.
type Config struct {
	Port         string
	DataDir      string
	SeedFile     string
	OpsRoot      string
	SyncInterval time.Duration
	SyncEnabled  bool
	LaPACURL     string
	AI           AIConfig
}

// Server is the biddesk HTTP server.
type Server struct {
	cfg           Config
	store         *Store
	businesses    []Business
	ai            *aiService
	httpClient    *http.Client
	lapacURL      string
	syncStatePath string
	syncLogPath   string
	mu            sync.RWMutex
	lastSync      SyncState
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func loadConfig() Config {
	port := envOr("BIDDESK_PORT", "8080")
	dataDir := envOr("BIDDESK_DATA_DIR", "data")
	seed := envOr("BIDDESK_SEED_FILE", "~/workspace/ops-seed/app/cli/data/bids.json")
	opsRoot := expandHome(envOr("BIDDESK_OPS_ROOT", "~/workspace/ops-seed"))
	intervalRaw := envOr("BIDDESK_SYNC_INTERVAL", "6h")
	syncEnabled := true
	interval := 6 * time.Hour
	if intervalRaw == "0" || strings.EqualFold(intervalRaw, "off") {
		syncEnabled = false
	} else if d, err := time.ParseDuration(intervalRaw); err != nil {
		log.Printf("biddesk: invalid BIDDESK_SYNC_INTERVAL %q, using 6h: %v", intervalRaw, err)
	} else if d <= 0 {
		syncEnabled = false
	} else {
		interval = d
	}
	return Config{
		Port:         port,
		DataDir:      dataDir,
		SeedFile:     expandHome(seed),
		OpsRoot:      opsRoot,
		SyncInterval: interval,
		SyncEnabled:  syncEnabled,
		LaPACURL:     envOr("BIDDESK_LAPAC_URL", lapacURL),
		AI:           loadAIConfig(),
	}
}

// seedStoreIfNeeded creates data/bids.json from the seed file on first
// start, when no store exists yet. The seed file is read only — never
// modified — and the copy lands in gitignored data/, never in a
// committed file.
func seedStoreIfNeeded(dataDir, seedFile string) (string, error) {
	bidsPath := filepath.Join(dataDir, "bids.json")
	if _, err := os.Stat(bidsPath); err == nil {
		return bidsPath, nil
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("stat bids store: %w", err)
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return "", fmt.Errorf("create data dir: %w", err)
	}
	raw, err := os.ReadFile(seedFile)
	if err != nil {
		return "", fmt.Errorf("read seed file %s: %w — set BIDDESK_SEED_FILE or create %s", seedFile, err, bidsPath)
	}
	// Validate the seed parses as bids before writing anything.
	store, err := LoadStore(seedFile)
	if err != nil {
		return "", fmt.Errorf("seed file is not valid bids data: %w", err)
	}
	_ = store
	tmp, err := os.CreateTemp(dataDir, ".bids-seed-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp seed file: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return "", fmt.Errorf("write seed copy: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return "", fmt.Errorf("close seed copy: %w", err)
	}
	if err := os.Rename(tmpName, bidsPath); err != nil {
		os.Remove(tmpName)
		return "", fmt.Errorf("install seed copy: %w", err)
	}
	log.Printf("biddesk: seeded %s from %s (first start; live data stays in gitignored data/)", bidsPath, seedFile)
	return bidsPath, nil
}

func newServer(cfg Config) (*Server, error) {
	bidsPath, err := seedStoreIfNeeded(cfg.DataDir, cfg.SeedFile)
	if err != nil {
		return nil, err
	}
	store, err := LoadStore(bidsPath)
	if err != nil {
		return nil, err
	}
	businesses, err := LoadBusinesses(filepath.Join(cfg.DataDir, "businesses.json"))
	if err != nil {
		return nil, err
	}
	st, err := loadSyncState(filepath.Join(cfg.DataDir, "sync-state.json"))
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg:           cfg,
		store:         store,
		businesses:    businesses,
		ai:            &aiService{cfg: cfg.AI, client: &http.Client{Timeout: 30 * time.Second}},
		httpClient:    &http.Client{Timeout: 30 * time.Second},
		lapacURL:      cfg.LaPACURL,
		syncStatePath: filepath.Join(cfg.DataDir, "sync-state.json"),
		syncLogPath:   filepath.Join(cfg.DataDir, "sync.log"),
		lastSync:      st,
	}
	return s, nil
}

// isStale reports whether live data is older than 24h or never synced.
func (s *Server) isStale() (bool, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.lastSync.LastSync == "" {
		return true, ""
	}
	t, err := time.Parse(time.RFC3339, s.lastSync.LastSync)
	if err != nil {
		return true, s.lastSync.LastSync
	}
	if time.Since(t) > 24*time.Hour {
		return true, s.lastSync.LastSync
	}
	return false, s.lastSync.LastSync
}

// startSyncLoop runs a background LaPAC sync on cfg.SyncInterval.
// A failed run changes nothing and is logged; the loop keeps going.
func (s *Server) startSyncLoop() {
	if !s.cfg.SyncEnabled {
		log.Printf("biddesk: background LaPAC sync disabled (BIDDESK_SYNC_INTERVAL=off)")
		return
	}
	log.Printf("biddesk: background LaPAC sync every %s", s.cfg.SyncInterval)
	go func() {
		ticker := time.NewTicker(s.cfg.SyncInterval)
		defer ticker.Stop()
		for range ticker.C {
			if _, err := s.syncLaPAC(); err != nil {
				log.Printf("biddesk: background LaPAC sync failed: %v", err)
			}
		}
	}()
}

func main() {
	cfg := loadConfig()
	srv, err := newServer(cfg)
	if err != nil {
		log.Fatalf("biddesk: %v", err)
	}
	srv.startSyncLoop()
	mux := srv.routes()
	addr := ":" + cfg.Port
	log.Printf("biddesk: listening on %s (bids=%d, businesses=%d, ai=%s, sync=%v)",
		addr, srv.store.Count(), len(srv.businesses), cfg.AI.Provider, cfg.SyncEnabled)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatalf("biddesk: listen: %v", err)
	}
}
