package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"
)

// ---- PlanMigrate / ApplyMigrate 测试 ----

type mpUserV1 struct {
	Id     int64  `db:"id,pk,autoincrement"`
	Name   string `db:"name"`
	Age    int    `db:"age"`
	Score  int    `db:"score"`
	Legacy string `db:"legacy"`
	Email  string `db:"email,unique"`
}

func (mpUserV1) TableName() string { return "mp_users" }

// mpUserV2 相对模拟的库结构：legacy 改名为 title（待重命名）、score 改为 string（类型漂移）、
// 新增 extra、库里的 obsolete 列已不在模型。
type mpUserV2 struct {
	Id    int64  `db:"id,pk,autoincrement"`
	Name  string `db:"name"`
	Age   int    `db:"age"`
	Score string `db:"score"`
	Title string `db:"title,index"`
	Extra int    `db:"extra"`
	Email string `db:"email,unique"`
}

func (mpUserV2) TableName() string { return "mp_users" }

type mpUserOK struct {
	Id    int64  `db:"id,pk,autoincrement"`
	Name  string `db:"name"`
	Score string `db:"score"`
	Email string `db:"email,unique"`
	Title string `db:"title,index"`
}

func (mpUserOK) TableName() string { return "mp_users_ok" }

type mpBroken struct {
	Id   int64  `db:"id,pk,autoincrement"`
	Name string `db:"name"`
}

func (mpBroken) TableName() string { return "mp_broken" }

type mpDocV1 struct {
	Id      int64 `db:"id,pk,autoincrement"`
	Code    int   `db:"code"`
	Updated int64 `db:"updated"`
}

func (mpDocV1) TableName() string { return "mp_docs" }

type mpDocV2 struct {
	Id      int64     `db:"id,pk,autoincrement"`
	Code    string    `db:"code"`
	Updated time.Time `db:"updated"`
}

func (mpDocV2) TableName() string { return "mp_docs" }

type mpAdd struct {
	Id    int64  `db:"id,pk,autoincrement"`
	Name  string `db:"name"`
	Email string `db:"email,unique"`
	Age   int    `db:"age,index"`
}

func (mpAdd) TableName() string { return "mp_adds" }

// registerPlanRows 往 mockFactories 注册「每次查询现造一份」的假结果集，并在测试结束清理。
func registerPlanRows(t *testing.T, key string, cols []string, data [][]driver.Value) {
	t.Helper()
	mockFactories[key] = func() driver.Rows {
		return &mockRows{cols: cols, data: data}
	}
	t.Cleanup(func() { delete(mockFactories, key) })
}

