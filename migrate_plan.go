package orm

import (
	"context"
	"fmt"
	"strings"
)

// ---- 迁移计划（PlanMigrate / ApplyMigrate）----
//
// AutoMigrate 只做「只增不减」的安全迁移（建表 + 补缺失列 + 补索引）。当模型演进需要
// **改列类型、列重命名、删列** 时，AutoMigrate 刻意不做任何动作 —— 这些操作可能丢数据，
// 必须由调用方显式决策。PlanMigrate 把「库 vs 模型的差异」算成一份可审查的计划
// （每条操作附带将执行的 SQL），ApplyMigrate 在确认后按序执行。
//
// 工作流：
//
//	opts := orm.MigrateOptions{Renames: []orm.ColumnRename{{Table: "users", From: "name", To: "full_name"}}}
//	ops, err := orm.PlanMigrate(ctx, db, opts, &User{})   // 只读：看差异、看将执行的 SQL
//	// 审阅 ops 无误后执行（含破坏性操作时需显式 AllowDestructive）：
//	ops, err = orm.ApplyMigrate(ctx, db, opts, &User{})
//
// 破坏性操作（删列、SQLite 重建表）默认被拦截：计划里只要有一条 Destructive 操作且
// opts.AllowDestructive 为 false，ApplyMigrate **一条 DDL 都不会执行**，返回错误列出
// 危险操作供人工确认。重命名与类型变更不丢数据（类型变更能否转换由数据库决定，
// 转不了由数据库报错并回滚），不标记为 Destructive。
//
// 方言差异：
//   - PG：ALTER TABLE ... RENAME COLUMN / ALTER COLUMN ... TYPE ... USING / DROP COLUMN；
//   - MySQL：RENAME COLUMN（8.0+）/ MODIFY COLUMN（保留可空性、默认值、自增、排序规则）/
//     DROP COLUMN；
//   - SQLite：没有 ALTER COLUMN，删列与改类型改为「重建表」（建临时表 → 复制数据 →
//     删旧表 → 改名 → 重建模型声明的索引），整表只有一条 Destructive 的 rebuild_table。
//
// 与 AutoMigrate 同口径：索引只增不删（模型里删掉的索引不会从库里移除）；
// 重命名列后旧索引名不会自动跟随（会补建新的模型索引，旧索引需手工清理）。

// ColumnRename 声明一次「数据库现有旧列 → 模型新列」的列重命名。
//
// 列重命名无法从模型自动推断（库里是旧列、模型是新列，看起来就是「一多一少」），
// 必须显式声明：不声明时旧列会被当作多余列删掉、新列被当作缺失列加上，旧数据就丢了。
type ColumnRename struct {
	Table string // 物理表名（含 db 前缀，即模型最终表名；大小写不敏感）
	From  string // 数据库中现有的列名
	To    string // 模型里改名后的列名（必须是模型声明的列）
}

// MigrateOptions 控制 PlanMigrate / ApplyMigrate 的行为。
type MigrateOptions struct {
	// Renames 列重命名映射（见 ColumnRename）。表不存在时对应重命名自动跳过
	// （建表语句本身就会直接建出模型的新列）。
	Renames []ColumnRename
	// AllowDestructive 允许执行破坏性操作（删列、SQLite 重建表）。默认 false：
	// 计划含破坏性操作时 ApplyMigrate 拒绝执行任何 DDL 并返回错误。
	AllowDestructive bool
}

// SchemaOpKind 是迁移计划中单条操作的种类。
type SchemaOpKind string

const (
	SchemaCreateTable     SchemaOpKind = "create_table"      // 表不存在：建表 + 二级索引；SQL = migrateStatements
	SchemaAddColumn       SchemaOpKind = "add_column"        // 补缺失列（含 ,unique 列的 CREATE UNIQUE INDEX）；Column=列名，To=列定义
	SchemaRenameColumn    SchemaOpKind = "rename_column"     // 重命名列；Column=新列名，From=旧列名，To=新列名
	SchemaAlterColumnType SchemaOpKind = "alter_column_type" // 改列类型（PG / MySQL）；Column=列名，From=库报告的旧类型，To=模型期望的新类型
	SchemaDropColumn      SchemaOpKind = "drop_column"       // 删多余列；Column=列名；Destructive=true
	SchemaRebuildTable    SchemaOpKind = "rebuild_table"     // SQLite 专用：重建表以应用删列/类型变更；Column=涉及的列（逗号分隔），Detail=原因；Destructive=true
	SchemaCreateIndex     SchemaOpKind = "create_index"      // 补缺失的模型索引；Column=索引列（逗号分隔），To=索引名
)

