package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// MihomoProxyInput 是 mihomo 同步写入代理表的输入（由 internal/mihomo 的 Node 映射而来）。
// 数据库层不依赖 internal/mihomo，避免包循环。
type MihomoProxyInput struct {
	NodeKey  string
	URL      string
	Label    string
	Provider string
	NodeType string
}

// MihomoProxyURLChange 记录 mihomo 代理行 URL 变更及随之迁移绑定的账号。
type MihomoProxyURLChange struct {
	OldURL     string
	NewURL     string
	AccountIDs []int64
}

// MihomoProxySyncResult 汇总一次 mihomo 同步的数据库结果。
type MihomoProxySyncResult struct {
	Inserted          int
	Updated           int
	Retired           int
	Skipped           int
	ReplacedBindings  int
	Unbound           int
	URLChanges        []MihomoProxyURLChange
	ReboundAccountIDs []int64
	RetiredProxyURLs  []string
	UnboundAccountIDs []int64
}

type proxySyncRow struct {
	ID       int64
	URL      string
	Label    string
	Source   string
	NodeKey  string
	Provider string
	NodeType string
}

type mihomoProxyPlan struct {
	input   MihomoProxyInput
	row     *proxySyncRow
	adopted bool
	keep    bool
	moving  bool
	oldURL  string
}

type proxyURLMigration struct {
	oldURL      string
	newURL      string
	changeIndex int
}

