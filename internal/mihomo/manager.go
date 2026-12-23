package mihomo

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var ErrNotConfigured = errors.New("未配置 mihomo")

// ErrBackendRefreshFailed 表示 DB 事务已提交、但随后刷新代理池/运行时失败。
// 该错误下 runtime 与 DB 均已更新，调用方不得回滚旧 runtime；保存新 state 并在下轮重试刷新即可收敛。
var ErrBackendRefreshFailed = errors.New("mihomo 代理池运行时刷新失败: ")

// SyncCounts 是上层数据库/运行时应用同步后的计数。
type SyncCounts struct {
	Inserted         int
	Updated          int
	Retired          int
	Skipped          int
	ReplacedBindings int
}

// SyncBackend 由上层实现：将当前有效节点写入代理表并应用运行时变更。
type SyncBackend interface {
	ApplyMihomoSync(ctx context.Context, nodes []Node, activeKeys []string) (SyncCounts, error)
}

// ExistingProxyChecker 可选接口：让上层回答数据库里是否已有 mihomo 代理行，
// 用于在 mihomo 返回 0 节点但状态文件丢失时仍保护现有代理。
type ExistingProxyChecker interface {
	HasMihomoProxies(ctx context.Context) (bool, error)
}

// SyncBackendFunc 便于测试注入。
type SyncBackendFunc func(ctx context.Context, nodes []Node, activeKeys []string) (SyncCounts, error)

func (f SyncBackendFunc) ApplyMihomoSync(ctx context.Context, nodes []Node, activeKeys []string) (SyncCounts, error) {
	return f(ctx, nodes, activeKeys)
}

// SyncResult 是一次同步的节点清单与汇总。
type SyncResult struct {
	Nodes            []Node `json:"-"`
	NodeCount        int    `json:"node_count"`
	PortsUsed        int    `json:"ports_used"`
	Skipped          int    `json:"skipped"`
	Inserted         int    `json:"inserted"`
	Updated          int    `json:"updated"`
	Retired          int    `json:"retired"`
	ReplacedBindings int    `json:"-"`
	Reloaded         bool   `json:"reloaded"`
}

// Status 是管理接口暴露的同步状态，绝不包含 secret。
type Status struct {
	Configured      bool   `json:"configured"`
	Reachable       bool   `json:"reachable"`
	Version         string `json:"version"`
	NodeCount       int    `json:"node_count"`
	Skipped         int    `json:"skipped"`
	PortsUsed       int    `json:"ports_used"`
	PortBase        int    `json:"port_base"`
	PortCount       int    `json:"port_count"`
	RuntimeReloaded bool   `json:"runtime_reloaded"`
	LastAttemptAt   string `json:"last_attempt_at"`
	LastSuccessAt   string `json:"last_success_at"`
	LastError       string `json:"last_error"`
}

// UnconfiguredStatus 返回未配置 manager 时使用的状态结构。
func UnconfiguredStatus(cfg Config) Status {
	cfg = cfg.withDefaults()
	return Status{
		Configured: false,
		PortBase:   cfg.PortBase,
		PortCount:  cfg.PortCount,
	}
}

func formatStatusTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// Manager 负责与 mihomo 容器同步节点、端口与 runtime 配置。
type Manager struct {
	cfg     Config
	client  *Client
	backend SyncBackend

	syncMu   sync.Mutex
	statusMu sync.RWMutex
	status   Status

	// forceReload 在回滚/补偿失败后置位，强制下一次同步不跳过重载。
	forceReload      bool
	writeRuntimeFile func(path string, data []byte) error
	removeRuntimeFile func(path string) error

	logMu           sync.Mutex
	lastLoggedError string
	logf            func(format string, args ...any)
	now             func() time.Time
}

// NewManager 创建 manager。cfg 未配置 APIURL 时 Status().Configured 为 false，
// Sync 返回 ErrNotConfigured，Run 直接返回。
func NewManager(cfg Config, backend SyncBackend) *Manager {
	cfg = cfg.withDefaults()
	return &Manager{
		cfg:     cfg,
		client:  NewClient(cfg),
		backend: backend,
		status: Status{
			Configured: cfg.Configured(),
			PortBase:   cfg.PortBase,
			PortCount:  cfg.PortCount,
		},
		writeRuntimeFile: writeFileAtomic,
		removeRuntimeFile: func(path string) error {
			err := os.Remove(path)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return nil
		},
		logf: log.Printf,
		now:  time.Now,
	}
}

// Config 返回补齐默认值后的配置副本。
func (m *Manager) Config() Config {
	if m == nil {
		return ConfigFromEnv()
	}
	return m.cfg
}

