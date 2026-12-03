package orm

import (
	"context"
	"database/sql/driver"
	"strings"
	"testing"
)

// ---- BatchUpsert 自增主键回填（v0.1.16 起与单条 Upsert 对齐） ----
//
// 三个路径各自的用例：
//   1. SQLite/PG：多行 RETURNING 按行序回写（mock driver 按 VALUES 元组数返回连续 id）；
//   2. MySQL：需要回填时整批退化为逐行 Upsert（LAST_INSERT_ID 技巧无法多行对应）；
//   3. 返回行数与 VALUES 元组数不一致：显式报错，不错位回填。
//
// 另有 TestBatchUpsertSplitsWhenExceedingParamLimit（audit2_regression_test.go，exec 路径
// 主键已赋值场景）与 TestBatchUpsertBackfillSplitsWithReturning（本文件，回填路径跨批）。

// TestBatchUpsertSQLiteBackfillsPKs 全零主键 + SQLite 方言 → RETURNING 路径逐行回写。
func TestBatchUpsertSQLiteBackfillsPKs(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t) // SQLite 方言
	ents := []User{
		{Name: "a", Age: 1},
		{Name: "b", Age: 2},
		{Name: "c", Age: 3},
	}
	if err := BatchUpsert(ctx, db, ents, nil); err != nil {
		t.Fatalf("BatchUpsert 失败: %v", err)
	}
	if recQuery == "" || !strings.Contains(recQuery, `RETURNING "id"`) {
		t.Fatalf("SQLite 批量回填应走 RETURNING: %s", recQuery)
	}
	for i, e := range ents {
		if e.Id != int64(i+1) {
			t.Fatalf("第 %d 行主键应回填为 %d，实际 %d（mock 按 VALUES 元组数返回连续 id）", i, i+1, e.Id)
		}
	}
}

// TestBatchUpsertSQLiteBackfillPreservesAssignedPK 已赋值主键的行不被 RETURNING 值覆盖。
// （赋值行会走整批「冲突键前置」，回填时只写仍为零值的行。）
func TestBatchUpsertSQLiteBackfillPreservesAssignedPK(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)
	ents := []User{
		{Id: 7, Name: "a", Age: 1},
		{Id: 8, Name: "b", Age: 2},
	}
	if err := BatchUpsert(ctx, db, ents, nil); err != nil {
		t.Fatalf("BatchUpsert 失败: %v", err)
	}
	if ents[0].Id != 7 || ents[1].Id != 8 {
		t.Fatalf("已赋值主键不应被回填覆盖，实际 %d / %d", ents[0].Id, ents[1].Id)
	}
}

// TestBatchUpsertMySQLPerRowFallback MySQL 需要回填时整批退化为逐行 Upsert。
func TestBatchUpsertMySQLPerRowFallback(t *testing.T) {
	ctx := context.Background()
	h := &testHook{}
	db := NewDB(mustOpenMock(t), MySQL).WithHooks(h)
	ents := []User{
		{Name: "a", Age: 1},
		{Name: "b", Age: 2},
		{Name: "c", Age: 3},
	}
	if err := BatchUpsert(ctx, db, ents, nil); err != nil {
		t.Fatalf("BatchUpsert 失败: %v", err)
	}
	// 3 行 → 3 条独立的 upsert 语句（mock 每条语句 LastInsertId 恒为 1）。
	execCount := 0
	upsertCount := 0
	for _, e := range h.events {
		if e.Kind == HookKindExec && e.Phase == HookPhaseAfter {
			execCount++
			if strings.Contains(e.Query, "ON DUPLICATE KEY UPDATE") {
				upsertCount++
			}
		}
	}
	if upsertCount != 3 {
		t.Fatalf("MySQL 回填应退化为 3 条逐行 Upsert，实际 %d 条（exec 总数 %d）", upsertCount, execCount)
	}
	for i, e := range ents {
		if e.Id != 1 {
			t.Fatalf("第 %d 行主键应回填为 1（mock LastInsertId 恒为 1），实际 %d", i, e.Id)
		}
	}
}

// TestBatchUpsertMySQLNoBackfillKeepsBatch 主键已赋值时 MySQL 仍走单条多行 VALUES。
func TestBatchUpsertMySQLNoBackfillKeepsBatch(t *testing.T) {
	ctx := context.Background()
	h := &testHook{}
	db := NewDB(mustOpenMock(t), MySQL).WithHooks(h)
	ents := []User{
		{Id: 1, Name: "a", Age: 1},
		{Id: 2, Name: "b", Age: 2},
	}
	if err := BatchUpsert(ctx, db, ents, nil); err != nil {
		t.Fatalf("BatchUpsert 失败: %v", err)
	}
	upsertCount := 0
	for _, e := range h.events {
		if e.Kind == HookKindExec && e.Phase == HookPhaseAfter && strings.Contains(e.Query, "ON DUPLICATE KEY UPDATE") {
			upsertCount++
		}
	}
	if upsertCount != 1 {
		t.Fatalf("主键已赋值时应保持 1 条多行 VALUES 语句，实际 %d 条", upsertCount)
	}
}

// TestBatchUpsertReturningRowMismatch RETURNING 返回行数与 VALUES 元组数不一致 → 显式报错，
// 绝不把主键错位回填到错误的行上。
func TestBatchUpsertReturningRowMismatch(t *testing.T) {
	ctx := context.Background()
	registerRemoveRows(t, `RETURNING "id"`, []string{"id"}, [][]driver.Value{
		{int64(1)}, // 2 行 VALUES 只返回 1 行（模拟 DO NOTHING 跳过冲突行等异常）
	})
	db := newMockDB(t)
	ents := []User{
		{Name: "a", Age: 1},
		{Name: "b", Age: 2},
	}
	err := BatchUpsert(ctx, db, ents, nil)
	if err == nil {
		t.Fatal("RETURNING 缺行应显式报错")
	}
	if !strings.Contains(err.Error(), "RETURNING 返回 1 行，期望 2 行") {
		t.Fatalf("错误信息应说明行数不对齐，实际：%v", err)
	}
	// 错位保护：报错路径上不得偷偷写回任何主键。
	if ents[0].Id != 0 || ents[1].Id != 0 {
		t.Fatalf("报错时不应回填任何主键，实际 %d / %d", ents[0].Id, ents[1].Id)
	}
}

// TestBatchUpsertBackfillSplitsWithReturning 回填路径同样按参数上限分批，每批独立回写。
func TestBatchUpsertBackfillSplitsWithReturning(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t) // SQLite：User 可写列 name/age = 2 → 每批 (32766-8)/2 = 16379 行
	per := batchRowsPerStmt(SQLite, 2)
	const tail = 5
	ents := make([]User, 0, per+tail)
	for i := 0; i < per+tail; i++ {
		ents = append(ents, User{Name: "n", Age: i})
	}
	if err := BatchUpsert(ctx, db, ents, nil); err != nil {
		t.Fatalf("BatchUpsert 失败: %v", err)
	}
	// mock 每次查询的 RETURNING id 从 1 重新计起：第一批 1..per，第二批 1..tail。
	for i := 0; i < per; i++ {
		if ents[i].Id != int64(i+1) {
			t.Fatalf("第一批第 %d 行应回填 %d，实际 %d", i, i+1, ents[i].Id)
		}
	}
	for i := 0; i < tail; i++ {
		if ents[per+i].Id != int64(i+1) {
			t.Fatalf("第二批第 %d 行应回填 %d，实际 %d", i, i+1, ents[per+i].Id)
		}
	}
}
