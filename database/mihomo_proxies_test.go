package database

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"
)

func newMihomoDialectTestDB(t *testing.T, driver string) *DB {
	t.Helper()
	if driver == "sqlite" {
		return newProxyTestDB(t)
	}
	dsn := os.Getenv("CODEX2API_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("CODEX2API_TEST_POSTGRES_DSN is not set")
	}
	schema := fmt.Sprintf("mihomo_test_%d", time.Now().UnixNano())
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse postgres dsn: %v", err)
	}
	q := parsed.Query()
	q.Set("options", "-c search_path="+schema+",public")
	parsed.RawQuery = q.Encode()
	db, err := New("postgres", parsed.String(), schema)
	if err != nil {
		t.Fatalf("New(postgres isolated schema): %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
		cleanup, ce := sql.Open("pgx", dsn)
		if ce == nil {
			defer cleanup.Close()
			_, _ = cleanup.ExecContext(context.Background(), "DROP SCHEMA "+quotePostgresIdent(schema)+" CASCADE")
		}
	})
	return db
}

func proxyByNodeKey(t *testing.T, db *DB, nodeKey string) *ProxyRow {
	t.Helper()
	rows, err := db.ListProxies(context.Background())
	if err != nil {
		t.Fatalf("ListProxies: %v", err)
	}
	for _, row := range rows {
		if row.Source == ProxySourceMihomo && row.NodeKey == nodeKey {
			return row
		}
	}
	t.Fatalf("mihomo proxy with node_key %q not found in %+v", nodeKey, rows)
	return nil
}


func insertRiskSnapshotForTest(t *testing.T, db *DB, proxyID int64) {
	t.Helper()
	score := 12
	snap := &ProxyRiskScoreSnapshot{
		ProxyID:        proxyID,
		ProfileID:      7,
		Provider:       "scamalytics",
		ResolvedIP:     "1.2.3.4",
		Score:          &score,
		RiskLevel:      "low",
		Recommendation: "allow",
		ProxyType:      "http",
		Status:         proxyRiskScoringStatusSuccess,
		CheckedAt:      time.Now().UTC(),
	}
	if err := db.InsertProxyRiskScoreSnapshot(context.Background(), snap); err != nil {
		t.Fatalf("InsertProxyRiskScoreSnapshot: %v", err)
	}
}

func hasRiskSnapshotForTest(t *testing.T, db *DB, proxyID int64) bool {
	t.Helper()
	scores, err := db.ListLatestProxyRiskScores(context.Background(), []int64{proxyID})
	if err != nil {
		t.Fatalf("ListLatestProxyRiskScores: %v", err)
	}
	_, ok := scores[proxyID]
	return ok
}