func newPlanMockDB(t *testing.T, d Dialect) *DB {
	t.Helper()
	sqlDB, err := sql.Open("ormmock", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	return NewDB(sqlDB, d)
}

// mpUsersSQLiteMocks 注册「mp_users 表的库结构」（V1 形态 + 多余列 obsolete）的 SQLite 自省结果。
// 列顺序：id, name, age, score, legacy, email, obsolete。
func mpUsersSQLiteMocks(t *testing.T) {
	t.Helper()
	registerPlanRows(t,
		`FROM pragma_table_info('mp_users') ORDER BY "cid"`,
		[]string{"name", "type", "is_nullable", "column_default", "pk", "auto"},
		[][]driver.Value{
			{"id", "INTEGER", "NO", nil, int64(1), int64(1)},
			{"name", "TEXT", "YES", nil, int64(0), int64(0)},
			{"age", "INTEGER", "YES", nil, int64(0), int64(0)},
			{"score", "INTEGER", "YES", nil, int64(0), int64(0)},
			{"legacy", "TEXT", "YES", nil, int64(0), int64(0)},
			{"email", "TEXT", "YES", nil, int64(0), int64(0)},
			{"obsolete", "TEXT", "YES", nil, int64(0), int64(0)},
		})
	registerPlanRows(t,
		`SELECT name, type FROM pragma_table_info('mp_users')`,
		[]string{"name", "type"},
		[][]driver.Value{
			{"id", "INTEGER"},
			{"name", "TEXT"},
			{"age", "INTEGER"},
			{"score", "INTEGER"},
			{"legacy", "TEXT"},
			{"email", "TEXT"},
			{"obsolete", "TEXT"},
		})
}

func TestPlanMigrateCreateTable(t *testing.T) {
	ctx := context.Background()
	db := newPlanMockDB(t, SQLite)
	// 不注册任何自省结果 → 表不存在
	ops, err := PlanMigrate(ctx, db, MigrateOptions{}, &mpUserV2{})
	if err != nil {
		t.Fatalf("PlanMigrate 失败: %v", err)
	}
	if len(ops) != 1 || ops[0].Kind != SchemaCreateTable {
		t.Fatalf("表不存在应只有 1 条 create_table，实际: %+v", ops)
	}
	if ops[0].Destructive {
		t.Fatal("create_table 不应标记为破坏性")
	}
	want := migrateStatements(getMeta[mpUserV2](), SQLite, "")
	if strings.Join(ops[0].SQL, "\n---\n") != strings.Join(want, "\n---\n") {
		t.Fatalf("create_table 的 SQL 应与 migrateStatements 一致\n期望: %v\n实际: %v", want, ops[0].SQL)
	}
}

// TestPlanMigrateRenameSkippedWhenTableAbsent 表还不存在时重命名配置自动跳过（建表即新结构）。
func TestPlanMigrateRenameSkippedWhenTableAbsent(t *testing.T) {
	ctx := context.Background()
	db := newPlanMockDB(t, SQLite)
	opts := MigrateOptions{Renames: []ColumnRename{{Table: "mp_users", From: "legacy", To: "title"}}}
	ops, err := PlanMigrate(ctx, db, opts, &mpUserV2{})
	if err != nil {
		t.Fatalf("表不存在时重命名应跳过而非报错: %v", err)
	}
	if len(ops) != 1 || ops[0].Kind != SchemaCreateTable {
		t.Fatalf("应只产出 create_table，实际: %+v", ops)
	}
}

func TestPlanMigrateSQLiteRebuild(t *testing.T) {
	ctx := context.Background()
	db := newPlanMockDB(t, SQLite)
	mpUsersSQLiteMocks(t)

	opts := MigrateOptions{Renames: []ColumnRename{{Table: "mp_users", From: "legacy", To: "title"}}}
	ops, err := PlanMigrate(ctx, db, opts, &mpUserV2{})
	if err != nil {
		t.Fatalf("PlanMigrate 失败: %v", err)
	}
	if len(ops) != 1 {
		t.Fatalf("SQLite 含删列/类型变更应合并为 1 条 rebuild_table，实际 %d 条: %+v", len(ops), ops)
	}
	op := ops[0]
	if op.Kind != SchemaRebuildTable || !op.Destructive {
		t.Fatalf("应为破坏性的 rebuild_table，实际 kind=%s destructive=%v", op.Kind, op.Destructive)
	}
	if op.Table != "mp_users" || op.Column != "score" {
		t.Fatalf("操作元信息错误: table=%q column=%q", op.Table, op.Column)
	}
	if !strings.Contains(op.Detail, "obsolete") || !strings.Contains(op.Detail, "score(INTEGER→TEXT)") {
		t.Fatalf("Detail 应说明删列与类型变更，实际: %s", op.Detail)
	}
	if len(op.SQL) != 6 {
		t.Fatalf("重建表应有 6 条语句（drop tmp / create tmp / copy / drop old / rename / create index），实际 %d: %v", len(op.SQL), op.SQL)
	}
	wantSQL := []string{
		`DROP TABLE IF EXISTS "__orm_rebuild_mp_users"`,
		"",
		`INSERT INTO "__orm_rebuild_mp_users" ("id", "name", "age", "score", "title", "email") SELECT "id", "name", "age", "score", "legacy", "email" FROM "mp_users"`,
		`DROP TABLE "mp_users"`,
		`ALTER TABLE "__orm_rebuild_mp_users" RENAME TO "mp_users"`,
		`CREATE INDEX IF NOT EXISTS "idx_mp_users_title" ON "mp_users" ("title")`,
	}
	for i, want := range wantSQL {
		if want == "" {
			continue
		}
		if op.SQL[i] != want {
			t.Fatalf("第 %d 条语句不符\n期望: %s\n实际: %s", i, want, op.SQL[i])
		}
	}
	create := op.SQL[1]
	for _, frag := range []string{
		`CREATE TABLE "__orm_rebuild_mp_users" (`,
		`"score" TEXT`,
		`"title" TEXT`,
		`"extra" INTEGER`,
		`"email" TEXT UNIQUE`,
	} {
		if !strings.Contains(create, frag) {
			t.Fatalf("重建建表语句缺 %q:\n%s", frag, create)
		}
	}
	if strings.Contains(create, `"legacy"`) || strings.Contains(create, `"obsolete"`) {
		t.Fatalf("重建建表语句不应包含旧列 legacy/obsolete:\n%s", create)
	}
}

func TestPlanMigratePostgres(t *testing.T) {
	ctx := context.Background()
	db := newPlanMockDB(t, PG)
	registerPlanRows(t,
		`WHERE c.table_schema = current_schema() AND c.table_name = 'mp_users'`,
		[]string{"column_name", "data_type", "is_nullable", "column_default", "pk", "auto"},
		[][]driver.Value{
			{"id", "bigint", "NO", nil, int64(1), int64(1)},
			{"name", "text", "YES", nil, int64(0), int64(0)},
			{"age", "integer", "YES", nil, int64(0), int64(0)},
			{"score", "integer", "YES", nil, int64(0), int64(0)},
			{"legacy", "text", "YES", nil, int64(0), int64(0)},
			{"email", "text", "YES", nil, int64(0), int64(0)},
			{"obsolete", "text", "YES", nil, int64(0), int64(0)},
		})
	registerPlanRows(t,
		`format_type(a.atttypid, a.atttypmod)`,
		[]string{"attname", "type"},
		[][]driver.Value{
			{"id", "bigint"},
			{"name", "text"},
			{"age", "integer"},
			{"score", "integer"},
			{"legacy", "text"},
			{"email", "text"},
			{"obsolete", "text"},
		})
	registerPlanRows(t,
		`FROM pg_indexes WHERE schemaname = current_schema() AND tablename = 'mp_users'`,
		[]string{"indexname"},
		nil,
	)

	opts := MigrateOptions{Renames: []ColumnRename{{Table: "mp_users", From: "legacy", To: "title"}}}
	ops, err := PlanMigrate(ctx, db, opts, &mpUserV2{})
	if err != nil {
		t.Fatalf("PlanMigrate 失败: %v", err)
	}
	type wantOp struct {
		kind   SchemaOpKind
		column string
		sql    string
		destr  bool
	}
	wants := []wantOp{
		{SchemaRenameColumn, "title", `ALTER TABLE "mp_users" RENAME COLUMN "legacy" TO "title"`, false},
		{SchemaDropColumn, "obsolete", `ALTER TABLE "mp_users" DROP COLUMN "obsolete"`, true},
		{SchemaAddColumn, "extra", `ALTER TABLE "mp_users" ADD COLUMN "extra" INTEGER`, false},
		{SchemaAlterColumnType, "score", `ALTER TABLE "mp_users" ALTER COLUMN "score" TYPE TEXT USING "score"::TEXT`, false},
		{SchemaCreateIndex, "title", `CREATE INDEX IF NOT EXISTS "idx_mp_users_title" ON "mp_users" ("title")`, false},
	}
	if len(ops) != len(wants) {
		t.Fatalf("PG 应产出 %d 条操作，实际 %d: %+v", len(wants), len(ops), ops)
	}
	for i, w := range wants {
		op := ops[i]
		if op.Kind != w.kind || op.Column != w.column || op.Destructive != w.destr || len(op.SQL) != 1 || op.SQL[0] != w.sql {
			t.Fatalf("第 %d 条操作不符\n期望: kind=%s column=%s destructive=%v sql=%s\n实际: %+v",
				i, w.kind, w.column, w.destr, w.sql, op)
		}
	}
	// 附加字段
	if ops[0].From != "legacy" || ops[0].To != "title" {
		t.Fatalf("rename 的 From/To 错误: %+v", ops[0])
	}
	if ops[3].From != "integer" || ops[3].To != "TEXT" {
		t.Fatalf("alter 的 From/To 错误: %+v", ops[3])
	}
	if ops[1].Kind == SchemaDropColumn && ops[1].Table != "mp_users" {
		t.Fatalf("drop 的 Table 错误: %+v", ops[1])
	}
}

func TestPlanMigrateMySQL(t *testing.T) {
	ctx := context.Background()
	db := newPlanMockDB(t, MySQL)
	registerPlanRows(t,
		"WHERE table_schema = DATABASE() AND table_name = 'mp_users'\nORDER BY ordinal_position",
		[]string{"column_name", "data_type", "is_nullable", "column_default", "pk", "auto"},
		[][]driver.Value{
			{"id", "bigint", "NO", nil, int64(1), int64(1)},
			{"name", "text", "YES", nil, int64(0), int64(0)},
			{"age", "int", "YES", nil, int64(0), int64(0)},
			// score 在库里是 NOT NULL DEFAULT '0'、带排序规则，MODIFY 时必须保真带回
			{"score", "int", "NO", "0", int64(0), int64(0)},
			{"legacy", "text", "YES", nil, int64(0), int64(0)},
			{"email", "text", "YES", nil, int64(0), int64(0)},
			{"obsolete", "text", "YES", nil, int64(0), int64(0)},
		})
	registerPlanRows(t,
		`SELECT column_name, column_type FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'mp_users'`,
		[]string{"column_name", "column_type"},
		[][]driver.Value{
			{"id", "bigint"},
			{"name", "text"},
			{"age", "int"},
			{"score", "int"},
			{"legacy", "text"},
			{"email", "text"},
			{"obsolete", "text"},
		})
	registerPlanRows(t,
		`COALESCE(collation_name, '')`,
		[]string{"column_name", "extra", "collation"},
		[][]driver.Value{
			{"score", "", "utf8mb4_general_ci"},
		})
	registerPlanRows(t,
		`SELECT DISTINCT index_name FROM information_schema.statistics WHERE table_schema = DATABASE() AND table_name = 'mp_users'`,
		[]string{"index_name"},
		nil,
	)

	opts := MigrateOptions{Renames: []ColumnRename{{Table: "mp_users", From: "legacy", To: "title"}}}
	ops, err := PlanMigrate(ctx, db, opts, &mpUserV2{})
	if err != nil {
		t.Fatalf("PlanMigrate 失败: %v", err)
	}
	wantSQL := []string{
		"ALTER TABLE `mp_users` RENAME COLUMN `legacy` TO `title`",
		"ALTER TABLE `mp_users` DROP COLUMN `obsolete`",
		"ALTER TABLE `mp_users` ADD COLUMN `extra` INT",
		"ALTER TABLE `mp_users` MODIFY COLUMN `score` VARCHAR(255) COLLATE utf8mb4_general_ci NOT NULL DEFAULT '0'",
		"CREATE INDEX `idx_mp_users_title` ON `mp_users` (`title`)",
	}
	if len(ops) != len(wantSQL) {
		t.Fatalf("MySQL 应产出 %d 条操作，实际 %d: %+v", len(wantSQL), len(ops), ops)
	}
	for i, want := range wantSQL {
		if len(ops[i].SQL) != 1 || ops[i].SQL[0] != want {
			t.Fatalf("第 %d 条 SQL 不符\n期望: %s\n实际: %v", i, want, ops[i].SQL)
		}
	}
	if ops[1].Kind != SchemaDropColumn || !ops[1].Destructive {
		t.Fatalf("第 2 条应为破坏性 drop_column: %+v", ops[1])
	}
	if ops[3].Kind != SchemaAlterColumnType || ops[3].From != "int" || ops[3].To != "VARCHAR(255)" {
		t.Fatalf("第 4 条应为 alter_column_type（int→VARCHAR(255)）: %+v", ops[3])
	}
}

// TestPlanMigrateMySQLModifyPreservesAttrs 验证 MySQL MODIFY 对表达式默认值、
// ON UPDATE、非字符串列不带 COLLATE 等属性的保真。
func TestPlanMigrateMySQLModifyPreservesAttrs(t *testing.T) {
	ctx := context.Background()
	db := newPlanMockDB(t, MySQL)
	registerPlanRows(t,
		"WHERE table_schema = DATABASE() AND table_name = 'mp_docs'\nORDER BY ordinal_position",
		[]string{"column_name", "data_type", "is_nullable", "column_default", "pk", "auto"},
		[][]driver.Value{
			{"id", "bigint", "NO", nil, int64(1), int64(1)},
			{"code", "int", "NO", "0", int64(0), int64(0)},
			{"updated", "bigint", "NO", "CURRENT_TIMESTAMP", int64(0), int64(0)},
		})
	registerPlanRows(t,
		`SELECT column_name, column_type FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'mp_docs'`,
		[]string{"column_name", "column_type"},
		[][]driver.Value{
			{"id", "bigint"},
			{"code", "int"},
			{"updated", "bigint"},
		})
	registerPlanRows(t,
		`COALESCE(collation_name, '')`,
		[]string{"column_name", "extra", "collation"},
		[][]driver.Value{
			{"code", "", "utf8mb4_0900_ai_ci"},
			{"updated", "DEFAULT_GENERATED on update CURRENT_TIMESTAMP", ""},
		})
	registerPlanRows(t,
		`SELECT DISTINCT index_name FROM information_schema.statistics WHERE table_schema = DATABASE() AND table_name = 'mp_docs'`,
		[]string{"index_name"},
		nil,
	)

	ops, err := PlanMigrate(ctx, db, MigrateOptions{}, &mpDocV2{})
	if err != nil {
		t.Fatalf("PlanMigrate 失败: %v", err)
	}
	wantSQL := []string{
		"ALTER TABLE `mp_docs` MODIFY COLUMN `code` VARCHAR(255) COLLATE utf8mb4_0900_ai_ci NOT NULL DEFAULT '0'",
		// 表达式默认值与 ON UPDATE 原样保留；非字符串列不带 COLLATE
		"ALTER TABLE `mp_docs` MODIFY COLUMN `updated` DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP",
	}
	if len(ops) != len(wantSQL) {
		t.Fatalf("应产出 %d 条 alter_column_type，实际 %d: %+v", len(wantSQL), len(ops), ops)
	}
	for i, want := range wantSQL {
		if ops[i].Kind != SchemaAlterColumnType || len(ops[i].SQL) != 1 || ops[i].SQL[0] != want {
			t.Fatalf("第 %d 条不符\n期望: %s\n实际: %+v", i, want, ops[i])
		}
	}
}

func TestPlanMigrateUpToDateIsEmpty(t *testing.T) {
	ctx := context.Background()
	db := newPlanMockDB(t, SQLite)
	registerPlanRows(t,
		`FROM pragma_table_info('mp_users_ok') ORDER BY "cid"`,
		[]string{"name", "type", "is_nullable", "column_default", "pk", "auto"},
		[][]driver.Value{
			{"id", "INTEGER", "NO", nil, int64(1), int64(1)},
			{"name", "TEXT", "YES", nil, int64(0), int64(0)},
			{"score", "TEXT", "YES", nil, int64(0), int64(0)},
			{"email", "TEXT", "YES", nil, int64(0), int64(0)},
			{"title", "TEXT", "YES", nil, int64(0), int64(0)},
		})
	registerPlanRows(t,
		`SELECT name, type FROM pragma_table_info('mp_users_ok')`,
		[]string{"name", "type"},
		[][]driver.Value{
			{"id", "INTEGER"},
			{"name", "TEXT"},
			{"score", "TEXT"},
			{"email", "TEXT"},
			{"title", "TEXT"},
		})
	registerPlanRows(t,
		`FROM sqlite_master WHERE type = 'index' AND tbl_name = 'mp_users_ok'`,
		[]string{"name"},
		[][]driver.Value{{"idx_mp_users_ok_title"}},
	)

	ops, err := PlanMigrate(ctx, db, MigrateOptions{}, &mpUserOK{})
	if err != nil {
		t.Fatalf("PlanMigrate 失败: %v", err)
	}
	if len(ops) != 0 {
		t.Fatalf("结构与模型一致时计划应为空，实际: %+v", ops)
	}
}

// TestPlanMigrateRenameAlreadyAppliedIsNoop 重命名已落库（来源列已不在、目标列已在）
// 时同一份 Renames 配置重复调用必须幂等跳过，而不是报「来源列不存在」。
func TestPlanMigrateRenameAlreadyAppliedIsNoop(t *testing.T) {
	ctx := context.Background()
	db := newPlanMockDB(t, SQLite)
	registerPlanRows(t,
		`FROM pragma_table_info('mp_users_ok') ORDER BY "cid"`,
		[]string{"name", "type", "is_nullable", "column_default", "pk", "auto"},
		[][]driver.Value{
			{"id", "INTEGER", "NO", nil, int64(1), int64(1)},
			{"name", "TEXT", "YES", nil, int64(0), int64(0)},
			{"score", "TEXT", "YES", nil, int64(0), int64(0)},
			{"email", "TEXT", "YES", nil, int64(0), int64(0)},
			{"title", "TEXT", "YES", nil, int64(0), int64(0)},
		})
	registerPlanRows(t,
		`SELECT name, type FROM pragma_table_info('mp_users_ok')`,
		[]string{"name", "type"},
		[][]driver.Value{
			{"id", "INTEGER"},
			{"name", "TEXT"},
			{"score", "TEXT"},
			{"email", "TEXT"},
			{"title", "TEXT"},
		})
	registerPlanRows(t,
		`FROM sqlite_master WHERE type = 'index' AND tbl_name = 'mp_users_ok'`,
		[]string{"name"},
		[][]driver.Value{{"idx_mp_users_ok_title"}},
	)

	opts := MigrateOptions{Renames: []ColumnRename{{Table: "mp_users_ok", From: "legacy", To: "title"}}}
	ops, err := PlanMigrate(ctx, db, opts, &mpUserOK{})
	if err != nil {
		t.Fatalf("已应用的重命名不应报错: %v", err)
	}
	if len(ops) != 0 {
		t.Fatalf("重命名已落库且结构对齐时计划应为空，实际: %+v", ops)
	}
}

func TestPlanMigrateRenameValidation(t *testing.T) {
	ctx := context.Background()
	db := newPlanMockDB(t, SQLite)
	mpUsersSQLiteMocks(t)

	cases := []struct {
		name string
		rn   ColumnRename
		want string
	}{
		{"未知表", ColumnRename{Table: "nope", From: "legacy", To: "title"}, "不在本次迁移的模型里"},
		{"From 不存在", ColumnRename{Table: "mp_users", From: "ghost", To: "title"}, "不存在"},
		{"To 不在模型", ColumnRename{Table: "mp_users", From: "legacy", To: "ghost"}, "不在模型"},
		{"From 仍是模型列", ColumnRename{Table: "mp_users", From: "name", To: "title"}, "仍是模型"},
		{"To 已存在", ColumnRename{Table: "mp_users", From: "legacy", To: "name"}, "已存在"},
		{"空列名", ColumnRename{Table: "mp_users", From: "", To: "title"}, "空列名"},
		{"新旧同名", ColumnRename{Table: "mp_users", From: "name", To: "name"}, "新旧列名相同"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := PlanMigrate(ctx, db, MigrateOptions{Renames: []ColumnRename{c.rn}}, &mpUserV2{})
			if err == nil {
				t.Fatal("非法重命名应报错")
			}
			if !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("应包装 ErrInvalidArgument，实际: %v", err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("错误信息应含 %q，实际: %v", c.want, err)
			}
		})
	}
}

