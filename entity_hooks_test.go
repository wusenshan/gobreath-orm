package orm

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// 实体级生命周期钩子的单元测试。全局变量记录调用轨迹：测试串行执行，
// 每个用例开始与结束都会 resetEntityHooks。

var (
	hookTrace     []string
	hookLastDB    *DB
	hookSetName   string
	hookFailPhase string
	hookFailName  string
	hookFailErr   error
)

func resetEntityHooks() {
	hookTrace = nil
	hookLastDB = nil
	hookSetName = ""
	hookFailPhase = ""
	hookFailName = ""
	hookFailErr = nil
}

func hookTestDB(t *testing.T) *DB {
	t.Helper()
	resetEntityHooks()
	t.Cleanup(resetEntityHooks)
	return newMockDB(t)
}

func hookFailErrFor(phase, name string) error {
	if hookFailPhase != phase {
		return nil
	}
	if hookFailName != "" && hookFailName != name {
		return nil
	}
	return hookFailErr
}

// hookUser 实现全部六个实体级钩子，并带逻辑删除列以覆盖软删路径。
type hookUser struct {
	ID        int64      `db:"id,pk,autoincrement"`
	Name      string     `db:"name"`
	Age       int        `db:"age"`
	DeletedAt *time.Time `db:"deleted_at,logic"`
}

func (hookUser) TableName() string { return "hook_users" }

func (u *hookUser) BeforeCreate(ctx context.Context, db *DB) error {
	hookLastDB = db
	hookTrace = append(hookTrace, "BeforeCreate:"+u.Name)
	if err := hookFailErrFor("BeforeCreate", u.Name); err != nil {
		return err
	}
	if hookSetName != "" {
		u.Name = hookSetName
	}
	return nil
}

func (u *hookUser) AfterCreate(ctx context.Context, db *DB) error {
	hookLastDB = db
	hookTrace = append(hookTrace, fmt.Sprintf("AfterCreate:%d:%s", u.ID, u.Name))
	return hookFailErrFor("AfterCreate", u.Name)
}

func (u *hookUser) BeforeUpdate(ctx context.Context, db *DB) error {
	hookLastDB = db
	hookTrace = append(hookTrace, "BeforeUpdate:"+u.Name)
	if err := hookFailErrFor("BeforeUpdate", u.Name); err != nil {
		return err
	}
	if hookSetName != "" {
		u.Name = hookSetName
	}
	return nil
}

func (u *hookUser) AfterUpdate(ctx context.Context, db *DB) error {
	hookLastDB = db
	hookTrace = append(hookTrace, fmt.Sprintf("AfterUpdate:%d:%s", u.ID, u.Name))
	return hookFailErrFor("AfterUpdate", u.Name)
}

func (u *hookUser) BeforeDelete(ctx context.Context, db *DB) error {
	hookLastDB = db
	hookTrace = append(hookTrace, fmt.Sprintf("BeforeDelete:%d:%s", u.ID, u.Name))
	return hookFailErrFor("BeforeDelete", u.Name)
}

func (u *hookUser) AfterDelete(ctx context.Context, db *DB) error {
	hookLastDB = db
	hookTrace = append(hookTrace, fmt.Sprintf("AfterDelete:%d:%s", u.ID, u.Name))
	return hookFailErrFor("AfterDelete", u.Name)
}

// hookVersioned 带乐观锁版本列，只关心更新钩子（验证版本回填发生在 AfterUpdate 之前）。
type hookVersioned struct {
	ID      int64  `db:"id,pk"`
	Name    string `db:"name"`
	Version int    `db:"version,version"`
}

func (hookVersioned) TableName() string { return "hook_versioned" }

func (v *hookVersioned) BeforeUpdate(ctx context.Context, db *DB) error {
	hookLastDB = db
	hookTrace = append(hookTrace, "BeforeUpdate:"+v.Name)
	return hookFailErrFor("BeforeUpdate", v.Name)
}

func (v *hookVersioned) AfterUpdate(ctx context.Context, db *DB) error {
	hookLastDB = db
	hookTrace = append(hookTrace, fmt.Sprintf("AfterUpdate:%s:v%d", v.Name, v.Version))
	return hookFailErrFor("AfterUpdate", v.Name)
}