// SchemaOp 是一条迁移操作：做什么（Kind/Table/Column/From/To/Detail）与怎么做（SQL）。
// SQL 按序执行；一条操作内的多条语句（例如 add_column 附带建唯一索引）必须整体成功。
type SchemaOp struct {
	Kind        SchemaOpKind
	Table       string // 物理表名（含前缀）
	Column      string
	From        string
	To          string
	Detail      string
	SQL         []string
	Destructive bool // 为 true 时需 MigrateOptions.AllowDestructive 才会被 ApplyMigrate 执行
}

// PlanMigrate 对比「数据库当前结构」与「模型声明」，返回按序执行的迁移计划。
// 只读：只发系统表自省查询，不执行任何 DDL。
//
// 规则：
//   - 表不存在 → 一条 create_table（建表 + 全部二级索引）；
//   - 以下操作按表逐条产出，顺序固定：重命名 → 删列 → 补列 → 改类型（SQLite 改为重建表）→ 补索引；
//   - 重命名映射幂等：表不存在、或目标列已在库中（重命名已应用）时自动跳过，可反复用同一份 opts 调用；
//   - SQLite 表只要涉及删列或类型变更，就合并为**一条** rebuild_table（重建表覆盖该表全部差异）；
//   - 方言不支持自省（自定义方言未实现 DialectKinder）时返回包装 ErrNotSupported 的错误；
//   - 参数错误（重命名映射非法、缺主键/自增列等）返回错误，且发生在任何执行之前。
func PlanMigrate(ctx context.Context, db *DB, opts MigrateOptions, models ...any) ([]SchemaOp, error) {
	if _, known := dialectKindKnown(db.dialect); !known {
		return nil, fmt.Errorf("orm: PlanMigrate: %w（方言不支持结构自省，需要实现 DialectKind）", ErrNotSupported)
	}
	metas := make([]*modelMeta, 0, len(models))
	tables := make(map[string]struct{}, len(models))
	names := make([]string, 0, len(models))
	for _, m := range models {
		meta, err := metaOfAny(m)
		if err != nil {
			return nil, err
		}
		metas = append(metas, meta)
		tables[strings.ToLower(meta.finalTable(db.prefix))] = struct{}{}
		names = append(names, meta.finalTable(db.prefix))
	}
	renamesByTable := make(map[string][]ColumnRename, len(opts.Renames))
	for _, r := range opts.Renames {
		tbl := strings.ToLower(strings.TrimSpace(r.Table))
		if _, ok := tables[tbl]; !ok {
			return nil, fmt.Errorf("orm: PlanMigrate: %w：重命名配置的表 %q 不在本次迁移的模型里（本次表：%s）",
				ErrInvalidArgument, r.Table, strings.Join(names, ", "))
		}
		renamesByTable[tbl] = append(renamesByTable[tbl], r)
	}
	var ops []SchemaOp
	for _, meta := range metas {
		tableOps, err := planModelMigrate(ctx, db, meta, renamesByTable[strings.ToLower(meta.finalTable(db.prefix))])
		if err != nil {
			return nil, err
		}
		ops = append(ops, tableOps...)
	}
	return ops, nil
}

