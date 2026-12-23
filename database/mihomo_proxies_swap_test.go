package database

import (
	"context"
	"testing"
)

func TestUpsertMihomoProxiesURLSwapAndPermutation(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := newMihomoDialectTestDB(t, dialect)
			ctx := context.Background()
			const (
				urlA = "http://mihomo:18101"
				urlB = "http://mihomo:18102"
				urlC = "http://mihomo:18103"
			)
			inputs := []MihomoProxyInput{
				{NodeKey: "i::A", URL: urlA, Label: "A", NodeType: "VLESS"},
				{NodeKey: "i::B", URL: urlB, Label: "B", NodeType: "Trojan"},
				{NodeKey: "i::C", URL: urlC, Label: "C", NodeType: "VMess"},
			}
			if _, err := db.UpsertMihomoProxies(ctx, inputs); err != nil {
				t.Fatalf("initial upsert: %v", err)
			}
			rowA := proxyByNodeKey(t, db, "i::A")
			rowB := proxyByNodeKey(t, db, "i::B")
			rowC := proxyByNodeKey(t, db, "i::C")
			for _, pair := range []struct {
				id  int64
				url string
			}{{rowA.ID, urlA}, {rowB.ID, urlB}, {rowC.ID, urlC}} {
				if err := db.UpdateProxyTestResult(ctx, pair.id, pair.url, ProxyTestStatusSuccess, "1.2.3.4", "US", 100); err != nil {
					t.Fatalf("mark success %d: %v", pair.id, err)
				}
				insertRiskSnapshotForTest(t, db, pair.id)
			}
			accA, err := db.InsertAccount(ctx, "swap-acc-a", "rt-swap-a", urlA)
			if err != nil {
				t.Fatalf("InsertAccount A: %v", err)
			}
			accB, err := db.InsertAccount(ctx, "swap-acc-b", "rt-swap-b", urlB)
			if err != nil {
				t.Fatalf("InsertAccount B: %v", err)
			}
			accC, err := db.InsertAccount(ctx, "swap-acc-c", "rt-swap-c", urlC)
			if err != nil {
				t.Fatalf("InsertAccount C: %v", err)
			}

			// A 与 B 互换 URL，C 不变。
			swapInputs := []MihomoProxyInput{
				{NodeKey: "i::A", URL: urlB, Label: "A", NodeType: "VLESS"},
				{NodeKey: "i::B", URL: urlA, Label: "B", NodeType: "Trojan"},
				{NodeKey: "i::C", URL: urlC, Label: "C", NodeType: "VMess"},
			}
			res, err := db.UpsertMihomoProxies(ctx, swapInputs)
			if err != nil {
				t.Fatalf("swap upsert: %v", err)
			}
			if res.Inserted != 0 || res.Updated != 2 || res.Retired != 0 || res.Skipped != 0 || res.ReplacedBindings != 2 {
				t.Fatalf("swap result = %+v", res)
			}
			if len(res.URLChanges) != 2 {
				t.Fatalf("swap URLChanges = %+v", res.URLChanges)
			}
			changeByOld := make(map[string]MihomoProxyURLChange, len(res.URLChanges))
			for _, change := range res.URLChanges {
				changeByOld[change.OldURL] = change
			}
			if change, ok := changeByOld[urlA]; !ok || change.NewURL != urlB ||
				len(change.AccountIDs) != 1 || change.AccountIDs[0] != accA {
				t.Fatalf("swap change for A = %+v", changeByOld)
			}
			if change, ok := changeByOld[urlB]; !ok || change.NewURL != urlA ||
				len(change.AccountIDs) != 1 || change.AccountIDs[0] != accB {
				t.Fatalf("swap change for B = %+v", changeByOld)
			}
			if got := proxyByNodeKey(t, db, "i::A").URL; got != urlB {
				t.Fatalf("A URL after swap = %q", got)
			}
			if got := proxyByNodeKey(t, db, "i::B").URL; got != urlA {
				t.Fatalf("B URL after swap = %q", got)
			}
			if got := proxyByNodeKey(t, db, "i::C").URL; got != urlC {
				t.Fatalf("C URL after swap = %q", got)
			}
			if hasRiskSnapshotForTest(t, db, rowA.ID) || hasRiskSnapshotForTest(t, db, rowB.ID) {
				t.Fatal("URL swap did not clear moved-proxy risk snapshots")
			}
			if !hasRiskSnapshotForTest(t, db, rowC.ID) {
				t.Fatal("URL-unchanged proxy lost risk snapshot")
			}
			if got := proxyByNodeKey(t, db, "i::C").TestStatus; got != ProxyTestStatusSuccess {
				t.Fatalf("C test status = %q, want preserved success", got)
			}
			accountA, _ := db.GetAccountByID(ctx, accA)
			accountB, _ := db.GetAccountByID(ctx, accB)
			accountC, _ := db.GetAccountByID(ctx, accC)
			if accountA.ProxyURL != urlB || accountB.ProxyURL != urlA || accountC.ProxyURL != urlC {
				t.Fatalf("accounts after swap = %q / %q / %q", accountA.ProxyURL, accountB.ProxyURL, accountC.ProxyURL)
			}

			// 基于交换后的占位做三节点循环置换：A 当前 urlB->urlA，B 当前 urlA->urlC，C 当前 urlC->urlB。
			cycleInputs := []MihomoProxyInput{
				{NodeKey: "i::A", URL: urlA, Label: "A", NodeType: "VLESS"},
				{NodeKey: "i::B", URL: urlC, Label: "B", NodeType: "Trojan"},
				{NodeKey: "i::C", URL: urlB, Label: "C", NodeType: "VMess"},
			}
			res, err = db.UpsertMihomoProxies(ctx, cycleInputs)
			if err != nil {
				t.Fatalf("cycle upsert: %v", err)
			}
			if res.Inserted != 0 || res.Updated != 3 || res.Retired != 0 || res.Skipped != 0 || res.ReplacedBindings != 3 {
				t.Fatalf("cycle result = %+v", res)
			}
			if len(res.URLChanges) != 3 {
				t.Fatalf("cycle URLChanges = %+v", res.URLChanges)
			}
			if got := proxyByNodeKey(t, db, "i::A").URL; got != urlA {
				t.Fatalf("A URL after cycle = %q", got)
			}
			if got := proxyByNodeKey(t, db, "i::B").URL; got != urlC {
				t.Fatalf("B URL after cycle = %q", got)
			}
			if got := proxyByNodeKey(t, db, "i::C").URL; got != urlB {
				t.Fatalf("C URL after cycle = %q", got)
			}
			accountA, _ = db.GetAccountByID(ctx, accA)
			accountB, _ = db.GetAccountByID(ctx, accB)
			accountC, _ = db.GetAccountByID(ctx, accC)
			if accountA.ProxyURL != urlA || accountB.ProxyURL != urlC || accountC.ProxyURL != urlB {
				t.Fatalf("accounts after cycle = %q / %q / %q", accountA.ProxyURL, accountB.ProxyURL, accountC.ProxyURL)
			}
			for _, row := range []*ProxyRow{proxyByNodeKey(t, db, "i::A"), proxyByNodeKey(t, db, "i::B"), proxyByNodeKey(t, db, "i::C")} {
				if hasRiskSnapshotForTest(t, db, row.ID) {
					t.Fatalf("cycle left risk snapshot for proxy %d", row.ID)
				}
			}
		})
	}
}
