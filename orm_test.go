package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- 测试用模型 ----

type User struct {
	Id   int64  `db:"id,pk,autoincrement"`
	Name string `db:"name"`
	Age  int    `db:"age"`
}

func (User) TableName() string { return "users" }

// ---- 纯 Go mock driver：零依赖，用于验证真实结构体扫描 + 记录生成的 SQL ----

var (
	// recMu 保护下面两个记录变量。mock 的 stmt 是**每次调用现造**的，而
	// TestScanPlanConcurrent 这类用例会 8 个 goroutine × N 轮并发查询 ——
	// 无锁写 string 在 Go 里是数据竞态（两字 string 甚至可能撕裂成非法指针），
	// 任何一句 `recQuery` 的读取都可能读到半个值。测试本身没报是因为它们
	// 只在主 goroutine 里读，但一次 `-race` 就会把它炸出来。
	recMu    sync.Mutex
	recQuery string
	recArgs  []any
)

// recordSQL 记录一次执行的 SQL 与参数（并发安全）。
func recordSQL(query string, args []driver.Value) {
	recMu.Lock()
	defer recMu.Unlock()
	recQuery, recArgs = query, valuesToAny(args)
}

func init() { sql.Register("ormmock", mockDriver{}) }

type mockDriver struct{}

func (mockDriver) Open(dsn string) (driver.Conn, error) { return &mockConn{}, nil }

type mockConn struct{}

func (c *mockConn) Prepare(query string) (driver.Stmt, error) { return &mockStmt{query: query}, nil }
func (c *mockConn) Close() error                              { return nil }
func (c *mockConn) Begin() (driver.Tx, error)                 { return &mockTx{}, nil }

type mockTx struct{}

func (t *mockTx) Commit() error   { return nil }
func (t *mockTx) Rollback() error { return nil }

type mockStmt struct{ query string }

func (s *mockStmt) Close() error  { return nil }
func (s *mockStmt) NumInput() int { return -1 }
func (s *mockStmt) Exec(args []driver.Value) (driver.Result, error) {
	recordSQL(s.query, args)
	return mockResult{}, nil
}
func (s *mockStmt) Query(args []driver.Value) (driver.Rows, error) {
	recordSQL(s.query, args)
	return mockRowsFor(s.query), nil
}

func valuesToAny(vs []driver.Value) []any {
	out := make([]any, len(vs))
	for i, v := range vs {
		out[i] = v
	}
	return out
}

type mockResult struct{}

func (mockResult) LastInsertId() (int64, error) { return 1, nil }
func (mockResult) RowsAffected() (int64, error) { return 1, nil }

type mockRows struct {
	cols []string
	data [][]driver.Value
	pos  int
}

func (r *mockRows) Columns() []string { return r.cols }
func (r *mockRows) Close() error      { return nil }
func (r *mockRows) Next(dest []driver.Value) error {
	if r.pos >= len(r.data) {
		return io.EOF
	}
	for i, v := range r.data[r.pos] {
		dest[i] = v
	}
	r.pos++
	return nil
}

var mockRegistry = map[string]*mockRows{}

// mockFactories 与 mockRegistry 的区别：注册的是「每次查询现造一份」的工厂。
//
// mockRegistry 复用同一个 *mockRows 实例，而 mockRows.Next 会推进内部 pos，
// 所以同一个实例第二次被查询就直接 EOF —— 单次断言够用，循环里（基准测试）不行。
// 工厂先于 registry 匹配，现有用例不受影响。
var mockFactories = map[string]func() driver.Rows{}

