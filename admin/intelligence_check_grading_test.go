package admin

import (
	"context"
	"strings"
	"testing"

	"github.com/codex2api/internal/lmfpd"
)

func TestIntelligenceRunnerGradesByConfidenceThreshold(t *testing.T) {
	for _, tc := range []struct {
		name      string
		probability float64
		threshold float64
		want      string
	}{
		{"above threshold", 0.85, 0.80, "normal"},
		{"equal threshold", 0.75, 0.75, "normal"},
		{"below threshold", 0.60, 0.80, "degraded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newIntelligenceHoldFixture(t)
			s, err := f.db.GetIntelligenceCheckSettings(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			s.ConfidenceThreshold = tc.threshold
			if _, err = f.db.SaveIntelligenceCheckSettings(context.Background(), s); err != nil {
				t.Fatal(err)
			}
			f.detector.mu.Lock()
			f.detector.probability = tc.probability
			f.detector.mu.Unlock()
			f.tick()
			runs := f.runs()
			if len(runs) != 1 || runs[0].Status != tc.want {
				t.Fatalf("runs=%+v want status %s", runs, tc.want)
			}
			run := runs[0]
			if f.requests.Load() != 3 || len(run.Challenges) != 3 || len(run.Samples) != 3 || run.Analysis == nil {
				t.Fatalf("fingerprint flow missing: requests=%d challenges=%d samples=%d analysis=%v", f.requests.Load(), len(run.Challenges), len(run.Samples), run.Analysis)
			}
			for i, sample := range run.Samples {
				if !sample.Accepted || sample.State != "complete" || sample.ParsedNumbers < sample.MinimumNumbers || sample.MinimumNumbers != lmfpd.MinimumNumbers(300) || len(sample.Attempts) != 1 {
					t.Fatalf("sample %d=%+v", i, sample)
				}
				if attempt := sample.Attempts[0]; len(attempt.EffectiveContext) == 0 || attempt.EffectiveContext["attempts"] != "1" {
					t.Fatalf("sample %d attempt missing effective context: %+v", i, attempt)
				}
			}
			wantOutput := strings.Join([]string{intelligenceFingerprintReply, intelligenceFingerprintReply, intelligenceFingerprintReply}, "\n\n")
			if run.Output != wantOutput || run.ResponseModel != "gpt-5.4" || run.CachedTokens != 6 {
				t.Fatalf("top-level audit fields: output_len=%d response_model=%q cached_tokens=%d", len(run.Output), run.ResponseModel, run.CachedTokens)
			}
			if len(run.EffectiveContext) == 0 || run.EffectiveContext["attempts"] != "1" || run.EffectiveContext["transport"] != "http" || run.EffectiveContext["proxy"] != "direct" {
				t.Fatalf("missing top-level effective context: %v", run.EffectiveContext)
			}
			if run.Prediction != "gpt-6-astra" || run.Probability == nil || *run.Probability != tc.probability {
				t.Fatalf("summary fields: prediction=%q probability=%v", run.Prediction, run.Probability)
			}
			outputs, calls := f.detector.snapshot()
			if calls != 1 || len(outputs) != 3 {
				t.Fatalf("analysis calls=%d outputs=%d", calls, len(outputs))
			}
			for i, output := range outputs {
				if output.ExpectedCount != 300 || output.Text == "" {
					t.Fatalf("analysis output %d=%+v", i, output)
				}
			}
		})
	}
}
