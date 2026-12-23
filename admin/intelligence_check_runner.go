package admin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/codex2api/auth"
	"github.com/codex2api/database"
	ic "github.com/codex2api/internal/intelligencecheck"
	"github.com/codex2api/internal/lmfpd"
	"github.com/codex2api/proxy"
)

func (h *Handler) StartIntelligenceChecks(ctx context.Context, deviceConfig ...*proxy.DeviceProfileConfig) {
	if len(deviceConfig) > 0 {
		h.intelligenceDeviceConfig = deviceConfig[0]
	}
	if h.db == nil || h.store == nil {
		return
	}
	h.intelligenceOnce.Do(func() {
		h.intelligenceWG.Add(1)
		go func() {
			defer h.intelligenceWG.Done()
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				if ctx.Err() != nil {
					return
				}
				if err := h.intelligenceTick(ctx); err != nil && ctx.Err() == nil {
					log.Printf("降智检测调度失败: %v", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
		// Warm up the reference data in the background so the first scheduled
		// run does not spend its request timeout on the initial download.
		go func() {
			loadCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
			defer cancel()
			if _, err := h.loadIntelligenceDetector(loadCtx); err != nil && ctx.Err() == nil {
				log.Printf("降智检测参考数据预加载失败（将在检测时重试）: %v", err)
			}
		}()
	})
}
func (h *Handler) WaitIntelligenceChecks() { h.intelligenceWG.Wait() }
func (h *Handler) intelligenceTick(ctx context.Context) error {
	opCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, err := h.db.ExpireIntelligenceCheckLeases(opCtx, time.Now()); err != nil {
		return err
	}
	hold := func(id int64, model string) (time.Time, bool) {
		return h.intelligenceQuotaHold(h.store.FindByID(id), model)
	}
	if _, err := h.db.EnqueueDueIntelligenceChecks(opCtx, time.Now(), 100, hold); err != nil {
		return err
	}
	for i := 0; i < 100 && ctx.Err() == nil; i++ {
		var token [16]byte
		if _, err := rand.Read(token[:]); err != nil {
			return err
		}
		owner := hex.EncodeToString(token[:])
		run, err := h.db.ClaimIntelligenceCheck(opCtx, owner, time.Now(), 30*time.Second)
		if err != nil {
			return err
		}
		if run == nil {
			return nil
		}
		account := h.store.FindByID(run.AccountID)
		if account != nil && !h.store.TryAcquireIntelligenceCheck(account) {
			if err := h.db.RequeueIntelligenceCheck(opCtx, run.ID, owner, time.Now()); err != nil {
				return err
			}
			continue
		}
		h.intelligenceWG.Add(1)
		go func(run database.IntelligenceCheckRun) {
			defer h.intelligenceWG.Done()
			if account != nil {
				defer h.store.Release(account)
			}
			h.runIntelligenceCheck(ctx, run, account)
		}(*run)
	}
	return nil
}

// intelligenceQuotaHold reports whether a detector request to account would
// only be rejected for rate-limit or quota reasons, and when that should end.
func (h *Handler) intelligenceQuotaHold(account *auth.Account, model string) (time.Time, bool) {
	if account == nil {
		return time.Time{}, false
	}
	return account.IntelligenceCheckQuotaHold(model, proxy.DispatchPolicyForModel(model), time.Now())
}

func (h *Handler) loadIntelligenceDetector(ctx context.Context) (ic.Detector, error) {
	if h.intelligenceDetector != nil {
		return h.intelligenceDetector(ctx)
	}
	return ic.LoadDetector(ctx)
}

func (h *Handler) runIntelligenceCheck(parent context.Context, run database.IntelligenceCheckRun, account *auth.Account) {
	started := time.Now()
	ctx, cancel := context.WithTimeout(parent, time.Duration(ic.RunLeaseSeconds(run.Settings))*time.Second)
	var interrupted bool
	var fatalError string
	if h.db != nil {
		if err := h.db.ValidateIntelligenceCheckAccountSettings(ctx, run.Settings, run.Channel, run.AccountID); err != nil {
			fatalError = "配置错误：" + err.Error()
			interrupted = true
		}
	}
	// A rate-limited or exhausted account says nothing about model quality, so
	// neither outcome below is graded. An automatic check that was queued before
	// the limit was known is not sent; an explicit manual check still is.
	if fatalError == "" && run.Source == "automatic" {
		if _, held := h.intelligenceQuotaHold(account, run.Model); held {
			fatalError = "账号限流或额度耗尽，已跳过本次自动检测"
			interrupted = true
		}
	}
	var detector ic.Detector
	var challenges []lmfpd.Challenge
	var samples []ic.SampleResult
	if fatalError == "" && !interrupted {
		var err error
		detector, err = h.loadIntelligenceDetector(ctx)
		if err != nil {
			fatalError = err.Error()
		} else {
			challenges, err = detector.GenerateChallenges(ic.SamplesPerRun)
			if err != nil {
				fatalError = "指纹挑战生成失败: " + err.Error()
			}
		}
	}
	if fatalError == "" && !interrupted && len(challenges) > 0 {
		samples = make([]ic.SampleResult, len(challenges))
		var wg sync.WaitGroup
		for index, challenge := range challenges {
			index, challenge := index, challenge
			wg.Add(1)
			go func() {
				defer wg.Done()
				samples[index] = h.runIntelligenceSample(ctx, account, run, index, challenge)
			}()
		}
		wg.Wait()
	}
	cancel()

	interruptErr, transportErr := "", ""
	credentialRejected := false
	allAccepted := len(samples) == len(challenges) && len(samples) > 0
	var inputTokens, outputTokens, reasoningTokens, cachedTokens int64
	var responseModel string
	var outputParts []string
	var effectiveContext map[string]string
	for _, s := range samples {
		if s.CredentialRejected {
			credentialRejected = true
		}
		if s.State == "interrupted" && interruptErr == "" {
			interruptErr = s.Error
			if interruptErr == "" {
				interruptErr = "检测被中断"
			}
		}
		if (s.State == "error" || s.State == "cancelled") && transportErr == "" {
			transportErr = s.Error
			if transportErr == "" {
				transportErr = "样本请求失败"
			}
		}
		if !s.Accepted {
			allAccepted = false
		}
		// samples are indexed by challenge index, so the first nonempty values
		// keep the audit fields deterministic.
		if responseModel == "" && s.ResponseModel != "" {
			responseModel = s.ResponseModel
		}
		if text := strings.TrimSpace(s.Output); text != "" {
			outputParts = append(outputParts, text)
		}
		if effectiveContext == nil {
			for _, attempt := range s.Attempts {
				if len(attempt.EffectiveContext) > 0 {
					effectiveContext = copyStringMap(attempt.EffectiveContext)
					break
				}
			}
		}
		inputTokens += s.InputTokens
		outputTokens += s.OutputTokens
		reasoningTokens += s.ReasoningTokens
		cachedTokens += s.CachedTokens
	}
	if interruptErr != "" {
		interrupted = true
		if fatalError == "" {
			fatalError = interruptErr
		}
	} else if transportErr != "" && fatalError == "" {
		fatalError = "部分样本请求失败：" + transportErr
	}
	observation := ic.Observation{
		CredentialRejected: credentialRejected,
		Interrupted:        interrupted,
		Error:              fatalError,
		Complete:           allAccepted && fatalError == "",
		DurationMS:         time.Since(started).Milliseconds(),
		Output:             strings.Join(outputParts, "\n\n"),
		ResponseModel:      responseModel,
		InputTokens:        inputTokens,
		OutputTokens:       outputTokens,
		ReasoningTokens:    reasoningTokens,
		CachedTokens:       cachedTokens,
		EffectiveContext:   effectiveContext,
		Challenges:         challenges,
		Samples:            samples,
	}
	if detector != nil {
		observation.DetectorBuiltAt = detector.BuiltAt()
	}
	if detector != nil && !interrupted && len(samples) > 0 {
		outputs := make([]lmfpd.Output, len(samples))
		for i, s := range samples {
			text := ""
			if s.Accepted {
				text = s.Output
			}
			outputs[i] = lmfpd.Output{Text: text, ExpectedCount: s.ExpectedCount}
		}
		analysis, err := detector.Analyze(outputs, false)
		if err != nil {
			if observation.Error == "" {
				observation.Error = "指纹评分失败: " + err.Error()
			}
		} else if analysis != nil {
			observation.Analysis = analysis
			observation.Prediction = analysis.Prediction
			observation.Probability = analysis.Probability
			observation.Decision = analysis.Decision
		}
	}
	if parent.Err() != nil {
		observation.Interrupted = true
		observation.Error = "服务关闭，检测已中断"
		observation.Complete = false
	}
	finishCtx, finishCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer finishCancel()
	committed, err := h.db.FinishIntelligenceCheck(finishCtx, run.ID, run.LeaseOwner, observation, time.Now())
	if err != nil {
		log.Printf("降智检测 %d 保存失败: %v", run.ID, err)
		return
	}
	if committed {
		if err = h.store.RefreshIntelligenceAccount(finishCtx, run.AccountID); err != nil {
			log.Printf("降智检测 %d 调度同步失败，等待 outbox: %v", run.ID, err)
		}
		h.invalidateAccountSnapshotCaches()
	}
}

// runIntelligenceSample sends one dubias challenge and retries once when the
// reply is missing, failed, or below dubias's minimum valid-number threshold.
func (h *Handler) runIntelligenceSample(ctx context.Context, account *auth.Account, run database.IntelligenceCheckRun, index int, challenge lmfpd.Challenge) ic.SampleResult {
	result := ic.SampleResult{Index: index, ChallengeID: challenge.ID, ExpectedCount: challenge.ExpectedCount, State: "error"}
	for attempt := 1; attempt <= ic.AttemptsPerSample; attempt++ {
		if ctx.Err() != nil {
			result.State = "cancelled"
			result.Error = "检测已取消"
			return result
		}
		reqCtx, cancel := context.WithTimeout(ctx, time.Duration(run.Settings.TimeoutSeconds)*time.Second)
		execution := h.executeIntelligenceCheck(reqCtx, account, run.Model, run.ReasoningEffort, challenge.Prompt)
		cancel()
		parsed, minimum, accepted := ic.ParseSample(execution.Output, challenge.ExpectedCount)
		attemptResult := ic.SampleAttempt{
			Attempt: attempt, DurationMS: execution.DurationMS, ParsedNumbers: parsed, MinimumNumbers: minimum,
			Accepted: accepted, ResponseModel: execution.ResponseModel, Error: execution.Error,
			InputTokens: int64(execution.InputTokens), OutputTokens: int64(execution.OutputTokens),
			ReasoningTokens: int64(execution.ReasoningTokens), CachedTokens: int64(execution.CachedTokens),
			EffectiveContext: copyStringMap(execution.EffectiveContext),
		}
		switch {
		case execution.Interrupted:
			attemptResult.State = "interrupted"
		case execution.Error != "" || !execution.Complete:
			attemptResult.State = "error"
			if attemptResult.Error == "" {
				attemptResult.Error = "上游未返回完整响应"
			}
		case !accepted:
			attemptResult.State = "invalid"
			attemptResult.Error = "有效数字不足"
		default:
			attemptResult.State = "complete"
		}
		result.Attempts = append(result.Attempts, attemptResult)
		result.DurationMS += execution.DurationMS
		result.ParsedNumbers, result.MinimumNumbers = parsed, minimum
		result.InputTokens += int64(execution.InputTokens)
		result.OutputTokens += int64(execution.OutputTokens)
		result.ReasoningTokens += int64(execution.ReasoningTokens)
		result.CachedTokens += int64(execution.CachedTokens)
		if execution.ResponseModel != "" {
			result.ResponseModel = execution.ResponseModel
		}
		if execution.Output != "" {
			result.Output = execution.Output
		}
		if attemptResult.State == "complete" {
			result.State = "complete"
			result.Accepted = true
			result.Error = ""
			return result
		}
		result.Error = attemptResult.Error
		if execution.CredentialRejected {
			result.CredentialRejected = true
		}
		if execution.Interrupted {
			result.State = "interrupted"
			if result.Error == "" {
				result.Error = "检测被中断"
			}
			return result
		}
		if execution.CredentialRejected {
			// Preserve the existing credential-generation block: the result is
			// graded as an error, never as degradation, and is not retried.
			result.State = "error"
			if result.Error == "" {
				result.Error = "凭据被上游拒绝"
			}
			return result
		}
		if execution.Error != "" && account != nil {
			if _, held := h.intelligenceQuotaHold(account, run.Model); held {
				result.State = "interrupted"
				result.Error = "账号限流或额度耗尽，本次检测不计入结果：" + execution.Error
				return result
			}
		}
		if attemptResult.State == "invalid" {
			result.State = "invalid"
		} else {
			result.State = "error"
		}
		if attempt < ic.AttemptsPerSample {
			timer := time.NewTimer(ic.RetryDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				result.State = "cancelled"
				result.Error = "检测已取消"
				return result
			case <-timer.C:
			}
		}
	}
	return result
}

func copyStringMap(source map[string]string) map[string]string {
	if len(source) == 0 {
		return nil
	}
	copied := make(map[string]string, len(source))
	for key, value := range source {
		copied[key] = value
	}
	return copied
}