// planModelMigrate 计算单个模型的迁移操作列表。
func planModelMigrate(ctx context.Context, db *DB, meta *modelMeta, renames []ColumnRename) ([]SchemaOp, error) {
	d := db.dialect
	kind := dialectKind(d)
	tbl := meta.finalTable(db.prefix)
	tableQ := quoteTable(tbl, d)

	cols, err := db.planTableColumns(ctx, tbl)
	if err != nil {
		return nil, err
	}
	if len(cols) == 0 {
		// 表不存在：建表语句本身就是模型的最新结构，重命名无需应用
		create, indexes := migratePlan(meta, d, db.prefix)
		return []SchemaOp{{Kind: SchemaCreateTable, Table: tbl, SQL: append([]string{create}, indexes...)}}, nil
	}

	// existing：小写列名 → 列信息。重命名会把键从旧名迁到新名（值里 Name 仍是库里旧列名，
	// 供重建表复制数据使用）；因此「existing 的键」即「重命名生效后的目标列集合」。
	existing := make(map[string]*planColumn, len(cols))
	for i := range cols {
		existing[strings.ToLower(cols[i].Name)] = &cols[i]
	}
	modelCols := make(map[string]fieldInfo, len(meta.fields))
	for i := range meta.fields {
		f := meta.fields[i]
		if f.ignore {
			continue
		}
		modelCols[strings.ToLower(f.colName)] = f
	}

	// 1) 重命名（先校验、再落到 existing 上）
	var renameOps []SchemaOp
	for _, r := range renames {
		from := strings.ToLower(strings.TrimSpace(r.From))
		to := strings.ToLower(strings.TrimSpace(r.To))
		if from == "" || to == "" {
			return nil, fmt.Errorf("orm: PlanMigrate: %w：表 %s 的重命名 %q → %q 含空列名", ErrInvalidArgument, tbl, r.From, r.To)
		}
		if from == to {
			return nil, fmt.Errorf("orm: PlanMigrate: %w：表 %s 的重命名 %q → %q 新旧列名相同", ErrInvalidArgument, tbl, r.From, r.To)
		}
		col, hasFrom := existing[from]
		mf, inModel := modelCols[to]
		if !inModel {
			return nil, fmt.Errorf("orm: PlanMigrate: %w：表 %s 的重命名目标列 %q 不在模型 %s 中", ErrInvalidArgument, tbl, r.To, meta.table)
		}
		if _, still := modelCols[from]; still {
			return nil, fmt.Errorf("orm: PlanMigrate: %w：表 %s 的重命名来源列 %q 仍是模型 %s 的列（重命名后模型会把它当作缺失列重新补出来）",
				ErrInvalidArgument, tbl, r.From, meta.table)
		}
		if !hasFrom {
			// 幂等：目标列已落库（说明这次重命名之前已经应用过），跳过而不报错，
			// 否则带着固定 Renames 配置每次启动重跑 PlanMigrate 都会失败。
			if _, applied := existing[to]; applied {
				continue
			}
			return nil, fmt.Errorf("orm: PlanMigrate: %w：表 %s 的重命名来源列 %q 在数据库中不存在", ErrInvalidArgument, tbl, r.From)
		}
		if _, dup := existing[to]; dup {
			return nil, fmt.Errorf("orm: PlanMigrate: %w：表 %s 的重命名目标列 %q 在数据库中已存在", ErrInvalidArgument, tbl, r.To)
		}
		delete(existing, from)
		existing[to] = col
		renameOps = append(renameOps, SchemaOp{
			Kind:   SchemaRenameColumn,
			Table:  tbl,
			Column: mf.colName,
			From:   col.Name,
			To:     mf.colName,
			SQL: []string{fmt.Sprintf("ALTER TABLE %s RENAME COLUMN %s TO %s",
				tableQ, d.QuoteIdent(col.Name), d.QuoteIdent(mf.colName))},
		})
	}

	// 2) 多余列（库里还在、模型里没有）
	var dropped []planColumn
	for i := range cols {
		lower := strings.ToLower(cols[i].Name)
		if _, still := existing[lower]; !still {
			continue // 已被重命名迁走
		}
		if _, inModel := modelCols[lower]; inModel {
			continue
		}
		dropped = append(dropped, cols[i])
	}

	// 3) 缺失列（模型有、库里没有）
	var missing []fieldInfo
	for i := range meta.fields {
		f := meta.fields[i]
		if f.ignore {
			continue
		}
		if _, ok := existing[strings.ToLower(f.colName)]; ok {
			continue
		}
		missing = append(missing, f)
	}

	// 4) 类型漂移（两侧都按 classifyColType 归一类比，与 StrictTypeCheck 同口径）
	var drifts []driftInfo
	for i := range meta.fields {
		f := meta.fields[i]
		if f.ignore {
			continue
		}
		pc, ok := existing[strings.ToLower(f.colName)]
		if !ok || pc.DeclType == "" {
			continue
		}
		wantKind, wantDim := classifyColType(columnSQL(f, d))
		gotKind, gotDim := classifyColType(pc.DeclType)
		if wantKind == "other" || gotKind == "other" {
			continue
		}
		if wantKind != gotKind || (wantKind == "vector" && wantDim > 0 && gotDim > 0 && wantDim != gotDim) {
			drifts = append(drifts, driftInfo{f: f, pc: pc, oldType: pc.DeclType, newType: columnTypeSQL(f, d)})
		}
	}

	// SQLite：没有 ALTER COLUMN，删列/改类型统一走「重建表」（一条 op 覆盖该表全部差异，
	// 因此不再单独产出 rename/add/drop/alter/index）。
	if kind == "sqlite" && (len(dropped) > 0 || len(drifts) > 0) {
		return []SchemaOp{sqliteRebuildOp(meta, d, db.prefix, existing, dropped, drifts)}, nil
	}

	// 5) 删列（PG / MySQL）
	var dropOps []SchemaOp
	for _, c := range dropped {
		dropOps = append(dropOps, SchemaOp{
			Kind: SchemaDropColumn, Table: tbl, Column: c.Name, Destructive: true,
			SQL: []string{fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s", tableQ, d.QuoteIdent(c.Name))},
		})
	}

	// 6) 补列
	var addOps []SchemaOp
	for _, f := range missing {
		stmts, err := addColumnStatements(meta, d, db.prefix, []fieldInfo{f})
		if err != nil {
			return nil, err
		}
		addOps = append(addOps, SchemaOp{
			Kind: SchemaAddColumn, Table: tbl, Column: f.colName, To: columnSQL(f, d), SQL: stmts,
		})
	}

	// 7) 改类型（PG / MySQL）
	var alterOps []SchemaOp
	if len(drifts) > 0 {
		var extras map[string]mysqlColumnExtra
		if kind == "mysql" {
			extras, err = db.mysqlColumnExtras(ctx, tbl)
			if err != nil {
				return nil, err
			}
		}
		for _, dr := range drifts {
			var stmt string
			if kind == "mysql" {
				ex := extras[strings.ToLower(dr.f.colName)]
				stmt = mysqlModifyColumnSQL(tableQ, d.QuoteIdent(dr.f.colName), dr.newType, *dr.pc, dr.f, ex)
			} else {
				colQ := d.QuoteIdent(dr.f.colName)
				stmt = fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s TYPE %s USING %s::%s",
					tableQ, colQ, dr.newType, colQ, dr.newType)
			}
			alterOps = append(alterOps, SchemaOp{
				Kind: SchemaAlterColumnType, Table: tbl, Column: dr.f.colName, From: dr.oldType, To: dr.newType,
				SQL: []string{stmt},
			})
		}
	}

	// 8) 补索引（按模型声明的顺序，名字大小写不敏感比较）
	idxNames, err := db.tableIndexNames(ctx, tbl)
	if err != nil {
		return nil, err
	}
	var indexOps []SchemaOp
	for _, def := range modelIndexDefs(meta, d, db.prefix, tableQ) {
		if _, ok := idxNames[strings.ToLower(def.name)]; ok {
			continue
		}
		indexOps = append(indexOps, SchemaOp{
			Kind: SchemaCreateIndex, Table: tbl, Column: strings.Join(def.cols, ", "), To: def.name,
			SQL: []string{def.sql},
		})
	}

	ops := make([]SchemaOp, 0, len(renameOps)+len(dropOps)+len(addOps)+len(alterOps)+len(indexOps))
	ops = append(ops, renameOps...)
	ops = append(ops, dropOps...)
	ops = append(ops, addOps...)
	ops = append(ops, alterOps...)
	ops = append(ops, indexOps...)
	return ops, nil
}

