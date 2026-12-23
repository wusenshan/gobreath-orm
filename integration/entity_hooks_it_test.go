package integration

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	orm "github.com/wusenshan/gobreath-orm"
)

// 实体级生命周期钩子的真库验证：mock 用例证明「钩子按预期次序被调用」，
// 这里证明「Before* 对实体字段的修改真的进了服务器」「SQL 成功后 After* 看到的
// 主键 / 字段与库中一致」「事务内钩子拿到的是同一个事务句柄」。

var (
	itHookTrace          []string
	itHookLastDB         *orm.DB
	itHookAfterDeleteErr error
)

func resetItHooks() {
	itHookTrace = nil
	itHookLastDB = nil
}

// HookUser 是 integration 独占的钩子模型（不污染 harness 的 User）。
// Before* 统一做 strings.TrimSpace，便于用真库读回验证「修改进了 SQL」。
type HookUser struct {
	ID        int64      `db:"id,pk,autoincrement"`
	Name      string     `db:"name"`
	Age       int        `db:"age"`
	DeletedAt *time.Time `db:"deleted_at,logic"`
}

func (HookUser) TableName() string { return "it_hook_users" }

func (u *HookUser) BeforeCreate(ctx context.Context, db *orm.DB) error {
	itHookLastDB = db
	itHookTrace = append(itHookTrace, "BeforeCreate:"+u.Name)
	u.Name = strings.TrimSpace(u.Name)
	return nil
}

func (u *HookUser) AfterCreate(ctx context.Context, db *orm.DB) error {
	itHookLastDB = db
	itHookTrace = append(itHookTrace, fmt.Sprintf("AfterCreate:%d:%s:%d", u.ID, u.Name, u.Age))
	return nil
}

func (u *HookUser) BeforeUpdate(ctx context.Context, db *orm.DB) error {
	itHookLastDB = db
	itHookTrace = append(itHookTrace, "BeforeUpdate:"+u.Name)
	u.Name = strings.TrimSpace(u.Name)
	return nil
}

func (u *HookUser) AfterUpdate(ctx context.Context, db *orm.DB) error {
	itHookLastDB = db
	itHookTrace = append(itHookTrace, fmt.Sprintf("AfterUpdate:%d:%s:%d", u.ID, u.Name, u.Age))
	return nil
}

func (u *HookUser) BeforeDelete(ctx context.Context, db *orm.DB) error {
	itHookLastDB = db
	itHookTrace = append(itHookTrace, fmt.Sprintf("BeforeDelete:%d:%s", u.ID, u.Name))
	return nil
}

func (u *HookUser) AfterDelete(ctx context.Context, db *orm.DB) error {
	itHookLastDB = db
	itHookTrace = append(itHookTrace, fmt.Sprintf("AfterDelete:%d:%s", u.ID, u.Name))
	return itHookAfterDeleteErr
}

func assertItHookTrace(t *testing.T, backendName string, want ...string) {
	t.Helper()
	if !reflect.DeepEqual(itHookTrace, want) {
		t.Fatalf("[%s] 钩子轨迹不符\n got: %#v\nwant: %#v", backendName, itHookTrace, want)
	}
}

