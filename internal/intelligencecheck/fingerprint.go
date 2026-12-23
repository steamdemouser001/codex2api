package intelligencecheck

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/codex2api/internal/lmfpd"
)

const (
	// SamplesPerChallenge matches dubias's default of three challenges per round.
	SamplesPerRun = 3
	// AttemptsPerSample allows one retry for a failed or invalid reply.
	AttemptsPerSample = 2
	// RetryDelay is the wait before retrying an invalid sample.
	RetryDelay = time.Second
)

// RunLeaseSeconds is the maximum time a run may take, including one retry per
// sample. It also covers the initial reference-data download when needed.
func RunLeaseSeconds(s Settings) int {
	return s.TimeoutSeconds*AttemptsPerSample + 30
}

// SampleAttempt records one upstream request for a challenge.
type SampleAttempt struct {
	Attempt        int    `json:"attempt"`
	State          string `json:"state"`
	DurationMS     int64  `json:"duration_ms"`
	ParsedNumbers  int    `json:"parsed_numbers"`
	MinimumNumbers int    `json:"minimum_numbers"`
	Accepted       bool   `json:"accepted"`
	ResponseModel  string `json:"response_model,omitempty"`
	Error          string `json:"error,omitempty"`
	InputTokens    int64  `json:"input_tokens,omitempty"`
	OutputTokens   int64  `json:"output_tokens,omitempty"`
	ReasoningTokens  int64             `json:"reasoning_tokens,omitempty"`
	CachedTokens     int64             `json:"cached_tokens,omitempty"`
	EffectiveContext map[string]string `json:"effective_context,omitempty"`
}

// SampleResult is the settled result for one challenge, matching the dubias
// sample shape while retaining request timing and token usage.
type SampleResult struct {
	Index          int             `json:"index"`
	ChallengeID    string          `json:"challenge_id"`
	ExpectedCount  int             `json:"expected_count"`
	State          string          `json:"state"`
	Output         string          `json:"output,omitempty"`
	ParsedNumbers  int             `json:"parsed_numbers"`
	MinimumNumbers int             `json:"minimum_numbers"`
	Accepted       bool            `json:"accepted"`
	DurationMS     int64           `json:"duration_ms"`
	ResponseModel  string          `json:"response_model,omitempty"`
	Error          string          `json:"error,omitempty"`
	Attempts       []SampleAttempt `json:"attempts,omitempty"`
	InputTokens     int64           `json:"input_tokens,omitempty"`
	OutputTokens    int64           `json:"output_tokens,omitempty"`
	ReasoningTokens int64           `json:"reasoning_tokens,omitempty"`
	CachedTokens    int64           `json:"cached_tokens,omitempty"`
	CredentialRejected bool         `json:"-"`
}

// ParseSample inspects a saved reply and reports whether it meets the dubias
// minimum sample threshold for the challenge.
func ParseSample(text string, expectedCount int) (parsed, minimum int, accepted bool) {
	minimum = lmfpd.MinimumNumbers(expectedCount)
	parsed = len(lmfpd.ParseNumbers(text))
	return parsed, minimum, parsed >= minimum
}

// Evaluate turns a fingerprint observation into the normal/degraded/error state.
// It never grades request failures or interruptions as degradation.
func Evaluate(o Observation, threshold float64) Result {
	r := Result{Status: "error", Error: o.Error}
	if o.Interrupted {
		r.Status = "interrupted"
		return r
	}
	if o.Error != "" {
		if r.Error == "" {
			r.Error = "检测请求未成功完成"
		}
		return r
	}
	if o.Analysis == nil {
		r.Error = "未产生指纹分析结果"
		return r
	}
	switch o.Analysis.Decision {
	case "scored":
		if o.Analysis.Probability == nil {
			// A ranking without calibration cannot satisfy a confidence policy.
			r.Status = "degraded"
			return r
		}
		if *o.Analysis.Probability >= threshold {
			r.Status = "normal"
		} else {
			r.Status = "degraded"
		}
	case "partial", "not_model", "unscorable":
		r.Status = "degraded"
	default:
		r.Error = "未知的指纹评分结果"
	}
	return r
}

// Detector is the subset of the dubias detector used by intelligence checks.
type Detector interface {
	BuiltAt() string
	GenerateChallenges(count int) ([]lmfpd.Challenge, error)
	Analyze(outputs []lmfpd.Output, strict bool) (*lmfpd.Analysis, error)
}

type dubiasDetector struct{ *lmfpd.Detector }

func (d dubiasDetector) GenerateChallenges(count int) ([]lmfpd.Challenge, error) {
	return lmfpd.GenerateChallenges(count)
}

var (
	detectorMu    sync.Mutex
	detectorCache Detector
)

// LoadDetector loads the dubias reference data and caches it for the process.
// DUBIAS_DATA_DIR reads a local directory (containing unified_bank.json and
// shared_detector.bin); DUBIAS_CACHE_PATH overrides the downloaded cache file.
// Errors are not cached so a later check can retry after network recovery.
func LoadDetector(ctx context.Context) (Detector, error) {
	detectorMu.Lock()
	defer detectorMu.Unlock()
	if detectorCache != nil {
		return detectorCache, nil
	}
	options := lmfpd.LoadOptions{
		Cache: strings.TrimSpace(os.Getenv("DUBIAS_CACHE_PATH")),
	}
	if dir := strings.TrimSpace(os.Getenv("DUBIAS_DATA_DIR")); dir != "" {
		options.Sources = []string{dir}
	}
	loaded, err := lmfpd.Load(ctx, options)
	if err != nil {
		return nil, fmt.Errorf("dubias 参考数据加载失败: %w", err)
	}
	detectorCache = dubiasDetector{Detector: loaded}
	return detectorCache, nil
}

// ResetDetectorCache is intended for tests that swap reference data.
func ResetDetectorCache() {
	detectorMu.Lock()
	detectorCache = nil
	detectorMu.Unlock()
}
