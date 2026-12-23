// Package mihomo 对接 codex2api 专用 mihomo 容器：通过 REST API 读取节点、
// 生成并重载每节点 listener 的 runtime 配置、维护稳定端口映射与同步状态。
package mihomo

import (
	"net/url"
	"strings"
	"time"

	"github.com/codex2api/config"
)

const (
	// DefaultRemoteConfigDir 是 mihomo 容器内配置目录。
	DefaultRemoteConfigDir = config.DefaultMihomoRemoteConfigDir
	// DefaultSharedDir 是 codex2api 与 mihomo 容器共享的配置目录。
	DefaultSharedDir = config.DefaultMihomoSharedDir
	// DefaultProxyHost 是账号代理 URL 使用的默认主机名。
	DefaultProxyHost = config.DefaultMihomoProxyHost
	// DefaultPortBase / DefaultPortCount 是出口 HTTP listener 端口池默认值。
	DefaultPortBase  = config.DefaultMihomoPortBase
	DefaultPortCount = config.DefaultMihomoPortCount
	// DefaultSyncIntervalSeconds 是后台同步周期默认值。
	DefaultSyncIntervalSeconds = config.DefaultMihomoSyncIntervalSecs

	BaseConfigName    = "config.yaml"
	RuntimeConfigName = "codex2api-runtime.yaml"
	StateFileName     = "codex2api-mihomo-state.json"
)

// Config 是 mihomo 对接运行配置。
type Config struct {
	APIURL              string
	Secret              string
	SharedDir           string
	RemoteConfigDir     string
	ProxyHost           string
	PortBase            int
	PortCount           int
	SyncIntervalSeconds int
}

// FromConfig 从 config.MihomoConfig 构建并补齐默认值。
func FromConfig(cfg config.MihomoConfig) Config {
	return Config{
		APIURL:              cfg.APIURL,
		Secret:              cfg.Secret,
		SharedDir:           cfg.SharedDir,
		RemoteConfigDir:     cfg.RemoteConfigDir,
		ProxyHost:           cfg.ProxyHost,
		PortBase:            cfg.PortBase,
		PortCount:           cfg.PortCount,
		SyncIntervalSeconds: cfg.SyncIntervalSeconds,
	}.withDefaults()
}

// ConfigFromEnv 直接从 CODEX_MIHOMO_* 环境变量解析配置。
func ConfigFromEnv() Config {
	return FromConfig(config.LoadMihomoConfigFromEnv())
}

func (c Config) withDefaults() Config {
	c.APIURL = strings.TrimRight(strings.TrimSpace(c.APIURL), "/")
	c.Secret = strings.TrimSpace(c.Secret)
	c.SharedDir = strings.TrimSpace(c.SharedDir)
	if c.SharedDir == "" {
		c.SharedDir = DefaultSharedDir
	}
	c.RemoteConfigDir = strings.TrimRight(strings.TrimSpace(c.RemoteConfigDir), "/")
	if c.RemoteConfigDir == "" {
		c.RemoteConfigDir = DefaultRemoteConfigDir
	}
	c.ProxyHost = strings.TrimSpace(c.ProxyHost)
	if c.ProxyHost == "" {
		c.ProxyHost = DefaultProxyHost
		// 未显式设置时优先从 API URL 的 hostname 推导（同机部署可直接复用控制接口主机）。
		if c.APIURL != "" {
			if parsed, err := url.Parse(c.APIURL); err == nil {
				if host := strings.TrimSpace(parsed.Hostname()); host != "" {
					c.ProxyHost = host
				}
			}
		}
	}
	if c.PortBase <= 0 {
		c.PortBase = DefaultPortBase
	}
	if c.PortCount <= 0 {
		c.PortCount = DefaultPortCount
	}
	if c.SyncIntervalSeconds <= 0 {
		c.SyncIntervalSeconds = DefaultSyncIntervalSeconds
	}
	return c
}

// Configured 表示是否配置了 mihomo API 地址。
func (c Config) Configured() bool {
	return strings.TrimSpace(c.APIURL) != ""
}

// SyncInterval 返回后台同步间隔。
func (c Config) SyncInterval() time.Duration {
	seconds := c.SyncIntervalSeconds
	if seconds <= 0 {
		seconds = DefaultSyncIntervalSeconds
	}
	return time.Duration(seconds) * time.Second
}

// RemoteRuntimePath 返回 mihomo 容器内 runtime 配置路径。
func (c Config) RemoteRuntimePath() string {
	dir := strings.TrimRight(c.RemoteConfigDir, "/")
	if dir == "" {
		dir = DefaultRemoteConfigDir
	}
	return dir + "/" + RuntimeConfigName
}

// RemoteBasePath 返回 mihomo 容器内基础配置路径（补偿重载时回退用）。
func (c Config) RemoteBasePath() string {
	dir := strings.TrimRight(c.RemoteConfigDir, "/")
	if dir == "" {
		dir = DefaultRemoteConfigDir
	}
	return dir + "/" + BaseConfigName
}
