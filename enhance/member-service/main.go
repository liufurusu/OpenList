// Member service for the OpenList three-layer enhancement.
// It owns member data (invite codes, cards, tickets, notices, activity) in its
// own JSON store and delegates all user operations to the official OpenList
// admin API. It never writes into OpenList's data.db.
package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Config struct {
	Listen      string `json:"listen"`
	OpenListURL string `json:"openlist_url"`
	AdminToken  string `json:"admin_token"` // OpenList admin token (settings -> token)
	DataDir     string `json:"data_dir"`

	DefaultGroup       string `json:"default_group"`
	DefaultValidDays   int    `json:"default_valid_days"`
	DefaultBasePath    string `json:"default_base_path"`
	RegistrationOn     bool   `json:"registration_enabled"`
	InviteOn           bool   `json:"invite_enabled"`
	UserCanDeleteDev   bool   `json:"user_can_delete_session"`
}

func loadConfig() Config {
	c := Config{
		Listen:           ":5260",
		OpenListURL:      "http://127.0.0.1:5244",
		DataDir:          "data",
		DefaultGroup:     "default",
		DefaultValidDays: 30,
		DefaultBasePath:  "/",
		RegistrationOn:   false,
		InviteOn:         true,
	}
	if p := os.Getenv("MEMBER_CONFIG"); p != "" {
		b, err := os.ReadFile(p)
		if err != nil {
			log.Fatalf("read MEMBER_CONFIG: %v", err)
		}
		if err := json.Unmarshal(b, &c); err != nil {
			log.Fatalf("parse MEMBER_CONFIG: %v", err)
		}
	}
	if v := os.Getenv("OPENLIST_URL"); v != "" {
		c.OpenListURL = v
	}
	if v := os.Getenv("OPENLIST_ADMIN_TOKEN"); v != "" {
		c.AdminToken = v
	}
	if v := os.Getenv("MEMBER_DATA_DIR"); v != "" {
		c.DataDir = v
	}
	if v := os.Getenv("MEMBER_LISTEN"); v != "" {
		c.Listen = v
	}
	c.OpenListURL = strings.TrimRight(c.OpenListURL, "/")
	if c.DefaultBasePath == "" {
		c.DefaultBasePath = "/"
	}
	return c
}

type Server struct {
	cfg   Config
	store *Store
	ol    *OpenListClient
}

func main() {
	cfg := loadConfig()
	if err := os.MkdirAll(cfg.DataDir, 0755); err != nil {
		log.Fatalf("mkdir data dir: %v", err)
	}
	store, err := OpenStore(filepath.Join(cfg.DataDir, "member.json"))
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	s := &Server{
		cfg:   cfg,
		store: store,
		ol:    NewOpenListClient(cfg.OpenListURL, cfg.AdminToken),
	}

	mux := http.NewServeMux()
	s.routes(mux)

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           withCORS(logging(mux)),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("member-service listening on %s, upstream=%s", cfg.Listen, cfg.OpenListURL)
	log.Fatal(srv.ListenAndServe())
}

func logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Client-Id, X-Device-Name")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
