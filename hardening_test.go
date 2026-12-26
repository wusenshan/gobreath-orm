package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// ---- 批量主键 API 自动分片 ----

type captureHook struct {
	mu        sync.Mutex
	queries   []string
	argCounts []int
}

func (h *captureHook) On(e HookEvent) {
	if e.Phase != HookPhaseBefore {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.queries = append(h.queries, e.Query)
	h.argCounts = append(h.argCounts, len(e.Args))
}

type chunkPK struct {
	TenantID int64  `db:"tenant_id,pk"`
	ID       int64  `db:"id,pk"`
	Name     string `db:"name"`
}

func (chunkPK) TableName() string { return "chunk_pks" }

func TestChunkSizeWithFixedParams(t *testing.T) {
	cases := []struct {
		d     Dialect
		fixed int
		per   int
		want  int
	}{
		{SQLite, 0, 1, 32758},
		{SQLite, 1, 1, 32757},
		{SQLite, 1, 2, 16378},
		{PG, 0, 2, 32763},
		{MySQL, 3, 3, 21841},
		{SQLite, 0, 100000, 1},
	}
	for _, c := range cases {
		if got := chunkSizeWithFixedParams(c.d, c.fixed, c.per); got != c.want {
			t.Errorf("chunkSizeWithFixedParams(fixed=%d, per=%d) = %d, want %d",
				c.fixed, c.per, got, c.want)
		}
	}
}

// TestBatchKeyAPIsAutoChunk 用 SQLite 最小上限（32766-8=32758）构造 32759 个主键，
// 验证所有批量主键 API 都切成 2 条语句、且每条语句的参数数不超过上限。
func TestBatchKeyAPIsAutoChunk(t *testing.T) {
	ctx := context.Background()
	const n = 32759
	ids := make([]any, n)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	cases := []struct {
		name       string
		wantCounts []int
		run        func(*DB) error
	}{
		{"SelectByIds", []int{32758, 1}, func(db *DB) error {
			_, err := SelectByIds[User](ctx, db, ids...)
			return err
		}},
		{"DeleteByIds", []int{32757, 2}, func(db *DB) error {
			_, err := DeleteByIds[User](ctx, db, ids...)
			return err
		}},
		{"ForceDeleteByIds", []int{32758, 1}, func(db *DB) error {
			_, err := ForceDeleteByIds[User](ctx, db, ids...)
			return err
		}},
		{"UpdateByIdsSets", []int{32758, 3}, func(db *DB) error {
			_, err := UpdateByIdsSets[User](ctx, db, ids, map[string]any{"name": "x"})
			return err
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := &captureHook{}
			db := newMockDB(t).WithHooks(h)
			if err := c.run(db); err != nil {
				t.Fatalf("%s 出错: %v", c.name, err)
			}
			if !reflect.DeepEqual(h.argCounts, c.wantCounts) {
				t.Fatalf("%s 分片参数数与预期不符\n want: %v\n  got: %v", c.name, c.wantCounts, h.argCounts)
			}
			if len(h.queries) != 2 {
				t.Fatalf("%s 应生成 2 条语句，实际 %d 条", c.name, len(h.queries))
			}
			for _, q := range h.queries {
				if !strings.Contains(q, " IN (") || strings.Contains(q, "IN ()") {
					t.Fatalf("%s 生成了非法 IN 条件: %s", c.name, q)
				}
			}
		})
	}
}

// TestCompoundKeyAPIsAutoChunk 验证复合主键（每元组 2 个占位符）的批量 API 分片。
func TestCompoundKeyAPIsAutoChunk(t *testing.T) {
	ctx := context.Background()
	const n = 16380 // 32758/2 = 16379 每片，+1 触发两片
	keys := make([][]any, n)
	for i := range keys {
		keys[i] = []any{int64(1), int64(i + 1)}
	}
	cases := []struct {
		name       string
		wantCounts []int
		run        func(*DB) error
	}{
		{"SelectByKeys", []int{32758, 2}, func(db *DB) error {
			_, err := SelectByKeys[chunkPK](ctx, db, keys...)
			return err
		}},
		{"DeleteByKeys", []int{32758, 2}, func(db *DB) error {
			_, err := DeleteByKeys[chunkPK](ctx, db, keys...)
			return err
		}},
		{"ForceDeleteByKeys", []int{32758, 2}, func(db *DB) error {
			_, err := ForceDeleteByKeys[chunkPK](ctx, db, keys...)
			return err
		}},
		{"UpdateByKeysSets", []int{32757, 5}, func(db *DB) error {
			_, err := UpdateByKeysSets[chunkPK](ctx, db, keys, map[string]any{"name": "x"})
			return err
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := &captureHook{}
			db := newMockDB(t).WithHooks(h)
			if err := c.run(db); err != nil {
				t.Fatalf("%s 出错: %v", c.name, err)
			}
			if !reflect.DeepEqual(h.argCounts, c.wantCounts) {
				t.Fatalf("%s 分片参数数与预期不符\n want: %v\n  got: %v", c.name, c.wantCounts, h.argCounts)
			}
		})
	}
}

// ---- 事务 TxOptions 与嵌套 SAVEPOINT ----

type txMockState struct {
	mu    sync.Mutex
	stmts []string
	opts  []driver.TxOptions
}

func (s *txMockState) record(q string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stmts = append(s.stmts, q)
}

func (s *txMockState) snapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.stmts...)
}