func TestEntityHooksOnRealDB(t *testing.T) {
	forEachBackend(t, func(t *testing.T, db *orm.DB, b backend) {
		ctx := context.Background()
		resetItHooks()
		t.Cleanup(resetItHooks)

		if _, err := orm.RawExec(ctx, db, "DROP TABLE IF EXISTS it_hook_users"); err != nil {
			t.Fatalf("[%s] DROP it_hook_users 失败：%v", b.name, err)
		}
		if err := db.AutoMigrate(ctx, &HookUser{}); err != nil {
			t.Fatalf("[%s] AutoMigrate(HookUser) 失败：%v", b.name, err)
		}

		// ---- Insert：BeforeCreate 修剪空格 → 真库读回 alice；AfterCreate 看到回填主键 ----
		alice := HookUser{Name: "  alice  ", Age: 30}
		if err := orm.Insert(ctx, db, &alice); err != nil {
			t.Fatalf("[%s] Insert(HookUser)：%v", b.name, err)
		}
		if alice.ID == 0 {
			t.Fatalf("[%s] Insert 未回填主键", b.name)
		}
		if itHookLastDB != db {
			t.Errorf("[%s] 事务外钩子收到的 *DB 应与调用方一致", b.name)
		}
		assertItHookTrace(t, b.name, "BeforeCreate:  alice  ", fmt.Sprintf("AfterCreate:%d:alice:30", alice.ID))
		stored, err := orm.SelectById[HookUser](ctx, db, alice.ID)
		if err != nil || stored == nil || stored.Name != "alice" || stored.Age != 30 {
			t.Fatalf("[%s] 库中 alice 与钩子修改不符：%+v err=%v", b.name, stored, err)
		}

		// ---- UpdateById：BeforeUpdate 的修改进入 SET，AfterUpdate 看到更新后的字段 ----
		resetItHooks()
		upd := HookUser{ID: alice.ID, Name: "  alice2  ", Age: 31}
		if err := orm.UpdateById(ctx, db, &upd); err != nil {
			t.Fatalf("[%s] UpdateById(HookUser)：%v", b.name, err)
		}
		assertItHookTrace(t, b.name, "BeforeUpdate:  alice2  ", fmt.Sprintf("AfterUpdate:%d:alice2:31", alice.ID))
		stored, _ = orm.SelectById[HookUser](ctx, db, alice.ID)
		if stored == nil || stored.Name != "alice2" || stored.Age != 31 {
			t.Fatalf("[%s] UpdateById 后库中值不对：%+v", b.name, stored)
		}

		// ---- Upsert（冲突命中更新分支）：仍触发 Create 组钩子，BeforeCreate 修改生效 ----
		resetItHooks()
		ups := HookUser{ID: alice.ID, Name: "  upserted  ", Age: 32}
		if err := orm.Upsert(ctx, db, &ups, []string{"id"}); err != nil {
			t.Fatalf("[%s] Upsert(HookUser)：%v", b.name, err)
		}
		assertItHookTrace(t, b.name, "BeforeCreate:  upserted  ", fmt.Sprintf("AfterCreate:%d:upserted:32", alice.ID))
		stored, _ = orm.SelectById[HookUser](ctx, db, alice.ID)
		if stored == nil || stored.Name != "upserted" || stored.Age != 32 {
			t.Fatalf("[%s] Upsert 后库中值不对：%+v", b.name, stored)
		}

		// ---- BatchInsert：先全部 BeforeCreate，再 SQL，再全部 AfterCreate ----
		resetItHooks()
		batch := []HookUser{{Name: "  bob  ", Age: 20}, {Name: "  carol  ", Age: 21}}
		if err := orm.BatchInsert(ctx, db, batch); err != nil {
			t.Fatalf("[%s] BatchInsert(HookUser)：%v", b.name, err)
		}
		assertItHookTrace(t, b.name,
			"BeforeCreate:  bob  ", "BeforeCreate:  carol  ",
			"AfterCreate:0:bob:20", "AfterCreate:0:carol:21",
		)
		bob, err := orm.SelectOne[HookUser](ctx, db, orm.NewQuery[HookUser]().Eq(orm.ColOf[HookUser]("Name"), "bob"))
		if err != nil || bob == nil || bob.Age != 20 {
			t.Fatalf("[%s] 批量写入的 bob 未按修剪后的值落库：%+v err=%v", b.name, bob, err)
		}
		carol, err := orm.SelectOne[HookUser](ctx, db, orm.NewQuery[HookUser]().Eq(orm.ColOf[HookUser]("Name"), "carol"))
		if err != nil || carol == nil || carol.Age != 21 {
			t.Fatalf("[%s] 批量写入的 carol 未按修剪后的值落库：%+v err=%v", b.name, carol, err)
		}

		// ---- Transaction：钩子拿到的 *DB 就是 tx 句柄，写入随事务提交 ----
		resetItHooks()
		var dave HookUser
		var txHandle *orm.DB
		if err := db.Transaction(ctx, func(tx *orm.DB) error {
			txHandle = tx
			dave = HookUser{Name: " dave ", Age: 22}
			if err := orm.Insert(ctx, tx, &dave); err != nil {
				return err
			}
			if itHookLastDB != tx {
				t.Errorf("[%s] 事务内钩子收到的 *DB 不是 tx 句柄", b.name)
			}
			return nil
		}); err != nil {
			t.Fatalf("[%s] db.Transaction：%v", b.name, err)
		}
		if txHandle == nil || itHookLastDB != txHandle {
			t.Errorf("[%s] 事务内钩子未收到 tx 句柄（lastDB=%p tx=%p）", b.name, itHookLastDB, txHandle)
		}
		assertItHookTrace(t, b.name, "BeforeCreate: dave ", fmt.Sprintf("AfterCreate:%d:dave:22", dave.ID))
		daveStored, err := orm.SelectById[HookUser](ctx, db, dave.ID)
		if err != nil || daveStored == nil || daveStored.Name != "dave" {
			t.Fatalf("[%s] 事务提交后 dave 不可见：%+v err=%v", b.name, daveStored, err)
		}

		// ---- DeleteById：软删也触发删除钩子，合成实体只填主键（Name 为空） ----
		resetItHooks()
		if err := orm.DeleteById[HookUser](ctx, db, bob.ID); err != nil {
			t.Fatalf("[%s] DeleteById(HookUser)：%v", b.name, err)
		}
		assertItHookTrace(t, b.name, fmt.Sprintf("BeforeDelete:%d:", bob.ID), fmt.Sprintf("AfterDelete:%d:", bob.ID))
		softCnt, err := orm.RawOne[int64](ctx, db,
			fmt.Sprintf("SELECT COUNT(*) FROM it_hook_users WHERE id = %s AND deleted_at IS NOT NULL", itPh(b, 1)), bob.ID)
		if err != nil || softCnt != 1 {
			t.Errorf("[%s] 软删后 deleted_at 未置位：cnt=%d err=%v", b.name, softCnt, err)
		}

		// ---- ForceDeleteById：物理删除 ----
		resetItHooks()
		if err := orm.ForceDeleteById[HookUser](ctx, db, carol.ID); err != nil {
			t.Fatalf("[%s] ForceDeleteById(HookUser)：%v", b.name, err)
		}
		assertItHookTrace(t, b.name, fmt.Sprintf("BeforeDelete:%d:", carol.ID), fmt.Sprintf("AfterDelete:%d:", carol.ID))
		hardCnt, err := orm.RawOne[int64](ctx, db,
			fmt.Sprintf("SELECT COUNT(*) FROM it_hook_users WHERE id = %s", itPh(b, 1)), carol.ID)
		if err != nil || hardCnt != 0 {
			t.Errorf("[%s] 物理删后记录仍在：cnt=%d err=%v", b.name, hardCnt, err)
		}

		// ---- DeleteByIds：先全部 BeforeDelete，再 SQL，再全部 AfterDelete ----
		resetItHooks()
		n, err := orm.DeleteByIds[HookUser](ctx, db, alice.ID, dave.ID)
		if err != nil {
			t.Fatalf("[%s] DeleteByIds(HookUser)：%v", b.name, err)
		}
		if n != 2 {
			t.Errorf("[%s] DeleteByIds 影响 %d 行；期望 2", b.name, n)
		}
		assertItHookTrace(t, b.name,
			fmt.Sprintf("BeforeDelete:%d:", alice.ID), fmt.Sprintf("BeforeDelete:%d:", dave.ID),
			fmt.Sprintf("AfterDelete:%d:", alice.ID), fmt.Sprintf("AfterDelete:%d:", dave.ID),
		)
		visible, err := orm.Count(ctx, db, orm.NewQuery[HookUser]())
		if err != nil || visible != 0 {
			t.Errorf("[%s] 全部软删后可见行 %d err=%v；期望 0", b.name, visible, err)
		}
		unscoped, err := orm.Count(ctx, db, orm.NewQuery[HookUser]().Unscoped())
		if err != nil || unscoped != 3 {
			t.Errorf("[%s] Unscoped 行数 %d err=%v；期望 3（alice/bob/dave 软删行仍在，carol 物理删）", b.name, unscoped, err)
		}
	})
}