func TestUpsertMihomoProxiesInsertsUpdatesAndRebinds(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := newMihomoDialectTestDB(t, dialect)
			ctx := context.Background()

			const (
				keyA    = "p:sub::HK 1"
				keyB    = "i::US 2"
				urlA    = "http://mihomo:18101"
				urlB    = "http://mihomo:18102"
				urlBNew = "http://mihomo:18103"
			)
			res, err := db.UpsertMihomoProxies(ctx, []MihomoProxyInput{
				{NodeKey: keyA, URL: urlA, Label: "node-a", Provider: "sub", NodeType: "VLESS"},
				{NodeKey: keyB, URL: urlB, Label: "node-b", NodeType: "Trojan"},
			})
			if err != nil {
				t.Fatalf("UpsertMihomoProxies: %v", err)
			}
			if res.Inserted != 2 || res.Updated != 0 || res.Retired != 0 || res.Skipped != 0 || res.ReplacedBindings != 0 {
				t.Fatalf("first upsert result = %+v", res)
			}

			rowA := proxyByNodeKey(t, db, keyA)
			rowB := proxyByNodeKey(t, db, keyB)
			if rowA.Source != ProxySourceMihomo || rowA.URL != urlA || rowA.Label != "node-a" ||
				rowA.Provider != "sub" || rowA.NodeType != "VLESS" || !rowA.Enabled ||
				rowA.TestStatus != ProxyTestStatusUntested {
				t.Fatalf("rowA = %+v", rowA)
			}
			if rowB.Source != ProxySourceMihomo || rowB.URL != urlB || rowB.Label != "node-b" ||
				rowB.Provider != "" || rowB.NodeType != "Trojan" || !rowB.Enabled {
				t.Fatalf("rowB = %+v", rowB)
			}

			// GetProxy / ListProxiesByIDs / ListEnabledProxies 都应带出新增字段。
			got, err := db.GetProxy(ctx, rowA.ID)
			if err != nil {
				t.Fatalf("GetProxy: %v", err)
			}
			if got.Source != ProxySourceMihomo || got.NodeKey != keyA || got.Provider != "sub" || got.NodeType != "VLESS" {
				t.Fatalf("GetProxy fields = %+v", got)
			}
			byIDs, err := db.ListProxiesByIDs(ctx, []int64{rowA.ID, rowB.ID})
			if err != nil || len(byIDs) != 2 {
				t.Fatalf("ListProxiesByIDs = %+v, err=%v", byIDs, err)
			}
			for _, row := range byIDs {
				if row.Source != ProxySourceMihomo || row.NodeKey == "" {
					t.Fatalf("ListProxiesByIDs missing fields: %+v", row)
				}
			}

			if err := db.UpdateProxyTestResult(ctx, rowA.ID, urlA, ProxyTestStatusSuccess, "1.2.3.4", "US", 100); err != nil {
				t.Fatalf("mark A success: %v", err)
			}
			if err := db.UpdateProxyTestResult(ctx, rowB.ID, urlB, ProxyTestStatusSuccess, "2.3.4.5", "HK", 120); err != nil {
				t.Fatalf("mark B success: %v", err)
			}
			disabled := false
			if err := db.UpdateProxy(ctx, rowB.ID, nil, nil, &disabled); err != nil {
				t.Fatalf("disable B: %v", err)
			}

			accA, err := db.InsertAccount(ctx, "mihomo-acc-a", "rt-a", urlA)
			if err != nil {
				t.Fatalf("InsertAccount A: %v", err)
			}
			accB, err := db.InsertAccount(ctx, "mihomo-acc-b", "rt-b", "  "+urlB+"  ")
			if err != nil {
				t.Fatalf("InsertAccount B: %v", err)
			}

			res2, err := db.UpsertMihomoProxies(ctx, []MihomoProxyInput{
				{NodeKey: keyA, URL: urlA, Label: "node-a2", Provider: "sub", NodeType: "VMess"},
				{NodeKey: keyB, URL: urlBNew, Label: "node-b2", Provider: "sub2", NodeType: "SS"},
			})
			if err != nil {
				t.Fatalf("second UpsertMihomoProxies: %v", err)
			}
			if res2.Inserted != 0 || res2.Updated != 2 || res2.Retired != 0 || res2.Skipped != 0 {
				t.Fatalf("second upsert result = %+v", res2)
			}
			if res2.ReplacedBindings != 1 || len(res2.ReboundAccountIDs) != 1 || res2.ReboundAccountIDs[0] != accB {
				t.Fatalf("rebind info = %+v", res2)
			}
			if len(res2.URLChanges) != 1 || res2.URLChanges[0].OldURL != urlB || res2.URLChanges[0].NewURL != urlBNew ||
				len(res2.URLChanges[0].AccountIDs) != 1 || res2.URLChanges[0].AccountIDs[0] != accB {
				t.Fatalf("URLChanges = %+v", res2.URLChanges)
			}

			rowA = proxyByNodeKey(t, db, keyA)
			if rowA.Label != "node-a2" || rowA.NodeType != "VMess" || rowA.Provider != "sub" || rowA.URL != urlA {
				t.Fatalf("rowA metadata/url = %+v", rowA)
			}
			if rowA.TestStatus != ProxyTestStatusSuccess || rowA.TestIP != "1.2.3.4" || rowA.TestLatencyMs != 100 || !rowA.Enabled {
				t.Fatalf("rowA state was not preserved: %+v", rowA)
			}

			rowB = proxyByNodeKey(t, db, keyB)
			if rowB.URL != urlBNew || rowB.Label != "node-b2" || rowB.Provider != "sub2" || rowB.NodeType != "SS" {
				t.Fatalf("rowB update = %+v", rowB)
			}
			if rowB.TestStatus != ProxyTestStatusUntested || rowB.TestIP != "" || rowB.TestLocation != "" || rowB.TestLatencyMs != 0 {
				t.Fatalf("rowB test state was not reset: %+v", rowB)
			}
			if rowB.Enabled {
				t.Fatalf("rowB enabled was not preserved: %+v", rowB)
			}

			accountA, err := db.GetAccountByID(ctx, accA)
			if err != nil || accountA.ProxyURL != urlA {
				t.Fatalf("account A proxy_url = %+v err=%v", accountA, err)
			}
			accountB, err := db.GetAccountByID(ctx, accB)
			if err != nil || accountB.ProxyURL != urlBNew {
				t.Fatalf("account B proxy_url = %+v err=%v", accountB, err)
			}

			enabledRows, err := db.ListEnabledProxies(ctx)
			if err != nil {
				t.Fatalf("ListEnabledProxies: %v", err)
			}
			for _, row := range enabledRows {
				if row.Source != ProxySourceMihomo || row.NodeKey == "" {
					t.Fatalf("ListEnabledProxies missing fields: %+v", row)
				}
			}
		})
	}
}