// driftInfo 是计划期发现的一列类型漂移（f 同时对应 existing 里的 pc）。
type driftInfo struct {
	f       fieldInfo
	pc      *planColumn
	oldType string
	newType string
}

// sqliteRebuildOp 生成 SQLite 重建表的单条操作。
//
// 顺序：DROP 残留临时表 → CREATE 临时表（模型最新结构）→ INSERT ... SELECT 复制数据
// （只复制模型列 ∩ 现有列；重命名的列按「新列名 ← 旧列名」映射；新增列留给默认值/NULL）
// → DROP 旧表 → RENAME 临时表 → 重建模型声明的全部二级索引。
//
// 注意：DROP TABLE 会连带删掉表上的旧索引与非模型触发器，重建后只恢复模型声明的索引；
// 手工建的额外索引/触发器需自行重建（该操作本身是 Destructive，会被 AllowDestructive 门禁拦截）。
func sqliteRebuildOp(meta *modelMeta, d Dialect, prefix string, existing map[string]*planColumn, dropped []planColumn, drifts []driftInfo) SchemaOp {
	tbl := meta.finalTable(prefix)
	schema, name := splitTableName(tbl)
	tmpTbl := "__orm_rebuild_" + name
	if schema != "" {
		tmpTbl = schema + "." + tmpTbl
	}
	oldQ := quoteTable(tbl, d)
	tmpQ := quoteTable(tmpTbl, d)

	var targets, sources []string
	for i := range meta.fields {
		f := meta.fields[i]
		if f.ignore {
			continue
		}
		pc, ok := existing[strings.ToLower(f.colName)]
		if !ok {
			continue // 新增列：不参与复制，走默认值/NULL
		}
		// pc.Name 是数据库里的原样列名：未重命名的列同名；重命名的列仍是旧列名（数据源）。
		targets = append(targets, d.QuoteIdent(f.colName))
		sources = append(sources, d.QuoteIdent(pc.Name))
	}
	stmts := []string{
		fmt.Sprintf("DROP TABLE IF EXISTS %s", tmpQ),
		fmt.Sprintf("CREATE TABLE %s (\n%s\n)", tmpQ, tableColumnsBody(meta, d)),
		fmt.Sprintf("INSERT INTO %s (%s) SELECT %s FROM %s",
			tmpQ, strings.Join(targets, ", "), strings.Join(sources, ", "), oldQ),
		fmt.Sprintf("DROP TABLE %s", oldQ),
		fmt.Sprintf("ALTER TABLE %s RENAME TO %s", tmpQ, d.QuoteIdent(name)),
	}
	for _, def := range modelIndexDefs(meta, d, prefix, oldQ) {
		stmts = append(stmts, def.sql)
	}

	var reasons []string
	if len(dropped) > 0 {
		names := make([]string, len(dropped))
		for i, c := range dropped {
			names[i] = c.Name
		}
		reasons = append(reasons, "删列 ["+strings.Join(names, ", ")+"]")
	}
	var cols []string
	for _, dr := range drifts {
		cols = append(cols, dr.f.colName)
		reasons = append(reasons, fmt.Sprintf("类型变更 %s(%s→%s)", dr.f.colName, dr.oldType, dr.newType))
	}
	return SchemaOp{
		Kind:        SchemaRebuildTable,
		Table:       tbl,
		Column:      strings.Join(cols, ", "),
		Detail:      "SQLite 不支持 ALTER COLUMN / 约束外删列，重建表以应用：" + strings.Join(reasons, "；"),
		SQL:         stmts,
		Destructive: true,
	}
}

