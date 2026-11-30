package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/langrenjh-alt/S2AM-GO/internal/upstream"
)

func TestSyncAccountRateWriteback(t *testing.T) {
	tests := []struct {
		name        string
		account     string
		getStatus   int
		putStatus   int
		putResponse string
		wantRate    float64
		wantSkipped bool
		wantPut     bool
		wantError   string
	}{
		{
			name:     "auto sync skips PUT even when computed rate differs",
			account:  `{"id":42,"rate_multiplier":0.08,"extra":{"upstream_billing_rate_sync_enabled":true}}`,
			wantRate: 0.08, wantSkipped: true,
		},
		{
			name:     "auto sync skips PUT even when computed rate matches",
			account:  `{"id":42,"rate_multiplier":0.5,"extra":{"upstream_billing_rate_sync_enabled":true}}`,
			wantRate: 0.5, wantSkipped: true,
		},
		{
			name:     "auto sync preserves zero rate",
			account:  `{"id":42,"rate_multiplier":0,"extra":{"upstream_billing_rate_sync_enabled":true}}`,
			wantRate: 0, wantSkipped: true,
		},
		{
			name:     "rate sync flag alone prevents writeback",
			account:  `{"id":42,"rate_multiplier":0.08,"extra":{"upstream_billing_rate_sync_enabled":true,"upstream_billing_probe_enabled":false}}`,
			wantRate: 0.08, wantSkipped: true,
		},
		{
			name:     "disabled auto sync writes computed rate",
			account:  `{"id":42,"rate_multiplier":1,"extra":{"upstream_billing_rate_sync_enabled":false}}`,
			wantRate: 0.5, wantPut: true,
		},
		{
			name:     "legacy account writes computed rate",
			account:  `{"id":42,"rate_multiplier":1}`,
			wantRate: 0.5, wantPut: true,
		},
		{
			name:      "failed settings read prevents PUT",
			getStatus: http.StatusForbidden, account: `{"message":"forbidden"}`,
			wantError: "403",
		},
		{
			name:      "malformed settings prevent PUT",
			account:   `{"id":42,"rate_multiplier":1,"extra":{"upstream_billing_rate_sync_enabled":"true"}}`,
			wantError: "unexpected upstream object response",
		},
		{
			name:        "missing actual rate is not replaced with computed rate",
			account:     `{"id":42,"extra":{"upstream_billing_rate_sync_enabled":true}}`,
			wantSkipped: true, wantError: "Sub2API 未返回账号实际倍率",
		},
		{
			name:      "invalid actual rate prevents PUT",
			account:   `{"id":42,"rate_multiplier":-1,"extra":{"upstream_billing_rate_sync_enabled":true}}`,
			wantError: "invalid account rate multiplier",
		},
		{
			name:    "write failure remains an error",
			account: `{"id":42,"rate_multiplier":1}`, putStatus: http.StatusConflict,
			wantPut: true, wantError: "409",
		},
		{
			name:    "unpersisted rate remains an error",
			account: `{"id":42,"rate_multiplier":1}`, putResponse: `{"id":42,"rate_multiplier":1}`,
			wantPut: true, wantError: "Sub2API 未持久化账号倍率",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var methods []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				methods = append(methods, r.Method)
				if r.URL.Path != "/api/v1/admin/accounts/42" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.Method {
				case http.MethodGet:
					if tt.getStatus != 0 {
						w.WriteHeader(tt.getStatus)
					}
					_, _ = w.Write([]byte(tt.account))
				case http.MethodPut:
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Errorf("decode update: %v", err)
					}
					if !reflect.DeepEqual(body, map[string]any{"rate_multiplier": 0.5}) {
						t.Errorf("update must contain only the computed rate: %#v", body)
					}
					if tt.putStatus != 0 {
						w.WriteHeader(tt.putStatus)
					}
					response := tt.putResponse
					if response == "" {
						response = `{"code":0,"data":{"id":42,"rate_multiplier":0.5}}`
					}
					_, _ = w.Write([]byte(response))
				default:
					t.Errorf("unexpected method: %s", r.Method)
					w.WriteHeader(http.StatusMethodNotAllowed)
				}
			}))
			defer server.Close()
			client, err := upstream.NewSub2Client(server.URL, "test-key", server.Client())
			if err != nil {
				t.Fatal(err)
			}
			remote, skipped, err := syncAccountRateWriteback(context.Background(), client, 42, 0.5)
			if tt.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Errorf("error = %v, want %q", err, tt.wantError)
				}
			} else if err != nil {
				t.Fatalf("syncAccountRateWriteback: %v", err)
			} else if remote.RateMultiplier == nil || *remote.RateMultiplier != tt.wantRate {
				t.Errorf("remote rate = %v, want %v", remote.RateMultiplier, tt.wantRate)
			}
			if skipped != tt.wantSkipped {
				t.Errorf("skipped = %v, want %v", skipped, tt.wantSkipped)
			}
			wantMethods := []string{http.MethodGet}
			if tt.wantPut {
				wantMethods = append(wantMethods, http.MethodPut)
			}
			if !reflect.DeepEqual(methods, wantMethods) {
				t.Errorf("requests = %v, want %v", methods, wantMethods)
			}
		})
	}
}
