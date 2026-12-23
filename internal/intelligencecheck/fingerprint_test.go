package intelligencecheck

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/codex2api/internal/lmfpd"
)

func TestDefaultConfidenceThresholdMigration(t *testing.T) {
	if DefaultSettings().ConfidenceThreshold != DefaultConfidenceThreshold {
		t.Fatal(DefaultSettings().ConfidenceThreshold)
	}
	var legacy Settings
	if err := json.Unmarshal([]byte(`{"gpt_model":"gpt-6-astra","claude_model":"claude-sonnet-4-6"}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.ConfidenceThreshold != DefaultConfidenceThreshold || legacy.ConfidenceThresholdSet {
		t.Fatalf("missing field did not inherit default: %+v", legacy)
	}
	var explicit Settings
	if err := json.Unmarshal([]byte(`{"confidence_threshold":0.42}`), &explicit); err != nil {
		t.Fatal(err)
	}
	if explicit.ConfidenceThreshold != 0.42 || !explicit.ConfidenceThresholdSet {
		t.Fatalf("explicit threshold lost: %+v", explicit)
	}
}

func TestEvaluateFingerprint(t *testing.T) {
	prob := func(v float64) *float64 { return &v }
	cases := []struct {
		name      string
		o         Observation
		threshold float64
		want      string
	}{
		{"above", Observation{Analysis: &lmfpd.Analysis{Decision: "scored", Probability: prob(0.9)}}, 0.75, "normal"},
		{"equal", Observation{Analysis: &lmfpd.Analysis{Decision: "scored", Probability: prob(0.75)}}, 0.75, "normal"},
		{"below", Observation{Analysis: &lmfpd.Analysis{Decision: "scored", Probability: prob(0.74)}}, 0.75, "degraded"},
		{"uncalibrated", Observation{Analysis: &lmfpd.Analysis{Decision: "scored"}}, 0.75, "degraded"},
		{"partial", Observation{Analysis: &lmfpd.Analysis{Decision: "partial"}}, 0.75, "degraded"},
		{"not_model", Observation{Analysis: &lmfpd.Analysis{Decision: "not_model"}}, 0.75, "degraded"},
		{"unscorable", Observation{Analysis: &lmfpd.Analysis{Decision: "unscorable"}}, 0.75, "degraded"},
		{"transport", Observation{Error: "timeout"}, 0.75, "error"},
		{"interrupted", Observation{Interrupted: true, Error: "rate limited"}, 0.75, "interrupted"},
		{"missing analysis", Observation{}, 0.75, "error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Evaluate(tc.o, tc.threshold)
			if got.Status != tc.want {
				t.Fatalf("status=%s want=%s result=%+v", got.Status, tc.want, got)
			}
			if tc.want == "error" && got.Error == "" {
				t.Fatal("error status must explain why")
			}
		})
	}
}

func TestParseSampleThreshold(t *testing.T) {
	minimum := lmfpd.MinimumNumbers(300)
	if minimum != 165 {
		t.Fatalf("minimum=%d", minimum)
	}
	text := func(count int) string { return strings.Repeat("1 ", count) }
	if parsed, min, accepted := ParseSample(text(164), 300); parsed < 164 || min != 165 || accepted {
		t.Fatalf("under minimum accepted: parsed=%d min=%d accepted=%v", parsed, min, accepted)
	}
	if parsed, min, accepted := ParseSample(text(165), 300); parsed < 165 || min != 165 || !accepted {
		t.Fatalf("minimum rejected: parsed=%d min=%d accepted=%v", parsed, min, accepted)
	}
	if _, min, accepted := ParseSample(text(1), 10); min != 80 || accepted {
		t.Fatalf("floor minimum wrong: min=%d accepted=%v", min, accepted)
	}
}

func TestRunLeaseCoversRetries(t *testing.T) {
	s := DefaultSettings()
	s.TimeoutSeconds = 60
	if got, want := RunLeaseSeconds(s), 60*AttemptsPerSample+30; got != want {
		t.Fatalf("lease=%d want=%d", got, want)
	}
}