// mockRowsFor 按「子串命中」把查询路由到注册的假结果集。
//
// 命中规则刻意做成**确定性**的：候选键里最长的优先，等长再比字典序。
// 原因是 mockRegistry / mockFactories 是包级 map，而 `range` 的遍历顺序随机，
// 一旦两个键同时命中同一句 SQL，返回哪份结果就变成掷硬币 ——
// 典型是 raw_test.go 遗留的 "COUNT(*)" 与分组用例的 "GROUP BY" 同时命中
// `SELECT COUNT(*) FROM (SELECT ... GROUP BY ...) "_t"`，前者只有 1 列，
// 会让列表扫描报 `expected 2 destination arguments in Scan, not 1`。
// 最长键优先同时符合直觉：注册得越具体的键越应该赢。
func mockRowsFor(query string) driver.Rows {
	// 注册工厂最优先：允许用例用更具体的键覆盖下面的内置 RETURNING 兜底
	// （比如构造「返回行数少于 VALUES 元组数」的错位场景）。
	if f, ok := longestMatch(query, mockFactories); ok {
		return f()
	}
	// RETURNING（PG/SQLite 回填路径）：按 VALUES 元组数量返回连续 id（每次查询从 1 起）。
	// 单行回填用例拿到 1，与历史行为一致；多行 RETURNING（BatchUpsert 回填）拿到 N 行 ——
	// 框架会校验「返回行数 == VALUES 元组数」并按行序对齐回写。
	// 计数要截到冲突处理子句为止：ON CONFLICT ("id") 的括号不是值元组。
	if strings.Contains(strings.ToUpper(query), "RETURNING") {
		n := 1
		if i := strings.Index(query, "VALUES "); i >= 0 {
			upper := strings.ToUpper(query)
			seg := query[i:]
			cut := len(seg)
			if j := strings.Index(upper[i:], " ON CONFLICT"); j >= 0 && j < cut {
				cut = j
			}
			if j := strings.Index(upper[i:], " ON DUPLICATE"); j >= 0 && j < cut {
				cut = j
			}
			n = strings.Count(seg[:cut], "(")
			if n < 1 {
				n = 1
			}
		}
		data := make([][]driver.Value, 0, n)
		for j := 0; j < n; j++ {
			data = append(data, []driver.Value{driver.Value(int64(j + 1))})
		}
		return &mockRows{cols: []string{"id"}, data: data}
	}
	if v, ok := longestMatch2(query, mockRegistry); ok {
		return v
	}
	return &mockRows{}
}

// longestMatch 在 map 里挑出「是 query 子串且最长」的键，返回其取值；
// 无命中返回 false。等长时按字典序取小的，保证结果与 map 遍历顺序无关。
func longestMatch(query string, m map[string]func() driver.Rows) (func() driver.Rows, bool) {
	var bestKey string
	var best func() driver.Rows
	for k, v := range m {
		if !strings.Contains(query, k) {
			continue
		}
		if best == nil || len(k) > len(bestKey) || (len(k) == len(bestKey) && k < bestKey) {
			bestKey, best = k, v
		}
	}
	return best, best != nil
}

// longestMatch2 是 longestMatch 的「值不是工厂函数」版本（mockRegistry 存的是结果集实例）。
func longestMatch2(query string, m map[string]*mockRows) (*mockRows, bool) {
	var bestKey string
	var best *mockRows
	for k, v := range m {
		if !strings.Contains(query, k) {
			continue
		}
		if best == nil || len(k) > len(bestKey) || (len(k) == len(bestKey) && k < bestKey) {
			bestKey, best = k, v
		}
	}
	return best, best != nil
}

func newMockDB(t *testing.T) *DB {
	t.Helper()
	return newMockDBFor(t)
}

// newMockDBFor 与 newMockDB 同义，只是接受 testing.TB —— 基准测试拿到的是 *testing.B。
func newMockDBFor(tb testing.TB) *DB {
	tb.Helper()
	sqlDB, err := sql.Open("ormmock", "")
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { sqlDB.Close() })
	return NewDB(sqlDB, SQLite)
}

type testHook struct {
	events []HookEvent
}

func (h *testHook) On(event HookEvent) {
	h.events = append(h.events, event)
}

func TestOpenConfigStruct(t *testing.T) {
	db, err := Open(Config{Driver: "ormmock", DSN: ""})
	if err != nil {
		t.Fatalf("Open(Config) 返回错误: %v", err)
	}
	if db == nil {
		t.Fatal("Open(Config) 返回 nil DB")
	}
	if db.prefix != "" {
		t.Fatalf("Open(Config) 默认前缀应为空，实际 %q", db.prefix)
	}
	if db.dialect != PG {
		t.Fatalf("Open(Config) 未知驱动应回退到 PG，实际 %v", db.dialect)
	}
	if err := db.exec.(*sql.DB).Close(); err != nil {
		t.Fatalf("关闭 DB 错误: %v", err)
	}
}