func TestUpsertMihomoProxiesRetiresMissingNodes(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := newMihomoDialectTestDB(t, dialect)
			ctx := context.Background()

			const (
				manualURL = "http://manual.example:8000"
				urlA      = "http://mihomo:18101"
				urlB      = "http://mihomo:18102"
			)
			manualID, err := db.InsertProxy(ctx, manualURL, "manual-proxy")
			if err != nil {
				t.Fatalf("InsertProxy: %v", err)
			}
			manualAcc, err := db.InsertAccount(ctx, "manual-acc", "rt-manual", manualURL)
			if err != nil {
				t.Fatalf("InsertAccount manual: %v", err)
			}
			if _, err := db.UpsertMihomoProxies(ctx, []MihomoProxyInput{
				{NodeKey: "i::A", URL: urlA, Label: "A", NodeType: "VLESS"},
				{NodeKey: "i::B", URL: urlB, Label: "B", NodeType: "Trojan"},
			}); err != nil {
				t.Fatalf("initial upsert: %v", err)
			}
			accA, err := db.InsertAccount(ctx, "mihomo-acc-a", "rt-a", urlA)
			if err != nil {
				t.Fatalf("InsertAccount A: %v", err)
			}
			accB, err := db.InsertAccount(ctx, "mihomo-acc-b", "rt-b", urlB)
			if err != nil {
				t.Fatalf("InsertAccount B: %v", err)
			}
			rowA := proxyByNodeKey(t, db, "i::A")
			rowB := proxyByNodeKey(t, db, "i::B")
			insertRiskSnapshotForTest(t, db, rowA.ID)
			insertRiskSnapshotForTest(t, db, rowB.ID)

			res, err := db.UpsertMihomoProxies(ctx, []MihomoProxyInput{
				{NodeKey: "i::A", URL: urlA, Label: "A", NodeType: "VLESS"},
			})
			if err != nil {
				t.Fatalf("retire upsert: %v", err)
			}
			if res.Inserted != 0 || res.Updated != 0 || res.Retired != 1 || res.Unbound != 1 {
				t.Fatalf("retire result = %+v", res)
			}
			if len(res.RetiredProxyURLs) != 1 || res.RetiredProxyURLs[0] != urlB {
				t.Fatalf("RetiredProxyURLs = %v", res.RetiredProxyURLs)
			}
			if len(res.UnboundAccountIDs) != 1 || res.UnboundAccountIDs[0] != accB {
				t.Fatalf("UnboundAccountIDs = %v", res.UnboundAccountIDs)
			}
			if !hasRiskSnapshotForTest(t, db, rowA.ID) {
				t.Fatal("retiring B deleted A risk snapshot")
			}
			if hasRiskSnapshotForTest(t, db, rowB.ID) {
				t.Fatal("retired B risk snapshot was not deleted")
			}

			rows, err := db.ListProxies(ctx)
			if err != nil {
				t.Fatalf("ListProxies: %v", err)
			}
			if len(rows) != 2 {
				t.Fatalf("remaining proxies = %+v, want manual+A", rows)
			}
			var sawManual, sawA bool
			for _, row := range rows {
				if row.ID == manualID {
					sawManual = true
					if row.Source != ProxySourceManual || row.Label != "manual-proxy" || row.NodeKey != "" {
						t.Fatalf("manual row changed: %+v", row)
					}
				}
				if row.Source == ProxySourceMihomo && row.NodeKey == "i::A" {
					sawA = true
				}
			}
			if !sawManual || !sawA {
				t.Fatalf("remaining proxies = %+v, want manual and i::A", rows)
			}

			accountA, _ := db.GetAccountByID(ctx, accA)
			if accountA.ProxyURL != urlA {
				t.Fatalf("account A proxy_url = %q", accountA.ProxyURL)
			}
			accountB, _ := db.GetAccountByID(ctx, accB)
			if accountB.ProxyURL != "" {
				t.Fatalf("account B proxy_url = %q, want empty", accountB.ProxyURL)
			}
			manualAccount, _ := db.GetAccountByID(ctx, manualAcc)
			if manualAccount.ProxyURL != manualURL {
				t.Fatalf("manual account proxy_url = %q", manualAccount.ProxyURL)
			}

			// 空集合退役所有 mihomo 行，手动行仍保留。
			res, err = db.UpsertMihomoProxies(ctx, nil)
			if err != nil {
				t.Fatalf("empty upsert: %v", err)
			}
			if res.Retired != 1 {
				t.Fatalf("empty upsert result = %+v", res)
			}
			rows, _ = db.ListProxies(ctx)
			if len(rows) != 1 || rows[0].ID != manualID || rows[0].Source != ProxySourceManual {
				t.Fatalf("after empty upsert proxies = %+v", rows)
			}
			if hasRiskSnapshotForTest(t, db, rowA.ID) {
				t.Fatal("retired A risk snapshot was not deleted")
			}
			accountA, _ = db.GetAccountByID(ctx, accA)
			if accountA.ProxyURL != "" {
				t.Fatalf("account A should be unbound after retirement: %q", accountA.ProxyURL)
			}
			manualAccount, _ = db.GetAccountByID(ctx, manualAcc)
			if manualAccount.ProxyURL != manualURL {
				t.Fatalf("manual account changed: %q", manualAccount.ProxyURL)
			}
		})
	}
}

