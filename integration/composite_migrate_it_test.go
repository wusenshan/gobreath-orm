package integration

import (
	"context"
	"errors"
	"strings"
	"testing"

	orm "github.com/wusenshan/gobreath-orm"
)

// ---- 复合主键真库用例 ----

type itMember struct {
	TenantID int64  `db:"tenant_id,pk"`
	UserID   int64  `db:"user_id,pk"`
	Role     string `db:"role"`
	Score    int    `db:"score"`
}

func (itMember) TableName() string { return "it_members" }

// TestCompositePKCRUD 在真库上验证复合主键的建表、唯一约束与全部读写路径。
func TestCompositePKCRUD(t *testing.T) {
	forEachBackend(t, func(t *testing.T, db *orm.DB, b backend) {
		ctx := context.Background()
		dropIt := func() {
			_, _ = orm.RawExec(ctx, db, "DROP TABLE IF EXISTS it_members")
		}
		dropIt()
		t.Cleanup(dropIt)

		if err := db.AutoMigrate(ctx, &itMember{}); err != nil {
			t.Fatalf("[%s] AutoMigrate 失败: %v", b.name, err)
		}
		seed := []itMember{
			{TenantID: 1, UserID: 10, Role: "admin", Score: 5},
			{TenantID: 1, UserID: 20, Role: "editor", Score: 7},
			{TenantID: 2, UserID: 10, Role: "viewer", Score: 1},
		}
		for i := range seed {
			if err := orm.Insert(ctx, db, &seed[i]); err != nil {
				t.Fatalf("[%s] 插入第 %d 行失败: %v", b.name, i, err)
			}
		}
		// 复合主键约束真实生效：同 (tenant_id,user_id) 重复插入必须被拒绝
		if err := orm.Insert(ctx, db, &itMember{TenantID: 1, UserID: 10, Role: "dup", Score: 0}); err == nil {
			t.Fatalf("[%s] 复合主键未生效：重复 (1,10) 插入成功", b.name)
		}

		// SelectById：按声明顺序传主键值；个数不符必须明确报错
		got, err := orm.SelectById[itMember](ctx, db, 1, 10)
		if err != nil {
			t.Fatalf("[%s] SelectById(1,10) 失败: %v", b.name, err)
		}
		if got.Role != "admin" || got.Score != 5 {
			t.Fatalf("[%s] SelectById 读回数据不对: %+v", b.name, *got)
		}
		if _, err := orm.SelectById[itMember](ctx, db, 1); !errors.Is(err, orm.ErrInvalidArgument) {
			t.Fatalf("[%s] 主键值个数不足应报 ErrInvalidArgument，实际: %v", b.name, err)
		}
		if _, err := orm.SelectById[itMember](ctx, db, 1, 10, 99); !errors.Is(err, orm.ErrInvalidArgument) {
			t.Fatalf("[%s] 主键值个数过多应报 ErrInvalidArgument，实际: %v", b.name, err)
		}

		// UpdateById：WHERE 命中完整复合主键
		if err := orm.UpdateById(ctx, db, &itMember{TenantID: 1, UserID: 10, Role: "owner", Score: 6}); err != nil {
			t.Fatalf("[%s] UpdateById 失败: %v", b.name, err)
		}
		if got, _ := orm.SelectById[itMember](ctx, db, 1, 10); got == nil || got.Role != "owner" || got.Score != 6 {
			t.Fatalf("[%s] UpdateById 未生效: %+v", b.name, got)
		}

		// Upsert：conflictCols 传 nil → 默认用全部主键列
		if err := orm.Upsert(ctx, db, &itMember{TenantID: 1, UserID: 20, Role: "writer", Score: 9}, nil); err != nil {
			t.Fatalf("[%s] Upsert(更新分支) 失败: %v", b.name, err)
		}
		if got, _ := orm.SelectById[itMember](ctx, db, 1, 20); got == nil || got.Role != "writer" || got.Score != 9 {
			t.Fatalf("[%s] Upsert 更新分支未生效: %+v", b.name, got)
		}
		if err := orm.Upsert(ctx, db, &itMember{TenantID: 3, UserID: 30, Role: "new", Score: 2}, nil); err != nil {
			t.Fatalf("[%s] Upsert(插入分支) 失败: %v", b.name, err)
		}

		// BatchUpsert：一批里同时覆盖更新与插入
		if err := orm.BatchUpsert(ctx, db, []itMember{
			{TenantID: 1, UserID: 10, Role: "batch", Score: 1},
			{TenantID: 4, UserID: 40, Role: "b2", Score: 2},
		}, nil); err != nil {
			t.Fatalf("[%s] BatchUpsert 失败: %v", b.name, err)
		}
		if got, _ := orm.SelectById[itMember](ctx, db, 1, 10); got == nil || got.Role != "batch" || got.Score != 1 {
			t.Fatalf("[%s] BatchUpsert 更新行不对: %+v", b.name, got)
		}
		if got, _ := orm.SelectById[itMember](ctx, db, 4, 40); got == nil || got.Role != "b2" {
			t.Fatalf("[%s] BatchUpsert 插入行不对: %+v", b.name, got)
		}
		if n, err := orm.Count(ctx, db, orm.NewQuery[itMember]()); err != nil || n != 5 {
			t.Fatalf("[%s] 当前应 5 行，实际 %d（err=%v）", b.name, n, err)
		}

		// SelectByKeys：元组命中
		rows, err := orm.SelectByKeys[itMember](ctx, db, []any{1, 10}, []any{4, 40})
		if err != nil {
			t.Fatalf("[%s] SelectByKeys 失败: %v", b.name, err)
		}
		if len(rows) != 2 {
			t.Fatalf("[%s] SelectByKeys 应返回 2 行，实际 %d", b.name, len(rows))
		}
		if _, err := orm.SelectByKeys[itMember](ctx, db, []any{1, 10, 99}); !errors.Is(err, orm.ErrInvalidArgument) {
			t.Fatalf("[%s] 元组长度不符应报 ErrInvalidArgument，实际: %v", b.name, err)
		}

		// UpdateByKeySets / UpdateByKeysSets
		n, err := orm.UpdateByKeySets[itMember](ctx, db, []any{1, 10}, map[string]any{"role": "kupd"})
		if err != nil || n != 1 {
			t.Fatalf("[%s] UpdateByKeySets 应影响 1 行，实际 %d（err=%v）", b.name, n, err)
		}
		n, err = orm.UpdateByKeysSets[itMember](ctx, db, [][]any{{1, 10}, {1, 20}}, map[string]any{"score": 100})
		if err != nil || n != 2 {
			t.Fatalf("[%s] UpdateByKeysSets 应影响 2 行，实际 %d（err=%v）", b.name, n, err)
		}
		if got, _ := orm.SelectById[itMember](ctx, db, 1, 10); got == nil || got.Role != "kupd" || got.Score != 100 {
			t.Fatalf("[%s] UpdateByKeySets 未生效: %+v", b.name, got)
		}
		if got, _ := orm.SelectById[itMember](ctx, db, 1, 20); got == nil || got.Score != 100 {
			t.Fatalf("[%s] UpdateByKeysSets 未生效: %+v", b.name, got)
		}

		// DeleteByKeys：只删命中的那个元组
		n, err = orm.DeleteByKeys[itMember](ctx, db, []any{1, 10})
		if err != nil || n != 1 {
			t.Fatalf("[%s] DeleteByKeys 应删除 1 行，实际 %d（err=%v）", b.name, n, err)
		}
		if _, err := orm.SelectById[itMember](ctx, db, 1, 10); !errors.Is(err, orm.ErrNotFound) {
			t.Fatalf("[%s] 删除后应查不到 (1,10)，实际 err=%v", b.name, err)
		}
		if left, err := orm.SelectByKeys[itMember](ctx, db, []any{1, 20}, []any{2, 10}); err != nil || len(left) != 2 {
			t.Fatalf("[%s] 相邻主键不应被误删，实际 %d 行（err=%v）", b.name, len(left), err)
		}

		// Save：主键非零 → UPDATE（记录不存在时明确报 ErrNotFound）；全零主键 → INSERT
		m := &itMember{TenantID: 5, UserID: 50, Role: "saved", Score: 0}
		if err := orm.Insert(ctx, db, m); err != nil {
			t.Fatalf("[%s] 插入 Save 目标行失败: %v", b.name, err)
		}
		if n, _ := orm.Count(ctx, db, orm.NewQuery[itMember]()); n != 5 {
			t.Fatalf("[%s] 插入后应 5 行，实际 %d", b.name, n)
		}
		m.Role = "saved-2"
		if err := orm.Save(ctx, db, m); err != nil {
			t.Fatalf("[%s] Save(更新) 失败: %v", b.name, err)
		}
		if got, _ := orm.SelectById[itMember](ctx, db, 5, 50); got == nil || got.Role != "saved-2" {
			t.Fatalf("[%s] Save 更新未生效: %+v", b.name, got)
		}
		if n, _ := orm.Count(ctx, db, orm.NewQuery[itMember]()); n != 5 {
			t.Fatalf("[%s] Save 更新不应新增行，实际 %d 行", b.name, n)
		}
		if err := orm.Save(ctx, db, &itMember{TenantID: 9, UserID: 99, Role: "ghost"}); !errors.Is(err, orm.ErrNotFound) {
			t.Fatalf("[%s] Save 更新不存在的复合主键应报 ErrNotFound，实际: %v", b.name, err)
		}
		if err := orm.Save(ctx, db, &itMember{Role: "zero"}); err != nil {
			t.Fatalf("[%s] Save(全零主键) 应走 INSERT，实际: %v", b.name, err)
		}
		if got, _ := orm.SelectById[itMember](ctx, db, 0, 0); got == nil || got.Role != "zero" {
			t.Fatalf("[%s] Save 全零主键插入未生效: %+v", b.name, got)
		}
	})
}