var txMockStates = struct {
	mu sync.Mutex
	m  map[string]*txMockState
}{m: map[string]*txMockState{}}

func init() { sql.Register("ormtxmock", txMockDriver{}) }

type txMockDriver struct{}

func (txMockDriver) Open(dsn string) (driver.Conn, error) {
	txMockStates.mu.Lock()
	s := txMockStates.m[dsn]
	txMockStates.mu.Unlock()
	if s == nil {
		return nil, fmt.Errorf("orm: 未注册的 txMock dsn %q", dsn)
	}
	return &txMockConn{state: s}, nil
}

type txMockConn struct{ state *txMockState }

func (c *txMockConn) Prepare(q string) (driver.Stmt, error) {
	return &txMockStmt{query: q, state: c.state}, nil
}
func (c *txMockConn) Close() error { return nil }
func (c *txMockConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}
func (c *txMockConn) BeginTx(_ context.Context, opts driver.TxOptions) (driver.Tx, error) {
	c.state.mu.Lock()
	c.state.opts = append(c.state.opts, opts)
	c.state.mu.Unlock()
	c.state.record("BEGIN")
	return &txMockTx{state: c.state}, nil
}
func (c *txMockConn) ExecContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Result, error) {
	c.state.record(q)
	return driver.RowsAffected(1), nil
}
func (c *txMockConn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	c.state.record(q)
	return &mockRows{}, nil
}

type txMockTx struct{ state *txMockState }

func (t *txMockTx) Commit() error   { t.state.record("COMMIT"); return nil }
func (t *txMockTx) Rollback() error { t.state.record("ROLLBACK"); return nil }

type txMockStmt struct {
	query string
	state *txMockState
}

func (s *txMockStmt) Close() error  { return nil }
func (s *txMockStmt) NumInput() int { return -1 }
func (s *txMockStmt) Exec(_ []driver.Value) (driver.Result, error) {
	s.state.record(s.query)
	return driver.RowsAffected(1), nil
}
func (s *txMockStmt) Query(_ []driver.Value) (driver.Rows, error) {
	s.state.record(s.query)
	return &mockRows{}, nil
}

func newTxMockDB(t *testing.T) (*DB, *txMockState) {
	t.Helper()
	dsn := t.Name()
	st := &txMockState{}
	txMockStates.mu.Lock()
	txMockStates.m[dsn] = st
	txMockStates.mu.Unlock()
	t.Cleanup(func() {
		txMockStates.mu.Lock()
		delete(txMockStates.m, dsn)
		txMockStates.mu.Unlock()
	})
	sqlDB, err := sql.Open("ormtxmock", dsn)
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { sqlDB.Close() })
	return NewDB(sqlDB, SQLite), st
}

func TestTransactionWithOptions(t *testing.T) {
	ctx := context.Background()
	db, st := newTxMockDB(t)
	opts := &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true}
	err := db.TransactionWithOptions(ctx, opts, func(tx *DB) error {
		_, e := RawExec(ctx, tx, "SELECT 1")
		return e
	})
	if err != nil {
		t.Fatalf("TransactionWithOptions 失败: %v", err)
	}
	if len(st.opts) != 1 || st.opts[0].Isolation != driver.IsolationLevel(sql.LevelSerializable) || !st.opts[0].ReadOnly {
		t.Fatalf("BeginTx 未收到 TxOptions: %+v", st.opts)
	}
	stmts := st.snapshot()
	if stmts[0] != "BEGIN" || stmts[len(stmts)-1] != "COMMIT" {
		t.Fatalf("事务起止语句不符: %v", stmts)
	}
}