// ApplyMigrate 先计算迁移计划，再在**一个事务**内按序执行全部语句，返回执行的计划。
//
// 安全门禁：计划里只要有一条 Destructive 操作且 opts.AllowDestructive 为 false，
// 一条 DDL 都不会执行 —— 返回计划与错误（错误里列出危险操作）。
// 执行失败时返回已计算的计划与错误；PG / SQLite 的 DDL 在事务内，失败整体回滚；
// MySQL 的 DDL 会隐式提交，原子性只能覆盖其中的 DML，失败后需人工检查。
func ApplyMigrate(ctx context.Context, db *DB, opts MigrateOptions, models ...any) ([]SchemaOp, error) {
	ops, err := PlanMigrate(ctx, db, opts, models...)
	if err != nil {
		return nil, err
	}
	if len(ops) == 0 {
		return ops, nil
	}
	if !opts.AllowDestructive {
		var blocked []string
		for _, op := range ops {
			if op.Destructive {
				desc := fmt.Sprintf("  - %s %s", op.Kind, op.Table)
				if op.Column != "" {
					desc += " 列=" + op.Column
				}
				if op.Detail != "" {
					desc += "（" + op.Detail + "）"
				}
				blocked = append(blocked, desc)
			}
		}
		if len(blocked) > 0 {
			return ops, fmt.Errorf("orm: ApplyMigrate 被拦截：计划包含 %d 个破坏性操作，未执行任何 DDL"+
				"（确认允许丢失数据后设置 MigrateOptions{AllowDestructive: true}）：\n%s",
				len(blocked), strings.Join(blocked, "\n"))
		}
	}
	err = db.Transaction(ctx, func(tx *DB) error {
		for _, op := range ops {
			for _, s := range op.SQL {
				if _, err := tx.execContext(ctx, s); err != nil {
					// MySQL 没有 CREATE INDEX IF NOT EXISTS，索引已存在按幂等处理（同 AutoMigrate）
					if op.Kind == SchemaCreateIndex && isDuplicateIndexErr(err) {
						continue
					}
					return fmt.Errorf("orm: ApplyMigrate 执行失败（%s %s 列=%s）: %w\nSQL: %s",
						op.Kind, op.Table, op.Column, err, s)
				}
			}
		}
		return nil
	})
	if err != nil {
		return ops, err
	}
	return ops, nil
}