// ---- PlanMigrate / ApplyMigrate 真库用例 ----

type itPlanV1 struct {
	ID       int64  `db:"id,pk,autoincrement"`
	Name     string `db:"name"`
	Age      int    `db:"age"`
	Score    int    `db:"score"`
	Legacy   string `db:"legacy"`
	Obsolete string `db:"obsolete"`
}

func (itPlanV1) TableName() string { return "it_plan_users" }

// itPlanV2 相对 V1：legacy 改名 title（带索引）、score 由整数改字符串、新增 extra、删除 obsolete。
type itPlanV2 struct {
	ID    int64  `db:"id,pk,autoincrement"`
	Name  string `db:"name"`
	Age   int    `db:"age"`
	Score string `db:"score"`
	Title string `db:"title,index"`
	Extra int    `db:"extra"`
}

func (itPlanV2) TableName() string { return "it_plan_users" }

// TestPlanApplyMigrateRealDB 真库验证：重命名 + 类型变更 + 新增列 + 删列 + 补索引，
// 以及破坏性操作门禁与数据保留。
func TestPlanApplyMigrateRealDB(t *testing.T) {
	forEachBackend(t, func(t *testing.T, db *orm.DB, b backend) {
		ctx := context.Background()
		dropIt := func() {
			_, _ = orm.RawExec(ctx, db, "DROP TABLE IF EXISTS it_plan_users")
		}
		dropIt()
		t.Cleanup(dropIt)

		if err := db.AutoMigrate(ctx, &itPlanV1{}); err != nil {
			t.Fatalf("[%s] AutoMigrate(V1) 失败: %v", b.name, err)
		}
		if err := orm.Insert(ctx, db, &itPlanV1{Name: "alice", Age: 18, Score: 7, Legacy: "old", Obsolete: "gone"}); err != nil {
			t.Fatalf("[%s] 插入 V1 数据失败: %v", b.name, err)
		}

		opts := orm.MigrateOptions{Renames: []orm.ColumnRename{{Table: "it_plan_users", From: "legacy", To: "title"}}}

		// 计划阶段：只读，必须算出破坏性操作与完整差异
		ops, err := orm.PlanMigrate(ctx, db, opts, &itPlanV2{})
		if err != nil {
			t.Fatalf("[%s] PlanMigrate 失败: %v", b.name, err)
		}
		kinds := make([]string, len(ops))
		hasDestructive := false
		for i, op := range ops {
			kinds[i] = string(op.Kind)
			if op.Destructive {
				hasDestructive = true
			}
			if len(op.SQL) == 0 {
				t.Fatalf("[%s] 第 %d 条操作没有 SQL: %+v", b.name, i, op)
			}
		}
		if !hasDestructive {
			t.Fatalf("[%s] 计划应含破坏性操作（删列/重建表），实际: %s", b.name, strings.Join(kinds, ", "))
		}
		if b.dialect == orm.SQLite {
			if len(ops) != 1 || ops[0].Kind != orm.SchemaRebuildTable {
				t.Fatalf("[%s] SQLite 应合并为 1 条 rebuild_table，实际: %s", b.name, strings.Join(kinds, ", "))
			}
		} else {
			want := []string{"rename_column", "drop_column", "add_column", "alter_column_type", "create_index"}
			if strings.Join(kinds, ",") != strings.Join(want, ",") {
				t.Fatalf("[%s] 计划操作顺序应为 %v，实际 %v", b.name, want, kinds)
			}
		}

		// 门禁：未显式 AllowDestructive → 拒绝执行任何 DDL，表结构保持 V1
		blockedOps, err := orm.ApplyMigrate(ctx, db, opts, &itPlanV2{})
		if err == nil {
			t.Fatalf("[%s] 含破坏性操作且未允许时应被拦截", b.name)
		}
		if !strings.Contains(err.Error(), "AllowDestructive") {
			t.Fatalf("[%s] 拦截错误应提示 AllowDestructive，实际: %v", b.name, err)
		}
		if len(blockedOps) == 0 {
			t.Fatalf("[%s] 被拦截时仍应返回计划供审阅", b.name)
		}
		if oldRows, err := orm.SelectList(ctx, db, orm.NewQuery[itPlanV1]()); err != nil || len(oldRows) != 1 {
			t.Fatalf("[%s] 被拦截后表结构应保持 V1 不变（SelectList V1 失败: %v，行数 %d）", b.name, err, len(oldRows))
		}

		// 显式允许后执行
		opts.AllowDestructive = true
		applied, err := orm.ApplyMigrate(ctx, db, opts, &itPlanV2{})
		if err != nil {
			t.Fatalf("[%s] ApplyMigrate 失败: %v", b.name, err)
		}
		if len(applied) != len(ops) {
			t.Fatalf("[%s] 实际执行的操作数 %d 与计划 %d 不一致", b.name, len(applied), len(ops))
		}

		// 数据保留：存量行仍在，改名/改类型/新增列读回正确
		rows, err := orm.SelectList(ctx, db, orm.NewQuery[itPlanV2]())
		if err != nil {
			// pgx 在连接级缓存预编译语句：表结构变更后同一条 SELECT * 的首次执行必然报
			// "cached plan must not change result type"（SQLSTATE 0A000），pgx 借此把失效
			// 语句移出缓存，重试一次即重新 Prepare；lib/pq 无此缓存。
			// 不按报错文案匹配：PG 服务端语言（如中文 locale）会改变错误文本，
			// 只认英文会让非英文环境偶发红；真有别的错误时重试同样会再次报错。
			rows, err = orm.SelectList(ctx, db, orm.NewQuery[itPlanV2]())
		}
		if err != nil {
			t.Fatalf("[%s] 迁移后按 V2 查询失败: %v", b.name, err)
		}
		if len(rows) != 1 {
			t.Fatalf("[%s] 迁移后应保留 1 行，实际 %d", b.name, len(rows))
		}
		got := rows[0]
		if got.Name != "alice" || got.Age != 18 {
			t.Fatalf("[%s] 未变更列数据被破坏: %+v", b.name, got)
		}
		if got.Title != "old" {
			t.Fatalf("[%s] 重命名列应保留旧值 old，实际 %q", b.name, got.Title)
		}
		if got.Score != "7" {
			t.Fatalf("[%s] 类型变更列应读回字符串 \"7\"，实际 %q", b.name, got.Score)
		}
		if got.Extra != 0 {
			t.Fatalf("[%s] 新增列存量行应为零值，实际 %d", b.name, got.Extra)
		}

		// 幂等：迁移后再做计划应为空（含索引已存在）
		again, err := orm.PlanMigrate(ctx, db, opts, &itPlanV2{})
		if err != nil {
			t.Fatalf("[%s] 二次 PlanMigrate 失败: %v", b.name, err)
		}
		if len(again) != 0 {
			t.Fatalf("[%s] 迁移后结构已对齐，计划应为空，实际: %+v", b.name, again)
		}
	})
}

