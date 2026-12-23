package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codex2api/auth"
	"github.com/codex2api/cache"
	"github.com/codex2api/database"
	"github.com/codex2api/internal/mihomo"
	"github.com/codex2api/proxy"
	"github.com/gin-gonic/gin"
)

type adminFakeMihomo struct {
	server *httptest.Server

	mu          sync.Mutex
	version     string
	providers   map[string]mihomo.ProviderInfo
	proxies     map[string]mihomo.ProxyInfo
	groupNames  []string
	loaded      bool
	authHeaders []string
	reloadCalls int
	reloadPath  string
	failReload  bool
}

func newAdminFakeMihomo(t *testing.T) *adminFakeMihomo {
	t.Helper()
	f := &adminFakeMihomo{
		version:   "v1.19.0",
		providers: map[string]mihomo.ProviderInfo{},
		proxies:   map[string]mihomo.ProxyInfo{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/version", func(w http.ResponseWriter, r *http.Request) {
		f.recordAuth(r)
		_ = json.NewEncoder(w).Encode(map[string]string{"version": f.version})
	})
	mux.HandleFunc("/providers/proxies", func(w http.ResponseWriter, r *http.Request) {
		f.recordAuth(r)
		f.mu.Lock()
		providers := f.providers
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"providers": providers})
	})
	mux.HandleFunc("/proxies", func(w http.ResponseWriter, r *http.Request) {
		f.recordAuth(r)
		f.mu.Lock()
		proxies := make(map[string]mihomo.ProxyInfo, len(f.proxies)+len(f.groupNames))
		for k, v := range f.proxies {
			proxies[k] = v
		}
		if f.loaded {
			for _, group := range f.groupNames {
				proxies[group] = mihomo.ProxyInfo{Name: group, Type: "Selector"}
			}
		}
		f.mu.Unlock()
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
		f.reloadPath = body.Path
		fail := f.failReload
		if !fail {
			f.loaded = true
		}
		f.mu.Unlock()
		if fail {
			http.Error(w, "reload failed", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func (f *adminFakeMihomo) recordAuth(r *http.Request) {
	f.mu.Lock()
	f.authHeaders = append(f.authHeaders, r.Header.Get("Authorization"))
	f.mu.Unlock()
}

func (f *adminFakeMihomo) setNodes(nodes map[string]string) {
	proxies := make(map[string]mihomo.ProxyInfo, len(nodes))
	groups := make([]string, 0, len(nodes))
	for name, ntype := range nodes {
		proxies[name] = mihomo.ProxyInfo{Name: name, Type: ntype}
		groups = append(groups, mihomo.NodeGroupName("i::"+name))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.proxies = proxies
	f.groupNames = groups
}

func (f *adminFakeMihomo) snapshot() (reloadCalls int, reloadPath string, authHeaders []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reloadCalls, f.reloadPath, append([]string(nil), f.authHeaders...)
}

func writeAdminBaseConfig(t *testing.T, dir string) {
	t.Helper()
	base := "mixed-port: 7890\nallow-lan: true\nmode: rule\n"
	if err := os.WriteFile(filepath.Join(dir, mihomo.BaseConfigName), []byte(base), 0o644); err != nil {
		t.Fatalf("write base config: %v", err)
	}
}

func setMihomoTestEnv(t *testing.T, apiURL, secret, sharedDir string) {
	t.Helper()
	t.Setenv("CODEX_MIHOMO_API_URL", apiURL)
	t.Setenv("CODEX_MIHOMO_SECRET", secret)
	t.Setenv("CODEX_MIHOMO_SHARED_DIR", sharedDir)
	t.Setenv("CODEX_MIHOMO_REMOTE_CONFIG_DIR", "/root/.config/mihomo")
	t.Setenv("CODEX_MIHOMO_PROXY_HOST", "mihomo")
	t.Setenv("CODEX_MIHOMO_PORT_BASE", "18101")
	t.Setenv("CODEX_MIHOMO_PORT_COUNT", "8")
	t.Setenv("CODEX_MIHOMO_SYNC_INTERVAL_SECONDS", "60")
}

func newMihomoAdminTestHandler(t *testing.T) (*Handler, *database.DB, *auth.Store) {
	t.Helper()
	db := newTestAdminDB(t)
	tc := cache.NewMemory(1)
	t.Cleanup(func() { _ = tc.Close() })
	store := auth.NewStore(db, tc, defaultBootstrapSettings())
	t.Cleanup(store.Stop)
	handler := NewHandler(store, db, tc, proxy.NewRateLimiter(0), "test-admin")
	return handler, db, store
}

func callMihomoSync(t *testing.T, h *Handler) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/admin/mihomo/sync", nil)
	h.SyncMihomo(c)
	return rec
}

type mihomoSyncAPIResponse struct {
	Message  string        `json:"message"`
	Inserted int           `json:"inserted"`
	Updated  int           `json:"updated"`
	Retired  int           `json:"retired"`
	Skipped  int           `json:"skipped"`
	Status   mihomo.Status `json:"status"`
}

func callMihomoStatus(t *testing.T, h *Handler) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/admin/mihomo/status", nil)
	h.GetMihomoStatus(c)
	return rec
}

func TestMihomoSyncAdminLifecycleAndStatusAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	fake := newAdminFakeMihomo(t)
	fake.setNodes(map[string]string{"Node A": "vless", "Node B": "trojan"})
	sharedDir := t.TempDir()
	writeAdminBaseConfig(t, sharedDir)
	const secret = "admin-secret-value"
	setMihomoTestEnv(t, fake.server.URL, secret, sharedDir)

	handler, db, store := newMihomoAdminTestHandler(t)
	ctx := context.Background()

	const manualURL = "http://manual.example:8000"
	manualID, err := db.InsertProxy(ctx, manualURL, "manual-proxy")
	if err != nil {
		t.Fatalf("InsertProxy manual: %v", err)
	}
	manualAcc, err := db.InsertAccount(ctx, "manual-acc", "rt-manual", manualURL)
	if err != nil {
		t.Fatalf("InsertAccount manual: %v", err)
	}

	rec := callMihomoSync(t, handler)
	if rec.Code != http.StatusOK {
		t.Fatalf("first sync status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("sync response leaked secret: %s", rec.Body.String())
	}
	var syncResp mihomoSyncAPIResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &syncResp); err != nil {
		t.Fatalf("decode sync response: %v body=%s", err, rec.Body.String())
	}
	if syncResp.Message != "已同步 2 个节点" || syncResp.Inserted != 2 || syncResp.Updated != 0 ||
		syncResp.Retired != 0 || syncResp.Skipped != 0 {
		t.Fatalf("first sync payload = %+v", syncResp)
	}
	if !syncResp.Status.Configured || !syncResp.Status.Reachable || syncResp.Status.Version != "v1.19.0" ||
		syncResp.Status.NodeCount != 2 || syncResp.Status.PortsUsed != 2 ||
		syncResp.Status.PortBase != 18101 || syncResp.Status.PortCount != 8 ||
		!syncResp.Status.RuntimeReloaded || syncResp.Status.LastError != "" {
		t.Fatalf("first sync status = %+v", syncResp.Status)
	}

	rows, err := db.ListProxies(ctx)
	if err != nil {
		t.Fatalf("ListProxies: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("proxies after first sync = %+v, want manual+2 mihomo", rows)
	}
	byKey := make(map[string]*database.ProxyRow)
	var manualRow *database.ProxyRow
	for _, row := range rows {
		if row.Source == database.ProxySourceMihomo {
			byKey[row.NodeKey] = row
		}
		if row.ID == manualID {
			manualRow = row
		}
	}
	rowA := byKey["i::Node A"]
	rowB := byKey["i::Node B"]
	if rowA == nil || rowB == nil {
		t.Fatalf("mihomo rows missing: %+v", rows)
	}
	if rowA.Source != database.ProxySourceMihomo || rowA.URL != "http://mihomo:18101" || rowA.Label != "Node A" ||
		rowA.NodeType != "VLESS" || rowA.Provider != "" || !rowA.Enabled {
		t.Fatalf("row A = %+v", rowA)
	}
	if rowB.URL != "http://mihomo:18102" || rowB.Label != "Node B" || rowB.NodeType != "Trojan" {
		t.Fatalf("row B = %+v", rowB)
	}
	if manualRow == nil || manualRow.Source != database.ProxySourceManual || manualRow.Label != "manual-proxy" || manualRow.URL != manualURL {
		t.Fatalf("manual row = %+v", manualRow)
	}

	reloadCalls, reloadPath, authHeaders := fake.snapshot()
	if reloadCalls != 1 || reloadPath != "/root/.config/mihomo/"+mihomo.RuntimeConfigName {
		t.Fatalf("reload calls=%d path=%q", reloadCalls, reloadPath)
	}
	for _, auth := range authHeaders {
		if auth != "Bearer "+secret {
			t.Fatalf("auth header = %q", auth)
		}
	}
	runtimeData, err := os.ReadFile(filepath.Join(sharedDir, mihomo.RuntimeConfigName))
	if err != nil {
		t.Fatalf("read runtime: %v", err)
	}
	runtimeText := string(runtimeData)
	if !strings.Contains(runtimeText, mihomo.ListenerName(18101)) || !strings.Contains(runtimeText, mihomo.ListenerName(18102)) ||
		!strings.Contains(runtimeText, mihomo.NodeGroupName("i::Node A")) || !strings.Contains(runtimeText, mihomo.NodeGroupName("i::Node B")) {
		t.Fatalf("runtime missing expected entries:\n%s", runtimeText)
	}

	accA, err := db.InsertAccount(ctx, "sync-acc-a", "rt-sync-a", "http://mihomo:18101")
	if err != nil {
		t.Fatalf("InsertAccount A: %v", err)
	}
	accB, err := db.InsertAccount(ctx, "sync-acc-b", "rt-sync-b", "http://mihomo:18102")
	if err != nil {
		t.Fatalf("InsertAccount B: %v", err)
	}
	store.AddAccount(&auth.Account{DBID: accA, AccessToken: "tok-sync-a", ProxyURL: "http://mihomo:18101", Status: auth.StatusReady})
	store.AddAccount(&auth.Account{DBID: accB, AccessToken: "tok-sync-b", ProxyURL: "http://mihomo:18102", Status: auth.StatusReady})

	// 移除 Node B 后再同步：行删除、账号解绑、手动行保留。
	fake.setNodes(map[string]string{"Node A": "vless"})
	rec = callMihomoSync(t, handler)
	if rec.Code != http.StatusOK {
		t.Fatalf("second sync status=%d body=%s", rec.Code, rec.Body.String())
	}
	syncResp = mihomoSyncAPIResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &syncResp); err != nil {
		t.Fatalf("decode second sync response: %v body=%s", err, rec.Body.String())
	}
	if syncResp.Message != "已同步 1 个节点" || syncResp.Inserted != 0 || syncResp.Updated != 0 ||
		syncResp.Retired != 1 || syncResp.Skipped != 0 {
		t.Fatalf("second sync payload = %+v", syncResp)
	}
	if syncResp.Status.NodeCount != 1 || syncResp.Status.PortsUsed != 1 {
		t.Fatalf("second sync status = %+v", syncResp.Status)
	}

	rows, err = db.ListProxies(ctx)
	if err != nil {
		t.Fatalf("ListProxies after retire: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("proxies after retire = %+v, want manual+Node A", rows)
	}
	for _, row := range rows {
		if row.NodeKey == "i::Node B" {
			t.Fatalf("retired row still present: %+v", row)
		}
		if row.ID == manualID && (row.Source != database.ProxySourceManual || row.Label != "manual-proxy") {
			t.Fatalf("manual row changed: %+v", row)
		}
	}
	accountA, err := db.GetAccountByID(ctx, accA)
	if err != nil || accountA.ProxyURL != "http://mihomo:18101" {
		t.Fatalf("account A proxy_url = %+v err=%v", accountA, err)
	}
	accountB, err := db.GetAccountByID(ctx, accB)
	if err != nil || accountB.ProxyURL != "" {
		t.Fatalf("account B should be unbound: %+v err=%v", accountB, err)
	}
	if got := store.FindByID(accB).GetProxyURL(); got != "" {
		t.Fatalf("runtime account B proxy_url = %q, want empty", got)
	}
	if got := store.FindByID(accA).GetProxyURL(); got != "http://mihomo:18101" {
		t.Fatalf("runtime account A proxy_url = %q, want kept URL", got)
	}
	manualAccount, err := db.GetAccountByID(ctx, manualAcc)
	if err != nil || manualAccount.ProxyURL != manualURL {
		t.Fatalf("manual account changed: %+v err=%v", manualAccount, err)
	}
	runtimeData, _ = os.ReadFile(filepath.Join(sharedDir, mihomo.RuntimeConfigName))
	if strings.Contains(string(runtimeData), mihomo.ListenerName(18102)) || strings.Contains(string(runtimeData), mihomo.NodeGroupName("i::Node B")) {
		t.Fatalf("retired node still in runtime:\n%s", runtimeData)
	}
	if reloadCalls, _, _ := fake.snapshot(); reloadCalls != 2 {
		t.Fatalf("reload calls after retire = %d, want 2", reloadCalls)
	}

	// URL 变化（PROXY_HOST 改变）应 rebind 账号绑定。
	handler.mihomoManager = mihomo.NewManager(mihomo.Config{
		APIURL:    fake.server.URL,
		Secret:    secret,
		SharedDir: sharedDir,
		ProxyHost: "mihomo-new",
		PortBase:  18101,
		PortCount: 8,
	}, handler)
	rec = callMihomoSync(t, handler)
	if rec.Code != http.StatusOK {
		t.Fatalf("host change sync status=%d body=%s", rec.Code, rec.Body.String())
	}
	syncResp = mihomoSyncAPIResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &syncResp); err != nil {
		t.Fatalf("decode host change response: %v", err)
	}
	if syncResp.Updated != 1 || syncResp.Retired != 0 {
		t.Fatalf("host change payload = %+v", syncResp)
	}
	rowA = byKeyRowForTest(t, db, "i::Node A")
	if rowA.URL != "http://mihomo-new:18101" {
		t.Fatalf("row A URL after host change = %q", rowA.URL)
	}
	accountA, _ = db.GetAccountByID(ctx, accA)
	if accountA.ProxyURL != "http://mihomo-new:18101" {
		t.Fatalf("account A after host change = %q", accountA.ProxyURL)
	}
	if got := store.FindByID(accA).GetProxyURL(); got != "http://mihomo-new:18101" {
		t.Fatalf("runtime account A after host change = %q", got)
	}
	manualAccount, _ = db.GetAccountByID(ctx, manualAcc)
	if manualAccount.ProxyURL != manualURL {
		t.Fatalf("manual account changed after host change: %q", manualAccount.ProxyURL)
	}

	// status 接口响应形状。
	rec = callMihomoStatus(t, handler)
	if rec.Code != http.StatusOK {
		t.Fatalf("status code=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("status response leaked secret: %s", rec.Body.String())
	}
	var statusResp mihomo.Status
	if err := json.Unmarshal(rec.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("decode status: %v body=%s", err, rec.Body.String())
	}
	if !statusResp.Configured || !statusResp.Reachable || statusResp.NodeCount != 1 || statusResp.PortsUsed != 1 ||
		statusResp.PortBase != 18101 || statusResp.PortCount != 8 || statusResp.LastError != "" {
		t.Fatalf("status payload = %+v", statusResp)
	}
	if _, err := time.Parse(time.RFC3339, statusResp.LastAttemptAt); err != nil {
		t.Fatalf("last_attempt_at = %q: %v", statusResp.LastAttemptAt, err)
	}
	if _, err := time.Parse(time.RFC3339, statusResp.LastSuccessAt); err != nil {
		t.Fatalf("last_success_at = %q: %v", statusResp.LastSuccessAt, err)
	}
	rawStatus := map[string]any{}
	if err := json.Unmarshal(rec.Body.Bytes(), &rawStatus); err != nil {
		t.Fatalf("decode raw status: %v", err)
	}
	for _, field := range []string{
		"configured", "reachable", "version", "node_count", "ports_used", "port_base",
		"port_count", "runtime_reloaded", "last_attempt_at", "last_success_at", "last_error",
	} {
		if _, ok := rawStatus[field]; !ok {
			t.Fatalf("status JSON missing field %q: %v", field, rawStatus)
		}
	}

	// ListProxies 接口应带出 source/node_key 字段。
	rec = httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/admin/proxies", nil)
	handler.ListProxies(c)
	if rec.Code != http.StatusOK {
		t.Fatalf("ListProxies status=%d body=%s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Proxies []map[string]any `json:"proxies"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode proxies: %v", err)
	}
	var sawMihomo, sawManual bool
	for _, item := range listResp.Proxies {
		switch item["source"] {
		case database.ProxySourceMihomo:
			sawMihomo = true
			if item["node_key"] != "i::Node A" || item["node_type"] != "VLESS" {
				t.Fatalf("mihomo proxy JSON = %v", item)
			}
		case database.ProxySourceManual:
			sawManual = true
		}
	}
	if !sawMihomo || !sawManual {
		t.Fatalf("proxies list missing source fields: %+v", listResp.Proxies)
	}
}

func byKeyRowForTest(t *testing.T, db *database.DB, nodeKey string) *database.ProxyRow {
	t.Helper()
	rows, err := db.ListProxies(context.Background())
	if err != nil {
		t.Fatalf("ListProxies: %v", err)
	}
	for _, row := range rows {
		if row.Source == database.ProxySourceMihomo && row.NodeKey == nodeKey {
			return row
		}
	}
	t.Fatalf("mihomo row %q not found", nodeKey)
	return nil
}

func TestMihomoSyncAdminFailureReturnsStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	fake := newAdminFakeMihomo(t)
	fake.setNodes(map[string]string{"Node A": "vless"})
	sharedDir := t.TempDir()
	writeAdminBaseConfig(t, sharedDir)
	const secret = "failure-secret"
	setMihomoTestEnv(t, fake.server.URL, secret, sharedDir)

	handler, _, _ := newMihomoAdminTestHandler(t)
	// 让首次 reload 失败。
	fake.mu.Lock()
	fake.failReload = true
	fake.mu.Unlock()
	rec := callMihomoSync(t, handler)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("failed sync status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("failed sync leaked secret: %s", rec.Body.String())
	}
	var payload struct {
		Error  string        `json:"error"`
		Status mihomo.Status `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode failure response: %v body=%s", err, rec.Body.String())
	}
	if payload.Error == "" || !strings.Contains(payload.Error, "mihomo 重载路由配置失败") {
		t.Fatalf("error = %q", payload.Error)
	}
	if !payload.Status.Configured || payload.Status.LastError == "" || payload.Status.LastError != payload.Error {
		t.Fatalf("failure status = %+v", payload.Status)
	}
	if payload.Status.NodeCount != 0 || payload.Status.PortsUsed != 0 {
		t.Fatalf("failure status counts = %+v", payload.Status)
	}
}

func TestMihomoAdminUnconfiguredAndNilManagerSafe(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("CODEX_MIHOMO_API_URL", "")
	t.Setenv("CODEX_MIHOMO_SECRET", "")
	t.Setenv("CODEX_MIHOMO_SHARED_DIR", "")
	t.Setenv("CODEX_MIHOMO_REMOTE_CONFIG_DIR", "")
	t.Setenv("CODEX_MIHOMO_PROXY_HOST", "")
	t.Setenv("CODEX_MIHOMO_PORT_BASE", "")
	t.Setenv("CODEX_MIHOMO_PORT_COUNT", "")
	t.Setenv("CODEX_MIHOMO_SYNC_INTERVAL_SECONDS", "")

	handler, _, _ := newMihomoAdminTestHandler(t)
	rec := callMihomoStatus(t, handler)
	if rec.Code != http.StatusOK {
		t.Fatalf("status code=%d body=%s", rec.Code, rec.Body.String())
	}
	var status mihomo.Status
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if status.Configured {
		t.Fatalf("status should be unconfigured: %+v", status)
	}
	if status.PortBase != mihomo.DefaultPortBase || status.PortCount != mihomo.DefaultPortCount {
		t.Fatalf("defaults missing: %+v", status)
	}

	rec = callMihomoSync(t, handler)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("sync code=%d body=%s", rec.Code, rec.Body.String())
	}
	var errPayload map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &errPayload); err != nil {
		t.Fatalf("decode error: %v", err)
	}
	if errPayload["error"] != "未配置 mihomo" {
		t.Fatalf("error = %q", errPayload["error"])
	}

	handler.StartMihomoSync(context.Background())
	handler.WaitMihomoSync()

	// 测试直接构造空 Handler 也必须安全。
	empty := &Handler{}
	rec = callMihomoStatus(t, empty)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty handler status code=%d", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil || status.Configured {
		t.Fatalf("empty handler status = %+v err=%v", status, err)
	}
	rec = callMihomoSync(t, empty)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty handler sync code=%d body=%s", rec.Code, rec.Body.String())
	}
	empty.StartMihomoSync(context.Background())
	empty.WaitMihomoSync()

	var nilHandler *Handler
	nilHandler.WaitMihomoSync()
}

func (f *adminFakeMihomo) setProviderNodes(providers map[string]mihomo.ProviderInfo, groups []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.providers = providers
	f.groupNames = groups
}

func TestMihomoSyncAdminProviderRenameKeepsPortAndBinding(t *testing.T) {
	gin.SetMode(gin.TestMode)
	fake := newAdminFakeMihomo(t)
	const (
		oldKey = "p:old-sub::Node P"
		newKey = "p:new-sub::Node P"
		proxyURL = "http://mihomo:18101"
	)
	fake.setProviderNodes(map[string]mihomo.ProviderInfo{
		"old-sub": {
			Name:        "old-sub",
			VehicleType: "HTTP",
			Proxies:     []mihomo.ProxyInfo{{Name: "Node P", Type: "vless"}},
		},
	}, []string{mihomo.NodeGroupName(oldKey)})
	sharedDir := t.TempDir()
	writeAdminBaseConfig(t, sharedDir)
	setMihomoTestEnv(t, fake.server.URL, "rename-secret", sharedDir)

	handler, db, store := newMihomoAdminTestHandler(t)
	ctx := context.Background()
	rec := callMihomoSync(t, handler)
	if rec.Code != http.StatusOK {
		t.Fatalf("initial rename sync status=%d body=%s", rec.Code, rec.Body.String())
	}
	oldRow := byKeyRowForTest(t, db, oldKey)
	if oldRow.URL != proxyURL {
		t.Fatalf("initial provider node URL = %q, want %q", oldRow.URL, proxyURL)
	}
	accID, err := db.InsertAccount(ctx, "rename-acc", "rt-rename", proxyURL)
	if err != nil {
		t.Fatalf("InsertAccount: %v", err)
	}
	store.AddAccount(&auth.Account{DBID: accID, AccessToken: "tok-rename", ProxyURL: proxyURL, Status: auth.StatusReady})

	fake.setProviderNodes(map[string]mihomo.ProviderInfo{
		"new-sub": {
			Name:        "new-sub",
			VehicleType: "HTTP",
			Proxies:     []mihomo.ProxyInfo{{Name: "Node P", Type: "vless"}},
		},
	}, []string{mihomo.NodeGroupName(newKey)})
	rec = callMihomoSync(t, handler)
	if rec.Code != http.StatusOK {
		t.Fatalf("renamed sync status=%d body=%s", rec.Code, rec.Body.String())
	}
	var syncResp mihomoSyncAPIResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &syncResp); err != nil {
		t.Fatalf("decode rename response: %v body=%s", err, rec.Body.String())
	}
	if syncResp.Updated != 1 || syncResp.Retired != 0 || syncResp.Skipped != 0 || syncResp.Inserted != 0 {
		t.Fatalf("rename payload = %+v", syncResp)
	}
	newRow := byKeyRowForTest(t, db, newKey)
	if newRow.ID != oldRow.ID || newRow.URL != proxyURL || newRow.Provider != "new-sub" {
		t.Fatalf("renamed row = %+v (old %+v)", newRow, oldRow)
	}
	account, _ := db.GetAccountByID(ctx, accID)
	if account.ProxyURL != proxyURL {
		t.Fatalf("rename lost DB account binding: %q", account.ProxyURL)
	}
	if got := store.FindByID(accID).GetProxyURL(); got != proxyURL {
		t.Fatalf("rename lost runtime account binding: %q", got)
	}
}
