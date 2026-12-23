package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/codex2api/database"
	"github.com/gin-gonic/gin"
)

func adminMihomoRowByKey(t *testing.T, db *database.DB, nodeKey string) *database.ProxyRow {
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
	t.Fatalf("mihomo row %q not found in %+v", nodeKey, rows)
	return nil
}

func adminProxyGinContext(method, path, body string, params gin.Params) (*gin.Context, *httptest.ResponseRecorder) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Params = params
	if body == "" {
		c.Request = httptest.NewRequest(method, path, nil)
	} else {
		c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
	}
	return c, recorder
}

func TestMihomoProxyAdminProtectionAndCleanup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newAdminProxyTestDB(t)
	ctx := context.Background()
	const (
		mihomoKey  = "p:sub::Node A"
		mihomoURL  = "http://mihomo:18101"
		manualURL  = "http://manual.example:8000"
		manualErr  = "http://manual-error.example:8000"
	)
	if _, err := db.UpsertMihomoProxies(ctx, []database.MihomoProxyInput{
		{NodeKey: mihomoKey, URL: mihomoURL, Label: "Node A", Provider: "sub", NodeType: "VLESS"},
	}); err != nil {
		t.Fatalf("UpsertMihomoProxies: %v", err)
	}
	mihomoRow := adminMihomoRowByKey(t, db, mihomoKey)
	manualID, err := db.InsertProxy(ctx, manualURL, "manual")
	if err != nil {
		t.Fatalf("InsertProxy manual: %v", err)
	}
	manualAcc, err := db.InsertAccount(ctx, "protect-manual-acc", "rt-protect-manual", manualURL)
	if err != nil {
		t.Fatalf("InsertAccount manual: %v", err)
	}
	mihomoAcc, err := db.InsertAccount(ctx, "protect-mihomo-acc", "rt-protect-mihomo", mihomoURL)
	if err != nil {
		t.Fatalf("InsertAccount mihomo: %v", err)
	}

	handler := &Handler{db: db}

	// DeleteProxy 拒绝删除 mihomo 行。
	c, rec := adminProxyGinContext(http.MethodDelete, fmt.Sprintf("/api/admin/proxies/%d", mihomoRow.ID), "", gin.Params{{Key: "id", Value: fmt.Sprintf("%d", mihomoRow.ID)}})
	handler.DeleteProxy(c)
	if rec.Code != http.StatusConflict {
		t.Fatalf("DeleteProxy mihomo status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := findAdminProxyRow(t, db, mihomoRow.ID); got.Source != database.ProxySourceMihomo {
		t.Fatalf("mihomo row deleted: %+v", got)
	}
	mihomoAccount, _ := db.GetAccountByID(ctx, mihomoAcc)
	if mihomoAccount.ProxyURL != mihomoURL {
		t.Fatalf("mihomo account unbound after rejected delete: %q", mihomoAccount.ProxyURL)
	}

	// UpdateProxy 禁止修改 mihomo URL（409），但允许 label/enabled。
	c, rec = adminProxyGinContext(http.MethodPatch, fmt.Sprintf("/api/admin/proxies/%d", mihomoRow.ID), `{"url":"http://evil.example:9999"}`, gin.Params{{Key: "id", Value: fmt.Sprintf("%d", mihomoRow.ID)}})
	handler.UpdateProxy(c)
	if rec.Code != http.StatusConflict {
		t.Fatalf("UpdateProxy mihomo URL status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := findAdminProxyRow(t, db, mihomoRow.ID); got.URL != mihomoURL {
		t.Fatalf("mihomo URL changed after rejected update: %q", got.URL)
	}
	c, rec = adminProxyGinContext(http.MethodPatch, fmt.Sprintf("/api/admin/proxies/%d", mihomoRow.ID), `{"label":"Node A edited"}`, gin.Params{{Key: "id", Value: fmt.Sprintf("%d", mihomoRow.ID)}})
	handler.UpdateProxy(c)
	if rec.Code != http.StatusConflict {
		t.Fatalf("UpdateProxy mihomo label status=%d body=%s", rec.Code, rec.Body.String())
	}
	c, rec = adminProxyGinContext(http.MethodPatch, fmt.Sprintf("/api/admin/proxies/%d", mihomoRow.ID), `{"label":"Node A edited","enabled":false}`, gin.Params{{Key: "id", Value: fmt.Sprintf("%d", mihomoRow.ID)}})
	handler.UpdateProxy(c)
	if rec.Code != http.StatusConflict {
		t.Fatalf("UpdateProxy mihomo label+enabled status=%d body=%s", rec.Code, rec.Body.String())
	}
	mihomoRow = findAdminProxyRow(t, db, mihomoRow.ID)
	if !mihomoRow.Enabled || mihomoRow.Label != "Node A" || mihomoRow.URL != mihomoURL {
		t.Fatalf("mihomo row changed after rejected metadata update = %+v", mihomoRow)
	}
	c, rec = adminProxyGinContext(http.MethodPatch, fmt.Sprintf("/api/admin/proxies/%d", mihomoRow.ID), `{"enabled":false}`, gin.Params{{Key: "id", Value: fmt.Sprintf("%d", mihomoRow.ID)}})
	handler.UpdateProxy(c)
	if rec.Code != http.StatusOK {
		t.Fatalf("UpdateProxy mihomo enabled status=%d body=%s", rec.Code, rec.Body.String())
	}
	mihomoRow = findAdminProxyRow(t, db, mihomoRow.ID)
	if mihomoRow.Enabled || mihomoRow.Label != "Node A" || mihomoRow.URL != mihomoURL {
		t.Fatalf("mihomo row after allowed update = %+v", mihomoRow)
	}

	// 批量删除全为 mihomo 行：409，不做任何删除。
	c, rec = adminProxyGinContext(http.MethodPost, "/api/admin/proxies/batch-delete", fmt.Sprintf(`{"ids":[%d]}`, mihomoRow.ID), nil)
	handler.BatchDeleteProxies(c)
	if rec.Code != http.StatusConflict {
		t.Fatalf("BatchDelete all-mihomo status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := findAdminProxyRow(t, db, mihomoRow.ID); got.ID != mihomoRow.ID {
		t.Fatalf("mihomo row removed by rejected batch delete: %+v", got)
	}

	// 混合批量删除：仅删除手动行，mihomo 行保留且 skipped 计数。
	c, rec = adminProxyGinContext(http.MethodPost, "/api/admin/proxies/batch-delete", fmt.Sprintf(`{"ids":[%d,%d]}`, manualID, mihomoRow.ID), nil)
	handler.BatchDeleteProxies(c)
	if rec.Code != http.StatusOK {
		t.Fatalf("BatchDelete mixed status=%d body=%s", rec.Code, rec.Body.String())
	}
	var batchResp struct {
		Deleted int `json:"deleted"`
		Skipped int `json:"skipped"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &batchResp); err != nil {
		t.Fatalf("decode batch response: %v", err)
	}
	if batchResp.Deleted != 1 || batchResp.Skipped != 1 {
		t.Fatalf("batch response = %+v, want deleted=1 skipped=1", batchResp)
	}
	if rows, err := db.ListProxies(ctx); err != nil || len(rows) != 1 || rows[0].ID != mihomoRow.ID {
		t.Fatalf("proxies after mixed batch delete = %+v err=%v", rows, err)
	}
	manualAccount, _ := db.GetAccountByID(ctx, manualAcc)
	if manualAccount.ProxyURL != "" {
		t.Fatalf("manual account not unbound: %q", manualAccount.ProxyURL)
	}
	mihomoAccount, _ = db.GetAccountByID(ctx, mihomoAcc)
	if mihomoAccount.ProxyURL != mihomoURL {
		t.Fatalf("mihomo account changed: %q", mihomoAccount.ProxyURL)
	}

	// CleanErrorProxies 只清理手动错误代理；mihomo 错误行及绑定保留。
	manualErrID, err := db.InsertProxy(ctx, manualErr, "manual-error")
	if err != nil {
		t.Fatalf("InsertProxy manual error: %v", err)
	}
	if err := db.UpdateProxyTestResult(ctx, manualErrID, manualErr, database.ProxyTestStatusError, "", "", 0); err != nil {
		t.Fatalf("mark manual error: %v", err)
	}
	manualErrAcc, err := db.InsertAccount(ctx, "clean-manual-acc", "rt-clean-manual", manualErr)
	if err != nil {
		t.Fatalf("InsertAccount manual error: %v", err)
	}
	if err := db.UpdateProxyTestResult(ctx, mihomoRow.ID, mihomoURL, database.ProxyTestStatusError, "", "", 0); err != nil {
		t.Fatalf("mark mihomo error: %v", err)
	}
	c, rec = adminProxyGinContext(http.MethodPost, "/api/admin/proxies/clean-error", "", nil)
	handler.CleanErrorProxies(c)
	if rec.Code != http.StatusOK {
		t.Fatalf("CleanErrorProxies status=%d body=%s", rec.Code, rec.Body.String())
	}
	var cleanResp struct {
		Cleaned int `json:"cleaned"`
		Unbound int `json:"unbound"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cleanResp); err != nil {
		t.Fatalf("decode clean response: %v", err)
	}
	if cleanResp.Cleaned != 1 || cleanResp.Unbound != 1 {
		t.Fatalf("clean response = %+v, want cleaned=1 unbound=1", cleanResp)
	}
	rows, err := db.ListProxies(ctx)
	if err != nil || len(rows) != 1 || rows[0].ID != mihomoRow.ID || rows[0].Source != database.ProxySourceMihomo {
		t.Fatalf("proxies after clean = %+v err=%v", rows, err)
	}
	manualErrAccount, _ := db.GetAccountByID(ctx, manualErrAcc)
	if manualErrAccount.ProxyURL != "" {
		t.Fatalf("manual error account not unbound: %q", manualErrAccount.ProxyURL)
	}
	mihomoAccount, _ = db.GetAccountByID(ctx, mihomoAcc)
	if mihomoAccount.ProxyURL != mihomoURL {
		t.Fatalf("mihomo account unbound by clean-error: %q", mihomoAccount.ProxyURL)
	}
}

func TestMihomoSyncZeroNodesKeepsExistingDBProxies(t *testing.T) {
	gin.SetMode(gin.TestMode)
	fake := newAdminFakeMihomo(t)
	fake.setNodes(map[string]string{})
	sharedDir := t.TempDir()
	writeAdminBaseConfig(t, sharedDir)
	setMihomoTestEnv(t, fake.server.URL, "zero-guard-secret", sharedDir)
	handler, db, _ := newMihomoAdminTestHandler(t)
	ctx := context.Background()
	const (
		key = "i::Existing"
		url = "http://mihomo:18101"
	)
	if _, err := db.UpsertMihomoProxies(ctx, []database.MihomoProxyInput{
		{NodeKey: key, URL: url, Label: "Existing", NodeType: "VLESS"},
	}); err != nil {
		t.Fatalf("UpsertMihomoProxies: %v", err)
	}
	accID, err := db.InsertAccount(ctx, "zero-guard-acc", "rt-zero-guard", url)
	if err != nil {
		t.Fatalf("InsertAccount: %v", err)
	}

	rec := callMihomoSync(t, handler)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("zero-node sync status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "mihomo 返回 0 个节点，已保留现有代理") {
		t.Fatalf("zero-node response = %s", rec.Body.String())
	}
	row := adminMihomoRowByKey(t, db, key)
	if row.URL != url {
		t.Fatalf("existing mihomo row changed: %+v", row)
	}
	account, err := db.GetAccountByID(ctx, accID)
	if err != nil || account.ProxyURL != url {
		t.Fatalf("existing binding changed: %+v err=%v", account, err)
	}
}