func TestNestedTransactionSavepoint(t *testing.T) {
	ctx := context.Background()
	t.Run("commit", func(t *testing.T) {
		db, st := newTxMockDB(t)
		err := db.Transaction(ctx, func(tx *DB) error {
			return tx.Transaction(ctx, func(inner *DB) error {
				_, e := RawExec(ctx, inner, "SELECT 1")
				return e
			})
		})
		if err != nil {
			t.Fatalf("嵌套事务失败: %v", err)
		}
		stmts := st.snapshot()
		if countPrefix(stmts, "SAVEPOINT ") != 1 || countPrefix(stmts, "RELEASE SAVEPOINT ") != 1 || countPrefix(stmts, "ROLLBACK TO SAVEPOINT ") != 0 {
			t.Fatalf("保存点语句不符: %v", stmts)
		}
		if stmts[len(stmts)-1] != "COMMIT" {
			t.Fatalf("最外层未提交: %v", stmts)
		}
	})
	t.Run("rollback inner keeps outer", func(t *testing.T) {
		db, st := newTxMockDB(t)
		sentinel := errors.New("inner fail")
		err := db.Transaction(ctx, func(tx *DB) error {
			innerErr := tx.Transaction(ctx, func(inner *DB) error {
				_, _ = RawExec(ctx, inner, "SELECT 1")
				return sentinel
			})
			if !errors.Is(innerErr, sentinel) {
				t.Fatalf("内层错误未透传: %v", innerErr)
			}
			_, e := RawExec(ctx, tx, "SELECT 2")
			return e
		})
		if err != nil {
			t.Fatalf("外层不应受内层回滚影响: %v", err)
		}
		stmts := st.snapshot()
		if countPrefix(stmts, "ROLLBACK TO SAVEPOINT ") != 1 || countPrefix(stmts, "RELEASE SAVEPOINT ") != 1 {
			t.Fatalf("内层回滚语句不符: %v", stmts)
		}
		if stmts[len(stmts)-1] != "COMMIT" {
			t.Fatalf("外层未提交: %v", stmts)
		}
	})
	t.Run("panic rolls back to savepoint", func(t *testing.T) {
		db, st := newTxMockDB(t)
		err := db.Transaction(ctx, func(tx *DB) error {
			func() {
				defer func() {
					if r := recover(); r != "boom" {
						t.Fatalf("panic 未原样重抛: %v", r)
					}
				}()
				_ = tx.Transaction(ctx, func(inner *DB) error {
					panic("boom")
				})
			}()
			_, e := RawExec(ctx, tx, "SELECT 2")
			return e
		})
		if err != nil {
			t.Fatalf("外层事务失败: %v", err)
		}
		stmts := st.snapshot()
		if countPrefix(stmts, "ROLLBACK TO SAVEPOINT ") != 1 || stmts[len(stmts)-1] != "COMMIT" {
			t.Fatalf("panic 后保存点/外层状态不符: %v", stmts)
		}
	})
	t.Run("nested opts rejected", func(t *testing.T) {
		db, st := newTxMockDB(t)
		err := db.Transaction(ctx, func(tx *DB) error {
			return tx.TransactionWithOptions(ctx, &sql.TxOptions{ReadOnly: true}, func(inner *DB) error {
				return nil
			})
		})
		if err == nil || !strings.Contains(err.Error(), "嵌套事务不支持指定 TxOptions") {
			t.Fatalf("嵌套 opts 应报错，实际: %v", err)
		}
		if countPrefix(st.snapshot(), "SAVEPOINT ") != 0 {
			t.Fatalf("拒绝时不应开保存点: %v", st.snapshot())
		}
	})
	t.Run("repo TransactionWithOptions", func(t *testing.T) {
		db, _ := newTxMockDB(t)
		repo := NewRepo[User](db)
		err := repo.TransactionWithOptions(ctx, &sql.TxOptions{ReadOnly: true}, func(tx *Repo[User]) error {
			_, e := RawExec(ctx, tx.DB(), "SELECT 1")
			return e
		})
		if err != nil {
			t.Fatalf("Repo.TransactionWithOptions 失败: %v", err)
		}
	})
}

func countPrefix(list []string, prefix string) int {
	n := 0
	for _, s := range list {
		if strings.HasPrefix(s, prefix) {
			n++
		}
	}
	return n
}

// ---- 跨表列表达式 ColAs ----

type joinOrder struct {
	ID     int64 `db:"id,pk"`
	UserID int64 `db:"user_id"`
	Total  int   `db:"total"`
}

func (joinOrder) TableName() string { return "orders" }