// hookItem 复合主键模型，只实现删除钩子（验证主键各列都进入合成实体）。
type hookItem struct {
	A    int64  `db:"a,pk"`
	B    int64  `db:"b,pk"`
	Name string `db:"name"`
}

func (hookItem) TableName() string { return "hook_items" }

func (it *hookItem) BeforeDelete(ctx context.Context, db *DB) error {
	hookLastDB = db
	hookTrace = append(hookTrace, fmt.Sprintf("BeforeDelete:%d:%d:%s", it.A, it.B, it.Name))
	return hookFailErrFor("BeforeDelete", it.Name)
}

func (it *hookItem) AfterDelete(ctx context.Context, db *DB) error {
	hookLastDB = db
	hookTrace = append(hookTrace, fmt.Sprintf("AfterDelete:%d:%d:%s", it.A, it.B, it.Name))
	return hookFailErrFor("AfterDelete", it.Name)
}

// plainHookUser 不实现任何钩子：同一批入口不得 panic，也不得留下轨迹。
type plainHookUser struct {
	ID   int64  `db:"id,pk,autoincrement"`
	Name string `db:"name"`
}

func (plainHookUser) TableName() string { return "plain_hook_users" }

func assertHookTrace(t *testing.T, want ...string) {
	t.Helper()
	if !reflect.DeepEqual(hookTrace, want) {
		t.Fatalf("钩子轨迹不符\n got: %#v\nwant: %#v", hookTrace, want)
	}
}

// TestEntityHooksInsertMutationAndBackfill BeforeCreate 修改的字段进入 SQL，
// AfterCreate 在 SQL 之后触发且能看到回填的自增主键；收到的 db 就是调用方传入的句柄。
func TestEntityHooksInsertMutationAndBackfill(t *testing.T) {
	ctx := context.Background()
	db := hookTestDB(t)
	hookSetName = "alice"

	u := &hookUser{Name: " raw ", Age: 20}
	if err := Insert(ctx, db, u); err != nil {
		t.Fatalf("Insert 失败: %v", err)
	}
	if u.Name != "alice" {
		t.Fatalf("BeforeCreate 的修改应反映到实体上，实际 Name=%q", u.Name)
	}
	if u.ID != 1 {
		t.Fatalf("自增主键应回填为 1，实际 %d", u.ID)
	}
	if len(recArgs) == 0 || recArgs[0] != "alice" {
		t.Fatalf("SQL 参数应使用钩子修改后的字段值 alice，实际 %#v（SQL=%s）", recArgs, recQuery)
	}
	assertHookTrace(t, "BeforeCreate: raw ", "AfterCreate:1:alice")
	if hookLastDB != db {
		t.Fatal("钩子收到的 *DB 应与调用方传入的一致")
	}
}

