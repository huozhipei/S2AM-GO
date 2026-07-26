package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
)

type account struct {
	ID             int64      `json:"id"`
	Name           string     `json:"name"`
	Platform       string     `json:"platform"`
	Type           string     `json:"type"`
	Status         string     `json:"status"`
	Schedulable    bool       `json:"schedulable"`
	Priority       int        `json:"priority"`
	RateMultiplier float64    `json:"rate_multiplier"`
	AccountGroups  []groupRef `json:"account_groups"`
}

type groupRef struct {
	GroupID  int64 `json:"group_id"`
	Priority int   `json:"priority"`
}

type state struct {
	mu            sync.Mutex
	accounts      map[int64]*account
	probeSuccess  map[int64]bool
	probeFailures map[int64]map[string]any
	billingRate   map[int64]float64
	groupRate     float64
	groupUpdates  int
}

func main() {
	listenAddr := strings.TrimSpace(os.Getenv("S2AM_FAKE_LISTEN_ADDR"))
	if listenAddr == "" {
		listenAddr = "127.0.0.1:33888"
	}
	if err := validateListenAddr(listenAddr); err != nil {
		log.Fatal(err)
	}

	s := newState()
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		write(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("/control/reset", s.resetControl)
	mux.HandleFunc("/control/stats", s.controlStats)
	mux.HandleFunc("/control/", s.control)
	mux.HandleFunc("/newapi/api/user/self/groups", s.newAPIGroups)
	mux.HandleFunc("/newapi/api/user/self", s.newAPISelf)
	mux.HandleFunc("/newapi/api/pricing", s.newAPIPricing)
	mux.HandleFunc("/newapi-direct/api/user/self/groups", s.newAPIDirectGroups)
	mux.HandleFunc("/api/v1/admin/", s.admin)
	log.Printf("fake Sub2API listening on %s", listenAddr)
	log.Fatal(http.ListenAndServe(listenAddr, mux))
}

func newState() *state {
	return &state{
		accounts: map[int64]*account{
			101: {ID: 101, Name: "Claude primary", Platform: "anthropic", Type: "apikey", Status: "active", Schedulable: true, Priority: 20, RateMultiplier: 1, AccountGroups: []groupRef{{GroupID: 1, Priority: 20}}},
			102: {ID: 102, Name: "OpenAI standby", Platform: " OpenAI ", Type: "apikey", Status: "active", Schedulable: true, Priority: 20, RateMultiplier: 1, AccountGroups: []groupRef{{GroupID: 1, Priority: 20}}},
		},
		probeSuccess:  map[int64]bool{101: true, 102: true},
		probeFailures: make(map[int64]map[string]any),
		billingRate:   map[int64]float64{101: 0.75, 102: 1.25},
		groupRate:     1,
	}
}

func validateListenAddr(value string) error {
	host, _, err := net.SplitHostPort(value)
	if err != nil {
		return fmt.Errorf("invalid S2AM_FAKE_LISTEN_ADDR: %w", err)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("S2AM_FAKE_LISTEN_ADDR must use a loopback address")
	}
	return nil
}

func write(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (s *state) admin(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("x-api-key") != "test-admin-key" {
		write(w, http.StatusUnauthorized, map[string]any{"code": 401, "message": "invalid key"})
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/admin")
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case path == "/groups/all" && r.Method == http.MethodGet:
		write(w, http.StatusOK, map[string]any{"code": 0, "data": []map[string]any{{"id": 1, "name": "default", "platform": "all", "status": "active", "rate_multiplier": s.groupRate}}})
	case path == "/groups/1" && r.Method == http.MethodGet:
		write(w, http.StatusOK, map[string]any{"code": 0, "data": map[string]any{"id": 1, "name": "default", "platform": "all", "status": "active", "rate_multiplier": s.groupRate}})
	case path == "/groups/1" && r.Method == http.MethodPut:
		var update struct {
			RateMultiplier *float64 `json:"rate_multiplier"`
		}
		if err := json.NewDecoder(r.Body).Decode(&update); err != nil || update.RateMultiplier == nil || *update.RateMultiplier <= 0 {
			write(w, http.StatusBadRequest, map[string]any{"code": 400, "message": "invalid group rate"})
			return
		}
		s.groupRate = *update.RateMultiplier
		s.groupUpdates++
		write(w, http.StatusOK, map[string]any{"code": 0, "data": map[string]any{"id": 1, "name": "default", "platform": "all", "status": "active", "rate_multiplier": s.groupRate}})
	case path == "/accounts" && r.Method == http.MethodGet:
		items := make([]*account, 0, len(s.accounts))
		for _, item := range s.accounts {
			copy := *item
			items = append(items, &copy)
		}
		write(w, http.StatusOK, map[string]any{"code": 0, "data": map[string]any{"items": items, "total": len(items), "page": 1, "page_size": 200}})
	case path == "/system/version" && r.Method == http.MethodGet:
		write(w, http.StatusOK, map[string]any{"code": 0, "data": map[string]string{"version": "qa-1.0"}})
	case strings.HasPrefix(path, "/accounts/"):
		s.accountRoute(w, r, path)
	default:
		write(w, http.StatusNotFound, map[string]any{"code": 404, "message": "not found"})
	}
}

func (s *state) accountRoute(w http.ResponseWriter, r *http.Request, path string) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 2 {
		write(w, http.StatusNotFound, map[string]any{"code": 404})
		return
	}
	id, _ := strconv.ParseInt(parts[1], 10, 64)
	item := s.accounts[id]
	if item == nil {
		write(w, http.StatusNotFound, map[string]any{"code": 404})
		return
	}
	if len(parts) == 2 && r.Method == http.MethodGet {
		write(w, http.StatusOK, map[string]any{"code": 0, "data": item})
		return
	}
	if len(parts) == 2 && r.Method == http.MethodPut {
		var update struct {
			Priority       *int     `json:"priority"`
			RateMultiplier *float64 `json:"rate_multiplier"`
		}
		_ = json.NewDecoder(r.Body).Decode(&update)
		if update.Priority != nil {
			item.Priority = *update.Priority
		}
		if update.RateMultiplier != nil {
			item.RateMultiplier = *update.RateMultiplier
		}
		write(w, http.StatusOK, map[string]any{"code": 0, "data": item})
		return
	}
	if len(parts) != 3 {
		write(w, http.StatusNotFound, map[string]any{"code": 404})
		return
	}
	switch parts[2] {
	case "schedulable":
		var update struct {
			Schedulable bool `json:"schedulable"`
		}
		_ = json.NewDecoder(r.Body).Decode(&update)
		item.Schedulable = update.Schedulable
		write(w, http.StatusOK, map[string]any{"code": 0, "data": item})
	case "test":
		if s.probeSuccess[id] {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintln(w, "data: {\"type\":\"test_complete\",\"status\":\"succeeded\",\"success\":true,\"latency_ms\":12}")
			fmt.Fprintln(w)
		} else {
			w.Header().Set("Content-Type", "text/event-stream")
			failure := map[string]any{"type": "test_complete", "status": "failed", "success": false, "error": "simulated failure"}
			for key, value := range s.probeFailures[id] {
				failure[key] = value
			}
			encoded, _ := json.Marshal(failure)
			fmt.Fprintf(w, "data: %s\n", encoded)
			fmt.Fprintln(w)
		}
	case "models":
		write(w, http.StatusOK, map[string]any{"code": 0, "data": []map[string]any{
			{"id": "test-model", "type": "model", "display_name": "Test model"},
			{"id": "fallback-model", "type": "model", "display_name": "Fallback model"},
		}})
	case "upstream-billing-probe":
		write(w, http.StatusOK, map[string]any{"code": 0, "data": map[string]any{
			"account_id": id,
			"snapshot":   map[string]any{"status": "ok", "data": map[string]any{"effective_rate_multiplier": s.billingRate[id]}},
		}})
	default:
		write(w, http.StatusNotFound, map[string]any{"code": 404})
	}
}

func (s *state) resetControl(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		write(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	fresh := newState()
	s.mu.Lock()
	s.accounts = fresh.accounts
	s.probeSuccess = fresh.probeSuccess
	s.probeFailures = fresh.probeFailures
	s.billingRate = fresh.billingRate
	s.groupRate = fresh.groupRate
	s.groupUpdates = fresh.groupUpdates
	s.mu.Unlock()
	write(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *state) controlStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		write(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	write(w, http.StatusOK, map[string]any{"group_rate": s.groupRate, "group_updates": s.groupUpdates})
}

func (s *state) control(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		write(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	id, _ := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/control/"), 10, 64)
	if id <= 0 {
		write(w, http.StatusBadRequest, map[string]any{"error": "invalid account id"})
		return
	}
	var update struct {
		ProbeSuccess *bool          `json:"probe_success"`
		ProbeFailure map[string]any `json:"probe_failure"`
		BillingRate  *float64       `json:"billing_rate"`
	}
	_ = json.NewDecoder(r.Body).Decode(&update)
	s.mu.Lock()
	defer s.mu.Unlock()
	if update.ProbeSuccess != nil {
		s.probeSuccess[id] = *update.ProbeSuccess
	}
	if update.ProbeFailure != nil {
		s.probeFailures[id] = update.ProbeFailure
	}
	if update.BillingRate != nil {
		s.billingRate[id] = *update.BillingRate
	}
	write(w, http.StatusOK, map[string]bool{"ok": true})
}

func authNewAPI(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Authorization") != "Bearer test-newapi-key" || r.Header.Get("New-Api-User") != "7" {
		write(w, http.StatusUnauthorized, map[string]any{"success": false, "message": "invalid credential"})
		return false
	}
	return true
}

func (s *state) newAPIGroups(w http.ResponseWriter, r *http.Request) {
	if !authNewAPI(w, r) {
		return
	}
	write(w, http.StatusOK, map[string]any{"success": true, "message": "", "data": map[string]any{
		"codex-Plus": map[string]any{"desc": "plus pool", "ratio": 0.055},
		"default":    map[string]any{"desc": "default pool", "ratio": 0.6},
		"svip":       map[string]any{"desc": "user group", "ratio": 1.0},
	}})
}

func (s *state) newAPIDirectGroups(w http.ResponseWriter, r *http.Request) {
	if !authNewAPI(w, r) {
		return
	}
	write(w, http.StatusOK, map[string]any{"success": true, "groups": map[string]any{
		"direct": map[string]any{"desc": "root-level groups fixture", "ratio": 0.4},
	}})
}

func (s *state) newAPISelf(w http.ResponseWriter, r *http.Request) {
	if !authNewAPI(w, r) {
		return
	}
	write(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"group": "default"}})
}

func (s *state) newAPIPricing(w http.ResponseWriter, r *http.Request) {
	write(w, http.StatusOK, map[string]any{"success": true, "group_ratio": map[string]any{"default": 0.6}})
}