// TestEntityHooksAfterErrorOnRealDB：AfterDelete 返回错误时 SQL 已生效，错误原样冒泡。
func TestEntityHooksAfterErrorOnRealDB(t *testing.T) {
	forEachBackend(t, func(t *testing.T, db *orm.DB, b backend) {
		ctx := context.Background()
		resetItHooks()
		t.Cleanup(resetItHooks)
		if _, err := orm.RawExec(ctx, db, "DROP TABLE IF EXISTS it_hook_users"); err != nil {
			t.Fatalf("[%s] DROP：%v", b.name, err)
		}
		if err := db.AutoMigrate(ctx, &HookUser{}); err != nil {
			t.Fatalf("[%s] AutoMigrate：%v", b.name, err)
		}
		sentinel := errors.New("after delete 哨兵")
		itHookAfterDeleteErr = sentinel
		defer func() { itHookAfterDeleteErr = nil }()

		u := HookUser{Name: "err-user", Age: 1}
		if err := orm.Insert(ctx, db, &u); err != nil {
			t.Fatalf("[%s] Insert：%v", b.name, err)
		}
		resetItHooks() // 保留 afterDeleteErr 配置
		err := orm.ForceDeleteById[HookUser](ctx, db, u.ID)
		if !errors.Is(err, sentinel) {
			t.Fatalf("[%s] AfterDelete 错误应被包装返回，实际 %v", b.name, err)
		}
		if !strings.Contains(err.Error(), "AfterDelete") {
			t.Errorf("[%s] 错误信息应点明阶段，实际 %v", b.name, err)
		}
		cnt, rerr := orm.RawOne[int64](ctx, db, "SELECT COUNT(*) FROM it_hook_users")
		if rerr != nil || cnt != 0 {
			t.Errorf("[%s] AfterDelete 报错发生在 SQL 之后，行应已删除：cnt=%d err=%v", b.name, cnt, rerr)
		}
	})
}