func TestUpsertMihomoProxiesSkipsManualURLConflicts(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := newMihomoDialectTestDB(t, dialect)
			ctx := context.Background()
			const manualURL = "http://mihomo:18101"

			manualID, err := db.InsertProxy(ctx, manualURL, "manual")
			if err != nil {
				t.Fatalf("InsertProxy: %v", err)
			}
			manualAcc, err := db.InsertAccount(ctx, "manual-acc", "rt-manual", manualURL)
			if err != nil {
				t.Fatalf("InsertAccount: %v", err)
			}

			res, err := db.UpsertMihomoProxies(ctx, []MihomoProxyInput{
				{NodeKey: "i::A", URL: manualURL, Label: "A", NodeType: "VLESS"},
			})
			if err != nil {
				t.Fatalf("conflict upsert: %v", err)
			}
			if res.Inserted != 0 || res.Updated != 0 || res.Skipped != 1 || res.Retired != 0 {
				t.Fatalf("conflict result = %+v", res)
			}
			manual, err := db.GetProxy(ctx, manualID)
			if err != nil {
				t.Fatalf("GetProxy manual: %v", err)
			}
			if manual.Source != ProxySourceManual || manual.Label != "manual" || manual.NodeKey != "" {
				t.Fatalf("manual row changed: %+v", manual)
			}
			rows, _ := db.ListProxies(ctx)
			if len(rows) != 1 {
				t.Fatalf("unexpected extra rows: %+v", rows)
			}
			account, _ := db.GetAccountByID(ctx, manualAcc)
			if account.ProxyURL != manualURL {
				t.Fatalf("manual account proxy_url = %q", account.ProxyURL)
			}

			// 已存在的 mihomo 行改 URL 撞上手动行时也必须跳过，不修改任一方。
			const safeURL = "http://mihomo:18102"
			if _, err := db.UpsertMihomoProxies(ctx, []MihomoProxyInput{
				{NodeKey: "i::A", URL: safeURL, Label: "A", NodeType: "VLESS"},
			}); err != nil {
				t.Fatalf("safe upsert: %v", err)
			}
			res, err = db.UpsertMihomoProxies(ctx, []MihomoProxyInput{
				{NodeKey: "i::A", URL: manualURL, Label: "A2", NodeType: "VMess"},
			})
			if err != nil {
				t.Fatalf("existing conflict upsert: %v", err)
			}
			if res.Updated != 0 || res.Skipped != 1 || res.Inserted != 0 {
				t.Fatalf("existing conflict result = %+v", res)
			}
			rowA := proxyByNodeKey(t, db, "i::A")
			if rowA.URL != safeURL || rowA.Label != "A" || rowA.NodeType != "VLESS" {
				t.Fatalf("existing mihomo row changed on conflict: %+v", rowA)
			}
			manual, _ = db.GetProxy(ctx, manualID)
			if manual.Label != "manual" || manual.Source != ProxySourceManual || manual.URL != manualURL {
				t.Fatalf("manual row changed on second sync: %+v", manual)
			}
			account, _ = db.GetAccountByID(ctx, manualAcc)
			if account.ProxyURL != manualURL {
				t.Fatalf("manual account changed: %q", account.ProxyURL)
			}
		})
	}
}

