package mihomo

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// Node 是从 mihomo REST API 提取出的真实节点。
type Node struct {
	Key      string
	Name     string
	Type     string
	Provider string
	URL      string
	Port     int
}

// ProxyInfo 是 /proxies 与 provider proxies 条目中我们关心的字段。
type ProxyInfo struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// ProviderInfo 是 /providers/proxies 中的 provider 条目。
type ProviderInfo struct {
	Name        string       `json:"name"`
	VehicleType string       `json:"vehicleType"`
	Proxies     []ProxyInfo `json:"proxies"`
}

var controlTypes = map[string]struct{}{
	"direct": {}, "reject": {}, "rejectdrop": {}, "compatible": {},
	"pass": {}, "passrule": {}, "selector": {}, "urltest": {},
	"fallback": {}, "loadbalance": {}, "relay": {},
}

var controlNames = map[string]struct{}{
	"DIRECT": {}, "REJECT": {}, "REJECT-DROP": {}, "PASS": {},
	"PASS-RULE": {}, "COMPATIBLE": {}, "GLOBAL": {},
}

var typeNames = map[string]string{
	"shadowsocks": "SS", "ss": "SS", "vmess": "VMess", "vless": "VLESS",
	"trojan": "Trojan", "hysteria": "Hysteria", "hysteria2": "Hysteria2",
	"tuic": "TUIC", "wireguard": "WireGuard", "socks5": "SOCKS5",
	"http": "HTTP", "anytls": "AnyTLS", "snell": "Snell", "ssh": "SSH",
	"mieru": "Mieru", "juicity": "Juicity",
}

func nodeKey(provider, name string) string {
	provider = strings.TrimSpace(provider)
	name = strings.TrimSpace(name)
	if provider != "" {
		return "p:" + provider + "::" + name
	}
	return "i::" + name
}

// NodeNameOf 从节点 key 还原节点名。
func NodeNameOf(key string) string {
	idx := strings.Index(key, "::")
	if idx < 0 {
		return ""
	}
	return key[idx+2:]
}

// NodeGroupName 返回单节点 select 分组的稳定名称（c2a-n-<sha1(key)前10位>）。
func NodeGroupName(key string) string {
	sum := sha1.Sum([]byte(key))
	return "c2a-n-" + hex.EncodeToString(sum[:])[:10]
}

// ListenerName 返回节点 HTTP listener 名称。
func ListenerName(port int) string {
	return fmt.Sprintf("c2a-slot-%d", port)
}

func normalizeNodeType(value string) string {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return ""
	}
	if mapped, ok := typeNames[strings.ToLower(raw)]; ok {
		return mapped
	}
	return raw
}

func cleanNodeType(value string) string {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return ""
	}
	if _, control := controlTypes[strings.ToLower(raw)]; control {
		return ""
	}
	return normalizeNodeType(raw)
}

func isControlName(name string) bool {
	_, ok := controlNames[strings.ToUpper(strings.TrimSpace(name))]
	return ok
}

// regexEscape 转义节点名用于 mihomo (regexp2) 的 filter，空格保持原样。
func regexEscape(text string) string {
	const meta = ".^$*+?()[]{}|\\"
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		if strings.ContainsRune(meta, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ExtractNodes 从 /proxies 与 /providers/proxies 数据提取真实节点。
// provider 节点 key 为 p:<provider>::<name>，内联节点为 i::<name>；
// 跳过 vehicleType=Compatible 的伪 provider、控制类型/控制名节点；
// 与 provider 节点同名的内联节点不重复导入。输出按 key 排序以保证确定性。
func ExtractNodes(proxies map[string]ProxyInfo, providers map[string]ProviderInfo) []Node {
	nodes := make([]Node, 0)
	seen := make(map[string]struct{})
	providerNodeNames := make(map[string]struct{})

	providerKeys := make([]string, 0, len(providers))
	for rawName := range providers {
		providerKeys = append(providerKeys, rawName)
	}
	sort.Strings(providerKeys)

	for _, rawName := range providerKeys {
		entry := providers[rawName]
		pname := strings.TrimSpace(entry.Name)
		if pname == "" {
			pname = strings.TrimSpace(rawName)
		}
		if pname == "" {
			continue
		}
		// mihomo 为内联 proxies/proxy-groups 生成 vehicleType=Compatible 的伪 provider，
		// 它们不是订阅源，跳过避免重复导入同一批内联节点。
		if strings.EqualFold(strings.TrimSpace(entry.VehicleType), "compatible") {
			continue
		}
		for _, proxy := range entry.Proxies {
			name := strings.TrimSpace(proxy.Name)
			if name == "" || isControlName(name) {
				continue
			}
			ntype := cleanNodeType(proxy.Type)
			if ntype == "" {
				continue
			}
			key := nodeKey(pname, name)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			providerNodeNames[name] = struct{}{}
			nodes = append(nodes, Node{
				Key:      key,
				Name:     name,
				Type:     ntype,
				Provider: pname,
			})
		}
	}

	proxyKeys := make([]string, 0, len(proxies))
	for rawName := range proxies {
		proxyKeys = append(proxyKeys, rawName)
	}
	sort.Strings(proxyKeys)

	for _, rawName := range proxyKeys {
		proxy := proxies[rawName]
		name := strings.TrimSpace(proxy.Name)
		if name == "" {
			name = strings.TrimSpace(rawName)
		}
		if name == "" || isControlName(name) {
			continue
		}
		if _, fromProvider := providerNodeNames[name]; fromProvider {
			continue
		}
		ntype := cleanNodeType(proxy.Type)
		if ntype == "" {
			continue
		}
		key := nodeKey("", name)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		nodes = append(nodes, Node{
			Key:  key,
			Name: name,
			Type: ntype,
		})
	}

	sort.Slice(nodes, func(i, j int) bool {
		return nodes[i].Key < nodes[j].Key
	})
	return nodes
}

// ProxyURL 根据出口主机与端口构造账号代理 URL。
func ProxyURL(host string, port int) string {
	host = strings.TrimSpace(host)
	if host == "" {
		host = DefaultProxyHost
	}
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return fmt.Sprintf("http://%s:%d", host, port)
}
