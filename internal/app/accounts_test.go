package app

import (
	"context"
	"encoding/json"
	"math"
	"testing"
	"time"
)

func TestCalculateUptimePercent(t *testing.T) {
	tests := []struct {
		name      string
		successes int
		total     int
		want      *float64
	}{
		{name: "no persisted probes", successes: 0, total: 0},
		{name: "all successful", successes: 3, total: 3, want: float64Pointer(100)},
		{name: "partial success", successes: 2, total: 3, want: float64Pointer(66.7)},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := calculateUptimePercent(test.successes, test.total)
			if test.want == nil {
				if got != nil {
					t.Fatalf("calculateUptimePercent() = %v, want nil", *got)
				}
				return
			}
			if got == nil || math.Abs(*got-*test.want) > 1e-12 {
				t.Fatalf("calculateUptimePercent() = %v, want %v", got, *test.want)
			}
		})
	}
}

func TestAccountUptimePercentSerializesNullWithoutSamples(t *testing.T) {
	encoded, err := json.Marshal(Account{})
	if err != nil {
		t.Fatal(err)
	}
	var response map[string]any
	if err := json.Unmarshal(encoded, &response); err != nil {
		t.Fatal(err)
	}
	value, exists := response["uptime_percent"]
	if !exists || value != nil {
		t.Fatalf("uptime_percent = %#v (exists=%t), want explicit null", value, exists)
	}
}

func TestProbeControlStateAcceptsOnlyNewResultsFromCurrentSchedulingGeneration(t *testing.T) {
	tests := []struct {
		name  string
		state probeControlState
		token probeControlToken
		want  bool
	}{
		{
			name:  "new result in current generation",
			state: probeControlState{AppliedSequence: 4, SchedulingGeneration: 7},
			token: probeControlToken{Sequence: 5, SchedulingGeneration: 7},
			want:  true,
		},
		{
			name:  "older result completed after newer result",
			state: probeControlState{AppliedSequence: 5, SchedulingGeneration: 7},
			token: probeControlToken{Sequence: 4, SchedulingGeneration: 7},
			want:  false,
		},
		{
			name:  "duplicate result",
			state: probeControlState{AppliedSequence: 5, SchedulingGeneration: 7},
			token: probeControlToken{Sequence: 5, SchedulingGeneration: 7},
			want:  false,
		},
		{
			name:  "result predates manual scheduling intent",
			state: probeControlState{AppliedSequence: 4, SchedulingGeneration: 8},
			token: probeControlToken{Sequence: 5, SchedulingGeneration: 7},
			want:  false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.state.accepts(test.token); got != test.want {
				t.Fatalf("accepts() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestProbePersistenceContextSurvivesCallerCancellationWithValuesAndDeadline(t *testing.T) {
	type contextKey string
	parent, cancelParent := context.WithCancel(context.WithValue(context.Background(), contextKey("request"), "value"))
	cancelParent()

	persistenceCtx, cancelPersistence := newProbePersistenceContext(parent)
	defer cancelPersistence()
	if err := persistenceCtx.Err(); err != nil {
		t.Fatalf("persistence context inherited caller cancellation: %v", err)
	}
	if got := persistenceCtx.Value(contextKey("request")); got != "value" {
		t.Fatalf("persistence context value = %v, want value", got)
	}
	deadline, ok := persistenceCtx.Deadline()
	if !ok {
		t.Fatal("persistence context does not have a deadline")
	}
	remaining := time.Until(deadline)
	if remaining <= 0 || remaining > accountSchedulingOperationTimeout {
		t.Fatalf("persistence context deadline remaining = %v", remaining)
	}
}

func float64Pointer(value float64) *float64 { return &value }