func TestUpsertMihomoProxiesAdoptsNodeKeyDriftWithIdentityValidation(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			t.Run("same identity preserves state", func(t *testing.T) {
				db := newMihomoDialectTestDB(t, dialect)
				ctx := context.Background()
				const (
					oldKey = "i::legacy-key"
					newKey = "i::canonical-key"
					urlA   = "http://mihomo:18101"
				)
				if _, err := db.UpsertMihomoProxies(ctx, []MihomoProxyInput{
					{NodeKey: oldKey, URL: urlA, Label: "Node A", Provider: "", NodeType: "VLESS"},
				}); err != nil {
					t.Fatalf("initial upsert: %v", err)
				}
				row := proxyByNodeKey(t, db, oldKey)
				if err := db.UpdateProxyTestResult(ctx, row.ID, urlA, ProxyTestStatusSuccess, "1.2.3.4", "US", 80); err != nil {
					t.Fatalf("mark success: %v", err)
				}
				disabled := false
				if err := db.UpdateProxy(ctx, row.ID, nil, nil, &disabled); err != nil {
					t.Fatalf("disable: %v", err)
				}
				insertRiskSnapshotForTest(t, db, row.ID)
				accID, err := db.InsertAccount(ctx, "drift-same-acc", "rt-drift-same", urlA)
				if err != nil {
					t.Fatalf("InsertAccount: %v", err)
				}

				res, err := db.UpsertMihomoProxies(ctx, []MihomoProxyInput{
					{NodeKey: newKey, URL: urlA, Label: "Node A", Provider: "", NodeType: "VLESS"},
				})
				if err != nil {
					t.Fatalf("drift upsert: %v", err)
				}
				if res.Inserted != 0 || res.Updated != 1 || res.Retired != 0 || res.Skipped != 0 || res.Unbound != 0 {
					t.Fatalf("drift result = %+v", res)
				}
				rows, _ := db.ListProxies(ctx)
				if len(rows) != 1 {
					t.Fatalf("rows after drift = %+v", rows)
				}
				updated := rows[0]
				if updated.ID != row.ID || updated.NodeKey != newKey || updated.URL != urlA {
					t.Fatalf("adopted row = %+v", updated)
				}
				if updated.Enabled || updated.TestStatus != ProxyTestStatusSuccess || updated.TestIP != "1.2.3.4" {
					t.Fatalf("same-identity adopt did not preserve state: %+v", updated)
				}
				if !hasRiskSnapshotForTest(t, db, row.ID) {
					t.Fatal("same-identity adopt deleted risk snapshot")
				}
				account, _ := db.GetAccountByID(ctx, accID)
				if account.ProxyURL != urlA {
					t.Fatalf("account proxy_url = %q, want %q", account.ProxyURL, urlA)
				}
			})

			t.Run("identity changed resets test and risk but keeps binding", func(t *testing.T) {
				db := newMihomoDialectTestDB(t, dialect)
				ctx := context.Background()
				const (
					oldKey = "p:old-provider::Node A"
					newKey = "p:new-provider::Node A"
					urlA   = "http://mihomo:18101"
				)
				if _, err := db.UpsertMihomoProxies(ctx, []MihomoProxyInput{
					{NodeKey: oldKey, URL: urlA, Label: "Node A", Provider: "old-provider", NodeType: "VLESS"},
				}); err != nil {
					t.Fatalf("initial upsert: %v", err)
				}
				row := proxyByNodeKey(t, db, oldKey)
				if err := db.UpdateProxyTestResult(ctx, row.ID, urlA, ProxyTestStatusSuccess, "1.2.3.4", "US", 80); err != nil {
					t.Fatalf("mark success: %v", err)
				}
				disabled := false
				if err := db.UpdateProxy(ctx, row.ID, nil, nil, &disabled); err != nil {
					t.Fatalf("disable: %v", err)
				}
				insertRiskSnapshotForTest(t, db, row.ID)
				accID, err := db.InsertAccount(ctx, "drift-diff-acc", "rt-drift-diff", urlA)
				if err != nil {
					t.Fatalf("InsertAccount: %v", err)
				}

				res, err := db.UpsertMihomoProxies(ctx, []MihomoProxyInput{
					{NodeKey: newKey, URL: urlA, Label: "Node A", Provider: "new-provider", NodeType: "VLESS"},
				})
				if err != nil {
					t.Fatalf("provider rename upsert: %v", err)
				}
				if res.Inserted != 0 || res.Updated != 1 || res.Retired != 0 || res.Skipped != 0 || res.Unbound != 0 {
					t.Fatalf("rename result = %+v", res)
				}
				rows, _ := db.ListProxies(ctx)
				if len(rows) != 1 {
					t.Fatalf("rows after rename = %+v", rows)
				}
				updated := rows[0]
				if updated.ID != row.ID || updated.NodeKey != newKey || updated.Provider != "new-provider" || updated.URL != urlA {
					t.Fatalf("renamed row = %+v", updated)
				}
				if updated.TestStatus != ProxyTestStatusUntested || updated.TestIP != "" ||
					updated.TestLocation != "" || updated.TestLatencyMs != 0 {
					t.Fatalf("identity change did not reset test state: %+v", updated)
				}
				if updated.Enabled {
					t.Fatalf("identity change did not preserve enabled=false: %+v", updated)
				}
				if hasRiskSnapshotForTest(t, db, row.ID) {
					t.Fatal("identity change did not delete risk snapshot")
				}
				account, _ := db.GetAccountByID(ctx, accID)
				if account.ProxyURL != urlA {
					t.Fatalf("identity change lost account binding: %q", account.ProxyURL)
				}
			})
		})
	}
}

