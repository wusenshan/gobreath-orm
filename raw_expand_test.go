package orm

import (
	"context"
	"database/sql/driver"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// cleanRawDB 返回指定方言、共享 ormmock 驱动、且清空了 mockRegistry 的 *DB。
// 与 rawTestDB 同义，只是可指定方言（PG / MySQL 的占位符与词法规则不同）。
func cleanRawDB(t *testing.T, d Dialect) *DB {
	t.Helper()
	old := mockRegistry
	mockRegistry = map[string]*mockRows{}
	t.Cleanup(func() { mockRegistry = old })
	return NewDB(mustOpenMock(t), d)
}

func expandOK(t *testing.T, d Dialect, query string, args ...any) (string, []any) {
	t.Helper()
	db := NewDB(stubExecutor{}, d)
	gotSQL, gotArgs, err := expandRawArgs(db, query, args)
	if err != nil {
		t.Fatalf("[%T] expandRawArgs 意外失败: %v（SQL=%s）", d, err, query)
	}
	return gotSQL, gotArgs
}

func expandErr(t *testing.T, d Dialect, query string, args ...any) error {
	t.Helper()
	db := NewDB(stubExecutor{}, d)
	_, _, err := expandRawArgs(db, query, args)
	if err == nil {
		t.Fatalf("[%T] 期望报错，实际成功（SQL=%s args=%v）", d, query, args)
	}
	return err
}

// slowValuer 是「底层是切片但实现 driver.Valuer」的实参：不应被展开。
type sliceValuer []int

func (sliceValuer) Value() (driver.Value, error) { return "valuer", nil }

// TestRawExpandQuestionMark 覆盖 `?` 方言（MySQL / SQLite）的展开形态与参数顺序。
func TestRawExpandQuestionMark(t *testing.T) {
	cases := []struct {
		name  string
		query string
		args  []any
		want  string
		wantA []any
	}{
		{
			name:  "IN 括号内",
			query: "SELECT * FROM t WHERE id IN (?) AND age > ?",
			args:  []any{[]int{1, 2, 3}, 18},
			want:  "SELECT * FROM t WHERE id IN (?, ?, ?) AND age > ?",
			wantA: []any{1, 2, 3, 18},
		},
		{
			name:  "IN 括号内带空白",
			query: "SELECT * FROM t WHERE id IN ( ? ) AND age > ?",
			args:  []any{[]string{"a", "b"}, 18},
			want:  "SELECT * FROM t WHERE id IN ( ?, ? ) AND age > ?",
			wantA: []any{"a", "b", 18},
		},
		{
			name:  "IN 不带括号时自动补",
			query: "SELECT * FROM t WHERE id IN ? AND age > ?",
			args:  []any{[]int{1, 2}, 18},
			want:  "SELECT * FROM t WHERE id IN (?, ?) AND age > ?",
			wantA: []any{1, 2, 18},
		},
		{
			name:  "多个切片混合标量",
			query: "SELECT * FROM t WHERE a IN (?) AND b = ? AND c IN (?)",
			args:  []any{[]int{1}, "x", []string{"p", "q"}},
			want:  "SELECT * FROM t WHERE a IN (?) AND b = ? AND c IN (?, ?)",
			wantA: []any{1, "x", "p", "q"},
		},
		{
			name:  "定长数组也展开",
			query: "SELECT * FROM t WHERE id IN (?)",
			args:  []any{[2]int{7, 8}},
			want:  "SELECT * FROM t WHERE id IN (?, ?)",
			wantA: []any{7, 8},
		},
		{
			name:  "空切片在 IN 处改写为恒假谓词",
			query: "SELECT * FROM t WHERE id IN (?) AND age > ?",
			args:  []any{[]int{}, 18},
			want:  "SELECT * FROM t WHERE id IN (NULL) IS TRUE AND age > ?",
			wantA: []any{18},
		},
		{
			name:  "nil 切片且 IN 不带括号",
			query: "SELECT * FROM t WHERE id IN ?",
			args:  []any{[]int(nil)},
			want:  "SELECT * FROM t WHERE id IN (NULL) IS TRUE",
			wantA: []any{},
		},
		{
			name:  "NOT IN 空切片改写为恒真谓词（NOT 被并入改写区间）",
			query: "SELECT * FROM t WHERE id NOT IN (?)",
			args:  []any{[]int{}},
			want:  "SELECT * FROM t WHERE id IN (NULL) IS NOT FALSE",
			wantA: []any{},
		},
		{
			name:  "NOT IN 带空白与大小写同样改写",
			query: "SELECT * FROM t WHERE id not  in ( ? ) AND age = ?",
			args:  []any{[]int{}, 20},
			want:  "SELECT * FROM t WHERE id IN (NULL) IS NOT FALSE AND age = ?",
			wantA: []any{20},
		},
		{
			name:  "字符串与注释里的问号不当作占位符",
			query: "SELECT '?' AS q, \"col?\" FROM t WHERE note = 'it''s ?' AND id IN (?) /* ? */",
			args:  []any{[]int{1, 2}},
			want:  "SELECT '?' AS q, \"col?\" FROM t WHERE note = 'it''s ?' AND id IN (?, ?) /* ? */",
			wantA: []any{1, 2},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, d := range []Dialect{SQLite, MySQL} {
				gotSQL, gotArgs := expandOK(t, d, c.query, c.args...)
				if gotSQL != c.want {
					t.Errorf("[%T] SQL 不符\n got: %s\nwant: %s", d, gotSQL, c.want)
				}
				if !reflect.DeepEqual(gotArgs, c.wantA) {
					t.Errorf("[%T] args 不符：got %#v want %#v", d, gotArgs, c.wantA)
				}
			}
		})
	}
}

