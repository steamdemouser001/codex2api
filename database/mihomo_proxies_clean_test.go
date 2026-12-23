package database

import (
	"context"
	"testing"
)

func TestCleanErrorProxiesOnlyManual(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := newMihomoDialectTestDB(t, dialect)
			ctx := context.Background()
			const (
				manualErrURL = "http://manual-error.example:8080"
				mihomoURL    = "http://mihomo:18101"
			)
			manualErrID, err := db.InsertProxy(ctx, manualErrURL, "manual-error")
			if err != nil {
				t.Fatalf("InsertProxy manual: %v", err)
			}
			if err := db.UpdateProxyTestResult(ctx, manualErrID, manualErrURL, ProxyTestStatusError, "", "", 0); err != nil {
				t.Fatalf("mark manual error: %v", err)
			}
			manualAcc, err := db.InsertAccount(ctx, "clean-manual-acc", "rt-clean-manual", manualErrURL)
			if err != nil {
				t.Fatalf("InsertAccount manual: %v", err)
			}

			has, err := db.HasMihomoProxies(ctx)
			if err != nil || has {
				t.Fatalf("HasMihomoProxies before upsert = %v, err=%v", has, err)
			}
			if _, err := db.UpsertMihomoProxies(ctx, []MihomoProxyInput{
				{NodeKey: "i::A", URL: mihomoURL, Label: "A", Provider: "sub", NodeType: "VLESS"},
			}); err != nil {
				t.Fatalf("UpsertMihomoProxies: %v", err)
			}
			has, err = db.HasMihomoProxies(ctx)
			if err != nil || !has {
				t.Fatalf("HasMihomoProxies after upsert = %v, err=%v", has, err)
			}
			mihomoRow := proxyByNodeKey(t, db, "i::A")
			if err := db.UpdateProxyTestResult(ctx, mihomoRow.ID, mihomoURL, ProxyTestStatusError, "", "", 0); err != nil {
				t.Fatalf("mark mihomo error: %v", err)
			}
			mihomoAcc, err := db.InsertAccount(ctx, "clean-mihomo-acc", "rt-clean-mihomo", mihomoURL)
			if err != nil {
				t.Fatalf("InsertAccount mihomo: %v", err)
			}

			res, err := db.CleanErrorProxies(ctx)
			if err != nil {
				t.Fatalf("CleanErrorProxies: %v", err)
			}
			if res.Deleted != 1 || res.Unbound != 1 {
				t.Fatalf("cleanup result = %+v, want manual only deleted=1 unbound=1", res)
			}
			if len(res.DeletedProxyURLs) != 1 || res.DeletedProxyURLs[0] != manualErrURL {
				t.Fatalf("DeletedProxyURLs = %v", res.DeletedProxyURLs)
			}
			if len(res.UnboundAccountIDs) != 1 || res.UnboundAccountIDs[0] != manualAcc {
				t.Fatalf("UnboundAccountIDs = %v", res.UnboundAccountIDs)
			}

			rows, err := db.ListProxies(ctx)
			if err != nil {
				t.Fatalf("ListProxies: %v", err)
			}
			if len(rows) != 1 || rows[0].ID != mihomoRow.ID || rows[0].Source != ProxySourceMihomo ||
				rows[0].TestStatus != ProxyTestStatusError {
				t.Fatalf("remaining proxies = %+v, want mihomo error row intact", rows)
			}
			manualAccount, _ := db.GetAccountByID(ctx, manualAcc)
			if manualAccount.ProxyURL != "" {
				t.Fatalf("manual account proxy_url = %q, want empty", manualAccount.ProxyURL)
			}
			mihomoAccount, _ := db.GetAccountByID(ctx, mihomoAcc)
			if mihomoAccount.ProxyURL != mihomoURL {
				t.Fatalf("mihomo account proxy_url = %q, want %q", mihomoAccount.ProxyURL, mihomoURL)
			}

			again, err := db.CleanErrorProxies(ctx)
			if err != nil || again.Deleted != 0 || again.Unbound != 0 {
				t.Fatalf("second CleanErrorProxies = %+v err=%v, want no-op", again, err)
			}
		})
	}
}