func TestHooksConfigAndLifecycle(t *testing.T) {
	hook := &testHook{}
	db, err := Open(Config{Driver: "ormmock", Hooks: []Hook{hook}})
	if err != nil {
		t.Fatalf("Open(Config{Hooks}) 返回错误: %v", err)
	}
	if err := Insert(context.Background(), db, &User{Name: "alice", Age: 30}); err != nil {
		t.Fatalf("Insert 触发 hook 失败: %v", err)
	}
	if len(hook.events) < 2 {
		t.Fatalf("期望至少触发 before/after 两个 hook 事件，实际 %d", len(hook.events))
	}
	seenBefore, seenAfter := false, false
	for _, e := range hook.events {
		if e.Kind == HookKindExec && e.Phase == HookPhaseBefore {
			seenBefore = true
		}
		if e.Kind == HookKindExec && e.Phase == HookPhaseAfter {
			seenAfter = true
		}
	}
	if !seenBefore || !seenAfter {
		t.Fatalf("hook 生命周期不完整: %+v", hook.events)
	}
	if err := db.exec.(*sql.DB).Close(); err != nil {
		t.Fatalf("关闭 DB 错误: %v", err)
	}
}

func TestOpenConfigPool(t *testing.T) {
	db, err := Open(Config{
		Driver:          "ormmock",
		MaxOpenConns:    5,
		MaxIdleConns:    2,
		ConnMaxLifetime: time.Minute,
		ConnMaxIdleTime: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("Open(Config) 返回错误: %v", err)
	}
	defer db.SQL().Close()

	if got := db.SQL(); got == nil {
		t.Fatal("SQL() 应返回底层 *sql.DB")
	} else if got.Stats().MaxOpenConnections != 5 {
		t.Fatalf("MaxOpenConns 应为 5，实际 %d", got.Stats().MaxOpenConnections)
	}
}

func TestSQLAccessorNil(t *testing.T) {
	// 底层执行器不是 *sql.DB 时，SQL() 应返回 nil。
	db := NewDB(stubExecutor{}, SQLite)
	if db.SQL() != nil {
		t.Fatal("非 *sql.DB 底层时 SQL() 应返回 nil")
	}
}

type stubExecutor struct{}

func (stubExecutor) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return nil, fmt.Errorf("stub")
}
func (stubExecutor) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return nil
}
func (stubExecutor) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return nil, fmt.Errorf("stub")
}

// ---- 测试用例 ----

func TestQueryBuildBasic(t *testing.T) {
	q := NewQuery[User]().
		WithDialect(SQLite).
		Select("name", "age").
		Eq(Col(func(u *User) *int { return &u.Age }), 18).
		Like(Col[User](func(u *User) *string { return &u.Name }), "a").
		OrderBy(Col[User](func(u *User) *string { return &u.Name }), true).
		Limit(10).Offset(20)

	sqlStr, args := q.Build()
	if !strings.Contains(sqlStr, `SELECT "name", "age" FROM "users"`) {
		t.Fatalf("select/table 错误: %s", sqlStr)
	}
	if !strings.Contains(sqlStr, `"age" = ?`) || !strings.Contains(sqlStr, `"name" LIKE ?`) {
		t.Fatalf("where 错误: %s", sqlStr)
	}
	if !strings.Contains(sqlStr, `ORDER BY "name" ASC`) {
		t.Fatalf("order 错误: %s", sqlStr)
	}
	if !strings.Contains(sqlStr, "LIMIT 10 OFFSET 20") {
		t.Fatalf("limit/offset 错误: %s", sqlStr)
	}
	if len(args) != 2 {
		t.Fatalf("args 数量应为 2，实际 %d: %v", len(args), args)
	}
}