// Configured 表示是否已配置 mihomo API。
func (m *Manager) Configured() bool {
	return m != nil && m.cfg.Configured()
}

// Status 返回线程安全的状态快照。nil manager 返回未配置状态。
func (m *Manager) Status() Status {
	if m == nil {
		return UnconfiguredStatus(ConfigFromEnv())
	}
	m.statusMu.RLock()
	defer m.statusMu.RUnlock()
	return m.status
}

func (m *Manager) sanitizeErrorText(text string) string {
	text = strings.TrimSpace(text)
	if m != nil {
		if secret := strings.TrimSpace(m.cfg.Secret); secret != "" {
			text = strings.ReplaceAll(text, secret, "****")
		}
		if m.client != nil {
			if secret := m.client.secret(); secret != "" {
				text = strings.ReplaceAll(text, secret, "****")
			}
		}
	}
	return truncateRunes(text, 300)
}

func (m *Manager) fail(err error, reachable bool) error {
	text := ""
	if err != nil {
		text = m.sanitizeErrorText(err.Error())
	}
	if text == "" {
		text = "mihomo 同步失败"
	}
	m.statusMu.Lock()
	m.status.Reachable = reachable
	m.status.LastError = text
	m.statusMu.Unlock()
	return errors.New(text)
}

func (m *Manager) recordAttempt(at time.Time) {
	m.statusMu.Lock()
	m.status.LastAttemptAt = formatStatusTime(at)
	m.statusMu.Unlock()
}

func (m *Manager) markAPIVersion(version string) {
	m.statusMu.Lock()
	m.status.Reachable = true
	m.status.Version = version
	m.statusMu.Unlock()
}

func (m *Manager) recordSuccess(version string, nodeCount, portsUsed, skipped int, reloaded bool) {
	m.statusMu.Lock()
	m.status.Reachable = true
	m.status.Version = version
	m.status.NodeCount = nodeCount
	m.status.Skipped = skipped
	m.status.PortsUsed = portsUsed
	m.status.RuntimeReloaded = reloaded
	m.status.LastSuccessAt = formatStatusTime(m.now())
	m.status.LastError = ""
	m.statusMu.Unlock()
}

// recordRefreshFailure 记录“runtime/DB/state 已更新但代理池运行时刷新失败”的可收敛错误。
// 保留上次 last_success_at，但同步更新计数与 last_error；下一轮成功同步会清除错误。
func (m *Manager) recordRefreshFailure(version string, result SyncResult, err error) error {
	text := ""
	if err != nil {
		text = m.sanitizeErrorText(err.Error())
	}
	if text == "" {
		text = "mihomo 同步失败"
	}
	m.statusMu.Lock()
	m.status.Reachable = true
	m.status.Version = version
	m.status.NodeCount = result.NodeCount
	m.status.Skipped = result.Skipped
	m.status.PortsUsed = result.PortsUsed
	m.status.RuntimeReloaded = result.Reloaded
	m.status.LastError = text
	m.statusMu.Unlock()
	return errors.New(text)
}

func (m *Manager) hasExistingMihomo(ctx context.Context, state State) (bool, error) {
	if len(state.PortMap) > 0 || len(state.Nodes) > 0 {
		return true, nil
	}
	checker, ok := m.backend.(ExistingProxyChecker)
	if !ok || checker == nil {
		return false, nil
	}
	return checker.HasMihomoProxies(ctx)
}