// TestRawExpandMySQLQuoting MySQL 独有的词法：反斜杠转义的引号、# 行注释、反引号标识符。
func TestRawExpandMySQLQuoting(t *testing.T) {
	query := "SELECT `weird?col` FROM t WHERE name = 'it\\'s ?' AND note = \"a?b\" AND id IN (?) # trailing ?\n"
	want := "SELECT `weird?col` FROM t WHERE name = 'it\\'s ?' AND note = \"a?b\" AND id IN (?, ?) # trailing ?\n"
	gotSQL, gotArgs := expandOK(t, MySQL, query, []int{1, 2})
	if gotSQL != want {
		t.Fatalf("MySQL 转义词法处理错误\n got: %s\nwant: %s", gotSQL, want)
	}
	if !reflect.DeepEqual(gotArgs, []any{1, 2}) {
		t.Fatalf("args 应为 [1 2]，实际 %#v", gotArgs)
	}
}

// TestRawExpandSQLiteBracketIdent SQLite 的 [col?name] 方括号标识符里的问号不算占位符。
func TestRawExpandSQLiteBracketIdent(t *testing.T) {
	query := "SELECT [a?b] FROM t WHERE id IN (?)"
	want := "SELECT [a?b] FROM t WHERE id IN (?, ?)"
	gotSQL, gotArgs := expandOK(t, SQLite, query, []int{3, 4})
	if gotSQL != want {
		t.Fatalf("SQLite 方括号标识符处理错误\n got: %s\nwant: %s", gotSQL, want)
	}
	if !reflect.DeepEqual(gotArgs, []any{3, 4}) {
		t.Fatalf("args 应为 [3 4]，实际 %#v", gotArgs)
	}
}

