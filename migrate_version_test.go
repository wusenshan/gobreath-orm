package orm

import (
	"context"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"
)

// ---- Migrate / AppliedMigrations（版本化迁移）测试 ----

func execQueries(h *testHook) []HookEvent {
	out := make([]HookEvent, 0, len(h.events))
	for _, e := range h.events {
		if e.Kind == HookKindExec && e.Phase == HookPhaseBefore {
			out = append(out, e)
		}
	}
	return out
}

func TestMigrationTableDDLPerDialect(t *testing.T) {
	mysql := migrationTableDDL(MySQL)
	for _, frag := range []string{
		"CREATE TABLE IF NOT EXISTS `orm_schema_migrations` (",
		"`version` VARCHAR(191) PRIMARY KEY",
		"`name` VARCHAR(255)",
		"`applied_at` VARCHAR(64)",
	} {
		if !strings.Contains(mysql, frag) {
			t.Fatalf("MySQL 历史表 DDL 缺 %q:\n%s", frag, mysql)
		}
	}
	for _, d := range []Dialect{PG, SQLite} {
		ddl := migrationTableDDL(d)
		for _, frag := range []string{
			`CREATE TABLE IF NOT EXISTS "orm_schema_migrations" (`,
			`"version" TEXT PRIMARY KEY`,
			`"name" TEXT`,
			`"applied_at" TEXT`,
		} {
			if !strings.Contains(ddl, frag) {
				t.Fatalf("%v 历史表 DDL 缺 %q:\n%s", d, frag, ddl)
			}
		}
	}
}

func TestMigrateValidation(t *testing.T) {
	ctx := context.Background()
	base := newPlanMockDB(t, SQLite)
	hook := &testHook{}
	db := base.WithHooks(hook)

	cases := []struct {
		name string
		ms   []Migration
		want string
	}{
		{"空版本", []Migration{{Version: "  ", Up: []string{"SELECT 1"}}}, "Version 为空"},
		{"重复版本", []Migration{
			{Version: "v1", Up: []string{"SELECT 1"}},
			{Version: "v1", Up: []string{"SELECT 2"}},
		}, "重复"},
		{"无 Up 且无 UpFunc", []Migration{{Version: "v2"}}, "既没有 Up 语句也没有 UpFunc"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := Migrate(ctx, db, c.ms...)
			if err == nil {
				t.Fatal("非法迁移定义应报错")
			}
			if !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("应包装 ErrInvalidArgument，实际: %v", err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("错误信息应含 %q，实际: %v", c.want, err)
			}
		})
	}
	if len(hook.events) != 0 {
		t.Fatalf("校验失败不应触达数据库，实际事件: %+v", hook.events)
	}
}

func TestMigrateEmptyListNoop(t *testing.T) {
	base := newPlanMockDB(t, SQLite)
	hook := &testHook{}
	db := base.WithHooks(hook)
	if err := Migrate(context.Background(), db); err != nil {
		t.Fatalf("空迁移列表应直接返回 nil，实际: %v", err)
	}
	if len(hook.events) != 0 {
		t.Fatalf("空迁移列表不应访问数据库: %+v", hook.events)
	}
}

func TestMigrateRunsPendingAndSkipsApplied(t *testing.T) {
	ctx := context.Background()
	base := newPlanMockDB(t, SQLite)
	hook := &testHook{}
	db := base.WithHooks(hook)
	// 历史表里已有 20261201_a → 必须跳过
	registerPlanRows(t, `SELECT "version" FROM "orm_schema_migrations"`,
		[]string{"version"},
		[][]driver.Value{{"20261201_a"}})

	ms := []Migration{
		{Version: "20261201_a", Name: "已应用", Up: []string{`CREATE TABLE "should_not_run" ("id" INTEGER)`}},
		{Version: "20261202_b", Name: "加列", Up: []string{`ALTER TABLE "users" ADD COLUMN "email" TEXT`}},
		{Version: "20261203_c", Name: "回填", UpFunc: func(ctx context.Context, tx *DB) error {
			_, err := RawExec(ctx, tx, "UPDATE users SET email = ? WHERE email IS NULL", "")
			return err
		}},
	}
	if err := Migrate(ctx, db, ms...); err != nil {
		t.Fatalf("Migrate 失败: %v", err)
	}

	execs := execQueries(hook)
	if len(execs) != 5 {
		t.Fatalf("期望 5 条 exec（建历史表 + b 的 DDL + b 的登记 + UpFunc 的 UPDATE + c 的登记），实际 %d: %+v", len(execs), execs)
	}
	for _, e := range execs {
		if strings.Contains(e.Query, "should_not_run") {
			t.Fatalf("已应用的迁移 20261201_a 不应再执行: %s", e.Query)
		}
	}
	if !strings.Contains(execs[0].Query, `CREATE TABLE IF NOT EXISTS "orm_schema_migrations"`) {
		t.Fatalf("应先确保历史表存在，实际第一条: %s", execs[0].Query)
	}
	if execs[1].Query != `ALTER TABLE "users" ADD COLUMN "email" TEXT` {
		t.Fatalf("第 2 条应为 b 的 Up 语句，实际: %s", execs[1].Query)
	}
	wantInsert := `INSERT INTO "orm_schema_migrations" ("version", "name", "applied_at") VALUES (?, ?, ?)`
	if execs[2].Query != wantInsert {
		t.Fatalf("第 3 条应为登记 b，实际: %s", execs[2].Query)
	}
	assertArgs(t, execs[2].Args[:2], []any{"20261202_b", "加列"})
	atB, ok := execs[2].Args[2].(string)
	if !ok {
		t.Fatalf("applied_at 应写入 RFC3339Nano 文本，实际类型 %T", execs[2].Args[2])
	}
	if _, err := time.Parse(time.RFC3339Nano, atB); err != nil {
		t.Fatalf("applied_at 文本不是合法 RFC3339Nano: %q (%v)", atB, err)
	}
	if execs[3].Query != "UPDATE users SET email = ? WHERE email IS NULL" {
		t.Fatalf("第 4 条应为 UpFunc 内的语句，实际: %s", execs[3].Query)
	}
	if execs[4].Query != wantInsert {
		t.Fatalf("第 5 条应为登记 c，实际: %s", execs[4].Query)
	}
	assertArgs(t, execs[4].Args[:2], []any{"20261203_c", "回填"})
}