func TestPlanMigrateRejectsMissingPKColumn(t *testing.T) {
	ctx := context.Background()
	db := newPlanMockDB(t, SQLite)
	registerPlanRows(t,
		`FROM pragma_table_info('mp_broken') ORDER BY "cid"`,
		[]string{"name", "type", "is_nullable", "column_default", "pk", "auto"},
		[][]driver.Value{
			{"name", "TEXT", "YES", nil, int64(0), int64(0)},
		})

	_, err := PlanMigrate(ctx, db, MigrateOptions{}, &mpBroken{})
	if err == nil {
		t.Fatal("已有表缺主键列应报错")
	}
	if !strings.Contains(err.Error(), "id") || !strings.Contains(err.Error(), "主键") {
		t.Fatalf("报错应点名缺失的主键列，实际: %v", err)
	}
}

func TestPlanMigrateUnknownDialect(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := sql.Open("ormmock", "")
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	db := NewDB(sqlDB, migUnknownDialect{SQLite})
	if _, err := PlanMigrate(ctx, db, MigrateOptions{}, &mpUserV2{}); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("未知方言 PlanMigrate 应返回 ErrNotSupported，实际: %v", err)
	}
	if _, err := ApplyMigrate(ctx, db, MigrateOptions{}, &mpUserV2{}); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("未知方言 ApplyMigrate 应返回 ErrNotSupported，实际: %v", err)
	}
}