// TestRawExpandNumbered PG 的 $n 占位符：重编号、乱序、重复引用、空集合。
func TestRawExpandNumbered(t *testing.T) {
	cases := []struct {
		name  string
		query string
		args  []any
		want  string
		wantA []any
	}{
		{
			name:  "IN 括号内",
			query: "SELECT * FROM t WHERE id IN ($1) AND age > $2",
			args:  []any{[]int{1, 2, 3}, 18},
			want:  "SELECT * FROM t WHERE id IN ($1, $2, $3) AND age > $4",
			wantA: []any{1, 2, 3, 18},
		},
		{
			name:  "乱序与重复引用同时重编号",
			query: "SELECT * FROM t WHERE name = $2 AND id IN ($1) OR age = $2",
			args:  []any{[]int{7, 8}, "x"},
			want:  "SELECT * FROM t WHERE name = $1 AND id IN ($2, $3) OR age = $1",
			wantA: []any{"x", 7, 8},
		},
		{
			name:  "IN 不带括号时自动补",
			query: "SELECT * FROM t WHERE id IN $1 AND age > $2",
			args:  []any{[]int{1, 2}, 18},
			want:  "SELECT * FROM t WHERE id IN ($1, $2) AND age > $3",
			wantA: []any{1, 2, 18},
		},
		{
			name:  "空切片改写为恒假谓词且其余参数重编号",
			query: "SELECT $2, name FROM t WHERE id IN ($1)",
			args:  []any{[]int{}, "x"},
			want:  "SELECT $1, name FROM t WHERE id IN (NULL) IS TRUE",
			wantA: []any{"x"},
		},
		{
			name:  "PG NOT IN 空切片改写为恒真谓词",
			query: "SELECT name FROM t WHERE id NOT IN ($1) AND age = $2",
			args:  []any{[]int{}, 20},
			want:  "SELECT name FROM t WHERE id IN (NULL) IS NOT FALSE AND age = $1",
			wantA: []any{20},
		},
		{
			name:  "PG 同一空切片被引用两次各自按上下文改写",
			query: "SELECT name FROM t WHERE id NOT IN ($1) AND other IN ($1)",
			args:  []any{[]int{}},
			want:  "SELECT name FROM t WHERE id IN (NULL) IS NOT FALSE AND other IN (NULL) IS TRUE",
			wantA: []any{},
		},
		{
			name:  "dollar-quoted 里的 $n 与 ? 不展开",
			query: "SELECT $1, $$ $1 ? $$ FROM t WHERE id IN ($2)",
			args:  []any{"x", []int{3, 4}},
			want:  "SELECT $1, $$ $1 ? $$ FROM t WHERE id IN ($2, $3)",
			wantA: []any{"x", 3, 4},
		},
		{
			name:  "带标签的 dollar-quoted 跳过",
			query: "SELECT $tag$ $2 ? $$ $tag$, $1 FROM t WHERE id IN ($2)",
			args:  []any{"x", []int{3, 4}},
			want:  "SELECT $tag$ $2 ? $$ $tag$, $1 FROM t WHERE id IN ($2, $3)",
			wantA: []any{"x", 3, 4},
		},
		{
			name:  "E-string 里反斜杠转义的引号",
			query: `SELECT E'it\'s $2 ?' FROM t WHERE id IN ($1)`,
			args:  []any{[]int{1, 2}},
			want:  `SELECT E'it\'s $2 ?' FROM t WHERE id IN ($1, $2)`,
			wantA: []any{1, 2},
		},
		{
			name:  "嵌套块注释里的占位符跳过",
			query: "SELECT $1 /* outer /* $1 ? */ still $1 */ FROM t WHERE id IN ($2)",
			args:  []any{"x", []int{5}},
			want:  "SELECT $1 /* outer /* $1 ? */ still $1 */ FROM t WHERE id IN ($2)",
			wantA: []any{"x", 5},
		},
		{
			name:  "标识符尾部的 $1 不是占位符",
			query: "SELECT foo$1 FROM t WHERE id IN ($1) AND name = $2",
			args:  []any{[]int{1, 2}, "x"},
			want:  "SELECT foo$1 FROM t WHERE id IN ($1, $2) AND name = $3",
			wantA: []any{1, 2, "x"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			gotSQL, gotArgs := expandOK(t, PG, c.query, c.args...)
			if gotSQL != c.want {
				t.Errorf("SQL 不符\n got: %s\nwant: %s", gotSQL, c.want)
			}
			if !reflect.DeepEqual(gotArgs, c.wantA) {
				t.Errorf("args 不符：got %#v want %#v", gotArgs, c.wantA)
			}
		})
	}
}

// TestRawExpandSkipsNonSliceArgs 不触发解析的情形：无切片参数时原样透传；
// []byte 与 driver.Valuer 不当作切片展开。
func TestRawExpandSkipsNonSliceArgs(t *testing.T) {
	db := NewDB(stubExecutor{}, SQLite)

	// 无切片参数：SQL 文本里的 '?' 与注释完全不动（快速路径不解析 SQL）。
	q := "SELECT * FROM t WHERE note = 'what?' AND id = ? -- ?"
	if got, gotArgs, err := expandRawArgs(db, q, []any{1}); err != nil || got != q || len(gotArgs) != 1 || gotArgs[0] != 1 {
		t.Fatalf("无切片参数应原样透传：got=%q args=%v err=%v", got, gotArgs, err)
	}

	// []byte 是标量：即使同时存在其它占位符也不应被展开成数字列表。
	raw := []byte("hello?")
	got, gotArgs, err := expandRawArgs(db, "SELECT ?", []any{raw})
	if err != nil || got != "SELECT ?" || len(gotArgs) != 1 {
		t.Fatalf("[]byte 不应展开：got=%q args=%#v err=%v", got, gotArgs, err)
	}
	if b, ok := gotArgs[0].([]byte); !ok || string(b) != "hello?" {
		t.Fatalf("[]byte 参数应原样保留，实际 %#v", gotArgs[0])
	}

	// driver.Valuer 优先于切片形态：由实现者自己决定参数值。
	sv := sliceValuer{1, 2, 3}
	got, gotArgs, err = expandRawArgs(db, "SELECT ?", []any{sv})
	if err != nil || got != "SELECT ?" || len(gotArgs) != 1 {
		t.Fatalf("driver.Valuer 不应展开：got=%q args=%#v err=%v", got, gotArgs, err)
	}
	if _, ok := gotArgs[0].(sliceValuer); !ok {
		t.Fatalf("driver.Valuer 参数应原样保留，实际 %#v", gotArgs[0])
	}
}