// Sync 单飞执行一次完整同步：
// 读取 mihomo API -> 分配稳定端口 -> 生成/重载 runtime -> 通过 backend 更新 DB/运行时 -> 保存状态。
// API 不可达、返回 0 节点且已有 mihomo 代理、重载失败或 backend 失败时不会破坏现有代理与状态。
func (m *Manager) Sync(ctx context.Context) (SyncResult, error) {
	if m == nil || !m.cfg.Configured() {
		return SyncResult{}, ErrNotConfigured
	}
	m.syncMu.Lock()
	defer m.syncMu.Unlock()

	started := m.now()
	m.recordAttempt(started)

	version, err := m.client.Version(ctx)
	if err != nil {
		return SyncResult{}, m.fail(fmt.Errorf("mihomo 服务不可达: %s", truncateRunes(err.Error(), 160)), false)
	}
	m.markAPIVersion(version)

	nodes, err := m.client.LiveNodes(ctx)
	if err != nil {
		return SyncResult{}, m.fail(fmt.Errorf("mihomo 服务不可达: %s", truncateRunes(err.Error(), 160)), false)
	}

	state := loadState(statePath(m.cfg.SharedDir), m.cfg.PortBase, m.cfg.PortCount)
	if len(nodes) == 0 {
		hasExisting, err := m.hasExistingMihomo(ctx, state)
		if err != nil {
			return SyncResult{}, m.fail(fmt.Errorf("检查现有 mihomo 代理失败: %s", truncateRunes(err.Error(), 140)), true)
		}
		if hasExisting {
			return SyncResult{}, m.fail(errors.New("mihomo 返回 0 个节点，已保留现有代理"), true)
		}
	}

	keys := make([]string, 0, len(nodes))
	for _, node := range nodes {
		keys = append(keys, node.Key)
	}
	existingPorts := remapStatePorts(nodes, state, m.cfg.PortBase, m.cfg.PortCount)
	portMap, skippedKeys := ComputePortMap(keys, existingPorts, m.cfg.PortBase, m.cfg.PortCount)
	skipped := len(skippedKeys)

	active := make([]Node, 0, len(portMap))
	activeKeys := make([]string, 0, len(portMap))
	for _, node := range nodes {
		port, ok := portMap[node.Key]
		if !ok {
			continue
		}
		node.Port = port
		node.URL = ProxyURL(m.cfg.ProxyHost, port)
		active = append(active, node)
		activeKeys = append(activeKeys, node.Key)
	}

	outcome, err := m.applyRuntimeConfig(ctx, active)
	if err != nil {
		return SyncResult{}, m.fail(err, true)
	}

	counts := SyncCounts{}
	var refreshErr error
	if m.backend != nil {
		counts, err = m.backend.ApplyMihomoSync(ctx, active, activeKeys)
		if err != nil {
			if errors.Is(err, ErrBackendRefreshFailed) {
				// DB 事务已提交、runtime 已更新：不回滚 runtime，继续保存新 state。
				refreshErr = err
			} else {
				compErr := m.compensateRuntime(ctx, outcome)
				if compErr != nil {
					m.forceReload = true
					return SyncResult{}, m.fail(fmt.Errorf("同步代理数据失败: %s；恢复路由配置失败: %s",
						truncateRunes(err.Error(), 160), truncateRunes(compErr.Error(), 140)), true)
				}
				return SyncResult{}, m.fail(fmt.Errorf("同步代理数据失败: %s", truncateRunes(err.Error(), 160)), true)
			}
		}
	}
	skipped += counts.Skipped

	identities := make(map[string]NodeIdentity, len(active))
	for _, node := range active {
		identities[node.Key] = NodeIdentity{
			Name:     strings.TrimSpace(node.Name),
			Provider: strings.TrimSpace(node.Provider),
			NodeType: strings.TrimSpace(node.Type),
		}
	}
	if err := saveState(statePath(m.cfg.SharedDir), State{PortMap: portMap, Nodes: identities}); err != nil {
		if refreshErr != nil {
			return SyncResult{}, m.fail(fmt.Errorf("保存 mihomo 状态失败: %s；%s",
				truncateRunes(err.Error(), 140), refreshErr.Error()), true)
		}
		return SyncResult{}, m.fail(fmt.Errorf("保存 mihomo 状态失败: %s", truncateRunes(err.Error(), 140)), true)
	}

	result := SyncResult{
		Nodes:            active,
		NodeCount:        len(active),
		PortsUsed:        len(portMap),
		Skipped:          skipped,
		Inserted:         counts.Inserted,
		Updated:          counts.Updated,
		Retired:          counts.Retired,
		ReplacedBindings: counts.ReplacedBindings,
		Reloaded:         outcome.reloaded,
	}
	if refreshErr != nil {
		return result, m.recordRefreshFailure(version, result, refreshErr)
	}
	m.recordSuccess(version, result.NodeCount, result.PortsUsed, result.Skipped, outcome.reloaded)
	return result, nil
}

type runtimeReloadOutcome struct {
	reloaded  bool
	oldText   string
	oldExists bool
}

func allGroupsLoaded(live map[string]ProxyInfo, nodes []Node) bool {
	if len(nodes) == 0 {
		return true
	}
	for _, node := range nodes {
		if _, ok := live[NodeGroupName(node.Key)]; !ok {
			return false
		}
	}
	return true
}

func (m *Manager) restoreRuntimeFile(runtimePath, oldText string, oldExists bool) error {
	if oldExists {
		return m.writeRuntimeFile(runtimePath, []byte(oldText))
	}
	return m.removeRuntimeFile(runtimePath)
}