// TestEntityHooksBeforeErrorAbortsNoSQL Before* 返回错误时操作中止、不下发 SQL、错误可 errors.Is。
func TestEntityHooksBeforeErrorAbortsNoSQL(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("boom")

	t.Run("Insert", func(t *testing.T) {
		resetEntityHooks()
		exec := &auditExecutor{}
		db := NewDB(exec, SQLite)
		hookFailPhase = "BeforeCreate"
		hookFailErr = boom
		err := Insert(ctx, db, &hookUser{Name: "x"})
		if !errors.Is(err, boom) {
			t.Fatalf("应包装原始错误，实际 %v", err)
		}
		if !strings.Contains(err.Error(), "BeforeCreate") {
			t.Fatalf("错误信息应点明阶段，实际 %v", err)
		}
		if exec.query != "" {
			t.Fatalf("BeforeCreate 失败不应下发 SQL，实际: %s", exec.query)
		}
		assertHookTrace(t, "BeforeCreate:x")
	})

	t.Run("UpdateById", func(t *testing.T) {
		resetEntityHooks()
		exec := &auditExecutor{}
		db := NewDB(exec, SQLite)
		hookFailPhase = "BeforeUpdate"
		hookFailErr = boom
		err := UpdateById(ctx, db, &hookUser{ID: 1, Name: "x"})
		if !errors.Is(err, boom) || exec.query != "" {
			t.Fatalf("应报错且不下发 SQL：err=%v query=%q", err, exec.query)
		}
		assertHookTrace(t, "BeforeUpdate:x")
	})

	t.Run("Update", func(t *testing.T) {
		resetEntityHooks()
		exec := &auditExecutor{}
		db := NewDB(exec, SQLite)
		hookFailPhase = "BeforeUpdate"
		hookFailErr = boom
		q := NewQuery[hookUser]().Eq(Col[hookUser](func(u *hookUser) *int64 { return &u.ID }), 1)
		err := Update(ctx, db, q, &hookUser{Name: "x"})
		if !errors.Is(err, boom) || exec.query != "" {
			t.Fatalf("应报错且不下发 SQL：err=%v query=%q", err, exec.query)
		}
		assertHookTrace(t, "BeforeUpdate:x")
	})

	t.Run("BatchInsert 中途失败整批不下发", func(t *testing.T) {
		resetEntityHooks()
		exec := &auditExecutor{}
		db := NewDB(exec, SQLite)
		hookFailPhase = "BeforeCreate"
		hookFailName = "b"
		hookFailErr = boom
		err := BatchInsert(ctx, db, []hookUser{{Name: "a"}, {Name: "b"}})
		if !errors.Is(err, boom) {
			t.Fatalf("应包装原始错误，实际 %v", err)
		}
		if exec.query != "" {
			t.Fatalf("任一 BeforeCreate 失败整批都不应下发 SQL，实际: %s", exec.query)
		}
		assertHookTrace(t, "BeforeCreate:a", "BeforeCreate:b")
	})

	t.Run("DeleteById", func(t *testing.T) {
		resetEntityHooks()
		exec := &auditExecutor{}
		db := NewDB(exec, SQLite)
		hookFailPhase = "BeforeDelete"
		hookFailErr = boom
		err := DeleteById[hookUser](ctx, db, int64(5))
		if !errors.Is(err, boom) || exec.query != "" {
			t.Fatalf("应报错且不下发 SQL：err=%v query=%q", err, exec.query)
		}
		assertHookTrace(t, "BeforeDelete:5:")
	})
}

// TestEntityHooksAfterErrorReturned After* 报错时 SQL 已经执行，错误仍需向上返回。
func TestEntityHooksAfterErrorReturned(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("after boom")

	t.Run("Insert", func(t *testing.T) {
		db := hookTestDB(t)
		hookFailPhase = "AfterCreate"
		hookFailErr = boom
		u := &hookUser{Name: "x"}
		err := Insert(ctx, db, u)
		if !errors.Is(err, boom) {
			t.Fatalf("应包装 AfterCreate 错误，实际 %v", err)
		}
		if u.ID != 1 {
			t.Fatalf("AfterCreate 触发前主键已回填，实际 %d", u.ID)
		}
		if !strings.Contains(recQuery, `INSERT INTO "hook_users"`) {
			t.Fatalf("SQL 应已执行，实际 %s", recQuery)
		}
		assertHookTrace(t, "BeforeCreate:x", "AfterCreate:1:x")
	})

	t.Run("DeleteById", func(t *testing.T) {
		resetEntityHooks()
		exec := &auditExecutor{}
		db := NewDB(exec, SQLite)
		hookFailPhase = "AfterDelete"
		hookFailErr = boom
		err := DeleteById[hookUser](ctx, db, int64(7))
		if !errors.Is(err, boom) {
			t.Fatalf("应包装 AfterDelete 错误，实际 %v", err)
		}
		if !strings.Contains(exec.query, `UPDATE "hook_users"`) {
			t.Fatalf("AfterDelete 失败发生在 SQL 之后，实际 query=%q", exec.query)
		}
		assertHookTrace(t, "BeforeDelete:7:", "AfterDelete:7:")
	})
}