// TestRawExpandErrors 展开失败必须显式报错（而不是生成错位 SQL）：
// 参数个数不匹配、越界编号、未引用参数、?NNN 混用、未知方言占位符。
func TestRawExpandErrors(t *testing.T) {
	t.Run("问号占位符数量与参数不符", func(t *testing.T) {
		err := expandErr(t, SQLite, "SELECT * FROM t WHERE id IN (?) AND age > ?", []int{1, 2})
		if !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("应包装 ErrInvalidArgument，实际 %v", err)
		}
	})
	t.Run("没有占位符却传切片", func(t *testing.T) {
		err := expandErr(t, SQLite, "SELECT 1", []int{1, 2})
		if !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("应包装 ErrInvalidArgument，实际 %v", err)
		}
		err = expandErr(t, PG, "SELECT 1", []int{1, 2})
		if !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("PG 应包装 ErrInvalidArgument，实际 %v", err)
		}
	})
	t.Run("PG 占位符超出参数范围", func(t *testing.T) {
		err := expandErr(t, PG, "SELECT * FROM t WHERE id IN ($1) AND age = $5", []int{1, 2})
		if !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("应包装 ErrInvalidArgument，实际 %v", err)
		}
	})
	t.Run("PG 存在未被引用的参数", func(t *testing.T) {
		err := expandErr(t, PG, "SELECT * FROM t WHERE id IN ($1)", []int{1, 2}, "unused")
		if !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("应包装 ErrInvalidArgument，实际 %v", err)
		}
	})
	t.Run("PG $0 非法", func(t *testing.T) {
		err := expandErr(t, PG, "SELECT $0, id FROM t WHERE id IN ($1)", []int{1})
		if !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("应包装 ErrInvalidArgument，实际 %v", err)
		}
	})
	t.Run("SQLite ?NNN 编号占位符不能混用", func(t *testing.T) {
		err := expandErr(t, SQLite, "SELECT * FROM t WHERE a = ?1 AND id IN (?)", 1, []int{2})
		if !errors.Is(err, ErrNotSupported) {
			t.Fatalf("应包装 ErrNotSupported，实际 %v", err)
		}
	})
	t.Run("未知方言占位符", func(t *testing.T) {
		d := colonDialect{Dialect: SQLite}
		err := expandErr(t, d, "SELECT * FROM t WHERE id IN (:1)", []int{1, 2})
		if !errors.Is(err, ErrNotSupported) {
			t.Fatalf("应包装 ErrNotSupported，实际 %v", err)
		}
	})
	t.Run("空切片不在 IN 列表位置", func(t *testing.T) {
		for _, c := range []struct {
			d Dialect
			q string
		}{
			{SQLite, "SELECT * FROM t WHERE id = ?"},
			{SQLite, "SELECT (?)"},
			{MySQL, "SELECT * FROM t WHERE age IN (?) AND id = ?"},
			{PG, "SELECT $1"},
			{PG, "SELECT * FROM t WHERE age IN ($1) AND id = $1"},
		} {
			err := expandErr(t, c.d, c.q, []int{})
			if !errors.Is(err, ErrInvalidArgument) {
				t.Errorf("[%T] %q 应包装 ErrInvalidArgument，实际 %v", c.d, c.q, err)
			}
		}
	})
	t.Run("空切片混在多占位符 IN 列表中", func(t *testing.T) {
		err := expandErr(t, SQLite, "SELECT * FROM t WHERE (id, age) IN (?, 18)", []int{})
		if !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("应包装 ErrInvalidArgument，实际 %v", err)
		}
		err = expandErr(t, PG, "SELECT * FROM t WHERE (id, age) IN ($1, 18)", []int{})
		if !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("PG 应包装 ErrInvalidArgument，实际 %v", err)
		}
	})
}

type colonDialect struct{ Dialect }

func (colonDialect) Placeholder(int) string { return ":" }

