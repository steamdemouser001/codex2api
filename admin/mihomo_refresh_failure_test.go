package admin

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codex2api/auth"
	"github.com/codex2api/database"
	"github.com/codex2api/internal/mihomo"
	"github.com/gin-gonic/gin"
)

func TestMihomoRemovedProxyURLsExcludeNewURLs(t *testing.T) {
	const (
		url1 = "http://mihomo:18101"
		url2 = "http://mihomo:18102"
		url3 = "http://mihomo:18103"
		url4 = "http://mihomo:18104"
		url5 = "http://mihomo:18105"
	)
	res := database.MihomoProxySyncResult{
		URLChanges: []database.MihomoProxyURLChange{
			{OldURL: url1, NewURL: url2},
			{OldURL: url2, NewURL: url1},
			{OldURL: url3, NewURL: url4},
		},
		RetiredProxyURLs: []string{url4, url5},
	}
	all, removed := mihomoProxyURLChangeCandidates(res)
	allSet := make(map[string]bool, len(all))
	for _, url := range all {
		allSet[url] = true
	}
	for _, url := range []string{url1, url2, url3, url4, url5} {
		if !allSet[url] {
			t.Fatalf("all candidates missing %q: %v", url, all)
		}
	}
	removedSet := make(map[string]bool, len(removed))
	for _, url := range removed {
		removedSet[url] = true
	}
	for _, newURL := range []string{url1, url2, url4} {
		if removedSet[newURL] {
			t.Fatalf("removed URLs must not include active new URL %q: %v", newURL, removed)
		}
	}
	if !removedSet[url3] || !removedSet[url5] {
		t.Fatalf("removed URLs = %v, want %q and %q", removed, url3, url5)
	}
}

func TestMihomoSyncAdminPostCommitRefreshFailureConverges(t *testing.T) {
	gin.SetMode(gin.TestMode)
	fake := newAdminFakeMihomo(t)
	fake.setNodes(map[string]string{"Node A": "vless"})
	sharedDir := t.TempDir()
	writeAdminBaseConfig(t, sharedDir)
	setMihomoTestEnv(t, fake.server.URL, "refresh-secret", sharedDir)

	handler, db, _ := newMihomoAdminTestHandler(t)
	handler.reloadProxyPoolFn = func() error {
		return errors.New("pool reload unavailable")
	}

	rec := callMihomoSync(t, handler)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("post-commit refresh failure status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "mihomo 代理池运行时刷新失败") ||
		!strings.Contains(rec.Body.String(), "pool reload unavailable") {
		t.Fatalf("post-commit refresh failure body = %s", rec.Body.String())
	}
	status := handler.mihomoManager.Status()
	if status.LastError == "" || !strings.Contains(status.LastError, "mihomo 代理池运行时刷新失败") {
		t.Fatalf("status last_error = %q", status.LastError)
	}
	if !status.Reachable || status.NodeCount != 1 || status.PortsUsed != 1 {
		t.Fatalf("status after refresh failure = %+v", status)
	}
	if _, err := os.Stat(filepath.Join(sharedDir, mihomo.RuntimeConfigName)); err != nil {
		t.Fatalf("new runtime was rolled back after post-commit refresh failure: %v", err)
	}
	if _, err := os.Stat(filepath.Join(sharedDir, mihomo.StateFileName)); err != nil {
		t.Fatalf("new state was not saved after post-commit refresh failure: %v", err)
	}
	row := byKeyRowForTest(t, db, "i::Node A")
	if row.URL != "http://mihomo:18101" || row.Source != database.ProxySourceMihomo {
		t.Fatalf("DB row after refresh failure = %+v", row)
	}

	handler.reloadProxyPoolFn = nil
	rec = callMihomoSync(t, handler)
	if rec.Code != http.StatusOK {
		t.Fatalf("convergent sync status=%d body=%s", rec.Code, rec.Body.String())
	}
	status = handler.mihomoManager.Status()
	if status.LastError != "" || status.NodeCount != 1 {
		t.Fatalf("status did not converge: %+v", status)
	}
}

func TestMihomoApplySwapKeepsActiveURLsInPool(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newAdminProxyTestDB(t)
	ctx := context.Background()
	const (
		urlA = "http://mihomo:18101"
		urlB = "http://mihomo:18102"
	)
	if _, err := db.UpsertMihomoProxies(ctx, []database.MihomoProxyInput{
		{NodeKey: "i::A", URL: urlA, Label: "A", NodeType: "VLESS"},
		{NodeKey: "i::B", URL: urlB, Label: "B", NodeType: "Trojan"},
	}); err != nil {
		t.Fatalf("initial UpsertMihomoProxies: %v", err)
	}
	accA, err := db.InsertAccount(ctx, "swap-admin-a", "rt-swap-admin-a", urlA)
	if err != nil {
		t.Fatalf("InsertAccount A: %v", err)
	}
	accB, err := db.InsertAccount(ctx, "swap-admin-b", "rt-swap-admin-b", urlB)
	if err != nil {
		t.Fatalf("InsertAccount B: %v", err)
	}
	store := newAdminProxyTestStore(t, db)
	store.AddAccount(&auth.Account{DBID: accA, AccessToken: "tok-a", ProxyURL: urlA, Status: auth.StatusReady})
	store.AddAccount(&auth.Account{DBID: accB, AccessToken: "tok-b", ProxyURL: urlB, Status: auth.StatusReady})
	handler := &Handler{
		db:    db,
		store: store,
		reloadProxyPoolFn: func() error {
			return nil
		},
	}
	_, err = handler.ApplyMihomoSync(ctx, []mihomo.Node{
		{Key: "i::A", Name: "A", Type: "VLESS", URL: urlB, Port: 18102},
		{Key: "i::B", Name: "B", Type: "Trojan", URL: urlA, Port: 18101},
	}, []string{"i::A", "i::B"})
	if err != nil {
		t.Fatalf("ApplyMihomoSync swap: %v", err)
	}
	if got := store.FindByID(accA).GetProxyURL(); got != urlB {
		t.Fatalf("runtime account A = %q, want %q", got, urlB)
	}
	if got := store.FindByID(accB).GetProxyURL(); got != urlA {
		t.Fatalf("runtime account B = %q, want %q", got, urlA)
	}
	// reloadProxyPoolFn 被 stub 成 no-op：用于捕获置换时错误地 RemoveProxyURLs(新 URL)。
	if got := store.NextProxy(); got != urlA && got != urlB {
		t.Fatalf("runtime proxy pool lost swapped active URLs: NextProxy()=%q", got)
	}
}