// TestEntityHooksUpsertAndBatch 覆盖 Upsert / BatchUpsert：永远触发 Create 组钩子，
// MySQL 逐行回退路径不得重复调用。
func TestEntityHooksUpsertAndBatch(t *testing.T) {
	ctx := context.Background()

	t.Run("Upsert SQLite RETURNING 回填后 AfterCreate 看到主键", func(t *testing.T) {
		db := hookTestDB(t)
		hookSetName = "up"
		u := &hookUser{Name: "x", Age: 1}
		if err := Upsert(ctx, db, u, []string{"name"}); err != nil {
			t.Fatalf("Upsert 失败: %v", err)
		}
		if u.ID != 1 || u.Name != "up" {
			t.Fatalf("Upsert 后实体应为 ID=1 Name=up，实际 %d/%q", u.ID, u.Name)
		}
		if !strings.Contains(recQuery, `RETURNING "id"`) {
			t.Fatalf("SQLite 回填路径应走 RETURNING: %s", recQuery)
		}
		assertHookTrace(t, "BeforeCreate:x", "AfterCreate:1:up")
	})

	t.Run("BatchUpsert SQLite", func(t *testing.T) {
		db := hookTestDB(t)
		ents := []hookUser{{ID: 1, Name: "a"}, {ID: 2, Name: "b"}}
		if err := BatchUpsert(ctx, db, ents, nil); err != nil {
			t.Fatalf("BatchUpsert 失败: %v", err)
		}
		assertHookTrace(t, "BeforeCreate:a", "BeforeCreate:b", "AfterCreate:1:a", "AfterCreate:2:b")
	})

	t.Run("BatchUpsert MySQL 回退逐行不重复", func(t *testing.T) {
		resetEntityHooks()
		db := NewDB(mustOpenMock(t), MySQL)
		ents := []hookUser{{Name: "a", Age: 1}, {Name: "b", Age: 2}, {Name: "c", Age: 3}}
		if err := BatchUpsert(ctx, db, ents, nil); err != nil {
			t.Fatalf("BatchUpsert 失败: %v", err)
		}
		for i, e := range ents {
			if e.ID != 1 {
				t.Fatalf("第 %d 行主键应回填为 1，实际 %d", i, e.ID)
			}
		}
		assertHookTrace(t,
			"BeforeCreate:a", "BeforeCreate:b", "BeforeCreate:c",
			"AfterCreate:1:a", "AfterCreate:1:b", "AfterCreate:1:c",
		)
	})
}

// TestEntityHooksUpdateFamily 覆盖 UpdateById / Update / UpdateByIds / Save 与乐观锁。
func TestEntityHooksUpdateFamily(t *testing.T) {
	ctx := context.Background()

	t.Run("UpdateById 修改进入 SQL", func(t *testing.T) {
		db := hookTestDB(t)
		hookSetName = "new"
		u := &hookUser{ID: 3, Name: "old", Age: 9}
		if err := UpdateById(ctx, db, u); err != nil {
			t.Fatalf("UpdateById 失败: %v", err)
		}
		if u.Name != "new" {
			t.Fatalf("BeforeUpdate 修改应反映到实体，实际 %q", u.Name)
		}
		if len(recArgs) == 0 || recArgs[0] != "new" {
			t.Fatalf("SQL 参数应使用修改后的 new，实际 %#v（SQL=%s）", recArgs, recQuery)
		}
		assertHookTrace(t, "BeforeUpdate:old", "AfterUpdate:3:new")
	})

	t.Run("Update 按条件", func(t *testing.T) {
		db := hookTestDB(t)
		hookSetName = "changed"
		q := NewQuery[hookUser]().Eq(Col[hookUser](func(u *hookUser) *int64 { return &u.ID }), 1)
		if err := Update(ctx, db, q, &hookUser{Name: "orig", Age: 2}); err != nil {
			t.Fatalf("Update 失败: %v", err)
		}
		if len(recArgs) == 0 || recArgs[0] != "changed" {
			t.Fatalf("Update SQL 应使用修改后的参数，实际 %#v（SQL=%s）", recArgs, recQuery)
		}
		assertHookTrace(t, "BeforeUpdate:orig", "AfterUpdate:0:changed")
	})

	t.Run("UpdateByIds 逐行成对触发", func(t *testing.T) {
		db := hookTestDB(t)
		ents := []hookUser{{ID: 1, Name: "a"}, {ID: 2, Name: "b"}}
		if err := UpdateByIds(ctx, db, ents); err != nil {
			t.Fatalf("UpdateByIds 失败: %v", err)
		}
		assertHookTrace(t,
			"BeforeUpdate:a", "AfterUpdate:1:a",
			"BeforeUpdate:b", "AfterUpdate:2:b",
		)
	})

	t.Run("Save 插入分支走 Create 组", func(t *testing.T) {
		db := hookTestDB(t)
		u := &hookUser{Name: "s"}
		if err := Save(ctx, db, u); err != nil {
			t.Fatalf("Save 插入失败: %v", err)
		}
		if u.ID != 1 {
			t.Fatalf("Save 插入应回填主键，实际 %d", u.ID)
		}
		assertHookTrace(t, "BeforeCreate:s", "AfterCreate:1:s")
	})

	t.Run("Save 更新分支走 Update 组", func(t *testing.T) {
		db := hookTestDB(t)
		u := &hookUser{ID: 4, Name: "s2"}
		if err := Save(ctx, db, u); err != nil {
			t.Fatalf("Save 更新失败: %v", err)
		}
		assertHookTrace(t, "BeforeUpdate:s2", "AfterUpdate:4:s2")
	})

	t.Run("乐观锁成功时 AfterUpdate 看到自增后的版本", func(t *testing.T) {
		db := hookTestDB(t)
		v := &hookVersioned{ID: 1, Name: "n", Version: 5}
		if err := UpdateById(ctx, db, v); err != nil {
			t.Fatalf("UpdateById 失败: %v", err)
		}
		if v.Version != 6 {
			t.Fatalf("版本应回填为 6，实际 %d", v.Version)
		}
		assertHookTrace(t, "BeforeUpdate:n", "AfterUpdate:n:v6")
	})

	t.Run("乐观锁冲突时不触发 AfterUpdate", func(t *testing.T) {
		resetEntityHooks()
		t.Cleanup(resetEntityHooks)
		db := NewDB(zeroAffectedExecutor{}, SQLite)
		v := &hookVersioned{ID: 1, Name: "n", Version: 5}
		err := UpdateById(ctx, db, v)
		if !errors.Is(err, ErrOptimisticLock) {
			t.Fatalf("应返回 ErrOptimisticLock，实际 %v", err)
		}
		if v.Version != 5 {
			t.Fatalf("冲突时版本不应被修改，实际 %d", v.Version)
		}
		assertHookTrace(t, "BeforeUpdate:n")
	})
}