// ---- 计划期结构自省 ----

// planColumn 是迁移计划用到的单列信息。
type planColumn struct {
	Name     string // 数据库里的原样列名
	DeclType string // 数据库报告的声明类型文本（取不到时为空）
	Nullable bool
	Default  *string
}

// planTableColumns 读出表的列信息（原样列名 + 声明类型 + 可空性/默认值）。
// 表不存在（或没有列）时返回空列表。
func (db *DB) planTableColumns(ctx context.Context, table string) ([]planColumn, error) {
	schema, name := splitTableName(table)
	query, ok := tableColumnsDetailSQL(db.dialect, schema, name)
	if !ok {
		return nil, fmt.Errorf("orm: 读取表 %q 列信息失败: %w", table, ErrNotSupported)
	}
	rows, err := db.queryPrimaryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("orm: 读取表 %q 列信息失败: %w", table, err)
	}
	metas, err := scanColumnMeta(rows)
	if err != nil {
		return nil, fmt.Errorf("orm: 读取表 %q 列信息失败: %w", table, err)
	}
	if len(metas) == 0 {
		return nil, nil
	}
	// 声明类型优先用 tableColumnTypes（PG 的 format_type 保留 vector(N)，MySQL 的
	// column_type 保留长度/unsigned）；取不到时退回 detail 的 data_type。
	types, _ := db.tableColumnTypes(ctx, table)
	out := make([]planColumn, len(metas))
	for i, m := range metas {
		pc := planColumn{Name: m.Name, DeclType: m.DataType, Nullable: m.Nullable, Default: m.Default}
		if t, ok := types[strings.ToLower(m.Name)]; ok && t != "" {
			pc.DeclType = t
		}
		out[i] = pc
	}
	return out, nil
}

// tableIndexNames 读出表上已有的索引名集合（小写归一，含唯一索引与主键索引的方言原名）。
func (db *DB) tableIndexNames(ctx context.Context, table string) (map[string]struct{}, error) {
	schema, name := splitTableName(table)
	query, ok := tableIndexesSQL(db.dialect, schema, name)
	if !ok {
		return nil, fmt.Errorf("orm: 读取表 %q 索引列表失败: %w", table, ErrNotSupported)
	}
	rows, err := db.queryPrimaryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("orm: 读取表 %q 索引列表失败: %w", table, err)
	}
	defer rows.Close()
	out := make(map[string]struct{})
	for rows.Next() {
		var idx string
		if err := rows.Scan(&idx); err != nil {
			return nil, fmt.Errorf("orm: 读取表 %q 索引列表失败: %w", table, err)
		}
		out[strings.ToLower(idx)] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("orm: 读取表 %q 索引列表失败: %w", table, err)
	}
	return out, nil
}

