package orm

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// ---- 版本化迁移（Migrate / AppliedMigrations）----
//
// AutoMigrate / PlanMigrate 负责「模型 ↔ 当前结构」的差异对齐；版本化迁移负责
// **有状态演进**：数据回填、约束调整、跨表搬运等无法从模型自动推导的一次性变更。
// 每条迁移有唯一 Version，执行成功后记入历史表（orm_schema_migrations），再次执行
// 自动跳过 —— 幂等来自历史表，而不是来自 DDL 本身的 IF NOT EXISTS。
//
// 规则：
//   - 迁移按传入顺序依次执行（不按 Version 排序，调用方自己排好）；
//   - 每个迁移在**独立事务**中执行：Up 语句 → UpFunc → 写历史记录，任一步失败整体回滚
//     且不写历史（PG / SQLite 的 DDL 在事务内；MySQL 的 DDL 隐式提交，见下方说明）；
//   - Version 不能为空、不能重复；Up 与 UpFunc 至少提供一个；
//   - 并发执行不互相加锁：多实例同时跑 Migrate 需外部互斥（如分布式锁 / 单实例执行）。

// MigrationTable 是版本化迁移的历史表名（固定名，不叠加 db 前缀）。
const MigrationTable = "orm_schema_migrations"

// Migration 是一条版本化迁移。
type Migration struct {
	Version string // 唯一版本号（建议按可排序形式命名，如 "20261222_add_users_email"）
	Name    string // 人读名称（可空，仅写入历史表便于排查）
	// Up 按序执行的 SQL 语句（DDL / DML），可空（只用 UpFunc 时）。
	Up []string
	// UpFunc 可选的自定义迁移逻辑，在 Up 语句之后执行；tx 绑定当前事务，
	// 用它执行库操作才会与本次迁移一起提交/回滚。
	UpFunc func(ctx context.Context, tx *DB) error
}

// AppliedMigration 是历史表中的一条已应用记录。
type AppliedMigration struct {
	Version   string
	Name      string
	AppliedAt time.Time // 时间以 RFC3339Nano 文本存储；解析失败时为零值
}

// migrationTableDDL 生成迁移历史表的建表语句。
// 列宽按 MySQL 索引键长度限制取 VARCHAR(191)（utf8mb4 下 191×4 < 767 字节，老版本 5.6 也安全），
// applied_at 统一存 RFC3339Nano 文本，避开各驱动 time.Time 扫描（MySQL parseTime）的差异。
func migrationTableDDL(d Dialect) string {
	tbl := quoteTable(MigrationTable, d)
	vcol, ncol, acol := d.QuoteIdent("version"), d.QuoteIdent("name"), d.QuoteIdent("applied_at")
	if dialectKind(d) == "mysql" {
		return fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (\n  %s VARCHAR(191) PRIMARY KEY,\n  %s VARCHAR(255),\n  %s VARCHAR(64)\n)",
			tbl, vcol, ncol, acol)
	}
	return fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (\n  %s TEXT PRIMARY KEY,\n  %s TEXT,\n  %s TEXT\n)",
		tbl, vcol, ncol, acol)
}

// ensureMigrationTable 确保迁移历史表存在（幂等）。
func ensureMigrationTable(ctx context.Context, db *DB) error {
	if _, err := db.execContext(ctx, migrationTableDDL(db.dialect)); err != nil {
		return fmt.Errorf("orm: 创建迁移历史表 %s 失败: %w", MigrationTable, err)
	}
	return nil
}