func TestQueryLikeFamily(t *testing.T) {
	name := Col[User](func(u *User) *string { return &u.Name })
	cases := []struct {
		name string
		q    *Query[User]
		want string // 期望的占位参数值
		frag string // SQL 中期望出现的片段
	}{
		{"Like", NewQuery[User]().WithDialect(SQLite).Like(name, "a"), "%a%", `"name" LIKE ?`},
		{"LikeRight", NewQuery[User]().WithDialect(SQLite).LikeRight(name, "a"), "a%", `"name" LIKE ?`},
		{"LikeLeft", NewQuery[User]().WithDialect(SQLite).LikeLeft(name, "a"), "%a", `"name" LIKE ?`},
		{"NotLike", NewQuery[User]().WithDialect(SQLite).NotLike(name, "a"), "%a%", `"name" NOT LIKE ?`},
		{"NotLikeRight", NewQuery[User]().WithDialect(SQLite).NotLikeRight(name, "a"), "a%", `"name" NOT LIKE ?`},
		{"NotLikeLeft", NewQuery[User]().WithDialect(SQLite).NotLikeLeft(name, "a"), "%a", `"name" NOT LIKE ?`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sqlStr, args := c.q.Build()
			if !strings.Contains(sqlStr, c.frag) {
				t.Fatalf("%s SQL 期望含 %q，实际: %s", c.name, c.frag, sqlStr)
			}
			if len(args) != 1 || args[0] != c.want {
				t.Fatalf("%s 占位值期望 %q，实际 %v", c.name, c.want, args)
			}
		})
	}
}

func TestQueryBuildOrAndGroupBy(t *testing.T) {
	q := NewQuery[User]().
		WithDialect(PG).
		Eq(Col[User](func(u *User) *string { return &u.Name }), "a").
		Or().
		Eq(Col[User](func(u *User) *string { return &u.Name }), "b").
		Gt(Col[User](func(u *User) *int { return &u.Age }), 30).
		IsNull(Col[User](func(u *User) *string { return &u.Name })).
		NotIn(Col[User](func(u *User) *int { return &u.Age }), []any{1, 2, 3}).
		GroupBy(Col[User](func(u *User) *string { return &u.Name })).
		Having(Col[User](func(u *User) *int { return &u.Age }), ">", 18)

	sqlStr, _ := q.Build()
	if !strings.Contains(sqlStr, `("name" = $1 OR "name" = $2)`) {
		t.Fatalf("OR 组错误: %s", sqlStr)
	}
	if !strings.Contains(sqlStr, `"name" IS NULL`) {
		t.Fatalf("IS NULL 错误: %s", sqlStr)
	}
	if !strings.Contains(sqlStr, `"age" NOT IN ($4, $5, $6)`) {
		t.Fatalf("NOT IN 错误: %s", sqlStr)
	}
	if !strings.Contains(sqlStr, `GROUP BY "name"`) {
		t.Fatalf("GROUP BY 错误: %s", sqlStr)
	}
	if !strings.Contains(sqlStr, `HAVING "age" > $7`) {
		t.Fatalf("HAVING 错误: %s", sqlStr)
	}
}

func TestCRUDSQL(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)

	_ = Insert(ctx, db, &User{Name: "alice", Age: 30})
	if !strings.Contains(recQuery, `INSERT INTO "users" ("name", "age") VALUES (?, ?)`) {
		t.Fatalf("Insert SQL 错误: %s", recQuery)
	}

	_ = UpdateById(ctx, db, &User{Id: 1, Name: "bob", Age: 25})
	if !strings.Contains(recQuery, `UPDATE "users" SET "name" = ?, "age" = ? WHERE "id" = ?`) {
		t.Fatalf("UpdateById SQL 错误: %s", recQuery)
	}

	_ = DeleteById[User](ctx, db, 1)
	if !strings.Contains(recQuery, `DELETE FROM "users" WHERE "id" = ?`) {
		t.Fatalf("DeleteById SQL 错误: %s", recQuery)
	}

	err := Delete[User](ctx, db, NewQuery[User]())
	if err == nil {
		t.Fatalf("Delete 无条件未报错，存在全表删除风险")
	}

	_, _ = SelectById[User](ctx, db, 1)
	if !strings.Contains(recQuery, `SELECT * FROM "users" WHERE "id" = ?`) {
		t.Fatalf("SelectById SQL 错误: %s", recQuery)
	}

	_, _ = Count[User](ctx, db, NewQuery[User]().
		Gt(Col[User](func(u *User) *int { return &u.Age }), 18))
	if !strings.Contains(recQuery, `SELECT COUNT(*) FROM "users" WHERE "age" > ?`) {
		t.Fatalf("Count SQL 错误: %s", recQuery)
	}

	pr, err := Page[User](ctx, db, NewQuery[User](), 2, 15)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(recQuery, "LIMIT 15 OFFSET 15") {
		t.Fatalf("Page SQL 错误: %s", recQuery)
	}
	if pr.Page != 2 || pr.Size != 15 {
		t.Fatalf("Page 元信息错误: %+v", pr)
	}
}