func TestMigrateFailureRollsBackAndStops(t *testing.T) {
	ctx := context.Background()
	base := newPlanMockDB(t, SQLite)
	hook := &testHook{}
	db := base.WithHooks(hook)
	// 不注册历史查询 → 默认空结果集（没有已应用版本）

	boom := errors.New("boom")
	ms := []Migration{
		{
			Version: "20261210_fail",
			Name:    "会失败",
			Up:      []string{`CREATE TABLE "tmp_x" ("id" INTEGER)`},
			UpFunc: func(ctx context.Context, tx *DB) error {
				if _, err := RawExec(ctx, tx, "UPDATE users SET x = ?", 1); err != nil {
					return err
				}
				return boom
			},
		},
		{Version: "20261211_after", Up: []string{`CREATE TABLE "after_tbl" ("id" INTEGER)`}},
	}
	err := Migrate(ctx, db, ms...)
	if err == nil {
		t.Fatal("UpFunc 失败时 Migrate 应返回错误")
	}
	if !errors.Is(err, boom) {
		t.Fatalf("错误应可解包到原始 boom，实际: %v", err)
	}
	for _, frag := range []string{"20261210_fail", "会失败"} {
		if !strings.Contains(err.Error(), frag) {
			t.Fatalf("错误信息应含 %q，实际: %v", frag, err)
		}
	}
	execs := execQueries(hook)
	sawTmpX, sawUpdate := false, false
	for _, e := range execs {
		if strings.Contains(e.Query, `INSERT INTO "orm_schema_migrations"`) {
			t.Fatalf("失败的迁移不应写入历史表: %s", e.Query)
		}
		if strings.Contains(e.Query, "after_tbl") {
			t.Fatalf("前一条失败后不应继续执行后续版本: %s", e.Query)
		}
		if strings.Contains(e.Query, `"tmp_x"`) {
			sawTmpX = true
		}
		if strings.Contains(e.Query, "UPDATE users SET x") {
			sawUpdate = true
		}
	}
	if !sawTmpX || !sawUpdate {
		t.Fatalf("失败前已执行的语句应被记录（tmp_x=%v update=%v），实际: %+v", sawTmpX, sawUpdate, execs)
	}
}

func TestMigratePGPlaceholders(t *testing.T) {
	ctx := context.Background()
	base := newPlanMockDB(t, PG)
	hook := &testHook{}
	db := base.WithHooks(hook)
	err := Migrate(ctx, db, Migration{
		Version: "20261220_pg",
		Name:    "pg",
		Up:      []string{`CREATE TABLE "pg_only" ("id" BIGINT)`},
	})
	if err != nil {
		t.Fatalf("Migrate(PG) 失败: %v", err)
	}
	execs := execQueries(hook)
	wantInsert := `INSERT INTO "orm_schema_migrations" ("version", "name", "applied_at") VALUES ($1, $2, $3)`
	found := false
	for _, e := range execs {
		if e.Query == wantInsert {
			found = true
			assertArgs(t, e.Args[:2], []any{"20261220_pg", "pg"})
		}
	}
	if !found {
		t.Fatalf("PG 登记语句应使用 $1/$2/$3 占位，实际: %+v", execs)
	}
}

func TestAppliedMigrations(t *testing.T) {
	ctx := context.Background()
	base := newPlanMockDB(t, SQLite)
	hook := &testHook{}
	db := base.WithHooks(hook)
	registerPlanRows(t,
		`FROM "orm_schema_migrations" ORDER BY "version"`,
		[]string{"version", "name", "applied_at"},
		[][]driver.Value{
			{"20261201_a", "建表", "2026-12-01T08:00:00.5Z"},
			{"20261202_b", "", "2026-12-02T09:30:00Z"},
			{"20261203_c", "坏时间", "not-a-timestamp"},
		})

	got, err := AppliedMigrations(ctx, db)
	if err != nil {
		t.Fatalf("AppliedMigrations 失败: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("应返回 3 条历史记录，实际 %d: %+v", len(got), got)
	}
	if got[0].Version != "20261201_a" || got[0].Name != "建表" {
		t.Fatalf("第 1 条记录错误: %+v", got[0])
	}
	wantT := time.Date(2026, 12, 1, 8, 0, 0, 500000000, time.UTC)
	if !got[0].AppliedAt.Equal(wantT) {
		t.Fatalf("AppliedAt 解析错误: 期望 %v，实际 %v", wantT, got[0].AppliedAt)
	}
	if got[1].AppliedAt.IsZero() || got[1].Name != "" {
		t.Fatalf("第 2 条记录错误: %+v", got[1])
	}
	if !got[2].AppliedAt.IsZero() {
		t.Fatalf("非法时间文本应回落为零值，实际: %v", got[2].AppliedAt)
	}
	// 先确保历史表存在再查询
	first := ""
	if len(hook.events) > 0 {
		first = hook.events[0].Query
	}
	if !strings.Contains(first, `CREATE TABLE IF NOT EXISTS "orm_schema_migrations"`) {
		t.Fatalf("AppliedMigrations 应先确保历史表存在，实际第一条: %s", first)
	}
}