// TestApplyMigrateGateBlocksDestructive 计划含破坏性操作且未显式允许时：
// 返回计划 + 错误，且一条 DDL 都不执行。
func TestApplyMigrateGateBlocksDestructive(t *testing.T) {
	ctx := context.Background()
	base := newPlanMockDB(t, SQLite)
	mpUsersSQLiteMocks(t)
	hook := &testHook{}
	db := base.WithHooks(hook)

	opts := MigrateOptions{Renames: []ColumnRename{{Table: "mp_users", From: "legacy", To: "title"}}}
	ops, err := ApplyMigrate(ctx, db, opts, &mpUserV2{})
	if err == nil {
		t.Fatal("含破坏性操作且未允许时应被拦截")
	}
	if !strings.Contains(err.Error(), "AllowDestructive") || !strings.Contains(err.Error(), "rebuild_table") {
		t.Fatalf("拦截错误应说明原因并列出危险操作，实际: %v", err)
	}
	if len(ops) != 1 || ops[0].Kind != SchemaRebuildTable {
		t.Fatalf("被拦截时仍应返回已计算的计划，实际: %+v", ops)
	}
	for _, q := range hookQueries(hook) {
		up := strings.ToUpper(strings.TrimSpace(q))
		if strings.HasPrefix(up, "ALTER") || strings.HasPrefix(up, "CREATE") || strings.HasPrefix(up, "DROP") || strings.HasPrefix(up, "INSERT") {
			t.Fatalf("被拦截时不应执行任何 DDL/DML，实际执行了: %s", q)
		}
	}
}

