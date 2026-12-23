package mihomo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	apiErrorDetailLimit  = 200
	apiNetworkErrorLimit = 160
	secretConfigReadMax  = 256 * 1024
)

var (
	secretLineRE    = regexp.MustCompile(`(?m)^secret[ \t]*:[ \t]*(.*?)[ \t]*\r?$`)
	inlineCommentRE = regexp.MustCompile(`[ \t]+#`)
)

// Client 是带 Bearer secret 与禁用系统代理的 mihomo REST API 客户端。
type Client struct {
	cfg        Config
	httpClient *http.Client
}

// NewClient 创建 API 客户端。请求绝不经过系统代理（Transport.Proxy = nil）。
func NewClient(cfg Config) *Client {
	cfg = cfg.withDefaults()
	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = base.Clone()
	} else {
		transport = &http.Transport{}
	}
	transport.Proxy = nil
	return &Client{
		cfg: cfg,
		httpClient: &http.Client{
			Transport: transport,
			Timeout:   60 * time.Second,
		},
	}
}

// secret 优先使用显式配置，否则实时读取共享 config.yaml 顶层的 secret。
func (c *Client) secret() string {
	if secret := strings.TrimSpace(c.cfg.Secret); secret != "" {
		return secret
	}
	return readConfigSecret(filepath.Join(c.cfg.SharedDir, BaseConfigName))
}

func readConfigSecret(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, secretConfigReadMax))
	if err != nil {
		return ""
	}
	match := secretLineRE.FindSubmatch(data)
	if len(match) < 2 {
		return ""
	}
	return unquoteYAMLScalar(string(match[1]))
}

func unquoteYAMLScalar(value string) string {
	text := strings.TrimSpace(value)
	if text == "" {
		return ""
	}
	if text[0] == '\'' || text[0] == '"' {
		quote := text[0]
		if quote == '\'' {
			var b strings.Builder
			for i := 1; i < len(text); i++ {
				if text[i] != '\'' {
					b.WriteByte(text[i])
					continue
				}
				if i+1 < len(text) && text[i+1] == '\'' {
					b.WriteByte('\'')
					i++
					continue
				}
				return b.String()
			}
			return text[1:]
		}
		if end := strings.IndexByte(text[1:], quote); end >= 0 {
			inner := text[1 : 1+end]
			var decoded string
			if err := json.Unmarshal([]byte(`"`+inner+`"`), &decoded); err == nil {
				return decoded
			}
			return inner
		}
		return text[1:]
	}
	if loc := inlineCommentRE.FindStringIndex(text); loc != nil {
		return strings.TrimSpace(text[:loc[0]])
	}
	return text
}

func truncateRunes(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

func (c *Client) do(ctx context.Context, method, path string, body any, timeout time.Duration, out any) error {
	if !c.cfg.Configured() {
		return ErrNotConfigured
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("编码 mihomo 请求失败: %v", err)
		}
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, c.cfg.APIURL+path, reader)
	if err != nil {
		return fmt.Errorf("%s", truncateRunes(err.Error(), apiNetworkErrorLimit))
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if secret := c.secret(); secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		msg := truncateRunes(strings.TrimSpace(err.Error()), apiNetworkErrorLimit)
		if msg == "" {
			msg = "mihomo API 请求失败"
		}
		return fmt.Errorf("%s", msg)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("读取 mihomo 响应失败: %s", truncateRunes(err.Error(), apiNetworkErrorLimit))
	}
	if resp.StatusCode >= 400 {
		detail := strings.TrimSpace(string(raw))
		statusText := strings.TrimSpace(http.StatusText(resp.StatusCode))
		if statusText == "" {
			statusText = http.StatusText(resp.StatusCode)
		}
		if detail != "" {
			detail = truncateRunes(detail, apiErrorDetailLimit)
			return fmt.Errorf("HTTP %d %s: %s", resp.StatusCode, statusText, detail)
		}
		return fmt.Errorf("HTTP %d %s", resp.StatusCode, statusText)
	}
	if out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("解析 mihomo 响应失败: %s", truncateRunes(err.Error(), apiNetworkErrorLimit))
	}
	return nil
}

// Version 读取 mihomo 版本。
func (c *Client) Version(ctx context.Context) (string, error) {
	var payload struct {
		Version string `json:"version"`
	}
	if err := c.do(ctx, http.MethodGet, "/version", nil, 3*time.Second, &payload); err != nil {
		return "", err
	}
	return strings.TrimSpace(payload.Version), nil
}

// Providers 读取 /providers/proxies。
func (c *Client) Providers(ctx context.Context) (map[string]ProviderInfo, error) {
	var payload struct {
		Providers map[string]ProviderInfo `json:"providers"`
	}
	if err := c.do(ctx, http.MethodGet, "/providers/proxies", nil, 15*time.Second, &payload); err != nil {
		return nil, err
	}
	if payload.Providers == nil {
		return map[string]ProviderInfo{}, nil
	}
	return payload.Providers, nil
}

// Proxies 读取 /proxies。
func (c *Client) Proxies(ctx context.Context) (map[string]ProxyInfo, error) {
	var payload struct {
		Proxies map[string]ProxyInfo `json:"proxies"`
	}
	if err := c.do(ctx, http.MethodGet, "/proxies", nil, 15*time.Second, &payload); err != nil {
		return nil, err
	}
	if payload.Proxies == nil {
		return map[string]ProxyInfo{}, nil
	}
	return payload.Proxies, nil
}

// LiveNodes 读取 provider 与内联节点并提取真实节点。
func (c *Client) LiveNodes(ctx context.Context) ([]Node, error) {
	providers, err := c.Providers(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取 providers 失败: %s", truncateRunes(err.Error(), 140))
	}
	proxies, err := c.Proxies(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取 proxies 失败: %s", truncateRunes(err.Error(), 140))
	}
	return ExtractNodes(proxies, providers), nil
}

// ReloadConfig 调用 PUT /configs?force=true 重载指定配置。
func (c *Client) ReloadConfig(ctx context.Context, path string, timeout time.Duration) error {
	body := struct {
		Path string `json:"path"`
	}{Path: path}
	return c.do(ctx, http.MethodPut, "/configs?force=true", body, timeout, nil)
}