// HasMihomoProxies 判断代理表中是否已有 mihomo 来源行（用于 0 节点保护）。
func (db *DB) HasMihomoProxies(ctx context.Context) (bool, error) {
	if db == nil || db.conn == nil {
		return false, fmt.Errorf("database is not initialized")
	}
	rows, err := db.conn.QueryContext(ctx, `
		SELECT 1 FROM proxies
		WHERE COALESCE(source, 'manual') = 'mihomo'
		LIMIT 1
	`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	if rows.Next() {
		return true, nil
	}
	return false, rows.Err()
}

func deleteProxyRiskScoreSnapshotsTx(ctx context.Context, tx *sql.Tx, sqlite bool, proxyIDs []int64) error {
	if len(proxyIDs) == 0 {
		return nil
	}
	query := fmt.Sprintf(
		`DELETE FROM proxy_risk_score_snapshots WHERE proxy_id IN (%s)`,
		strings.Join(dbPlaceholders(sqlite, 1, len(proxyIDs)), ","),
	)
	_, err := tx.ExecContext(ctx, query, argsFromInt64s(proxyIDs)...)
	return err
}

func uniqueInt64IDs(ids []int64) []int64 {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// migrateAccountsForProxyURLsTx 在同一事务内按“更新前快照”把账号 proxy_url 从旧 URL 迁移到新 URL。
// 快照语义保证 URL 置换/循环置换不会出现顺序更新导致的二次迁移。
func migrateAccountsForProxyURLsTx(ctx context.Context, tx *sql.Tx, sqlite bool, migrations []proxyURLMigration, result *MihomoProxySyncResult) error {
	if len(migrations) == 0 {
		return nil
	}
	oldURLs := make([]string, 0, len(migrations))
	byOldURL := make(map[string]proxyURLMigration, len(migrations))
	for _, migration := range migrations {
		if migration.oldURL == "" || migration.newURL == "" || migration.oldURL == migration.newURL {
			continue
		}
		if _, dup := byOldURL[migration.oldURL]; dup {
			continue
		}
		byOldURL[migration.oldURL] = migration
		oldURLs = append(oldURLs, migration.oldURL)
	}
	if len(oldURLs) == 0 {
		return nil
	}

	args := make([]interface{}, len(oldURLs))
	for i, oldURL := range oldURLs {
		args[i] = oldURL
	}
	lockClause := ""
	if !sqlite {
		lockClause = " FOR UPDATE"
	}
	query := fmt.Sprintf(`
		SELECT id, TRIM(COALESCE(proxy_url, ''))
		FROM accounts
		WHERE TRIM(COALESCE(proxy_url, '')) IN (%s)
		ORDER BY id%s
	`, strings.Join(dbPlaceholders(sqlite, 1, len(oldURLs)), ","), lockClause)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	type accountBinding struct {
		id     int64
		oldURL string
	}
	bindings := make([]accountBinding, 0)
	for rows.Next() {
		var binding accountBinding
		if err := rows.Scan(&binding.id, &binding.oldURL); err != nil {
			_ = rows.Close()
			return err
		}
		bindings = append(bindings, binding)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	updateQuery := `UPDATE accounts SET proxy_url = $1, updated_at = CURRENT_TIMESTAMP WHERE id = $2`
	if sqlite {
		updateQuery = `UPDATE accounts SET proxy_url = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`
	}
	for _, binding := range bindings {
		migration, ok := byOldURL[binding.oldURL]
		if !ok {
			continue
		}
		if _, err := tx.ExecContext(ctx, updateQuery, migration.newURL, binding.id); err != nil {
			return err
		}
		result.URLChanges[migration.changeIndex].AccountIDs = append(result.URLChanges[migration.changeIndex].AccountIDs, binding.id)
		result.ReboundAccountIDs = append(result.ReboundAccountIDs, binding.id)
		result.ReplacedBindings++
	}
	return nil
}

// UpsertMihomoProxies 在单事务内同步 mihomo 节点：
//   - 新节点插入（source='mihomo'，enabled 默认启用，test_status='untested'）；
//   - 已有节点按 node_key 更新元数据；URL 变化时重置测试状态、清理风险快照并迁移账号绑定；
//   - node_key 漂移但 URL 相同：原地接管；身份（label/provider/node_type）不同时重置测试并清理风险快照，
//     身份相同则保留；两种接管都保留启用状态与账号绑定；
//   - URL 复用/置换采用两阶段搬迁（先移到唯一临时 URL 释放唯一约束，再落到目标 URL），
//     账号绑定基于迁移前快照一次性改写，循环置换也能收敛；
//   - 与手动代理（source='manual'）URL 冲突时跳过该输入，绝不修改手动行；
//   - 退役当前集合中不存在的 mihomo 节点并解绑引用其 URL 的账号。
func (db *DB) UpsertMihomoProxies(ctx context.Context, nodes []MihomoProxyInput) (MihomoProxySyncResult, error) {
	if db == nil || db.conn == nil {
		return MihomoProxySyncResult{}, fmt.Errorf("database is not initialized")
	}

	cleaned := make([]MihomoProxyInput, 0, len(nodes))
	seenKeys := make(map[string]struct{}, len(nodes))
	seenURLs := make(map[string]struct{}, len(nodes))
	result := MihomoProxySyncResult{}
	for _, input := range nodes {
		input.NodeKey = strings.TrimSpace(input.NodeKey)
		input.URL = strings.TrimSpace(input.URL)
		input.Label = strings.TrimSpace(input.Label)
		input.Provider = strings.TrimSpace(input.Provider)
		input.NodeType = strings.TrimSpace(input.NodeType)
		if input.NodeKey == "" || input.URL == "" {
			result.Skipped++
			continue
		}
		if _, dup := seenKeys[input.NodeKey]; dup {
			result.Skipped++
			continue
		}
		if _, dup := seenURLs[input.URL]; dup {
			result.Skipped++
			continue
		}
		seenKeys[input.NodeKey] = struct{}{}
		seenURLs[input.URL] = struct{}{}
		cleaned = append(cleaned, input)
	}
	activeKeys := make(map[string]struct{}, len(cleaned))
	for _, input := range cleaned {
		activeKeys[input.NodeKey] = struct{}{}
	}

	err := db.withWriteTx(ctx, func(tx *sql.Tx) error {
		lockClause := ""
		if !db.isSQLite() {
			lockClause = " FOR UPDATE"
		}
		rows, err := tx.QueryContext(ctx, `
			SELECT id, TRIM(url), COALESCE(label,''), COALESCE(source,'manual'),
			       COALESCE(node_key,''), COALESCE(provider,''), COALESCE(node_type,'')
			FROM proxies
			ORDER BY id`+lockClause)
		if err != nil {
			return err
		}
		records := make([]*proxySyncRow, 0)
		byKey := make(map[string]*proxySyncRow)
		byURL := make(map[string]*proxySyncRow)
		for rows.Next() {
			rec := &proxySyncRow{}
			if err := rows.Scan(&rec.ID, &rec.URL, &rec.Label, &rec.Source, &rec.NodeKey, &rec.Provider, &rec.NodeType); err != nil {
				_ = rows.Close()
				return err
			}
			records = append(records, rec)
			if rec.URL != "" {
				if _, ok := byURL[rec.URL]; !ok {
					byURL[rec.URL] = rec
				}
			}
			if rec.Source == ProxySourceMihomo && rec.NodeKey != "" {
				if _, ok := byKey[rec.NodeKey]; !ok {
					byKey[rec.NodeKey] = rec
				}
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}

		plans := make([]*mihomoProxyPlan, 0, len(cleaned))
		for _, input := range cleaned {
			plan := &mihomoProxyPlan{input: input, keep: true}
			if existing := byKey[input.NodeKey]; existing != nil {
				plan.row = existing
			} else if occupant := byURL[input.URL]; occupant != nil &&
				occupant.Source == ProxySourceMihomo && occupant.NodeKey != "" {
				if _, active := activeKeys[occupant.NodeKey]; !active {
					plan.row = occupant
					plan.adopted = true
				}
			}
			plans = append(plans, plan)
		}

		// 迭代冲突消解：保留/跳过计划会改变哪些行会搬迁或退役，直到稳定。
		for {
			keptRowIDs := make(map[int64]struct{}, len(plans))
			for _, plan := range plans {
				if plan.row != nil {
					keptRowIDs[plan.row.ID] = struct{}{}
				}
			}
			movingRowIDs := make(map[int64]struct{}, len(plans))
			for _, plan := range plans {
				if plan.keep && plan.row != nil && plan.input.URL != plan.row.URL {
					movingRowIDs[plan.row.ID] = struct{}{}
				}
			}
			retireRowIDs := make(map[int64]struct{})
			for _, rec := range records {
				if rec.Source != ProxySourceMihomo {
					continue
				}
				if _, kept := keptRowIDs[rec.ID]; kept {
					continue
				}
				retireRowIDs[rec.ID] = struct{}{}
			}
			changed := false
			for _, plan := range plans {
				if !plan.keep {
					continue
				}
				occupant := byURL[plan.input.URL]
				if occupant == nil {
					continue
				}
				if plan.row != nil && occupant.ID == plan.row.ID {
					continue
				}
				_, willRetire := retireRowIDs[occupant.ID]
				_, willMove := movingRowIDs[occupant.ID]
				switch {
				case occupant.Source == ProxySourceManual:
					plan.keep = false
					changed = true
				case willRetire:
					// 目标行将被退役释放
				case willMove:
					// 目标行将搬迁到临时 URL 释放
				default:
					plan.keep = false
					changed = true
				}
			}
			if !changed {
				break
			}
		}

		keptRowIDs := make(map[int64]struct{}, len(plans))
		for _, plan := range plans {
			if plan.row != nil {
				keptRowIDs[plan.row.ID] = struct{}{}
			}
		}
		retireSet := make(map[int64]struct{})
		retireRows := make([]*proxySyncRow, 0)
		for _, rec := range records {
			if rec.Source != ProxySourceMihomo {
				continue
			}
			if _, kept := keptRowIDs[rec.ID]; kept {
				continue
			}
			retireRows = append(retireRows, rec)
			retireSet[rec.ID] = struct{}{}
		}

		// 退役已消失的 mihomo 行（含重复历史行），先释放 URL 并解绑账号。
		riskDeleteIDs := make([]int64, 0)
		if len(retireRows) > 0 {
			retireURLs := make([]string, 0, len(retireRows))
			retireIDs := make([]int64, 0, len(retireRows))
			seenRetireURL := make(map[string]struct{}, len(retireRows))
			for _, rec := range retireRows {
				retireIDs = append(retireIDs, rec.ID)
				riskDeleteIDs = append(riskDeleteIDs, rec.ID)
				if rec.URL != "" {
					if _, dup := seenRetireURL[rec.URL]; !dup {
						seenRetireURL[rec.URL] = struct{}{}
						retireURLs = append(retireURLs, rec.URL)
					}
				}
			}
			unboundIDs, err := unbindAccountsFromProxyURLsTx(ctx, tx, db.isSQLite(), retireURLs)
			if err != nil {
				return err
			}
			result.UnboundAccountIDs = append(result.UnboundAccountIDs, unboundIDs...)
			result.Unbound += len(unboundIDs)
			result.RetiredProxyURLs = append(result.RetiredProxyURLs, retireURLs...)

			deleteQuery := fmt.Sprintf(
				`DELETE FROM proxies WHERE id IN (%s)`,
				strings.Join(dbPlaceholders(db.isSQLite(), 1, len(retireIDs)), ","),
			)
			res, err := tx.ExecContext(ctx, deleteQuery, argsFromInt64s(retireIDs)...)
			if err != nil {
				return err
			}
			affected, _ := res.RowsAffected()
			result.Retired += int(affected)
		}

		// 第一阶段：把需要改 URL 的 mihomo 行移到唯一临时 URL，释放原 URL 的唯一约束。
		usedURLs := make(map[string]struct{}, len(records)+len(plans))
		for _, rec := range records {
			if _, retired := retireSet[rec.ID]; retired {
				continue
			}
			if rec.URL != "" {
				usedURLs[rec.URL] = struct{}{}
			}
		}
		for _, plan := range plans {
			if plan.input.URL != "" {
				usedURLs[plan.input.URL] = struct{}{}
			}
		}
		for _, plan := range plans {
			if !plan.keep || plan.row == nil || plan.input.URL == plan.row.URL {
				continue
			}
			plan.moving = true
			plan.oldURL = plan.row.URL
			base := fmt.Sprintf("pending-mihomo://%d", plan.row.ID)
			tempURL := base
			for suffix := 1; ; suffix++ {
				if _, used := usedURLs[tempURL]; !used {
					break
				}
				tempURL = fmt.Sprintf("%s-%d", base, suffix)
			}
			usedURLs[tempURL] = struct{}{}
			if _, err := tx.ExecContext(ctx, `UPDATE proxies SET url = $1 WHERE id = $2`, tempURL, plan.row.ID); err != nil {
				return err
			}
			plan.row.URL = tempURL
		}

		// 第二阶段：落到最终 URL / 更新元数据 / 插入新行。
		migrations := make([]proxyURLMigration, 0)
		for _, plan := range plans {
			if !plan.keep {
				result.Skipped++
				continue
			}
			input := plan.input
			if row := plan.row; row != nil {
				identityDiff := strings.TrimSpace(row.Label) != input.Label ||
					strings.TrimSpace(row.Provider) != input.Provider ||
					strings.TrimSpace(row.NodeType) != input.NodeType
				changed := plan.moving || plan.adopted || identityDiff
				resetState := plan.moving || (plan.adopted && identityDiff)
				if changed || resetState {
					if resetState {
						if _, err := tx.ExecContext(ctx, `
							UPDATE proxies
							SET url = $1, label = $2, provider = $3, node_type = $4, node_key = $5,
							    test_status = 'untested', test_ip = '', test_location = '', test_latency_ms = 0
							WHERE id = $6
						`, input.URL, input.Label, input.Provider, input.NodeType, input.NodeKey, row.ID); err != nil {
							return err
						}
						riskDeleteIDs = append(riskDeleteIDs, row.ID)
					} else {
						if _, err := tx.ExecContext(ctx, `
							UPDATE proxies
							SET url = $1, label = $2, provider = $3, node_type = $4, node_key = $5
							WHERE id = $6
						`, input.URL, input.Label, input.Provider, input.NodeType, input.NodeKey, row.ID); err != nil {
							return err
						}
					}
				}
				if changed {
					result.Updated++
				}
				if plan.moving {
					changeIndex := len(result.URLChanges)
					result.URLChanges = append(result.URLChanges, MihomoProxyURLChange{
						OldURL: plan.oldURL,
						NewURL: input.URL,
					})
					migrations = append(migrations, proxyURLMigration{
						oldURL:      plan.oldURL,
						newURL:      input.URL,
						changeIndex: changeIndex,
					})
				}
				row.URL = input.URL
				row.Label = input.Label
				row.Provider = input.Provider
				row.NodeType = input.NodeType
				row.NodeKey = input.NodeKey
				row.Source = ProxySourceMihomo
				continue
			}

			if _, err := tx.ExecContext(ctx, `
				INSERT INTO proxies (url, label, source, node_key, provider, node_type)
				VALUES ($1, $2, 'mihomo', $3, $4, $5)
			`, input.URL, input.Label, input.NodeKey, input.Provider, input.NodeType); err != nil {
				return err
			}
			result.Inserted++
		}

		if err := deleteProxyRiskScoreSnapshotsTx(ctx, tx, db.isSQLite(), uniqueInt64IDs(riskDeleteIDs)); err != nil {
			return err
		}
		if err := migrateAccountsForProxyURLsTx(ctx, tx, db.isSQLite(), migrations, &result); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return MihomoProxySyncResult{}, err
	}
	return result, nil
}