func TestApplyMigrateRebuildExecutesSQLInOrder(t *testing.T) {
	ctx := context.Background()
	base := newPlanMockDB(t, SQLite)
	mpUsersSQLiteMocks(t)
	hook := &testHook{}
	db := base.WithHooks(hook)

	opts := MigrateOptions{
		Renames:          []ColumnRename{{Table: "mp_users", From: "legacy", To: "title"}},
		AllowDestructive: true,
	}
	ops, err := ApplyMigrate(ctx, db, opts, &mpUserV2{})
	if err != nil {
		t.Fatalf("ApplyMigrate 失败: %v", err)
	}
	if len(ops) != 1 || ops[0].Kind != SchemaRebuildTable {
		t.Fatalf("应执行 rebuild_table，实际: %+v", ops)
	}
	// 执行记录（Before 阶段的 exec 事件）应依次等于计划里的 SQL。
	var executed []string
	for _, e := range hook.events {
		if e.Kind == HookKindExec && e.Phase == HookPhaseBefore {
			executed = append(executed, e.Query)
		}
	}
	if strings.Join(executed, "\n---\n") != strings.Join(ops[0].SQL, "\n---\n") {
		t.Fatalf("执行语句与计划不一致\n执行: %v\n计划: %v", executed, ops[0].SQL)
	}
}

