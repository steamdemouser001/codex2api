package admin

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"

	ic "github.com/codex2api/internal/intelligencecheck"
	"github.com/codex2api/internal/lmfpd"
)

// fakeFingerprintDetector lets runner tests avoid downloading the dubias
// reference data while keeping the real challenge/sample pipeline.
type fakeFingerprintDetector struct {
	mu          sync.Mutex
	probability float64
	decision    string
	outputs     []lmfpd.Output
	calls       int
}

func newFakeFingerprintDetector(probability float64) *fakeFingerprintDetector {
	return &fakeFingerprintDetector{probability: probability, decision: "scored"}
}

func (f *fakeFingerprintDetector) BuiltAt() string { return "test-bank" }

func (f *fakeFingerprintDetector) GenerateChallenges(count int) ([]lmfpd.Challenge, error) {
	if count < 1 || count > 3 {
		return nil, fmt.Errorf("invalid count %d", count)
	}
	challenges := make([]lmfpd.Challenge, count)
	for i := range challenges {
		challenges[i] = lmfpd.Challenge{
			ID: fmt.Sprintf("probe-test-%d", i+1), ExpectedCount: 300,
			Prompt: fmt.Sprintf("测试挑战 %d，请输出 300 个 1 到 355 的整数。", i+1),
		}
	}
	return challenges, nil
}

func (f *fakeFingerprintDetector) Analyze(outputs []lmfpd.Output, strict bool) (*lmfpd.Analysis, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.outputs = append([]lmfpd.Output(nil), outputs...)
	decision := f.decision
	if decision == "" {
		decision = "scored"
	}
	probability := f.probability
	analysis := &lmfpd.Analysis{Decision: decision, Method: "shared-detector-v2"}
	if decision == "scored" {
		p := probability
		analysis.Prediction = "gpt-6-astra"
		analysis.PredictionName = "gpt-6-astra"
		analysis.FamilyPrediction = "gpt"
		analysis.FamilyPredictionName = "GPT"
		analysis.Probability = &p
		analysis.RankingScore = &p
		score := p
		other := 1 - p
		analysis.Results = []lmfpd.AnalysisResult{
			{Model: "gpt-6-astra", DisplayName: "gpt-6-astra", Family: "gpt", FamilyName: "GPT", Score: score, Probability: &p},
			{Model: "gpt-5.6-sol", DisplayName: "gpt-5.6-sol", Family: "gpt", FamilyName: "GPT", Score: other, Probability: &other},
		}
		analysis.ProbabilityStatus = "reference_calibrated"
		analysis.UsedOutputs = len(outputs)
	}
	return analysis, nil
}

func (f *fakeFingerprintDetector) snapshot() ([]lmfpd.Output, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]lmfpd.Output(nil), f.outputs...), f.calls
}

var intelligenceFingerprintReply = func() string {
	parts := make([]string, 320)
	for i := range parts {
		parts[i] = strconv.Itoa((i*47+13)%355 + 1)
	}
	return strings.Join(parts, ", ")
}()

var intelligenceFingerprintSuccess = `{"type":"response.completed","response":{"status":"completed","model":"gpt-5.4","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"` + intelligenceFingerprintReply + `"}]}],"usage":{"input_tokens":4,"output_tokens":320,"input_tokens_details":{"cached_tokens":2}}}}`

func fakeDetectorProvider(detector *fakeFingerprintDetector) func(context.Context) (ic.Detector, error) {
	return func(context.Context) (ic.Detector, error) { return detector, nil }
}