// compensateRuntime 在 DB backend 失败后尽力把 runtime 恢复为本次同步前的内容并重新 reload。
func (m *Manager) compensateRuntime(ctx context.Context, outcome runtimeReloadOutcome) error {
	if !outcome.reloaded {
		return nil
	}
	compCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 40*time.Second)
	defer cancel()
	runtimePath := filepath.Join(m.cfg.SharedDir, RuntimeConfigName)
	if err := m.restoreRuntimeFile(runtimePath, outcome.oldText, outcome.oldExists); err != nil {
		return err
	}
	reloadPath := m.cfg.RemoteRuntimePath()
	if !outcome.oldExists {
		reloadPath = m.cfg.RemoteBasePath()
	}
	return m.client.ReloadConfig(compCtx, reloadPath, 25*time.Second)
}

func (m *Manager) applyRuntimeConfig(ctx context.Context, nodes []Node) (runtimeReloadOutcome, error) {
	basePath := filepath.Join(m.cfg.SharedDir, BaseConfigName)
	baseBytes, err := os.ReadFile(basePath)
	if err != nil {
		return runtimeReloadOutcome{}, fmt.Errorf("无法读取共享 mihomo 配置 %s（%s）", basePath, truncateRunes(err.Error(), 100))
	}
	baseText := string(baseBytes)
	if strings.TrimSpace(baseText) == "" {
		return runtimeReloadOutcome{}, fmt.Errorf("共享 mihomo 配置为空: %s", basePath)
	}
	desired, err := BuildRuntimeConfig(baseText, nodes)
	if err != nil {
		return runtimeReloadOutcome{}, fmt.Errorf("生成路由配置失败: %s", truncateRunes(err.Error(), 200))
	}

	runtimePath := filepath.Join(m.cfg.SharedDir, RuntimeConfigName)
	oldText, oldExists, err := readRuntimeConfig(runtimePath)
	if err != nil {
		return runtimeReloadOutcome{}, fmt.Errorf("读取路由配置失败: %s", truncateRunes(err.Error(), 140))
	}
	outcome := runtimeReloadOutcome{oldText: oldText, oldExists: oldExists}

	if oldExists && oldText == desired && !m.forceReload {
		if len(nodes) == 0 {
			return outcome, nil
		}
		live, err := m.client.Proxies(ctx)
		if err != nil {
			return runtimeReloadOutcome{}, fmt.Errorf("mihomo API 不可达: %s", truncateRunes(err.Error(), 140))
		}
		if allGroupsLoaded(live, nodes) {
			return outcome, nil
		}
	}

	if err := m.writeRuntimeFile(runtimePath, []byte(desired)); err != nil {
		return runtimeReloadOutcome{}, fmt.Errorf("写入路由配置失败: %s", truncateRunes(err.Error(), 140))
	}
	if err := m.client.ReloadConfig(ctx, m.cfg.RemoteRuntimePath(), 25*time.Second); err != nil {
		restoreErr := m.restoreRuntimeFile(runtimePath, oldText, oldExists)
		if restoreErr != nil {
			m.forceReload = true
			return runtimeReloadOutcome{}, fmt.Errorf("mihomo 重载路由配置失败: %s；回滚路由配置失败: %s",
				truncateRunes(err.Error(), 160), truncateRunes(restoreErr.Error(), 140))
		}
		return runtimeReloadOutcome{}, fmt.Errorf("mihomo 重载路由配置失败: %s", truncateRunes(err.Error(), 160))
	}
	m.forceReload = false
	outcome.reloaded = true
	return outcome, nil
}

// Run 阻塞运行周期同步：启动先异步触发一次（在调用方 goroutine 内），之后按间隔执行。
func (m *Manager) Run(ctx context.Context) {
	if m == nil || !m.cfg.Configured() {
		return
	}
	m.runOnce(ctx)
	ticker := time.NewTicker(m.cfg.SyncInterval())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.runOnce(ctx)
		}
	}
}

func (m *Manager) runOnce(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	if _, err := m.Sync(ctx); err != nil {
		if ctx.Err() == nil {
			m.logErrorOnce(err)
		}
		return
	}
	m.resetLoggedError()
}

func (m *Manager) logErrorOnce(err error) {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	msg = m.sanitizeErrorText(msg)
	m.logMu.Lock()
	changed := msg != m.lastLoggedError
	if changed {
		m.lastLoggedError = msg
	}
	m.logMu.Unlock()
	if changed && m.logf != nil {
		m.logf("mihomo 同步失败: %s", msg)
	}
}

func (m *Manager) resetLoggedError() {
	m.logMu.Lock()
	m.lastLoggedError = ""
	m.logMu.Unlock()
}
