package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// 本文件专门验证 RawQuery 的扫描器复用：用一个会统计 Rows.Columns() 调用次数的
// 独立驱动，把「每查询一次」这个口径固定住 —— 走 mock 的单例 rows 看不出差别。

const rawsDriverName = "orm_raw_cols"

var rawsColCalls atomic.Int32

func init() { sql.Register(rawsDriverName, rawsDriver{}) }

type rawsDriver struct{}

func (rawsDriver) Open(string) (driver.Conn, error) { return rawsConn{}, nil }

type rawsConn struct{}

func (rawsConn) Prepare(q string) (driver.Stmt, error) { return rawsStmt{query: q}, nil }
func (rawsConn) Close() error                          { return nil }
func (rawsConn) Begin() (driver.Tx, error)             { return rawsTx{}, nil }

type rawsTx struct{}

func (rawsTx) Commit() error   { return nil }
func (rawsTx) Rollback() error { return nil }

type rawsStmt struct{ query string }

func (rawsStmt) Close() error  { return nil }
func (rawsStmt) NumInput() int { return -1 }
func (rawsStmt) Exec([]driver.Value) (driver.Result, error) {
	return driver.RowsAffected(0), nil
}
func (s rawsStmt) Query([]driver.Value) (driver.Rows, error) {
	switch {
	case strings.Contains(s.query, "only_time"):
		return &rawsRows{
			cols: []string{"t"},
			data: [][]driver.Value{
				{time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)},
				{time.Date(2026, 6, 7, 8, 9, 10, 0, time.UTC)},
			},
		}, nil
	case strings.Contains(s.query, "dup_zero"):
		// 0 行 + 重复列名：用于固定「即使没有数据也会校验列签名」这一行为。
		return &rawsRows{cols: []string{"id", "id"}}, nil
	case strings.Contains(s.query, "many"):
		rows := make([][]driver.Value, 0, 30)
		for i := 0; i < 30; i++ {
			rows = append(rows, []driver.Value{int64(i), "x", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
		}
		return &rawsRows{cols: []string{"id", "name", "created_at"}, data: rows}, nil
	}
	return &rawsRows{
		cols: []string{"id", "name", "created_at"},
		data: [][]driver.Value{
			{int64(1), "a", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
			{int64(2), "b", time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)},
			{int64(3), "c", time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)},
		},
	}, nil
}

type rawsRows struct {
	cols []string
	data [][]driver.Value
	pos  int
}

func (r *rawsRows) Columns() []string {
	rawsColCalls.Add(1)
	return r.cols
}
func (r *rawsRows) Close() error { return nil }
func (r *rawsRows) Next(dest []driver.Value) error {
	if r.pos >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.pos])
	r.pos++
	return nil
}

func rawsDB(t *testing.T) *DB {
	t.Helper()
	sqlDB, err := sql.Open(rawsDriverName, "")
	if err != nil {
		t.Fatalf("打开测试驱动失败：%v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return NewDB(sqlDB, SQLite)
}

type rawsRow struct {
	Id        int64     `db:"id"`
	Name      string    `db:"name"`
	CreatedAt time.Time `db:"created_at"`
}

// TestRawQueryBuildsScannerOnce 列信息调用次数不得随行数增长。
//
// 驱动侧看到的基线不是 1 而是 2：`database/sql` 在首次 Next 时会自己调一次
// `rowsi.Columns()` 来分配 lastcols，这一次与我们无关。所以判据是
// 「3 行与 30 行的调用次数相同」—— 改回逐行 newRowScanner 时，30 行会多出 27 次。
func TestRawQueryBuildsScannerOnce(t *testing.T) {
	db := rawsDB(t)
	ctx := context.Background()

	rawsColCalls.Store(0)
	list, err := RawQuery[rawsRow](ctx, db, "SELECT id, name, created_at FROM t")
	if err != nil {
		t.Fatalf("RawQuery 失败：%v", err)
	}
	if len(list) != 3 {
		t.Fatalf("行数 = %d；期望 3", len(list))
	}
	baseline := rawsColCalls.Load()
	if baseline > 2 {
		t.Fatalf("3 行数据就调了 %d 次 Rows.Columns()；期望 2（我们 1 次 + database/sql 首次 Next 1 次）", baseline)
	}
	if list[1].Id != 2 || list[1].Name != "b" || !list[1].CreatedAt.Equal(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("第 2 行映射错误：%+v", list[1])
	}

	rawsColCalls.Store(0)
	many, err := RawQuery[rawsRow](ctx, db, "SELECT id, name, created_at FROM t many")
	if err != nil {
		t.Fatalf("RawQuery（30 行）失败：%v", err)
	}
	if len(many) != 30 {
		t.Fatalf("行数 = %d；期望 30", len(many))
	}
	if got := rawsColCalls.Load(); got != baseline {
		t.Fatalf("行数从 3 增到 30 后，Rows.Columns() 调用从 %d 次变成 %d 次 —— 扫描器仍在按行重建",
			baseline, got)
	}
}

// TestRawQueryScalarTimeIsNotSilentZero time.Time 是结构体但必须走单列 Scan。
// 若误把它交给 scanRows，buildScanPlan 会「每列都映射不到」，静默返回零值时间。
func TestRawQueryScalarTimeIsNotSilentZero(t *testing.T) {
	list, err := RawQuery[time.Time](context.Background(), rawsDB(t), "SELECT only_time")
	if err != nil {
		t.Fatalf("RawQuery[time.Time] 失败：%v", err)
	}
	if len(list) != 2 {
		t.Fatalf("行数 = %d；期望 2", len(list))
	}
	if list[0].IsZero() {
		t.Fatal("time.Time 被静默映射成零值（已误用结构体扫描路径）")
	}
	if !list[0].Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Fatalf("时间值 = %v", list[0])
	}
}

// TestRawQueryZeroRowsStillValidatesColumns 0 行时也会构造扫描器，因此重复列名
// 照样报错。改前是「没有行就永不检查」——同一个 DTO 会因为结果集是否为空而
// 时好时坏，这类「看数据脸色」的报错方式比直接报错更难排查。
func TestRawQueryZeroRowsStillValidatesColumns(t *testing.T) {
	_, err := RawQuery[rawsRow](context.Background(), rawsDB(t), "SELECT dup_zero")
	if err == nil {
		t.Fatal("重复列名应报错")
	}
	if !strings.Contains(err.Error(), "重复出现") {
		t.Fatalf("错误文案 = %v", err)
	}
}
