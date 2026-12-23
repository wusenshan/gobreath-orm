package orm

import (
	"context"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
)

// ---------------------------------------------------------------- map 结果集

// TestRawQueryMap 覆盖 RawQuery[map[string]any]：列名即键、NULL 保留为 nil、
// []byte 归一化为 string（与 PG 两条驱动路径的值形态对齐）。
func TestRawQueryMap(t *testing.T) {
	db := rawTestDB(t)
	ctx := context.Background()
	mockRegistry["FROM users WHERE id IN"] = &mockRows{
		cols: []string{"id", "name", "note", "raw"},
		data: [][]driver.Value{
			{int64(1), "alice", nil, []byte("bin")},
			{int64(2), "bob", "hi", []byte{}},
		},
	}
	rows, err := RawQuery[map[string]any](ctx, db,
		"SELECT id, name, note, raw FROM users WHERE id IN (?)", []int{1, 2})
	if err != nil {
		t.Fatalf("RawQuery map 失败: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("应返回 2 行，实际 %d", len(rows))
	}
	r0 := rows[0]
	if r0["id"] != int64(1) || r0["name"] != "alice" {
		t.Fatalf("首行映射错误: %#v", r0)
	}
	if v, ok := r0["note"]; !ok || v != nil {
		t.Fatalf("NULL 列应存在且为 nil，实际 ok=%v val=%#v", ok, v)
	}
	if r0["raw"] != "bin" {
		t.Fatalf("[]byte 应归一化为 string，实际 %#v（%T）", r0["raw"], r0["raw"])
	}
	if rows[1]["raw"] != "" {
		t.Fatalf("空 []byte 应归一化为空串，实际 %#v", rows[1]["raw"])
	}
	if !strings.Contains(recQuery, "id IN (?, ?)") {
		t.Fatalf("切片参数应展开: %s", recQuery)
	}
}

func TestRawQueryMapEmptyResult(t *testing.T) {
	db := rawTestDB(t)
	ctx := context.Background()
	mockRegistry["FROM users WHERE id ="] = &mockRows{
		cols: []string{"id", "name"},
		data: nil,
	}
	rows, err := RawQuery[map[string]any](ctx, db, "SELECT id, name FROM users WHERE id = ?", 99)
	if err != nil {
		t.Fatalf("空结果不应报错: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("空结果应返回 0 行，实际 %d", len(rows))
	}
}

func TestRawOneMap(t *testing.T) {
	db := rawTestDB(t)
	ctx := context.Background()
	mockRegistry["FROM users WHERE id = ?"] = &mockRows{
		cols: []string{"id", "name", "note"},
		data: [][]driver.Value{{int64(5), "eve", nil}},
	}
	row, err := RawOne[map[string]any](ctx, db, "SELECT id, name, note FROM users WHERE id = ?", 5)
	if err != nil {
		t.Fatalf("RawOne map 失败: %v", err)
	}
	if row["id"] != int64(5) || row["name"] != "eve" || row["note"] != nil {
		t.Fatalf("RawOne map 结果错误: %#v", row)
	}
	if len(row) != 3 {
		t.Fatalf("应有 3 个键，实际 %#v", row)
	}
}

// TestRawMapDuplicateColumns 同名列会让 map 键互相覆盖，必须显式报错；
// 且空结果集也要在构造扫描器时就拦住（RawQuery / RawIter 先建扫描器再读行）。
func TestRawMapDuplicateColumns(t *testing.T) {
	ctx := context.Background()

	t.Run("RawQuery 有行", func(t *testing.T) {
		db := rawTestDB(t)
		mockRegistry["SELECT u.id, d.id"] = &mockRows{
			cols: []string{"id", "id"},
			data: [][]driver.Value{{int64(1), int64(2)}},
		}
		_, err := RawQuery[map[string]any](ctx, db, "SELECT u.id, d.id FROM users u JOIN dept d")
		if err == nil {
			t.Fatal("重复列名应报错")
		}
		if !strings.Contains(err.Error(), "重复") || !strings.Contains(err.Error(), "id") {
			t.Fatalf("错误信息应点明重复列名，实际: %v", err)
		}
	})

	t.Run("RawQuery 空结果", func(t *testing.T) {
		db := rawTestDB(t)
		mockRegistry["SELECT a, a FROM t"] = &mockRows{
			cols: []string{"a", "a"},
			data: nil,
		}
		if _, err := RawQuery[map[string]any](ctx, db, "SELECT a, a FROM t"); err == nil {
			t.Fatal("空结果集下重复列名也应报错")
		}
	})

	t.Run("RawOne", func(t *testing.T) {
		db := rawTestDB(t)
		mockRegistry["SELECT a, a FROM t"] = &mockRows{
			cols: []string{"a", "a"},
			data: [][]driver.Value{{"x", "y"}},
		}
		if _, err := RawOne[map[string]any](ctx, db, "SELECT a, a FROM t"); err == nil {
			t.Fatal("RawOne 重复列名应报错")
		}
	})

	t.Run("RawIter", func(t *testing.T) {
		db := rawTestDB(t)
		mockRegistry["SELECT a, a FROM t"] = &mockRows{
			cols: []string{"a", "a"},
			data: [][]driver.Value{{"x", "y"}},
		}
		var errs []error
		for _, err := range RawIter[map[string]any](ctx, db, "SELECT a, a FROM t") {
			errs = append(errs, err)
		}
		if len(errs) != 1 || errs[0] == nil {
			t.Fatalf("应恰好产出 1 个重复列错误，实际 %v", errs)
		}
	})
}

// TestRawMapUnsupportedKeyOrValueType 只支持 map[string]any；其它 map 形态在
// 发 SQL 之前就报 ErrInvalidArgument（自定义 map 类型无法靠通用扫描正确填充）。
func TestRawMapUnsupportedKeyOrValueType(t *testing.T) {
	ctx := context.Background()
	exec := &auditExecutor{}
	db := NewDB(exec, SQLite)

	if _, err := RawQuery[map[string]string](ctx, db, "SELECT a FROM t"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("map[string]string 应报 ErrInvalidArgument，实际 %v", err)
	}
	if exec.query != "" {
		t.Fatalf("类型校验应在发 SQL 之前失败，实际已执行: %s", exec.query)
	}

	exec2 := &auditExecutor{}
	db2 := NewDB(exec2, SQLite)
	if _, err := RawOne[map[int]any](ctx, db2, "SELECT a FROM t"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("map[int]any 应报 ErrInvalidArgument，实际 %v", err)
	}
	if exec2.query != "" {
		t.Fatalf("RawOne 类型校验应在发 SQL 之前失败，实际已执行: %s", exec2.query)
	}

	exec3 := &auditExecutor{}
	db3 := NewDB(exec3, SQLite)
	var gotErr error
	for _, err := range RawIter[map[string]int](ctx, db3, "SELECT a FROM t") {
		gotErr = err
	}
	if !errors.Is(gotErr, ErrInvalidArgument) {
		t.Fatalf("RawIter map[string]int 应产出 ErrInvalidArgument，实际 %v", gotErr)
	}
	if exec3.query != "" {
		t.Fatalf("RawIter 类型校验应在发 SQL 之前失败，实际已执行: %s", exec3.query)
	}
}

// ---------------------------------------------------------------- RawIter

// TestRawIterStructAndScalarOrder 验证 RawIter 对结构体 / DTO / 标量的逐行产出与行序。
func TestRawIterStructAndScalarOrder(t *testing.T) {
	ctx := context.Background()
	db := rawTestDB(t)
	mockRegistry[`SELECT id, name, age FROM "users"`] = &mockRows{
		cols: []string{"id", "name", "age"},
		data: [][]driver.Value{
			{int64(1), "alice", int64(20)},
			{int64(2), "bob", int64(21)},
			{int64(3), "carol", int64(22)},
		},
	}

	var users []User
	for u, err := range RawIter[User](ctx, db, `SELECT id, name, age FROM "users"`) {
		if err != nil {
			t.Fatalf("RawIter 结构体不应报错: %v", err)
		}
		users = append(users, *u)
	}
	if len(users) != 3 || users[0].Name != "alice" || users[2].Name != "carol" || users[1].Age != 21 {
		t.Fatalf("RawIter 结构体行序/映射错误: %+v", users)
	}

	type dto struct {
		ID   int64  `db:"id"`
		Name string `db:"name"`
	}
	mockRegistry[`SELECT id, name FROM "users"`] = &mockRows{
		cols: []string{"id", "name"},
		data: [][]driver.Value{
			{int64(1), "alice"},
			{int64(2), "bob"},
			{int64(3), "carol"},
		},
	}
	var dtos []dto
	for d, err := range RawIter[dto](ctx, db, `SELECT id, name FROM "users"`) {
		if err != nil {
			t.Fatalf("RawIter DTO 不应报错: %v", err)
		}
		dtos = append(dtos, *d)
	}
	if len(dtos) != 3 || dtos[1].ID != 2 || dtos[1].Name != "bob" {
		t.Fatalf("RawIter DTO 结果错误: %+v", dtos)
	}

	mockRegistry[`SELECT name FROM "users"`] = &mockRows{
		cols: []string{"name"},
		data: [][]driver.Value{{"alice"}, {"bob"}, {"carol"}},
	}
	var names []string
	for row, err := range RawIter[map[string]any](ctx, db, `SELECT name FROM "users"`) {
		if err != nil {
			t.Fatalf("RawIter map 不应报错: %v", err)
		}
		names = append(names, (*row)["name"].(string))
	}
	if len(names) != 3 || names[0] != "alice" || names[2] != "carol" {
		t.Fatalf("RawIter map 行序错误: %v", names)
	}
}

func TestRawIterScalar(t *testing.T) {
	ctx := context.Background()
	db := rawTestDB(t)
	mockRegistry["SELECT age FROM users"] = &mockRows{
		cols: []string{"age"},
		data: [][]driver.Value{{int64(30)}, {int64(40)}},
	}
	var ages []int64
	for v, err := range RawIter[int64](ctx, db, "SELECT age FROM users") {
		if err != nil {
			t.Fatalf("RawIter 标量不应报错: %v", err)
		}
		ages = append(ages, *v)
	}
	if len(ages) != 2 || ages[0] != 30 || ages[1] != 40 {
		t.Fatalf("RawIter 标量结果错误: %v", ages)
	}
}

func TestRawIterEmptyResult(t *testing.T) {
	ctx := context.Background()
	db := rawTestDB(t)
	mockRegistry["SELECT id FROM users"] = &mockRows{cols: []string{"id"}, data: nil}
	n := 0
	for _, err := range RawIter[int64](ctx, db, "SELECT id FROM users") {
		if err != nil {
			t.Fatalf("空结果集不应报错: %v", err)
		}
		n++
	}
	if n != 0 {
		t.Fatalf("空结果集应产出 0 行，实际 %d", n)
	}
}

// TestRawIterEarlyBreak 消费方 break 后不再继续拉取游标。
func TestRawIterEarlyBreak(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)
	spy := &iterRowsSpy{}
	spy.register(t, []string{"id", "name", "age"}, [][]driver.Value{
		{int64(1), "u1", int64(1)},
		{int64(2), "u2", int64(2)},
		{int64(3), "u3", int64(3)},
		{int64(4), "u4", int64(4)},
		{int64(5), "u5", int64(5)},
	})
	consumed := 0
	for _, err := range RawIter[User](ctx, db, `SELECT id, name, age FROM "users"`) {
		if err != nil {
			t.Fatalf("不应报错: %v", err)
		}
		consumed++
		if consumed == 2 {
			break
		}
	}
	if consumed != 2 {
		t.Fatalf("消耗行数 = %d，期望 2", consumed)
	}
	if spy.last.pos > 2 {
		t.Fatalf("break 后游标仍推进到第 %d 行", spy.last.pos)
	}
}

// TestRawIterErrorYieldedOnce 查询失败 / 扫描失败都只产出一次错误，随后终止迭代。
func TestRawIterErrorYieldedOnce(t *testing.T) {
	ctx := context.Background()

	t.Run("查询失败", func(t *testing.T) {
		db := NewDB(stubExecutor{}, SQLite)
		var errs []error
		rows := 0
		for v, err := range RawIter[int64](ctx, db, "SELECT 1") {
			if v != nil {
				t.Fatalf("出错行不应带值: %v", *v)
			}
			errs = append(errs, err)
			rows++
		}
		if rows != 1 || len(errs) != 1 || errs[0] == nil {
			t.Fatalf("查询失败应产出恰好 1 次错误，实际 rows=%d errs=%v", rows, errs)
		}
	})

	t.Run("扫描失败", func(t *testing.T) {
		db := rawTestDB(t)
		mockRegistry[`FROM "users"`] = &mockRows{
			cols: []string{"id", "name"},
			data: [][]driver.Value{
				{int64(1), "alice"},
				{"not-an-int", "bob"},
				{int64(3), "carol"},
			},
		}
		got := 0
		var errs []error
		for _, err := range RawIter[User](ctx, db, `SELECT id, name FROM "users"`) {
			if err != nil {
				errs = append(errs, err)
				continue
			}
			got++
		}
		if got != 1 || len(errs) != 1 {
			t.Fatalf("扫描失败应产出 1 行 + 1 个错误，实际 got=%d errs=%v", got, errs)
		}
	})
}

// TestRepoRawIter Repo 上的 RawIter 直接透传到包级 RawIter。
func TestRepoRawIter(t *testing.T) {
	ctx := context.Background()
	db := rawTestDB(t)
	mockRegistry[`FROM "users"`] = &mockRows{
		cols: []string{"id", "name", "age"},
		data: [][]driver.Value{{int64(1), "alice", int64(30)}},
	}
	repo := NewRepo[User](db)
	var got []string
	for u, err := range repo.RawIter(ctx, `SELECT id, name, age FROM "users"`) {
		if err != nil {
			t.Fatalf("Repo.RawIter 失败: %v", err)
		}
		got = append(got, u.Name)
	}
	if len(got) != 1 || got[0] != "alice" {
		t.Fatalf("Repo.RawIter 结果错误: %v", got)
	}
}