// tableIndexesSQL 生成「查某表已有索引名」的 SQL，返回单行单列。
// 与 tableColumnsSQL 同口径：系统表各写一份，标识符走字面量。
func tableIndexesSQL(d Dialect, schema, table string) (string, bool) {
	kind, known := dialectKindKnown(d)
	if !known {
		return "", false
	}
	switch kind {
	case "postgres":
		owner := "current_schema()"
		if schema != "" {
			owner = sqlLiteral(schema)
		}
		return fmt.Sprintf("SELECT indexname FROM pg_indexes WHERE schemaname = %s AND tablename = %s",
			owner, sqlLiteral(table)), true
	case "mysql":
		owner := "DATABASE()"
		if schema != "" {
			owner = sqlLiteral(schema)
		}
		return fmt.Sprintf("SELECT DISTINCT index_name FROM information_schema.statistics WHERE table_schema = %s AND table_name = %s",
			owner, sqlLiteral(table)), true
	default:
		master := "sqlite_master"
		if schema != "" {
			master = d.QuoteIdent(schema) + ".sqlite_master"
		}
		return fmt.Sprintf("SELECT name FROM %s WHERE type = 'index' AND tbl_name = %s AND name NOT LIKE 'sqlite_%%'",
			master, sqlLiteral(table)), true
	}
}

// mysqlColumnExtra 是 MySQL MODIFY COLUMN 需要保留、但 detail 查询没有的列属性。
type mysqlColumnExtra struct {
	Extra     string // information_schema.extra：DEFAULT_GENERATED / on update ... / auto_increment
	Collation string // information_schema.collation_name（非字符串列为空）
}

// mysqlColumnExtras 读取 MySQL 表的列扩展属性（extra + collation）。
func (db *DB) mysqlColumnExtras(ctx context.Context, table string) (map[string]mysqlColumnExtra, error) {
	schema, name := splitTableName(table)
	owner := "DATABASE()"
	if schema != "" {
		owner = sqlLiteral(schema)
	}
	query := fmt.Sprintf("SELECT column_name, extra, COALESCE(collation_name, '') FROM information_schema.columns WHERE table_schema = %s AND table_name = %s",
		owner, sqlLiteral(name))
	rows, err := db.queryPrimaryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("orm: 读取表 %q 列扩展属性失败: %w", table, err)
	}
	defer rows.Close()
	out := make(map[string]mysqlColumnExtra)
	for rows.Next() {
		var col, extra, coll string
		if err := rows.Scan(&col, &extra, &coll); err != nil {
			return nil, fmt.Errorf("orm: 读取表 %q 列扩展属性失败: %w", table, err)
		}
		out[strings.ToLower(col)] = mysqlColumnExtra{Extra: extra, Collation: coll}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("orm: 读取表 %q 列扩展属性失败: %w", table, err)
	}
	return out, nil
}

// mysqlModifyColumnSQL 生成 MySQL 的 MODIFY COLUMN 语句。
// MySQL 的 MODIFY 是「整列重定义」：不写 NOT NULL / DEFAULT / AUTO_INCREMENT / COLLATE
// 就等于把它们改掉，所以全部从现有列信息（pc）与扩展属性（ex）保真带回去。
func mysqlModifyColumnSQL(tableQ, colQ, newType string, pc planColumn, f fieldInfo, ex mysqlColumnExtra) string {
	def := newType
	if ex.Collation != "" && identRe.MatchString(ex.Collation) {
		def += " COLLATE " + ex.Collation
	}
	nullable := pc.Nullable
	if f.pk {
		nullable = false // 主键列必定 NOT NULL，不能因自省缺信息把约束改没
	}
	if nullable {
		def += " NULL"
	} else {
		def += " NOT NULL"
	}
	extraUpper := strings.ToUpper(ex.Extra)
	if pc.Default != nil {
		if strings.Contains(extraUpper, "DEFAULT_GENERATED") {
			// 表达式默认值（CURRENT_TIMESTAMP / (uuid()) 等）原样写出，不加引号
			def += " DEFAULT " + *pc.Default
		} else {
			def += " DEFAULT " + sqlLiteral(*pc.Default)
		}
	}
	if i := strings.Index(strings.ToLower(ex.Extra), "on update "); i >= 0 {
		def += " " + strings.ToUpper(ex.Extra[i:])
	}
	if f.autoInc || strings.Contains(strings.ToLower(ex.Extra), "auto_increment") {
		def += " AUTO_INCREMENT"
	}
	return fmt.Sprintf("ALTER TABLE %s MODIFY COLUMN %s %s", tableQ, colQ, def)
}