// Migrate 依次执行未应用过的版本化迁移，每条迁移成功后在历史表登记。
//
//	migrations := []orm.Migration{
//	    {Version: "20261201_create_orders", Name: "建订单表", Up: []string{"CREATE TABLE ..."}},
//	    {Version: "20261202_backfill_orders", Name: "回填", UpFunc: func(ctx context.Context, tx *orm.DB) error {
//	        _, err := orm.RawExec(ctx, tx, "UPDATE orders SET status = ? WHERE status = ?", "new", "")
//	        return err
//	    }},
//	}
//	err := orm.Migrate(ctx, db, migrations...)
//
// 同一批里已应用的版本自动跳过；某条失败时该版本回滚并立即返回错误（后续版本不再执行），
// 修复后重跑会从失败的那条继续。
//
// 注意：MySQL 的 DDL 会隐式提交（无法回滚），迁移里混有 DDL 时「失败整体回滚」
// 只对 PG / SQLite 成立；MySQL 上失败的迁移可能已留下部分 DDL 变更，需要人工核对。
func Migrate(ctx context.Context, db *DB, migrations ...Migration) error {
	if len(migrations) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(migrations))
	for i, m := range migrations {
		if strings.TrimSpace(m.Version) == "" {
			return fmt.Errorf("orm: Migrate: %w：第 %d 个迁移的 Version 为空", ErrInvalidArgument, i)
		}
		if _, dup := seen[m.Version]; dup {
			return fmt.Errorf("orm: Migrate: %w：迁移版本 %q 重复", ErrInvalidArgument, m.Version)
		}
		seen[m.Version] = struct{}{}
		if len(m.Up) == 0 && m.UpFunc == nil {
			return fmt.Errorf("orm: Migrate: %w：迁移版本 %q 既没有 Up 语句也没有 UpFunc", ErrInvalidArgument, m.Version)
		}
	}
	if err := ensureMigrationTable(ctx, db); err != nil {
		return err
	}
	applied, err := appliedVersions(ctx, db)
	if err != nil {
		return err
	}
	d := db.dialect
	insertSQL := fmt.Sprintf("INSERT INTO %s (%s, %s, %s) VALUES (%s, %s, %s)",
		quoteTable(MigrationTable, d), d.QuoteIdent("version"), d.QuoteIdent("name"), d.QuoteIdent("applied_at"),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3))
	for _, m := range migrations {
		if _, ok := applied[m.Version]; ok {
			continue
		}
		err := db.Transaction(ctx, func(tx *DB) error {
			for _, s := range m.Up {
				if _, err := tx.execContext(ctx, s); err != nil {
					return fmt.Errorf("Up 语句执行失败: %w\nSQL: %s", err, s)
				}
			}
			if m.UpFunc != nil {
				if err := m.UpFunc(ctx, tx); err != nil {
					return fmt.Errorf("UpFunc 执行失败: %w", err)
				}
			}
			_, err := tx.execContext(ctx, insertSQL, m.Version, m.Name, time.Now().UTC().Format(time.RFC3339Nano))
			return err
		})
		if err != nil {
			name := ""
			if m.Name != "" {
				name = " (" + m.Name + ")"
			}
			return fmt.Errorf("orm: Migrate 版本 %q%s 执行失败（该版本已回滚，未记入历史）：%w", m.Version, name, err)
		}
		applied[m.Version] = struct{}{}
	}
	return nil
}

// AppliedMigrations 按 Version 升序返回历史表中已应用的迁移记录。
// 历史表不存在时先创建（返回空列表而不是报错）。
func AppliedMigrations(ctx context.Context, db *DB) ([]AppliedMigration, error) {
	if err := ensureMigrationTable(ctx, db); err != nil {
		return nil, err
	}
	d := db.dialect
	q := fmt.Sprintf("SELECT %s, %s, %s FROM %s ORDER BY %s",
		d.QuoteIdent("version"), d.QuoteIdent("name"), d.QuoteIdent("applied_at"),
		quoteTable(MigrationTable, d), d.QuoteIdent("version"))
	rows, err := db.queryPrimaryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("orm: 读取迁移历史失败: %w", err)
	}
	defer rows.Close()
	var out []AppliedMigration
	for rows.Next() {
		var v, n string
		var at sql.NullString
		if err := rows.Scan(&v, &n, &at); err != nil {
			return nil, fmt.Errorf("orm: 扫描迁移历史失败: %w", err)
		}
		am := AppliedMigration{Version: v, Name: n}
		if at.Valid {
			if t, err := time.Parse(time.RFC3339Nano, at.String); err == nil {
				am.AppliedAt = t
			}
		}
		out = append(out, am)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("orm: 读取迁移历史失败: %w", err)
	}
	return out, nil
}

// appliedVersions 读出已应用的版本集合（只查 Version 列）。
func appliedVersions(ctx context.Context, db *DB) (map[string]struct{}, error) {
	d := db.dialect
	q := fmt.Sprintf("SELECT %s FROM %s", d.QuoteIdent("version"), quoteTable(MigrationTable, d))
	rows, err := db.queryPrimaryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("orm: 读取迁移历史失败: %w", err)
	}
	defer rows.Close()
	out := make(map[string]struct{})
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("orm: 扫描迁移版本失败: %w", err)
		}
		out[v] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("orm: 读取迁移历史失败: %w", err)
	}
	return out, nil
}