// TestRawExpandThroughPublicAPIs 展开贯通 RawQuery / RawOne / RawIter / RawExec：
// 四者都走同一个 expandRawArgs，SQL 实参与结果扫描正确。
func TestRawExpandThroughPublicAPIs(t *testing.T) {
	ctx := context.Background()

	t.Run("RawQuery", func(t *testing.T) {
		db := cleanRawDB(t, SQLite)
		mockRegistry["FROM t WHERE id IN"] = &mockRows{
			cols: []string{"id", "name"},
			data: [][]driver.Value{{int64(1), "a"}, {int64(3), "c"}},
		}
		type row struct {
			ID   int64  `db:"id"`
			Name string `db:"name"`
		}
		rows, err := RawQuery[row](ctx, db, "SELECT id, name FROM t WHERE id IN (?) AND name != ?", []int64{1, 3}, "z")
		if err != nil {
			t.Fatalf("RawQuery 失败: %v", err)
		}
		if len(rows) != 2 || rows[1].Name != "c" {
			t.Fatalf("RawQuery 结果错误: %+v", rows)
		}
		if !strings.Contains(recQuery, "id IN (?, ?) AND name != ?") {
			t.Fatalf("SQL 应展开 IN 占位符: %s", recQuery)
		}
		if len(recArgs) != 3 || recArgs[0] != int64(1) || recArgs[1] != int64(3) || recArgs[2] != "z" {
			t.Fatalf("args 应展开为 [1 3 z]，实际 %#v", recArgs)
		}
	})

	t.Run("RawOne", func(t *testing.T) {
		db := cleanRawDB(t, SQLite)
		mockRegistry["COUNT(*) FROM t WHERE id IN"] = &mockRows{
			cols: []string{"cnt"},
			data: [][]driver.Value{{int64(2)}},
		}
		n, err := RawOne[int64](ctx, db, "SELECT COUNT(*) FROM t WHERE id IN (?)", []int{5, 6})
		if err != nil || n != 2 {
			t.Fatalf("RawOne = %d, err=%v；期望 2", n, err)
		}
		if !strings.Contains(recQuery, "id IN (?, ?)") {
			t.Fatalf("RawOne 应展开占位符: %s", recQuery)
		}
	})

	t.Run("RawExec", func(t *testing.T) {
		db := cleanRawDB(t, SQLite)
		if _, err := RawExec(ctx, db, "UPDATE t SET status = ? WHERE id IN (?)", 1, []int{7, 8, 9}); err != nil {
			t.Fatalf("RawExec 失败: %v", err)
		}
		if recQuery != "UPDATE t SET status = ? WHERE id IN (?, ?, ?)" {
			t.Fatalf("RawExec SQL 错误: %s", recQuery)
		}
		want := []any{int64(1), int64(7), int64(8), int64(9)}
		if !reflect.DeepEqual(recArgs, want) {
			t.Fatalf("RawExec args = %#v；期望 %#v", recArgs, want)
		}
	})

	t.Run("RawIter", func(t *testing.T) {
		db := cleanRawDB(t, SQLite)
		mockRegistry["FROM t WHERE id IN"] = &mockRows{
			cols: []string{"id"},
			data: [][]driver.Value{{int64(10)}, {int64(20)}},
		}
		var got []int64
		for v, err := range RawIter[int64](ctx, db, "SELECT id FROM t WHERE id IN (?)", []int{10, 20}) {
			if err != nil {
				t.Fatalf("RawIter 失败: %v", err)
			}
			got = append(got, *v)
		}
		if !reflect.DeepEqual(got, []int64{10, 20}) {
			t.Fatalf("RawIter 结果 = %v；期望 [10 20]", got)
		}
		if !strings.Contains(recQuery, "id IN (?, ?)") {
			t.Fatalf("RawIter 应展开占位符: %s", recQuery)
		}
	})

	t.Run("PG 编号占位符", func(t *testing.T) {
		db := cleanRawDB(t, PG)
		if _, err := RawExec(ctx, db, "UPDATE t SET status = $1 WHERE id IN ($2)", "ok", []int{1, 2}); err != nil {
			t.Fatalf("PG RawExec 失败: %v", err)
		}
		if recQuery != "UPDATE t SET status = $1 WHERE id IN ($2, $3)" {
			t.Fatalf("PG SQL 错误: %s", recQuery)
		}
		want := []any{"ok", int64(1), int64(2)}
		if !reflect.DeepEqual(recArgs, want) {
			t.Fatalf("PG args = %#v；期望 %#v", recArgs, want)
		}
	})
}