// TestEntityHooksDeleteFamily 覆盖删除钩子的各个入口：软删 / 物理删 / 批量 / 复合主键。
// 合成实体只填充主键列，其余字段是零值。
func TestEntityHooksDeleteFamily(t *testing.T) {
	ctx := context.Background()

	t.Run("DeleteById 软删也触发", func(t *testing.T) {
		db := hookTestDB(t)
		if err := DeleteById[hookUser](ctx, db, int64(5)); err != nil {
			t.Fatalf("DeleteById 失败: %v", err)
		}
		if !strings.Contains(recQuery, `UPDATE "hook_users" SET "deleted_at"`) {
			t.Fatalf("软删模型应走 UPDATE 逻辑列，实际 %s", recQuery)
		}
		assertHookTrace(t, "BeforeDelete:5:", "AfterDelete:5:")
		if hookLastDB != db {
			t.Fatal("删除钩子收到的 *DB 应与调用方一致")
		}
	})

	t.Run("ForceDeleteById 物理删", func(t *testing.T) {
		db := hookTestDB(t)
		if err := ForceDeleteById[hookUser](ctx, db, int64(6)); err != nil {
			t.Fatalf("ForceDeleteById 失败: %v", err)
		}
		if !strings.Contains(recQuery, `DELETE FROM "hook_users"`) {
			t.Fatalf("ForceDeleteById 应走 DELETE，实际 %s", recQuery)
		}
		assertHookTrace(t, "BeforeDelete:6:", "AfterDelete:6:")
	})

	t.Run("DeleteByIds 先全部 Before 再 SQL 再全部 After", func(t *testing.T) {
		db := hookTestDB(t)
		n, err := DeleteByIds[hookUser](ctx, db, int64(1), int64(2))
		if err != nil {
			t.Fatalf("DeleteByIds 失败: %v", err)
		}
		if n != 1 {
			t.Fatalf("受影响行数应透传 mock 的 1，实际 %d", n)
		}
		assertHookTrace(t,
			"BeforeDelete:1:", "BeforeDelete:2:",
			"AfterDelete:1:", "AfterDelete:2:",
		)
	})

	t.Run("ForceDeleteByIds", func(t *testing.T) {
		db := hookTestDB(t)
		n, err := ForceDeleteByIds[hookUser](ctx, db, int64(3), int64(4))
		if err != nil {
			t.Fatalf("ForceDeleteByIds 失败: %v", err)
		}
		if n != 1 {
			t.Fatalf("受影响行数应透传 mock 的 1，实际 %d", n)
		}
		assertHookTrace(t,
			"BeforeDelete:3:", "BeforeDelete:4:",
			"AfterDelete:3:", "AfterDelete:4:",
		)
	})

	t.Run("DeleteByKeys 复合主键各列填入合成实体", func(t *testing.T) {
		db := hookTestDB(t)
		n, err := DeleteByKeys[hookItem](ctx, db,
			[]any{int64(1), int64(10)}, []any{int64(2), int64(20)})
		if err != nil {
			t.Fatalf("DeleteByKeys 失败: %v", err)
		}
		if n != 1 {
			t.Fatalf("受影响行数应透传 1，实际 %d", n)
		}
		assertHookTrace(t,
			"BeforeDelete:1:10:", "BeforeDelete:2:20:",
			"AfterDelete:1:10:", "AfterDelete:2:20:",
		)
	})

	t.Run("ForceDeleteByKeys 复合主键", func(t *testing.T) {
		db := hookTestDB(t)
		if _, err := ForceDeleteByKeys[hookItem](ctx, db, []any{int64(3), int64(30)}); err != nil {
			t.Fatalf("ForceDeleteByKeys 失败: %v", err)
		}
		assertHookTrace(t, "BeforeDelete:3:30:", "AfterDelete:3:30:")
	})
}