func TestApplyMigrateNonDestructiveAddAndIndex(t *testing.T) {
	ctx := context.Background()
	base := newPlanMockDB(t, SQLite)
	hook := &testHook{}
	db := base.WithHooks(hook)
	registerPlanRows(t,
		`FROM pragma_table_info('mp_adds') ORDER BY "cid"`,
		[]string{"name", "type", "is_nullable", "column_default", "pk", "auto"},
		[][]driver.Value{
			{"id", "INTEGER", "NO", nil, int64(1), int64(1)},
			{"name", "TEXT", "YES", nil, int64(0), int64(0)},
		})
	registerPlanRows(t,
		`SELECT name, type FROM pragma_table_info('mp_adds')`,
		[]string{"name", "type"},
		[][]driver.Value{
			{"id", "INTEGER"},
			{"name", "TEXT"},
		})
	registerPlanRows(t,
		`FROM sqlite_master WHERE type = 'index' AND tbl_name = 'mp_adds'`,
		[]string{"name"},
		nil,
	)

	ops, err := ApplyMigrate(ctx, db, MigrateOptions{}, &mpAdd{})
	if err != nil {
		t.Fatalf("ApplyMigrate 失败: %v", err)
	}
	// 期望 3 条操作：add email（含唯一索引）/ add age / create_index age
	wantOps := []SchemaOpKind{SchemaAddColumn, SchemaAddColumn, SchemaCreateIndex}
	if len(ops) != len(wantOps) {
		t.Fatalf("应产出 %d 条操作，实际 %d: %+v", len(wantOps), len(ops), ops)
	}
	for i, k := range wantOps {
		if ops[i].Kind != k {
			t.Fatalf("第 %d 条应为 %s，实际 %s", i, k, ops[i].Kind)
		}
		if ops[i].Destructive {
			t.Fatalf("补列/建索引不应是破坏性操作: %+v", ops[i])
		}
	}
	if ops[0].Column != "email" || len(ops[0].SQL) != 2 ||
		ops[0].SQL[0] != `ALTER TABLE "mp_adds" ADD COLUMN "email" TEXT` ||
		ops[0].SQL[1] != `CREATE UNIQUE INDEX IF NOT EXISTS "uidx_mp_adds_email" ON "mp_adds" ("email")` {
		t.Fatalf("email 补列操作错误: %+v", ops[0])
	}
	if ops[1].Column != "age" || len(ops[1].SQL) != 1 || ops[1].SQL[0] != `ALTER TABLE "mp_adds" ADD COLUMN "age" INTEGER` {
		t.Fatalf("age 补列操作错误: %+v", ops[1])
	}
	if ops[2].To != "idx_mp_adds_age" || ops[2].SQL[0] != `CREATE INDEX IF NOT EXISTS "idx_mp_adds_age" ON "mp_adds" ("age")` {
		t.Fatalf("索引操作错误: %+v", ops[2])
	}
	// 执行顺序：ALTER email → CREATE UNIQUE INDEX → ALTER age → CREATE INDEX
	var executed []string
	for _, e := range hook.events {
		if e.Kind == HookKindExec && e.Phase == HookPhaseBefore {
			executed = append(executed, e.Query)
		}
	}
	wantExec := []string{
		`ALTER TABLE "mp_adds" ADD COLUMN "email" TEXT`,
		`CREATE UNIQUE INDEX IF NOT EXISTS "uidx_mp_adds_email" ON "mp_adds" ("email")`,
		`ALTER TABLE "mp_adds" ADD COLUMN "age" INTEGER`,
		`CREATE INDEX IF NOT EXISTS "idx_mp_adds_age" ON "mp_adds" ("age")`,
	}
	if strings.Join(executed, "\n") != strings.Join(wantExec, "\n") {
		t.Fatalf("执行顺序错误\n期望: %v\n实际: %v", wantExec, executed)
	}
}