func TestColAsAcrossDialects(t *testing.T) {
	uid := ColAs[joinOrder]("o", func(o *joinOrder) *int64 { return &o.UserID })
	total := ColAs[joinOrder]("o", func(o *joinOrder) *int { return &o.Total })
	cases := []struct {
		d       Dialect
		wantSQL string
	}{
		{SQLite, `SELECT * FROM "users" "u" LEFT JOIN "orders" "o" ON "o"."user_id" = "u"."id" WHERE "o"."user_id" = ? GROUP BY "o"."user_id" HAVING "o"."total" > ? ORDER BY "o"."total" DESC`},
		{PG, `SELECT * FROM "users" "u" LEFT JOIN "orders" "o" ON "o"."user_id" = "u"."id" WHERE "o"."user_id" = $1 GROUP BY "o"."user_id" HAVING "o"."total" > $2 ORDER BY "o"."total" DESC`},
		{MySQL, "SELECT * FROM `users` `u` LEFT JOIN `orders` `o` ON `o`.`user_id` = `u`.`id` WHERE `o`.`user_id` = ? GROUP BY `o`.`user_id` HAVING `o`.`total` > ? ORDER BY `o`.`total` DESC"},
	}
	for _, c := range cases {
		on := `"o"."user_id" = "u"."id"`
		if c.d == MySQL {
			on = "`o`.`user_id` = `u`.`id`"
		}
		q := NewQuery[User]().WithDialect(c.d).Alias("u").
			LeftJoinAs("orders", "o", on).
			Eq(uid, 7).GroupBy(uid).Having(total, ">", 100).OrderBy(total, false)
		sqlStr, args := q.ToSQL()
		if sqlStr != c.wantSQL {
			t.Fatalf("ColAs SQL 不符\n want: %s\n  got: %s", c.wantSQL, sqlStr)
		}
		if !reflect.DeepEqual(args, []any{7, 100}) {
			t.Fatalf("ColAs 实参不符: %v", args)
		}
	}
}

func TestColAsWithWhereGroupAndTColAs(t *testing.T) {
	uid := TColAs[joinOrder]("o", func(o *joinOrder) *int64 { return &o.UserID })
	q := NewQuery[User]().Alias("u").
		LeftJoinAs("orders", "o", `"o"."user_id" = "u"."id"`).
		Where(func(w *WhereGroup[User]) {
			w.Eq(uid.ColExpr, 1).Or().Gt(uid.ColExpr, 2)
		})
	sqlStr, args := q.ToSQL()
	want := `SELECT * FROM "users" "u" LEFT JOIN "orders" "o" ON "o"."user_id" = "u"."id" WHERE ("o"."user_id" = $1 OR "o"."user_id" > $2)`
	if sqlStr != want {
		t.Fatalf("嵌套分组 + ColAs SQL 不符\n want: %s\n  got: %s", want, sqlStr)
	}
	if !reflect.DeepEqual(args, []any{1, 2}) {
		t.Fatalf("实参不符: %v", args)
	}
}

func TestColAsRejectsBadAlias(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("非法别名应 panic")
		}
	}()
	ColAs[joinOrder]("o; DROP TABLE users", func(o *joinOrder) *int64 { return &o.UserID })
}

func TestResolveAggColQualified(t *testing.T) {
	total := TColAs[joinOrder]("o", func(o *joinOrder) *int { return &o.Total })
	name, err := resolveAggCol[User](total)
	if err != nil || name != "o.total" {
		t.Fatalf("ColAs 应通过聚合列白名单: name=%q err=%v", name, err)
	}
	// 伪造的 qualified 字符串（不带 Qualified 标记）仍被模型列白名单拦住
	if _, err := resolveAggCol[User](ColExpr{name: "o.total; DROP TABLE users"}); err == nil {
		t.Fatal("伪造的跨表列字符串应被拒绝")
	}
}

func TestColAsSelectAndPluck(t *testing.T) {
	ctx := context.Background()
	h := &captureHook{}
	db := newMockDB(t).WithHooks(h)
	uid := TColAs[joinOrder]("o", func(o *joinOrder) *int64 { return &o.UserID })
	q := NewQuery[User]().Alias("u").
		LeftJoinAs("orders", "o", `"o"."user_id" = "u"."id"`).
		SelectCol(uid.ColExpr)
	sqlStr, args := q.ToSQL()
	want := `SELECT "o"."user_id" FROM "users" "u" LEFT JOIN "orders" "o" ON "o"."user_id" = "u"."id"`
	if sqlStr != want || len(args) != 0 {
		t.Fatalf("SelectCol + ColAs 不符: %s / %v", sqlStr, args)
	}
	// 执行链路也要能跑通（mock 返回空结果集）
	if _, err := SelectList[User](ctx, db, q); err != nil {
		t.Fatalf("SelectList 出错: %v", err)
	}
}