// TestEntityHooksNotTriggeredForNonEntityPaths 没有「单个实体」参与的入口不触发实体钩子。
func TestEntityHooksNotTriggeredForNonEntityPaths(t *testing.T) {
	ctx := context.Background()
	db := hookTestDB(t)
	uIDCol := Col[hookUser](func(u *hookUser) *int64 { return &u.ID })
	uNameCol := Col[hookUser](func(u *hookUser) *string { return &u.Name })

	if _, err := UpdateByIdSets[hookUser](ctx, db, int64(1), map[string]any{"name": "x"}); err != nil {
		t.Fatalf("UpdateByIdSets: %v", err)
	}
	if n, err := UpdatePartial(ctx, db, NewQuery[hookUser]().Eq(uIDCol, 1), map[string]any{"name": "x"}); err != nil || n != 1 {
		t.Fatalf("UpdatePartial: n=%d err=%v", n, err)
	}
	if _, err := UpdateSets(ctx, db, NewQuery[hookUser]().Eq(uIDCol, 1).Set(uNameCol, "x")); err != nil {
		t.Fatalf("UpdateSets: %v", err)
	}
	q := NewQuery[hookUser]().Eq(uIDCol, 1)
	if err := Delete(ctx, db, q); err != nil {
		t.Fatalf("Delete(q): %v", err)
	}
	if err := ForceDelete(ctx, db, q); err != nil {
		t.Fatalf("ForceDelete(q): %v", err)
	}
	if _, err := RawExec(ctx, db, "DELETE FROM hook_users WHERE id = ?", 1); err != nil {
		t.Fatalf("RawExec: %v", err)
	}
	if len(hookTrace) != 0 {
		t.Fatalf("非实体入口不应触发任何实体钩子，实际轨迹: %v", hookTrace)
	}
}

// TestEntityHooksZeroValueNoHookModel 未实现钩子的模型照常工作（不 panic、零额外行为）。
func TestEntityHooksZeroValueNoHookModel(t *testing.T) {
	ctx := context.Background()
	db := hookTestDB(t)
	p := &plainHookUser{Name: "n"}
	if err := Insert(ctx, db, p); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if p.ID != 1 {
		t.Fatalf("主键应正常回填，实际 %d", p.ID)
	}
	if err := UpdateById(ctx, db, p); err != nil {
		t.Fatalf("UpdateById: %v", err)
	}
	if err := DeleteById[plainHookUser](ctx, db, int64(1)); err != nil {
		t.Fatalf("DeleteById: %v", err)
	}
	if _, err := DeleteByIds[plainHookUser](ctx, db, int64(1), int64(2)); err != nil {
		t.Fatalf("DeleteByIds: %v", err)
	}
	if len(hookTrace) != 0 {
		t.Fatalf("未实现钩子的模型不应留下轨迹: %v", hookTrace)
	}
}