// TestApplyMigratePGAllowDestructive PG 下含删列的完整计划在 AllowDestructive=true 时可执行。
func TestApplyMigratePGAllowDestructive(t *testing.T) {
	ctx := context.Background()
	base := newPlanMockDB(t, PG)
	hook := &testHook{}
	db := base.WithHooks(hook)
	registerPlanRows(t,
		`WHERE c.table_schema = current_schema() AND c.table_name = 'mp_users'`,
		[]string{"column_name", "data_type", "is_nullable", "column_default", "pk", "auto"},
		[][]driver.Value{
			{"id", "bigint", "NO", nil, int64(1), int64(1)},
			{"name", "text", "YES", nil, int64(0), int64(0)},
			{"age", "integer", "YES", nil, int64(0), int64(0)},
			{"score", "integer", "YES", nil, int64(0), int64(0)},
			{"legacy", "text", "YES", nil, int64(0), int64(0)},
			{"email", "text", "YES", nil, int64(0), int64(0)},
			{"obsolete", "text", "YES", nil, int64(0), int64(0)},
		})
	registerPlanRows(t,
		`format_type(a.atttypid, a.atttypmod)`,
		[]string{"attname", "type"},
		[][]driver.Value{
			{"id", "bigint"},
			{"name", "text"},
			{"age", "integer"},
			{"score", "integer"},
			{"legacy", "text"},
			{"email", "text"},
			{"obsolete", "text"},
		})
	registerPlanRows(t,
		`FROM pg_indexes WHERE schemaname = current_schema() AND tablename = 'mp_users'`,
		[]string{"indexname"},
		nil,
	)
	opts := MigrateOptions{
		Renames:          []ColumnRename{{Table: "mp_users", From: "legacy", To: "title"}},
		AllowDestructive: true,
	}
	ops, err := ApplyMigrate(ctx, db, opts, &mpUserV2{})
	if err != nil {
		t.Fatalf("ApplyMigrate(PG) 失败: %v", err)
	}
	var want []string
	for _, op := range ops {
		want = append(want, op.SQL...)
	}
	var executed []string
	for _, e := range hook.events {
		if e.Kind == HookKindExec && e.Phase == HookPhaseBefore {
			executed = append(executed, e.Query)
		}
	}
	if strings.Join(executed, "\n") != strings.Join(want, "\n") {
		t.Fatalf("PG 执行语句与计划不一致\n期望: %v\n实际: %v", want, executed)
	}
}