func TestSQLiteMihomoProxyColumnsAndMigrationIdempotent(t *testing.T) {
	db := newProxyTestDB(t)
	ctx := context.Background()
	if err := db.migrateSQLite(ctx); err != nil {
		t.Fatalf("migrateSQLite first: %v", err)
	}
	if err := db.migrateSQLite(ctx); err != nil {
		t.Fatalf("migrateSQLite second: %v", err)
	}
	columns, err := db.sqliteTableColumns(ctx, "proxies")
	if err != nil {
		t.Fatalf("sqliteTableColumns: %v", err)
	}
	for _, name := range []string{"source", "node_key", "provider", "node_type"} {
		if _, ok := columns[name]; !ok {
			t.Fatalf("proxies table missing column %q: %v", name, columns)
		}
	}
	rows, err := db.conn.QueryContext(ctx, `PRAGMA index_list(proxies)`)
	if err != nil {
		t.Fatalf("index_list: %v", err)
	}
	defer rows.Close()
	foundIndex := false
	for rows.Next() {
		var (
			seq     int
			name    string
			unique  int
			origin  string
			partial int
		)
		if err := rows.Scan(&seq, &name, &unique, &origin, &partial); err != nil {
			t.Fatalf("scan index_list: %v", err)
		}
		if name == "idx_proxies_node_key" {
			foundIndex = true
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("index_list rows: %v", err)
	}
	if !foundIndex {
		t.Fatal("idx_proxies_node_key index not created")
	}
}