// ---- 版本化迁移（Migrate / AppliedMigrations）真库用例 ----

type itVerUserV1 struct {
	ID   int64  `db:"id,pk,autoincrement"`
	Name string `db:"name"`
}

func (itVerUserV1) TableName() string { return "it_ver_users" }

type itVerUserV2 struct {
	ID    int64  `db:"id,pk,autoincrement"`
	Name  string `db:"name"`
	Email string `db:"email"`
}

func (itVerUserV2) TableName() string { return "it_ver_users" }

// TestVersionedMigrateRealDB 真库验证：按版本执行、历史登记、重复执行跳过、
// 失败回滚且不写历史（MySQL 的 DDL 隐式提交除外）。
func TestVersionedMigrateRealDB(t *testing.T) {
	forEachBackend(t, func(t *testing.T, db *orm.DB, b backend) {
		ctx := context.Background()
		dropIt := func() {
			_, _ = orm.RawExec(ctx, db, "DROP TABLE IF EXISTS it_ver_users")
			_, _ = orm.RawExec(ctx, db, "DROP TABLE IF EXISTS "+orm.MigrationTable)
		}
		dropIt()
		t.Cleanup(dropIt)

		if err := db.AutoMigrate(ctx, &itVerUserV1{}); err != nil {
			t.Fatalf("[%s] AutoMigrate(V1) 失败: %v", b.name, err)
		}
		for _, n := range []string{"alice", "bob"} {
			u := &itVerUserV1{Name: n}
			if err := orm.Insert(ctx, db, u); err != nil {
				t.Fatalf("[%s] 插入 %s 失败: %v", b.name, n, err)
			}
		}

		var addEmailSQL string
		if b.dialect == orm.MySQL {
			addEmailSQL = "ALTER TABLE `it_ver_users` ADD COLUMN `email` VARCHAR(255)"
		} else {
			addEmailSQL = `ALTER TABLE "it_ver_users" ADD COLUMN "email" TEXT`
		}
		ph := "?"
		if b.dialect == orm.PG {
			ph = "$1"
		}
		backfillSQL := "UPDATE it_ver_users SET email = " + ph

		calls := 0
		migrations := []orm.Migration{
			{Version: "20261222_01_add_email", Name: "加 email 列", Up: []string{addEmailSQL}},
			{Version: "20261222_02_backfill", Name: "回填 email", UpFunc: func(ctx context.Context, tx *orm.DB) error {
				calls++
				_, err := orm.RawExec(ctx, tx, backfillSQL, "backfill@x.com")
				return err
			}},
		}
		if err := orm.Migrate(ctx, db, migrations...); err != nil {
			t.Fatalf("[%s] Migrate 失败: %v", b.name, err)
		}

		rows, err := orm.SelectList(ctx, db, orm.NewQuery[itVerUserV2]())
		if err != nil {
			t.Fatalf("[%s] 迁移后按 V2 查询失败: %v", b.name, err)
		}
		if len(rows) != 2 {
			t.Fatalf("[%s] 应保留 2 行，实际 %d", b.name, len(rows))
		}
		for _, r := range rows {
			if r.Email != "backfill@x.com" {
				t.Fatalf("[%s] 回填未生效: %+v", b.name, r)
			}
		}

		applied, err := orm.AppliedMigrations(ctx, db)
		if err != nil {
			t.Fatalf("[%s] AppliedMigrations 失败: %v", b.name, err)
		}
		if len(applied) != 2 || applied[0].Version != "20261222_01_add_email" || applied[1].Version != "20261222_02_backfill" {
			t.Fatalf("[%s] 迁移历史不对: %+v", b.name, applied)
		}
		for _, a := range applied {
			if a.AppliedAt.IsZero() {
				t.Fatalf("[%s] 迁移历史 %s 的时间未解析出来", b.name, a.Version)
			}
		}

		// 重复执行：已应用版本全部跳过，UpFunc 不再调用
		if err := orm.Migrate(ctx, db, migrations...); err != nil {
			t.Fatalf("[%s] 重复 Migrate 失败: %v", b.name, err)
		}
		if calls != 1 {
			t.Fatalf("[%s] 已应用版本的 UpFunc 不应再执行，实际调用 %d 次", b.name, calls)
		}

		// 失败的迁移：返回错误、不写历史；PG/SQLite 的 DDL 随事务回滚
		var failAddSQL string
		if b.dialect == orm.MySQL {
			failAddSQL = "ALTER TABLE `it_ver_users` ADD COLUMN `tmp_rollback_col` VARCHAR(255)"
		} else {
			failAddSQL = `ALTER TABLE "it_ver_users" ADD COLUMN "tmp_rollback_col" TEXT`
		}
		fail := orm.Migration{
			Version: "20261222_03_fail",
			Name:    "会失败",
			Up:      []string{failAddSQL},
			UpFunc: func(ctx context.Context, tx *orm.DB) error {
				return errors.New("intentional")
			},
		}
		err = orm.Migrate(ctx, db, fail)
		if err == nil {
			t.Fatalf("[%s] 失败的迁移应返回错误", b.name)
		}
		for _, frag := range []string{"20261222_03_fail", "intentional"} {
			if !strings.Contains(err.Error(), frag) {
				t.Fatalf("[%s] 错误信息应含 %q，实际: %v", b.name, frag, err)
			}
		}
		applied, err = orm.AppliedMigrations(ctx, db)
		if err != nil || len(applied) != 2 {
			t.Fatalf("[%s] 失败的迁移不应记入历史，实际 %d 条（err=%v）", b.name, len(applied), err)
		}
		exists, err := orm.ColumnExists(ctx, db, "it_ver_users", "tmp_rollback_col")
		if err != nil {
			t.Fatalf("[%s] ColumnExists 失败: %v", b.name, err)
		}
		if b.dialect == orm.MySQL {
			// MySQL 的 DDL 隐式提交，加列已生效无法回滚（文档已注明）
			if !exists {
				t.Fatalf("[%s] MySQL DDL 隐式提交，tmp_rollback_col 应已存在", b.name)
			}
		} else if exists {
			t.Fatalf("[%s] 失败迁移的 ADD COLUMN 应随事务回滚，但列仍存在", b.name)
		}

		// 修复后重跑原有迁移不受影响（全部跳过）
		if err := orm.Migrate(ctx, db, migrations...); err != nil {
			t.Fatalf("[%s] 失败后重跑已应用迁移失败: %v", b.name, err)
		}
	})
}