func TestComputePageMeta(t *testing.T) {
	cases := []struct {
		page, size  int
		total       int64
		wantPages   int
		wantHasNext bool
		wantHasPrev bool
	}{
		{1, 10, 0, 0, false, false}, // 无数据
		{1, 10, 5, 1, false, false}, // 不足一页
		{1, 10, 25, 3, true, false}, // 第一页，有下一页
		{2, 10, 25, 3, true, true},  // 中间页
		{3, 10, 25, 3, false, true}, // 最后一页
		{5, 10, 25, 3, false, true}, // 越界页，归正后仍无下一页
	}
	for _, c := range cases {
		pages, hasNext, hasPrev := computePageMeta(c.page, c.size, c.total)
		if pages != c.wantPages || hasNext != c.wantHasNext || hasPrev != c.wantHasPrev {
			t.Fatalf("computePageMeta(%d,%d,%d) = (%d,%v,%v)，期望 (%d,%v,%v)",
				c.page, c.size, c.total, pages, hasNext, hasPrev, c.wantPages, c.wantHasNext, c.wantHasPrev)
		}
	}
}

func TestRepoBinding(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)

	// 创建仓储句柄
	repo := NewRepo[User](db)
	if repo.DB() != db {
		t.Fatal("Repo.DB() 应返回底层 *DB")
	}

	// SelectById 通过 Repo 调用，SQL 与直接使用一致
	_, _ = repo.SelectById(ctx, 1)
	if !strings.Contains(recQuery, `SELECT * FROM "users" WHERE "id" = ?`) {
		t.Fatalf("Repo.SelectById SQL 错误: %s", recQuery)
	}

	// Page 通过 Repo 调用
	pr, err := repo.Page(ctx, NewQuery[User](), 2, 15)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(recQuery, `FROM "users" LIMIT 15 OFFSET 15`) {
		t.Fatalf("Repo.Page SQL 错误: %s", recQuery)
	}
	if pr.Page != 2 || pr.Size != 15 {
		t.Fatalf("Repo.Page 元信息错误: %+v", pr)
	}

	// Count 通过 Repo 调用
	_, _ = repo.Count(ctx, NewQuery[User]().Gt(Col[User](func(u *User) *int { return &u.Age }), 18))
	if !strings.Contains(recQuery, `SELECT COUNT(*) FROM "users" WHERE "age" > ?`) {
		t.Fatalf("Repo.Count SQL 错误: %s", recQuery)
	}

	// Transaction 回调内也应拿到绑定 T 的 Repo，且 SQL 正常
	mockRegistry["users"] = &mockRows{
		cols: []string{"id", "name", "age"},
		data: [][]driver.Value{{int64(1), "alice", int64(30)}},
	}
	err = repo.Transaction(ctx, func(tx *Repo[User]) error {
		_, e := tx.SelectById(ctx, 1)
		return e
	})
	if err != nil {
		t.Fatalf("Repo.Transaction 失败: %v", err)
	}
	if !strings.Contains(recQuery, `SELECT * FROM "users" WHERE "id" = ?`) {
		t.Fatalf("Repo.Transaction 内 SQL 错误: %s", recQuery)
	}
}

func TestScanRealRows(t *testing.T) {
	mockRegistry["users"] = &mockRows{
		cols: []string{"id", "name", "age"},
		data: [][]driver.Value{{int64(1), "alice", int64(30)}},
	}
	db := newMockDB(t)

	u, err := SelectById[User](context.Background(), db, 1)
	if err != nil {
		t.Fatalf("SelectById 失败: %v", err)
	}
	if u.Id != 1 || u.Name != "alice" || u.Age != 30 {
		t.Fatalf("扫描结果错误: %+v", *u)
	}
}
