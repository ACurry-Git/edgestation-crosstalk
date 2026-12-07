// Crosstalk helper: links the Crosstalk EdgeStation widget to the Discord desktop app.
//
// Discord only lets programs on the same PC control voice, over a local pipe that a widget
// cannot open. This program opens it and serves a small HTTP API on 127.0.0.1 for the widget.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const version = "0.1.1"

// Port is where the widget finds the helper. Keep it in step with src/helper.ts.
const defaultPort = 47615

// Member is one person in the voice channel, as the widget shows them.
type Member struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Avatar    string  `json:"avatar"` // image URL, or "" for none
	Speaking  bool    `json:"speaking"`
	Muted     bool    `json:"muted"` // self-muted or server-muted
	Deafened  bool    `json:"deafened"`
	Volume    float64 `json:"volume"` // 0 to 200, as only you hear them
	LocalMute bool    `json:"localMute"`
	Self      bool    `json:"self"`
}

// Channel is the voice channel you are in.
type Channel struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Server string `json:"server"`
}

// State is everything the widget draws. Version goes up on every change, for long polling.
type State struct {
	Version  int       `json:"version"`
	Helper   string    `json:"helper"`
	Status   string    `json:"status"` // no_discord, needs_setup, authorizing, ready, error
	Error    string    `json:"error,omitempty"`
	User     string    `json:"user,omitempty"`
	Mute     bool      `json:"mute"`
	Deaf     bool      `json:"deaf"`
	Channel  *Channel  `json:"channel"`
	Members  []*Member `json:"members"`
	ClientID string    `json:"clientId,omitempty"`
}

// Hub holds the state and wakes long polls when it changes.
type Hub struct {
	mu      sync.Mutex
	state   State
	changed chan struct{}
}

func newHub() *Hub {
	return &Hub{state: State{Helper: version, Status: "needs_setup", Members: []*Member{}}, changed: make(chan struct{})}
}

// Update changes the state under the lock and wakes every waiting poll.
func (h *Hub) Update(fn func(s *State)) {
	h.mu.Lock()
	fn(&h.state)
	h.state.Version++
	close(h.changed)
	h.changed = make(chan struct{})
	h.mu.Unlock()
}

// Snapshot returns a copy of the state and a channel that closes on the next change.
func (h *Hub) Snapshot() (State, <-chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.state
	s.Members = make([]*Member, len(h.state.Members))
	for i, m := range h.state.Members {
		c := *m
		s.Members[i] = &c
	}
	if s.Channel != nil {
		c := *s.Channel
		s.Channel = &c
	}
	return s, h.changed
}

func configDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "."
	}
	return filepath.Join(dir, "Crosstalk")
}

func main() {
	port := flag.Int("port", defaultPort, "port on 127.0.0.1 for the widget")
	flag.Parse()

	dir := configDir()
	_ = os.MkdirAll(dir, 0o700)
	if f, err := os.OpenFile(filepath.Join(dir, "helper.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
		log.SetOutput(io.MultiWriter(f, os.Stderr))
	}
	log.Printf("Crosstalk helper %s", version)

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		// Most likely another copy already runs. One is enough.
		log.Fatalf("listen on port %d: %v (is the helper already running?)", *port, err)
	}

	hub := newHub()
	d := newDiscord(hub, dir)
	go d.Run()

	srv := &http.Server{Handler: api(hub, d, *port), ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.Serve(ln))
}

// api serves the widget. Every request must carry the X-Crosstalk header: browsers can't send
// a custom header to another site without a CORS preflight, which this server never allows,
// so web pages can't reach it. The Host check stops DNS rebinding.
func api(hub *Hub, d *Discord, port int) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /state", func(w http.ResponseWriter, r *http.Request) {
		since, _ := strconv.Atoi(r.URL.Query().Get("v"))
		s, changed := hub.Snapshot()
		if s.Version == since {
			ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
			defer cancel()
			select {
			case <-changed:
			case <-ctx.Done():
			}
			s, _ = hub.Snapshot()
		}
		writeJSON(w, s)
	})
	mux.HandleFunc("POST /setup", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ ClientID, ClientSecret string }
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		d.Setup(strings.TrimSpace(body.ClientID), strings.TrimSpace(body.ClientSecret))
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /action", func(w http.ResponseWriter, r *http.Request) {
		var a Action
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&a); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		if err := d.Do(a); err != nil {
			w.WriteHeader(http.StatusConflict)
			writeJSON(w, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	hosts := map[string]bool{fmt.Sprintf("127.0.0.1:%d", port): true, fmt.Sprintf("localhost:%d", port): true}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hosts[r.Host] || r.Header.Get("X-Crosstalk") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}
