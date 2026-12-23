package mihomo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	yaml "github.com/goccy/go-yaml"
)

type fakeMihomoServer struct {
	t *testing.T

	server *httptest.Server

	mu                sync.Mutex
	version           string
	providers         map[string]ProviderInfo
	proxies           map[string]ProxyInfo
	groupNames        []string
	groupsLoaded      bool
	failVersion       bool
	failVersionBody   string
	failProviders     bool
	failProxies       bool
	failReload        bool
	reloadFailureBody string
	reloadCalls       int
	reloadPaths       []string
	reloadForce       bool
	authHeaders       []string
}

func newFakeMihomoServer(t *testing.T) *fakeMihomoServer {
	t.Helper()
	f := &fakeMihomoServer{
		t:         t,
		version:   "v1.19.0",
		providers: map[string]ProviderInfo{},
		proxies:   map[string]ProxyInfo{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/version", func(w http.ResponseWriter, r *http.Request) {
		f.recordAuth(r)
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.failVersion {
			http.Error(w, f.failVersionBody, http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"version": f.version})
	})
	mux.HandleFunc("/providers/proxies", func(w http.ResponseWriter, r *http.Request) {
		f.recordAuth(r)
		f.mu.Lock()
		fail := f.failProviders
		providers := make(map[string]ProviderInfo, len(f.providers))
		for k, v := range f.providers {
			providers[k] = v
		}
		f.mu.Unlock()
		if fail {
			http.Error(w, "providers unavailable", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"providers": providers})
	})
	mux.HandleFunc("/proxies", func(w http.ResponseWriter, r *http.Request) {
		f.recordAuth(r)
		f.mu.Lock()
		fail := f.failProxies
		proxies := make(map[string]ProxyInfo, len(f.proxies)+len(f.groupNames))
		for k, v := range f.proxies {
			proxies[k] = v
		}
		if f.groupsLoaded {
			for _, group := range f.groupNames {
				proxies[group] = ProxyInfo{Name: group, Type: "Selector"}
			}
		}
		f.mu.Unlock()
		if fail {
			http.Error(w, "proxies unavailable", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"proxies": proxies})
	})
	mux.HandleFunc("/configs", func(w http.ResponseWriter, r *http.Request) {
		f.recordAuth(r)
		if r.Method != http.MethodPut {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Path string `json:"path"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.reloadCalls++
		f.reloadPaths = append(f.reloadPaths, body.Path)
		f.reloadForce = r.URL.Query().Get("force") == "true"
		fail := f.failReload
		failureBody := f.reloadFailureBody
		if !fail {
			f.groupsLoaded = true
		}
		f.mu.Unlock()
		if fail {
			http.Error(w, failureBody, http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeMihomoServer) recordAuth(r *http.Request) {
	f.mu.Lock()
	f.authHeaders = append(f.authHeaders, r.Header.Get("Authorization"))
	f.mu.Unlock()
}

func (f *fakeMihomoServer) setProxies(proxies map[string]ProxyInfo, groups []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.proxies = proxies
	f.groupNames = groups
}

func (f *fakeMihomoServer) setProviders(providers map[string]ProviderInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.providers = providers
}

func (f *fakeMihomoServer) setFailVersion(fail bool, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failVersion = fail
	f.failVersionBody = body
}

func (f *fakeMihomoServer) setFailProviders(fail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failProviders = fail
}

func (f *fakeMihomoServer) setFailReload(fail bool, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failReload = fail
	f.reloadFailureBody = body
}

func (f *fakeMihomoServer) setGroupsLoaded(loaded bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.groupsLoaded = loaded
}

type fakeSnapshot struct {
	reloadCalls int
	reloadPaths []string
	reloadForce bool
	authHeaders []string
}

func (f *fakeMihomoServer) snapshot() fakeSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fakeSnapshot{
		reloadCalls: f.reloadCalls,
		reloadPaths: append([]string(nil), f.reloadPaths...),
		reloadForce: f.reloadForce,
		authHeaders: append([]string(nil), f.authHeaders...),
	}
}

type captureBackend struct {
	mu        sync.Mutex
	calls     int
	nodes     []Node
	keys      []string
	counts    SyncCounts
	failErr   error
	hasMihomo bool
	hasErr    error
}

func (b *captureBackend) ApplyMihomoSync(_ context.Context, nodes []Node, activeKeys []string) (SyncCounts, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	b.nodes = append([]Node(nil), nodes...)
	b.keys = append([]string(nil), activeKeys...)
	if b.failErr != nil {
		return b.counts, b.failErr
	}
	return b.counts, nil
}

func (b *captureBackend) setCounts(counts SyncCounts) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.counts = counts
}

func (b *captureBackend) setFailErr(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failErr = err
}

func (b *captureBackend) setHasMihomo(has bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.hasMihomo = has
	b.hasErr = err
}

func (b *captureBackend) HasMihomoProxies(_ context.Context) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.hasMihomo, b.hasErr
}

func (b *captureBackend) snapshot() (int, []Node) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls, append([]Node(nil), b.nodes...)
}

// installSteppingClock 注入确定性且每次调用递增 1 分钟的时钟，避免秒级 RFC3339
// 时间戳在同一秒内相等造成测试 flaky。
func installSteppingClock(manager *Manager) {
	steps := 0
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	manager.now = func() time.Time {
		steps++
		return base.Add(time.Duration(steps) * time.Minute)
	}
}

func writeBaseConfig(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, BaseConfigName), []byte(content), 0o644); err != nil {
		t.Fatalf("write base config: %v", err)
	}
}

const simpleBaseConfig = "mixed-port: 7890\nallow-lan: true\nmode: rule\nsecret: test-secret\n"

func TestConfigFromEnvDefaultsAndConfigured(t *testing.T) {
	t.Setenv("CODEX_MIHOMO_API_URL", " http://mihomo:19091/ ")
	t.Setenv("CODEX_MIHOMO_SECRET", " env-secret ")
	t.Setenv("CODEX_MIHOMO_SHARED_DIR", "/tmp/shared")
	t.Setenv("CODEX_MIHOMO_REMOTE_CONFIG_DIR", "/root/.config/mihomo/")
	t.Setenv("CODEX_MIHOMO_PROXY_HOST", "proxy.example")
	t.Setenv("CODEX_MIHOMO_PORT_BASE", "19000")
	t.Setenv("CODEX_MIHOMO_PORT_COUNT", "8")
	t.Setenv("CODEX_MIHOMO_SYNC_INTERVAL_SECONDS", "7")

	cfg := ConfigFromEnv()
	if !cfg.Configured() {
		t.Fatal("ConfigFromEnv should be configured")
	}
	if cfg.APIURL != "http://mihomo:19091" {
		t.Fatalf("APIURL = %q", cfg.APIURL)
	}
	if cfg.Secret != "env-secret" {
		t.Fatalf("Secret = %q", cfg.Secret)
	}
	if cfg.SharedDir != "/tmp/shared" || cfg.RemoteConfigDir != "/root/.config/mihomo" || cfg.ProxyHost != "proxy.example" {
		t.Fatalf("unexpected paths/host: %+v", cfg)
	}
	if cfg.PortBase != 19000 || cfg.PortCount != 8 || cfg.SyncIntervalSeconds != 7 {
		t.Fatalf("unexpected ports/interval: %+v", cfg)
	}

	t.Setenv("CODEX_MIHOMO_API_URL", "")
	t.Setenv("CODEX_MIHOMO_SECRET", "")
	t.Setenv("CODEX_MIHOMO_SHARED_DIR", "")
	t.Setenv("CODEX_MIHOMO_REMOTE_CONFIG_DIR", "")
	t.Setenv("CODEX_MIHOMO_PROXY_HOST", "")
	t.Setenv("CODEX_MIHOMO_PORT_BASE", "not-a-number")
	t.Setenv("CODEX_MIHOMO_PORT_COUNT", "-3")
	t.Setenv("CODEX_MIHOMO_SYNC_INTERVAL_SECONDS", "")
	cfg = ConfigFromEnv()
	if cfg.Configured() {
		t.Fatal("empty API URL must be unconfigured")
	}
	if cfg.SharedDir != DefaultSharedDir || cfg.RemoteConfigDir != DefaultRemoteConfigDir || cfg.ProxyHost != DefaultProxyHost {
		t.Fatalf("defaults not applied: %+v", cfg)
	}
	if cfg.PortBase != DefaultPortBase || cfg.PortCount != DefaultPortCount || cfg.SyncIntervalSeconds != DefaultSyncIntervalSeconds {
		t.Fatalf("default ports/interval not applied: %+v", cfg)
	}
}

func TestExtractNodesFiltersCompatibleAndControls(t *testing.T) {
	providers := map[string]ProviderInfo{
		"sub": {
			Name:        "SubProvider",
			VehicleType: "HTTP",
			Proxies: []ProxyInfo{
				{Name: "HK 1", Type: "vless"},
				{Name: "HK 1", Type: "vmess"},
				{Name: "HK 2", Type: "shadowsocks"},
				{Name: "DIRECT", Type: "direct"},
				{Name: "REJECT", Type: "reject"},
				{Name: "group", Type: "Selector"},
			},
		},
		"inline-compat": {
			Name:        "inline",
			VehicleType: "compatible",
			Proxies:     []ProxyInfo{{Name: "dup", Type: "vmess"}},
		},
	}
	proxies := map[string]ProxyInfo{
		"HK 1":     {Name: "HK 1", Type: "vmess"},
		"inline-a": {Name: "inline-a", Type: "Trojan"},
		"dup":      {Name: "dup", Type: "vmess"},
		"GLOBAL":   {Name: "GLOBAL", Type: "Selector"},
		"DIRECT":   {Name: "DIRECT", Type: "Direct"},
		"control":  {Name: "control", Type: "URLTest"},
	}

	nodes := ExtractNodes(proxies, providers)
	got := make(map[string]Node, len(nodes))
	for _, node := range nodes {
		got[node.Key] = node
	}
	if len(got) != 4 {
		t.Fatalf("got %d nodes (%+v), want 4", len(got), nodes)
	}
	want := map[string]struct {
		name     string
		ntype    string
		provider string
	}{
		"p:SubProvider::HK 1": {name: "HK 1", ntype: "VLESS", provider: "SubProvider"},
		"p:SubProvider::HK 2": {name: "HK 2", ntype: "SS", provider: "SubProvider"},
		"i::inline-a":         {name: "inline-a", ntype: "Trojan", provider: ""},
		"i::dup":              {name: "dup", ntype: "VMess", provider: ""},
	}
	for key, expected := range want {
		node, ok := got[key]
		if !ok {
			t.Fatalf("missing node %q in %+v", key, nodes)
		}
		if node.Name != expected.name || node.Type != expected.ntype || node.Provider != expected.provider {
			t.Fatalf("node %q = %+v, want %+v", key, node, expected)
		}
	}
	if _, exists := got["i::HK 1"]; exists {
		t.Fatal("inline node sharing provider node name must be skipped")
	}
	if NodeNameOf("p:SubProvider::HK 1") != "HK 1" || NodeNameOf("i::inline-a") != "inline-a" {
		t.Fatal("NodeNameOf mismatch")
	}
	group := NodeGroupName("p:SubProvider::HK 1")
	if !strings.HasPrefix(group, "c2a-n-") || len(group) != len("c2a-n-")+10 {
		t.Fatalf("unexpected group name %q", group)
	}
	if regexEscape("HK 1.0 (a+b)") != `HK 1\.0 \(a\+b\)` {
		t.Fatalf("regexEscape = %q", regexEscape("HK 1.0 (a+b)"))
	}
	if ProxyURL("mihomo", 18101) != "http://mihomo:18101" {
		t.Fatal("ProxyURL mismatch")
	}
	if ProxyURL("2001:db8::1", 18101) != "http://[2001:db8::1]:18101" {
		t.Fatalf("ProxyURL ipv6 = %q", ProxyURL("2001:db8::1", 18101))
	}
}

func TestComputePortMapStableAllocateReclaimAndSkip(t *testing.T) {
	ports, skipped := ComputePortMap(
		[]string{"a", "b", "c", "d"},
		map[string]int{"b": 18102, "stale": 18200},
		18101, 3,
	)
	if len(ports) != 3 {
		t.Fatalf("ports = %v, want 3 assignments", ports)
	}
	if ports["b"] != 18102 || ports["a"] != 18101 || ports["c"] != 18103 {
		t.Fatalf("unexpected ports: %v", ports)
	}
	if len(skipped) != 1 || skipped[0] != "d" {
		t.Fatalf("skipped = %v, want [d]", skipped)
	}

	ports2, skipped2 := ComputePortMap(
		[]string{"b", "c", "e"},
		map[string]int{"a": 18101, "b": 18102, "c": 18103},
		18101, 3,
	)
	if len(skipped2) != 0 {
		t.Fatalf("unexpected skipped: %v", skipped2)
	}
	if ports2["b"] != 18102 || ports2["c"] != 18103 || ports2["e"] != 18101 {
		t.Fatalf("reclaimed ports = %v, want e to reuse freed 18101", ports2)
	}

	ports3, skipped3 := ComputePortMap([]string{"x"}, nil, 18101, 0)
	if len(ports3) != 0 || len(skipped3) != 1 {
		t.Fatalf("zero port count result = %v skipped=%v", ports3, skipped3)
	}
}

func TestBuildRuntimeConfigMergesExistingSections(t *testing.T) {
	base := "mixed-port: 7890\n" +
		"secret: test-secret\n" +
		"proxy-groups:\n" +
		"  - name: existing\n" +
		"    type: select\n" +
		"    proxies:\n" +
		"      - DIRECT\n" +
		"listeners:\n" +
		"  - name: old\n" +
		"    type: http\n" +
		"    listen: 0.0.0.0\n" +
		"    port: 7891\n" +
		"    proxy: DIRECT\n"
	nodes := []Node{
		{Key: "i::HK 1.0 (a+b)", Name: "HK 1.0 (a+b)", Type: "VLESS", Port: 18101},
		{Key: "p:sub::US", Name: "US", Type: "Trojan", Provider: "sub", Port: 18102},
	}

	out, err := BuildRuntimeConfig(base, nodes)
	if err != nil {
		t.Fatalf("BuildRuntimeConfig: %v", err)
	}
	for _, needle := range []string{
		"mixed-port: 7890",
		"secret: test-secret",
		"  - name: existing",
		"  - name: \"c2a-slot-18101\"",
		"    port: 18101",
		"  - name: \"c2a-slot-18102\"",
		"    port: 18102",
		"    use:",
		"      - \"sub\"",
		"    filter: " + yamlQuote("^US$"),
		"  - name: old",
	} {
		if !strings.Contains(out, needle) {
			t.Fatalf("runtime config missing %q:\n%s", needle, out)
		}
	}
	var doc struct {
		Secret      string `yaml:"secret"`
		MixedPort   int    `yaml:"mixed-port"`
		ProxyGroups []struct {
			Name    string   `yaml:"name"`
			Type    string   `yaml:"type"`
			Proxies []string `yaml:"proxies"`
			Use     []string `yaml:"use"`
			Filter  string   `yaml:"filter"`
		} `yaml:"proxy-groups"`
		Listeners []struct {
			Name  string `yaml:"name"`
			Type  string `yaml:"type"`
			Port  int    `yaml:"port"`
			Proxy string `yaml:"proxy"`
		} `yaml:"listeners"`
	}
	if err := yaml.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("generated runtime YAML is not parseable: %v\n%s", err, out)
	}
	if doc.Secret != "test-secret" || doc.MixedPort != 7890 {
		t.Fatalf("base config changed: %+v", doc)
	}
	if len(doc.ProxyGroups) != 3 {
		t.Fatalf("proxy-groups count = %d, want 3", len(doc.ProxyGroups))
	}
	if len(doc.Listeners) != 3 {
		t.Fatalf("listeners count = %d, want 3", len(doc.Listeners))
	}
	if doc.ProxyGroups[0].Name != "existing" {
		t.Fatalf("existing group order changed: %+v", doc.ProxyGroups)
	}
	if doc.Listeners[0].Name != "old" {
		t.Fatalf("existing listener changed: %+v", doc.Listeners[0])
	}
	if doc.Listeners[1].Name != ListenerName(18101) || doc.Listeners[1].Proxy != NodeGroupName("i::HK 1.0 (a+b)") {
		t.Fatalf("listener 1 = %+v", doc.Listeners[1])
	}
	inlineGroup := doc.ProxyGroups[1]
	if inlineGroup.Name != NodeGroupName("i::HK 1.0 (a+b)") || inlineGroup.Type != "select" ||
		len(inlineGroup.Proxies) != 1 || inlineGroup.Proxies[0] != "HK 1.0 (a+b)" ||
		len(inlineGroup.Use) != 0 || inlineGroup.Filter != "" {
		t.Fatalf("inline group = %+v", inlineGroup)
	}
	providerGroup := doc.ProxyGroups[2]
	if len(providerGroup.Use) != 1 || providerGroup.Use[0] != "sub" || providerGroup.Filter != "^US$" {
		t.Fatalf("provider group = %+v", providerGroup)
	}
}

func TestBuildRuntimeConfigHandlesInlineEmptySectionsAndNoNodes(t *testing.T) {
	base := "proxy-groups: []\nlisteners: null\nsecret: s\n"
	nodes := []Node{{Key: "i::A", Name: "A", Port: 18105}}
	out, err := BuildRuntimeConfig(base, nodes)
	if err != nil {
		t.Fatalf("BuildRuntimeConfig: %v", err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("YAML parse failed: %v\n%s", err, out)
	}
	if groups, ok := doc["proxy-groups"].([]any); !ok || len(groups) != 1 {
		t.Fatalf("proxy-groups = %#v", doc["proxy-groups"])
	}
	if listeners, ok := doc["listeners"].([]any); !ok || len(listeners) != 1 {
		t.Fatalf("listeners = %#v", doc["listeners"])
	}

	emptyOut, err := BuildRuntimeConfig(base, nil)
	if err != nil {
		t.Fatalf("BuildRuntimeConfig(empty): %v", err)
	}
	if emptyOut != base {
		t.Fatalf("empty nodes should keep base config intact, got:\n%s", emptyOut)
	}
	if err := yaml.Unmarshal([]byte(emptyOut), &doc); err != nil {
		t.Fatalf("empty runtime YAML parse failed: %v", err)
	}

	if _, err := BuildRuntimeConfig("proxy-groups: not-a-list\n", nodes); err == nil {
		t.Fatal("non-list proxy-groups section must error")
	}
	if _, err := BuildRuntimeConfig("listeners: [bad]\n", nodes); err == nil {
		t.Fatal("non-list listeners section must error")
	}
}

func TestReadConfigSecretVariants(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{name: "plain", content: "secret: abc123\n", want: "abc123"},
		{name: "double quoted", content: "secret: \"abc # not comment\"\n", want: "abc # not comment"},
		{name: "single quoted", content: "secret: 'abc''d'\n", want: "abc'd"},
		{name: "inline comment", content: "secret: abc123 # trailing\n", want: "abc123"},
		{name: "missing", content: "mixed-port: 7890\n", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeBaseConfig(t, dir, tc.content)
			if got := readConfigSecret(filepath.Join(dir, BaseConfigName)); got != tc.want {
				t.Fatalf("readConfigSecret = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestManagerSyncHappyPathReloadSkipAndRestart(t *testing.T) {
	fake := newFakeMihomoServer(t)
	fake.setProxies(map[string]ProxyInfo{
		"HK 1": {Name: "HK 1", Type: "vless"},
		"US 2": {Name: "US 2", Type: "trojan"},
	}, []string{NodeGroupName("i::HK 1"), NodeGroupName("i::US 2")})
	dir := t.TempDir()
	writeBaseConfig(t, dir, simpleBaseConfig)

	backend := &captureBackend{counts: SyncCounts{Inserted: 2}}
	manager := NewManager(Config{
		APIURL:    fake.server.URL + "/",
		Secret:    "test-secret",
		SharedDir: dir,
		ProxyHost: "mihomo",
		PortBase:  18101,
		PortCount: 2,
	}, backend)

	res, err := manager.Sync(context.Background())
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if !res.Reloaded || res.Inserted != 2 || res.NodeCount != 2 || res.PortsUsed != 2 || res.Skipped != 0 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if len(res.Nodes) != 2 {
		t.Fatalf("nodes = %+v", res.Nodes)
	}
	if res.Nodes[0].URL != "http://mihomo:18101" || res.Nodes[1].URL != "http://mihomo:18102" {
		t.Fatalf("node URLs = %q, %q", res.Nodes[0].URL, res.Nodes[1].URL)
	}
	if res.Nodes[0].Key != "i::HK 1" || res.Nodes[0].Type != "VLESS" || res.Nodes[1].Type != "Trojan" {
		t.Fatalf("node metadata = %+v", res.Nodes)
	}

	calls, nodes := backend.snapshot()
	if calls != 1 || len(nodes) != 2 {
		t.Fatalf("backend calls=%d nodes=%d", calls, len(nodes))
	}
	state := loadState(filepath.Join(dir, StateFileName), 18101, 2)
	if state.PortMap["i::HK 1"] != 18101 || state.PortMap["i::US 2"] != 18102 {
		t.Fatalf("state = %+v", state)
	}
	runtimeData, err := os.ReadFile(filepath.Join(dir, RuntimeConfigName))
	if err != nil {
		t.Fatalf("read runtime: %v", err)
	}
	if !strings.Contains(string(runtimeData), ListenerName(18101)) || !strings.Contains(string(runtimeData), NodeGroupName("i::US 2")) {
		t.Fatalf("runtime content missing expected entries:\n%s", runtimeData)
	}

	snap := fake.snapshot()
	if snap.reloadCalls != 1 || !snap.reloadForce {
		t.Fatalf("reload calls=%d force=%v", snap.reloadCalls, snap.reloadForce)
	}
	if len(snap.reloadPaths) != 1 || snap.reloadPaths[0] != "/root/.config/mihomo/"+RuntimeConfigName {
		t.Fatalf("reload paths = %v", snap.reloadPaths)
	}
	for _, auth := range snap.authHeaders {
		if auth != "Bearer test-secret" {
			t.Fatalf("auth header = %q", auth)
		}
	}

	status := manager.Status()
	if !status.Configured || !status.Reachable || status.Version != "v1.19.0" {
		t.Fatalf("status = %+v", status)
	}
	if status.NodeCount != 2 || status.PortsUsed != 2 || status.PortBase != 18101 || status.PortCount != 2 ||
		!status.RuntimeReloaded || status.LastError != "" {
		t.Fatalf("status fields = %+v", status)
	}
	if _, err := time.Parse(time.RFC3339, status.LastAttemptAt); err != nil {
		t.Fatalf("last_attempt_at = %q: %v", status.LastAttemptAt, err)
	}
	if _, err := time.Parse(time.RFC3339, status.LastSuccessAt); err != nil {
		t.Fatalf("last_success_at = %q: %v", status.LastSuccessAt, err)
	}
	statusJSON, _ := json.Marshal(status)
	if strings.Contains(string(statusJSON), "test-secret") || strings.Contains(string(statusJSON), `"secret"`) {
		t.Fatalf("status leaked secret: %s", statusJSON)
	}

	// 第二次同步：文件未变且 /proxies 已含首个 c2a 分组，跳过 reload。
	backend.setCounts(SyncCounts{})
	res, err = manager.Sync(context.Background())
	if err != nil {
		t.Fatalf("second Sync: %v", err)
	}
	if res.Reloaded {
		t.Fatalf("second sync should skip reload: %+v", res)
	}
	if got := fake.snapshot().reloadCalls; got != 1 {
		t.Fatalf("second sync reloadCalls = %d, want 1", got)
	}

	// 模拟 mihomo 重启后丢失 runtime：文件未变但 /proxies 无分组，应重新 reload。
	fake.setGroupsLoaded(false)
	res, err = manager.Sync(context.Background())
	if err != nil {
		t.Fatalf("third Sync: %v", err)
	}
	if !res.Reloaded {
		t.Fatalf("restart sync should reload: %+v", res)
	}
	if got := fake.snapshot().reloadCalls; got != 2 {
		t.Fatalf("third sync reloadCalls = %d, want 2", got)
	}
}

func TestManagerSyncSecretFromSharedConfigAndNoLeak(t *testing.T) {
	fake := newFakeMihomoServer(t)
	fake.setProxies(map[string]ProxyInfo{"A": {Name: "A", Type: "vless"}}, []string{NodeGroupName("i::A")})
	dir := t.TempDir()
	writeBaseConfig(t, dir, "mixed-port: 7890\nsecret: \"file-secret\"\n")

	manager := NewManager(Config{APIURL: fake.server.URL, SharedDir: dir, ProxyHost: "mihomo"}, nil)
	if _, err := manager.Sync(context.Background()); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	for _, auth := range fake.snapshot().authHeaders {
		if auth != "Bearer file-secret" {
			t.Fatalf("auth = %q, want file secret", auth)
		}
	}
	if strings.Contains(manager.Status().LastError, "file-secret") {
		t.Fatal("status leaked secret")
	}

	// 错误响应 body 回显 secret 时，状态/日志/返回错误都必须脱敏。
	fake.setFailVersion(true, "boom file-secret")
	var logBuf bytes.Buffer
	manager.logf = func(format string, args ...any) {
		log.New(&logBuf, "", 0).Printf(format, args...)
	}
	_, err := manager.Sync(context.Background())
	if err == nil {
		t.Fatal("expected sync error")
	}
	if strings.Contains(err.Error(), "file-secret") {
		t.Fatalf("returned error leaked secret: %v", err)
	}
	manager.logErrorOnce(err)
	status := manager.Status()
	if strings.Contains(status.LastError, "file-secret") {
		t.Fatalf("status leaked secret: %+v", status)
	}
	if strings.Contains(logBuf.String(), "file-secret") {
		t.Fatalf("log leaked secret: %s", logBuf.String())
	}
}

func TestManagerSyncOverflowPortCountReportsSkipped(t *testing.T) {
	fake := newFakeMihomoServer(t)
	fake.setProxies(map[string]ProxyInfo{
		"A": {Name: "A", Type: "vless"},
		"B": {Name: "B", Type: "vless"},
	}, []string{NodeGroupName("i::A")})
	dir := t.TempDir()
	writeBaseConfig(t, dir, simpleBaseConfig)
	backend := &captureBackend{counts: SyncCounts{Inserted: 1}}

	manager := NewManager(Config{
		APIURL:    fake.server.URL,
		Secret:    "test-secret",
		SharedDir: dir,
		ProxyHost: "mihomo",
		PortBase:  19000,
		PortCount: 1,
	}, backend)
	res, err := manager.Sync(context.Background())
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if res.NodeCount != 1 || res.PortsUsed != 1 || res.Skipped != 1 {
		t.Fatalf("result = %+v", res)
	}
	if len(res.Nodes) != 1 || res.Nodes[0].Key != "i::A" || res.Nodes[0].URL != "http://mihomo:19000" {
		t.Fatalf("active nodes = %+v", res.Nodes)
	}
	status := manager.Status()
	if status.NodeCount != 1 || status.PortsUsed != 1 || status.Skipped != 1 {
		t.Fatalf("status = %+v", status)
	}
	calls, nodes := backend.snapshot()
	if calls != 1 || len(nodes) != 1 || nodes[0].Key != "i::A" {
		t.Fatalf("backend calls=%d nodes=%+v", calls, nodes)
	}
	runtimeData, _ := os.ReadFile(filepath.Join(dir, RuntimeConfigName))
	if strings.Contains(string(runtimeData), NodeGroupName("i::B")) || strings.Contains(string(runtimeData), ListenerName(19001)) {
		t.Fatalf("overflow node leaked into runtime:\n%s", runtimeData)
	}
}

func TestManagerSyncReloadFailureRollsBackRuntime(t *testing.T) {
	fake := newFakeMihomoServer(t)
	fake.setProxies(map[string]ProxyInfo{"A": {Name: "A", Type: "vless"}}, []string{NodeGroupName("i::A")})
	dir := t.TempDir()
	writeBaseConfig(t, dir, simpleBaseConfig)
	backend := &captureBackend{counts: SyncCounts{Inserted: 1}}
	manager := NewManager(Config{APIURL: fake.server.URL, Secret: "test-secret", SharedDir: dir, ProxyHost: "mihomo"}, backend)
	installSteppingClock(manager)
	if _, err := manager.Sync(context.Background()); err != nil {
		t.Fatalf("initial Sync: %v", err)
	}
	oldRuntime, err := os.ReadFile(filepath.Join(dir, RuntimeConfigName))
	if err != nil {
		t.Fatalf("read old runtime: %v", err)
	}
	oldState, err := os.ReadFile(filepath.Join(dir, StateFileName))
	if err != nil {
		t.Fatalf("read old state: %v", err)
	}
	oldSuccess := manager.Status().LastSuccessAt

	fake.setProxies(map[string]ProxyInfo{
		"A": {Name: "A", Type: "vless"},
		"B": {Name: "B", Type: "vless"},
	}, []string{NodeGroupName("i::A"), NodeGroupName("i::B")})
	fake.setFailReload(true, "reload failed test-secret")

	_, err = manager.Sync(context.Background())
	if err == nil {
		t.Fatal("expected reload failure")
	}
	if !strings.Contains(err.Error(), "mihomo 重载路由配置失败") || strings.Contains(err.Error(), "test-secret") {
		t.Fatalf("unexpected error: %v", err)
	}
	afterRuntime, _ := os.ReadFile(filepath.Join(dir, RuntimeConfigName))
	if string(afterRuntime) != string(oldRuntime) {
		t.Fatalf("runtime file was not rolled back:\nold=%s\nnew=%s", oldRuntime, afterRuntime)
	}
	afterState, _ := os.ReadFile(filepath.Join(dir, StateFileName))
	if string(afterState) != string(oldState) {
		t.Fatalf("state should not change on reload failure:\nold=%s\nnew=%s", oldState, afterState)
	}
	calls, _ := backend.snapshot()
	if calls != 1 {
		t.Fatalf("backend called on failed sync: calls=%d", calls)
	}
	status := manager.Status()
	if status.LastSuccessAt != oldSuccess {
		t.Fatalf("last_success_at changed on failure: %+v", status)
	}
	if strings.Contains(status.LastError, "test-secret") || !strings.Contains(status.LastError, "mihomo 重载路由配置失败") {
		t.Fatalf("last_error = %q", status.LastError)
	}

	// 首次写入即失败（旧文件不存在）时应清理刚写入的 runtime 文件。
	dir2 := t.TempDir()
	writeBaseConfig(t, dir2, simpleBaseConfig)
	fake2 := newFakeMihomoServer(t)
	fake2.setProxies(map[string]ProxyInfo{"A": {Name: "A", Type: "vless"}}, []string{NodeGroupName("i::A")})
	fake2.setFailReload(true, "nope")
	manager2 := NewManager(Config{APIURL: fake2.server.URL, Secret: "test-secret", SharedDir: dir2, ProxyHost: "mihomo"}, nil)
	if _, err := manager2.Sync(context.Background()); err == nil {
		t.Fatal("expected initial reload failure")
	}
	if _, err := os.Stat(filepath.Join(dir2, RuntimeConfigName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("runtime file should be removed after failed initial reload, stat err=%v", err)
	}
}

func TestManagerSyncAPIFailurePreservesExistingData(t *testing.T) {
	fake := newFakeMihomoServer(t)
	fake.setProxies(map[string]ProxyInfo{"A": {Name: "A", Type: "vless"}}, []string{NodeGroupName("i::A")})
	dir := t.TempDir()
	writeBaseConfig(t, dir, simpleBaseConfig)
	backend := &captureBackend{counts: SyncCounts{Inserted: 1}}
	manager := NewManager(Config{APIURL: fake.server.URL, Secret: "test-secret", SharedDir: dir, ProxyHost: "mihomo"}, backend)
	installSteppingClock(manager)
	if _, err := manager.Sync(context.Background()); err != nil {
		t.Fatalf("initial Sync: %v", err)
	}
	oldState, _ := os.ReadFile(filepath.Join(dir, StateFileName))
	oldRuntime, _ := os.ReadFile(filepath.Join(dir, RuntimeConfigName))
	oldStatus := manager.Status()

	fake.setFailProviders(true)
	_, err := manager.Sync(context.Background())
	if err == nil {
		t.Fatal("expected providers failure")
	}
	status := manager.Status()
	if status.Reachable {
		t.Fatalf("reachable should be false: %+v", status)
	}
	if status.LastError == "" || !strings.Contains(status.LastError, "读取 providers 失败") {
		t.Fatalf("last_error = %q", status.LastError)
	}
	if status.NodeCount != oldStatus.NodeCount || status.PortsUsed != oldStatus.PortsUsed || status.LastSuccessAt != oldStatus.LastSuccessAt {
		t.Fatalf("status counters cleared on API failure: old=%+v new=%+v", oldStatus, status)
	}
	afterState, _ := os.ReadFile(filepath.Join(dir, StateFileName))
	afterRuntime, _ := os.ReadFile(filepath.Join(dir, RuntimeConfigName))
	if string(afterState) != string(oldState) || string(afterRuntime) != string(oldRuntime) {
		t.Fatal("state/runtime files modified on API failure")
	}
	calls, _ := backend.snapshot()
	if calls != 1 {
		t.Fatalf("backend called on API failure: calls=%d", calls)
	}
}

func TestManagerUnconfiguredIsSafe(t *testing.T) {
	manager := NewManager(Config{SharedDir: t.TempDir()}, nil)
	if manager.Configured() {
		t.Fatal("empty API URL should not be configured")
	}
	status := manager.Status()
	if status.Configured || status.Reachable || status.NodeCount != 0 {
		t.Fatalf("unexpected status: %+v", status)
	}
	if status.PortBase != DefaultPortBase || status.PortCount != DefaultPortCount {
		t.Fatalf("defaults missing: %+v", status)
	}
	if _, err := manager.Sync(context.Background()); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("Sync error = %v, want ErrNotConfigured", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() {
		manager.Run(ctx)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("unconfigured Run should return immediately")
	}

	var nilManager *Manager
	if nilManager.Configured() {
		t.Fatal("nil manager must not be configured")
	}
	if status := nilManager.Status(); status.Configured {
		t.Fatalf("nil manager status = %+v", status)
	}
}

func TestManagerRunSyncsOnceAndStopsOnCancel(t *testing.T) {
	fake := newFakeMihomoServer(t)
	fake.setProxies(map[string]ProxyInfo{"A": {Name: "A", Type: "vless"}}, []string{NodeGroupName("i::A")})
	dir := t.TempDir()
	writeBaseConfig(t, dir, simpleBaseConfig)
	backend := &captureBackend{counts: SyncCounts{Inserted: 1}}
	manager := NewManager(Config{
		APIURL:              fake.server.URL,
		Secret:              "test-secret",
		SharedDir:           dir,
		ProxyHost:           "mihomo",
		SyncIntervalSeconds: 60,
	}, backend)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		manager.Run(ctx)
		close(done)
	}()

	deadline := time.Now().Add(3 * time.Second)
	for {
		calls, nodes := backend.snapshot()
		if calls >= 1 && len(nodes) == 1 {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("Run did not execute initial sync, calls=%d", calls)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop after context cancel")
	}
	if status := manager.Status(); !status.Configured || !status.Reachable || status.NodeCount != 1 {
		t.Fatalf("status after Run = %+v", status)
	}
}

func TestManagerSyncMissingBaseConfigFailsSafely(t *testing.T) {
	fake := newFakeMihomoServer(t)
	fake.setProxies(map[string]ProxyInfo{"A": {Name: "A", Type: "vless"}}, nil)
	dir := t.TempDir()
	manager := NewManager(Config{APIURL: fake.server.URL, Secret: "test-secret", SharedDir: dir, ProxyHost: "mihomo"}, nil)
	_, err := manager.Sync(context.Background())
	if err == nil || !strings.Contains(err.Error(), "无法读取共享 mihomo 配置") {
		t.Fatalf("error = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, RuntimeConfigName)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("runtime file should not exist, stat err=%v", statErr)
	}
	if got := fake.snapshot().reloadCalls; got != 0 {
		t.Fatalf("reload should not be called: %d", got)
	}
}

func TestConfigFromEnvDerivesProxyHostFromAPIURL(t *testing.T) {
	t.Setenv("CODEX_MIHOMO_API_URL", "http://mihomo-from-url:19091")
	t.Setenv("CODEX_MIHOMO_SECRET", "")
	t.Setenv("CODEX_MIHOMO_SHARED_DIR", "")
	t.Setenv("CODEX_MIHOMO_REMOTE_CONFIG_DIR", "")
	t.Setenv("CODEX_MIHOMO_PROXY_HOST", "")
	t.Setenv("CODEX_MIHOMO_PORT_BASE", "")
	t.Setenv("CODEX_MIHOMO_PORT_COUNT", "")
	t.Setenv("CODEX_MIHOMO_SYNC_INTERVAL_SECONDS", "")
	cfg := ConfigFromEnv()
	if cfg.ProxyHost != "mihomo-from-url" {
		t.Fatalf("ProxyHost derived = %q, want mihomo-from-url", cfg.ProxyHost)
	}
	if ProxyURL(cfg.ProxyHost, 18101) != "http://mihomo-from-url:18101" {
		t.Fatalf("ProxyURL = %q", ProxyURL(cfg.ProxyHost, 18101))
	}

	t.Setenv("CODEX_MIHOMO_API_URL", "http://[::1]:19091")
	cfg = ConfigFromEnv()
	if cfg.ProxyHost != "::1" {
		t.Fatalf("IPv6 ProxyHost derived = %q, want ::1", cfg.ProxyHost)
	}
	if ProxyURL(cfg.ProxyHost, 18101) != "http://[::1]:18101" {
		t.Fatalf("IPv6 ProxyURL = %q", ProxyURL(cfg.ProxyHost, 18101))
	}

	t.Setenv("CODEX_MIHOMO_API_URL", "")
	cfg = ConfigFromEnv()
	if cfg.ProxyHost != DefaultProxyHost {
		t.Fatalf("fallback ProxyHost = %q, want %q", cfg.ProxyHost, DefaultProxyHost)
	}
}

func TestRemapStatePortsUniqueNameOnly(t *testing.T) {
	state := State{
		PortMap: map[string]int{"p:old::A": 18105, "p:old::B": 18106},
		Nodes: map[string]NodeIdentity{
			"p:old::A": {Name: "A", Provider: "old"},
			"p:old::B": {Name: "B", Provider: "old"},
		},
	}
	nodes := []Node{
		{Key: "p:new::A", Name: "A", Provider: "new"},
		{Key: "p:new::B", Name: "B", Provider: "new"},
	}
	got := remapStatePorts(nodes, state, 18101, 8)
	if got["p:new::A"] != 18105 || got["p:new::B"] != 18106 {
		t.Fatalf("unique name remap = %v", got)
	}
	reversed := []Node{nodes[1], nodes[0]}
	reversedPorts := remapStatePorts(reversed, state, 18101, 8)
	if reversedPorts["p:new::A"] != 18105 || reversedPorts["p:new::B"] != 18106 {
		t.Fatalf("order change must keep ports: %v", reversedPorts)
	}

	dupOld := State{
		PortMap: map[string]int{"p:o1::A": 18101, "p:o2::A": 18102},
		Nodes: map[string]NodeIdentity{
			"p:o1::A": {Name: "A", Provider: "o1"},
			"p:o2::A": {Name: "A", Provider: "o2"},
		},
	}
	if got := remapStatePorts([]Node{{Key: "p:new::A", Name: "A"}}, dupOld, 18101, 8); len(got) != 0 {
		t.Fatalf("duplicate old names must not inherit: %v", got)
	}

	dupNew := State{
		PortMap: map[string]int{"p:old::A": 18103},
		Nodes:   map[string]NodeIdentity{"p:old::A": {Name: "A", Provider: "old"}},
	}
	dupNewNodes := []Node{
		{Key: "p:n1::A", Name: "A", Provider: "n1"},
		{Key: "p:n2::A", Name: "A", Provider: "n2"},
	}
	if got := remapStatePorts(dupNewNodes, dupNew, 18101, 8); len(got) != 0 {
		t.Fatalf("duplicate new names must not inherit: %v", got)
	}

	oldStillPresent := []Node{
		{Key: "p:old::A", Name: "A", Provider: "old"},
		{Key: "p:new::A", Name: "A", Provider: "new"},
	}
	got = remapStatePorts(oldStillPresent, dupNew, 18101, 8)
	if got["p:old::A"] != 18103 {
		t.Fatalf("direct old key should keep port: %v", got)
	}
	if _, exists := got["p:new::A"]; exists {
		t.Fatalf("old key still present must not lend port to another node: %v", got)
	}

	noIdentity := State{
		PortMap: map[string]int{"p:legacy::Node X": 18104},
		Nodes:   map[string]NodeIdentity{},
	}
	got = remapStatePorts([]Node{{Key: "p:renamed::Node X", Name: "Node X", Provider: "renamed"}}, noIdentity, 18101, 8)
	if got["p:renamed::Node X"] != 18104 {
		t.Fatalf("identity fallback from old key failed: %v", got)
	}
}

func TestManagerSyncInheritsPortOnProviderRename(t *testing.T) {
	fake := newFakeMihomoServer(t)
	oldKey := "p:old-sub::Node A"
	newKey := "p:new-sub::Node A"
	fake.setProviders(map[string]ProviderInfo{
		"old-sub": {
			Name:        "old-sub",
			VehicleType: "HTTP",
			Proxies:     []ProxyInfo{{Name: "Node A", Type: "vless"}},
		},
	})
	fake.setProxies(map[string]ProxyInfo{}, []string{NodeGroupName(oldKey)})
	dir := t.TempDir()
	writeBaseConfig(t, dir, simpleBaseConfig)
	backend := &captureBackend{counts: SyncCounts{Inserted: 1}}
	manager := NewManager(Config{
		APIURL:    fake.server.URL,
		Secret:    "test-secret",
		SharedDir: dir,
		ProxyHost: "mihomo",
		PortBase:  18101,
		PortCount: 4,
	}, backend)

	if _, err := manager.Sync(context.Background()); err != nil {
		t.Fatalf("initial Sync: %v", err)
	}
	_, nodes := backend.snapshot()
	if len(nodes) != 1 || nodes[0].Key != oldKey || nodes[0].URL != "http://mihomo:18101" {
		t.Fatalf("initial nodes = %+v", nodes)
	}
	state := loadState(filepath.Join(dir, StateFileName), 18101, 4)
	if state.PortMap[oldKey] != 18101 || state.Nodes[oldKey].Provider != "old-sub" {
		t.Fatalf("initial state = %+v", state)
	}

	fake.setProviders(map[string]ProviderInfo{
		"new-sub": {
			Name:        "new-sub",
			VehicleType: "HTTP",
			Proxies:     []ProxyInfo{{Name: "Node A", Type: "vless"}},
		},
	})
	fake.setProxies(map[string]ProxyInfo{}, []string{NodeGroupName(newKey)})
	res, err := manager.Sync(context.Background())
	if err != nil {
		t.Fatalf("rename Sync: %v", err)
	}
	if res.NodeCount != 1 || res.PortsUsed != 1 || res.Skipped != 0 {
		t.Fatalf("rename result = %+v", res)
	}
	_, nodes = backend.snapshot()
	if len(nodes) != 1 || nodes[0].Key != newKey || nodes[0].URL != "http://mihomo:18101" {
		t.Fatalf("renamed node lost port: %+v", nodes)
	}
	state = loadState(filepath.Join(dir, StateFileName), 18101, 4)
	if state.PortMap[newKey] != 18101 {
		t.Fatalf("renamed state = %+v", state)
	}
	if _, oldExists := state.PortMap[oldKey]; oldExists {
		t.Fatalf("old key still in state: %+v", state)
	}
	if state.Nodes[newKey].Provider != "new-sub" || state.Nodes[newKey].Name != "Node A" {
		t.Fatalf("renamed identity = %+v", state.Nodes)
	}
}

func TestManagerSyncStateLossReallocatesAndPersists(t *testing.T) {
	fake := newFakeMihomoServer(t)
	proxies := map[string]ProxyInfo{
		"A": {Name: "A", Type: "vless"},
		"B": {Name: "B", Type: "trojan"},
	}
	groups := []string{NodeGroupName("i::A"), NodeGroupName("i::B")}
	fake.setProxies(proxies, groups)
	dir := t.TempDir()
	writeBaseConfig(t, dir, simpleBaseConfig)
	backend := &captureBackend{counts: SyncCounts{Inserted: 2}}
	manager := NewManager(Config{
		APIURL:    fake.server.URL,
		Secret:    "test-secret",
		SharedDir: dir,
		ProxyHost: "mihomo",
		PortBase:  18101,
		PortCount: 4,
	}, backend)

	// 预先写入一份与排序不同的旧状态：key 直接命中时应保留既有端口（18102/18101）。
	if err := saveState(statePath(dir), State{
		PortMap: map[string]int{"i::A": 18102, "i::B": 18101},
		Nodes: map[string]NodeIdentity{
			"i::A": {Name: "A", NodeType: "VLESS"},
			"i::B": {Name: "B", NodeType: "Trojan"},
		},
	}); err != nil {
		t.Fatalf("seed state: %v", err)
	}
	if _, err := manager.Sync(context.Background()); err != nil {
		t.Fatalf("Sync with existing state: %v", err)
	}
	_, nodes := backend.snapshot()
	if len(nodes) != 2 || nodes[0].URL != "http://mihomo:18102" || nodes[1].URL != "http://mihomo:18101" {
		t.Fatalf("direct state ports not preserved: %+v", nodes)
	}

	// 模拟状态文件丢失：按排序重新分配端口，而不是因旧 URL 被占用永久 skipped。
	if err := os.Remove(statePath(dir)); err != nil {
		t.Fatalf("remove state: %v", err)
	}
	res, err := manager.Sync(context.Background())
	if err != nil {
		t.Fatalf("Sync after state loss: %v", err)
	}
	if res.Skipped != 0 || res.NodeCount != 2 {
		t.Fatalf("state loss result = %+v", res)
	}
	_, nodes = backend.snapshot()
	if len(nodes) != 2 || nodes[0].Key != "i::A" || nodes[0].URL != "http://mihomo:18101" ||
		nodes[1].Key != "i::B" || nodes[1].URL != "http://mihomo:18102" {
		t.Fatalf("state loss ports = %+v", nodes)
	}
	state := loadState(statePath(dir), 18101, 4)
	if state.PortMap["i::A"] != 18101 || state.PortMap["i::B"] != 18102 || len(state.Nodes) != 2 {
		t.Fatalf("state not persisted after loss: %+v", state)
	}
}

