package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/codex2api/database"
	"github.com/codex2api/internal/i18n"
	"github.com/codex2api/internal/mihomo"
	"github.com/gin-gonic/gin"
)

// ApplyMihomoSync 实现 mihomo.SyncBackend：把当前有效节点写入代理表，
// 并同步账号绑定与运行时代理池。退役与 URL 变更都通过一次运行时刷新收口。
func (h *Handler) ApplyMihomoSync(ctx context.Context, nodes []mihomo.Node, activeKeys []string) (mihomo.SyncCounts, error) {
	if h == nil || h.db == nil {
		return mihomo.SyncCounts{}, errors.New("数据库未初始化")
	}
	_ = activeKeys
	inputs := make([]database.MihomoProxyInput, 0, len(nodes))
	for _, node := range nodes {
		inputs = append(inputs, database.MihomoProxyInput{
			NodeKey:  node.Key,
			URL:      node.URL,
			Label:    node.Name,
			Provider: node.Provider,
			NodeType: node.Type,
		})
	}
	res, err := h.db.UpsertMihomoProxies(ctx, inputs)
	if err != nil {
		return mihomo.SyncCounts{}, err
	}
	counts := mihomo.SyncCounts{
		Inserted:         res.Inserted,
		Updated:          res.Updated,
		Retired:          res.Retired,
		Skipped:          res.Skipped,
		ReplacedBindings: res.ReplacedBindings,
	}

	if h.store != nil {
		for _, change := range res.URLChanges {
			for _, accountID := range change.AccountIDs {
				h.store.ApplyAccountProxyURL(accountID, change.NewURL)
			}
		}
	}

	allRemovedURLs, removedURLs := mihomoProxyURLChangeCandidates(res)
	if h.store != nil {
		for _, accountID := range res.UnboundAccountIDs {
			h.store.ClearAccountProxyURLIfMatches(accountID, allRemovedURLs)
		}
	}

	if len(removedURLs) > 0 || len(res.UnboundAccountIDs) > 0 {
		if err := h.applyRetiredProxiesToRuntime(removedURLs, res.UnboundAccountIDs); err != nil {
			return counts, fmt.Errorf("%w%s", mihomo.ErrBackendRefreshFailed, err.Error())
		}
	} else if err := h.reloadProxyPool(); err != nil {
		return counts, fmt.Errorf("%w%s", mihomo.ErrBackendRefreshFailed, err.Error())
	}
	return counts, nil
}

// mihomoProxyURLChangeCandidates 返回所有旧/退役 URL（用于清理账号绑定）以及
// 可安全从运行时移除的 URL；若旧 URL 已成为其他行新 URL，不得从运行时移除。
func mihomoProxyURLChangeCandidates(res database.MihomoProxySyncResult) (all []string, removed []string) {
	newURLs := make(map[string]struct{}, len(res.URLChanges))
	for _, change := range res.URLChanges {
		if change.NewURL != "" {
			newURLs[change.NewURL] = struct{}{}
		}
	}
	all = make([]string, 0, len(res.URLChanges)+len(res.RetiredProxyURLs))
	removed = make([]string, 0, len(res.URLChanges)+len(res.RetiredProxyURLs))
	seen := make(map[string]struct{}, len(res.URLChanges)+len(res.RetiredProxyURLs))
	add := func(url string) {
		if url == "" {
			return
		}
		if _, dup := seen[url]; dup {
			return
		}
		seen[url] = struct{}{}
		all = append(all, url)
		if _, superseded := newURLs[url]; !superseded {
			removed = append(removed, url)
		}
	}
	for _, change := range res.URLChanges {
		add(change.OldURL)
	}
	for _, url := range res.RetiredProxyURLs {
		add(url)
	}
	return all, removed
}

// HasMihomoProxies 实现 mihomo.ExistingProxyChecker：用于状态丢失时的 0 节点保护。
func (h *Handler) HasMihomoProxies(ctx context.Context) (bool, error) {
	if h == nil || h.db == nil {
		return false, nil
	}
	return h.db.HasMihomoProxies(ctx)
}

func (h *Handler) mihomoStatus() mihomo.Status {
	if h == nil || h.mihomoManager == nil {
		return mihomo.UnconfiguredStatus(mihomo.ConfigFromEnv())
	}
	return h.mihomoManager.Status()
}

// GetMihomoStatus 返回 mihomo 同步状态（不含 secret）。
func (h *Handler) GetMihomoStatus(c *gin.Context) {
	c.JSON(http.StatusOK, h.mihomoStatus())
}

// SyncMihomo 立即执行一次 mihomo 节点同步。
func (h *Handler) SyncMihomo(c *gin.Context) {
	if h == nil || h.mihomoManager == nil || !h.mihomoManager.Configured() {
		writeError(c, http.StatusBadRequest, "未配置 mihomo")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 90*time.Second)
	defer cancel()

	result, err := h.mihomoManager.Sync(ctx)
	status := h.mihomoManager.Status()
	if err != nil {
		if errors.Is(err, mihomo.ErrNotConfigured) {
			writeError(c, http.StatusBadRequest, "未配置 mihomo")
			return
		}
		c.JSON(http.StatusBadGateway, gin.H{
			"error":  i18n.ForRequest(c.Request, err.Error()),
			"status": status,
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"message":  i18n.ForRequest(c.Request, fmt.Sprintf("已同步 %d 个节点", result.NodeCount)),
		"inserted": result.Inserted,
		"updated":  result.Updated,
		"retired":  result.Retired,
		"skipped":  result.Skipped,
		"status":   status,
	})
}

// StartMihomoSync 启动周期同步 goroutine（首次启动立即触发一次同步）。
// 未配置 mihomo 时不启动任何后台任务。
func (h *Handler) StartMihomoSync(ctx context.Context) {
	if h == nil || h.mihomoManager == nil || !h.mihomoManager.Configured() {
		return
	}
	manager := h.mihomoManager
	h.mihomoStartOnce.Do(func() {
		h.mihomoWG.Add(1)
		go func() {
			defer h.mihomoWG.Done()
			manager.Run(ctx)
		}()
	})
}

// WaitMihomoSync 等待周期同步 goroutine 退出（服务关闭时调用）。
func (h *Handler) WaitMihomoSync() {
	if h == nil {
		return
	}
	h.mihomoWG.Wait()
}
