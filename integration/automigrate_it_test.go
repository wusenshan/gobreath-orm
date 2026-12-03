package integration

import (
	"context"
	"fmt"
	"strings"
	"testing"

	orm "github.com/wusenshan/gobreath-orm"
)

// ---- AutoMigrate：复合唯一/复合索引（v0.1.16 起） ----

// itCompMember 复合唯一唯一性 (org_id, user_id) + 单列唯一 email + 复合普通索引 (org_id, user_id)。
type itCompMember struct {
	ID     int64  `db:"id,pk,autoincrement"`
	OrgID  int64  `db:"org_id,unique:user_id"`
	UserID int64  `db:"user_id"`
	Email  string `db:"email,unique"`
}

func (itCompMember) TableName() string { return "it_comp_members" }

func TestAutoMigrateCompositeUnique(t *testing.T) {
	forEachBackend(t, func(t *testing.T, db *orm.DB, b backend) {
		ctx := context.Background()
		if err := db.AutoMigrate(ctx, &itCompMember{}); err != nil {
			t.Fatalf("[%s] AutoMigrate 失败: %v", b.name, err)
		}
		if err := db.AutoMigrate(ctx, &itCompMember{}); err != nil {
			t.Fatalf("[%s] AutoMigrate 二次执行应幂等: %v", b.name, err)
		}
		clean := func() {
			_, _ = orm.RawExec(ctx, db, "DROP TABLE IF EXISTS it_comp_members")
		}
		t.Cleanup(clean)

		if err := orm.Insert(ctx, db, &itCompMember{OrgID: 1, UserID: 100, Email: "a@x.com"}); err != nil {
			t.Fatalf("[%s] 首次插入失败: %v", b.name, err)
		}
		if err := orm.Insert(ctx, db, &itCompMember{OrgID: 1, UserID: 200, Email: "b@x.com"}); err != nil {
			t.Fatalf("[%s] 同 org 不同 user 应可插入: %v", b.name, err)
		}
		// 复合唯一命中：同 (org_id, user_id) 再次插入必须被唯一索引拒绝。
		err := orm.Insert(ctx, db, &itCompMember{OrgID: 1, UserID: 100, Email: "c@x.com"})
		if err == nil {
			t.Fatalf("[%s] 复合唯一索引未生效：同 (org_id,user_id) 重复插入未报错", b.name)
		}
		// 单列唯一仍独立生效。
		if err := orm.Insert(ctx, db, &itCompMember{OrgID: 9, UserID: 999, Email: "a@x.com"}); err == nil {
			t.Fatalf("[%s] 单列唯一 email 未生效", b.name)
		}
	})
}

// ---- AutoMigrate：StrictTypeCheck 类型漂移检测（v0.1.16 起，默认关闭） ----

type itDrift struct {
	ID   int64  `db:"id,pk,autoincrement"`
	Name string `db:"name"`
}

func (itDrift) TableName() string { return "it_drift" }

// driftDDL 按方言建一张 name 列**故意建错类型**的表（整数列，模型里 Name 是 string）。
func driftDDL(b backend, nameColType string) string {
	switch b.name {
	case "postgres", "postgres-libpq":
		return "CREATE TABLE it_drift (id bigserial PRIMARY KEY, name " + nameColType + ")"
	case "mysql":
		return "CREATE TABLE it_drift (id BIGINT AUTO_INCREMENT PRIMARY KEY, name " + nameColType + ")"
	default:
		return "CREATE TABLE it_drift (id INTEGER PRIMARY KEY AUTOINCREMENT, name " + nameColType + ")"
	}
}

func TestAutoMigrateStrictTypeCheck(t *testing.T) {
	forEachBackend(t, func(t *testing.T, db *orm.DB, b backend) {
		ctx := context.Background()
		dropIt := func() {
			_, _ = orm.RawExec(ctx, db, "DROP TABLE IF EXISTS it_drift")
		}
		dropIt()
		t.Cleanup(dropIt)

		// 正确类型的表：StrictTypeCheck 开启也必须通过。
		okType := map[string]string{
			"postgres": "text", "postgres-libpq": "text",
			"mysql": "VARCHAR(255)",
		}[b.name]
		if okType == "" {
			okType = "TEXT" // sqlite
		}
		if _, err := orm.RawExec(ctx, db, driftDDL(b, okType)); err != nil {
			t.Fatalf("[%s] 建正确类型表失败: %v", b.name, err)
		}
		strict := orm.Config{Driver: b.driver, DSN: b.dsn, StrictTypeCheck: true, MaxOpenConns: b.maxOpen, MaxIdleConns: b.maxOpen}
		sdb, err := orm.Open(strict)
		if err != nil {
			t.Fatalf("[%s] Open 失败: %v", b.name, err)
		}
		if err := sdb.AutoMigrate(ctx, &itDrift{}); err != nil {
			t.Fatalf("[%s] 类型一致时 StrictTypeCheck 不应报错: %v", b.name, err)
		}

		// 故意漂移的表：name 建成整数列，模型是 string —— 必须显式报错。
		if _, err := orm.RawExec(ctx, db, "DROP TABLE IF EXISTS it_drift"); err != nil {
			t.Fatalf("[%s] 清表失败: %v", b.name, err)
		}
		badType := map[string]string{
			"postgres": "integer", "postgres-libpq": "integer", "mysql": "BIGINT",
		}[b.name]
		if badType == "" {
			badType = "INTEGER" // sqlite
		}
		if _, err := orm.RawExec(ctx, db, driftDDL(b, badType)); err != nil {
			t.Fatalf("[%s] 建漂移表失败: %v", b.name, err)
		}
		err = sdb.AutoMigrate(ctx, &itDrift{})
		if err == nil {
			t.Fatalf("[%s] 类型漂移未被检测到：StrictTypeCheck 开启但 name 列整数 vs 模型 string 未报错", b.name)
		}
		if !strings.Contains(err.Error(), "类型漂移") {
			t.Fatalf("[%s] 报错应说明类型漂移，实际: %v", b.name, err)
		}

		// 默认关闭（不传 StrictTypeCheck）时行为不变：漂移静默放行（只补列不改列的兼容语义）。
		plain := orm.Config{Driver: b.driver, DSN: b.dsn, MaxOpenConns: b.maxOpen, MaxIdleConns: b.maxOpen}
		pdb, err := orm.Open(plain)
		if err != nil {
			t.Fatalf("[%s] Open 失败: %v", b.name, err)
		}
		if err := pdb.AutoMigrate(ctx, &itDrift{}); err != nil {
			t.Fatalf("[%s] 默认关闭 StrictTypeCheck 时不应报错: %v", b.name, err)
		}
	})
}

// ---- BatchUpsert：自增主键回填（v0.1.16 起） ----

type itBUItem struct {
	ID   int64  `db:"id,pk,autoincrement"`
	Code string `db:"code,unique"`
	Name string `db:"name"`
}

func (itBUItem) TableName() string { return "it_bu_items" }

func TestBatchUpsertBackfillsPKs(t *testing.T) {
	forEachBackend(t, func(t *testing.T, db *orm.DB, b backend) {
		ctx := context.Background()
		dropIt := func() {
			_, _ = orm.RawExec(ctx, db, "DROP TABLE IF EXISTS it_bu_items")
		}
		dropIt()
		t.Cleanup(dropIt)
		if err := db.AutoMigrate(ctx, &itBUItem{}); err != nil {
			t.Fatalf("[%s] AutoMigrate 失败: %v", b.name, err)
		}

		// 插入批：主键全零 → 数据库发号并逐行回填。
		first := []itBUItem{
			{Code: "c1", Name: "n1"},
			{Code: "c2", Name: "n2"},
			{Code: "c3", Name: "n3"},
		}
		if err := orm.BatchUpsert(ctx, db, first, []string{"code"}); err != nil {
			t.Fatalf("[%s] BatchUpsert 插入失败: %v", b.name, err)
		}
		for i, e := range first {
			if e.ID == 0 {
				t.Fatalf("[%s] 第 %d 行自增主键未回填", b.name, i)
			}
		}
		if first[0].ID == first[1].ID || first[1].ID == first[2].ID {
			t.Fatalf("[%s] 回填主键应各不相同：%v", b.name, []int64{first[0].ID, first[1].ID, first[2].ID})
		}

		// 更新批：同 code、主键留零 → upsert 命中已有行，回填的应是**已存在行**的主键。
		second := []itBUItem{
			{Code: "c1", Name: "n1-updated"},
			{Code: "c3", Name: "n3-updated"},
		}
		if err := orm.BatchUpsert(ctx, db, second, []string{"code"}); err != nil {
			t.Fatalf("[%s] BatchUpsert 更新失败: %v", b.name, err)
		}
		if second[0].ID != first[0].ID {
			t.Fatalf("[%s] upsert 更新分支回填的主键 %d 应等于已存在行的主键 %d", b.name, second[0].ID, first[0].ID)
		}
		if second[1].ID != first[2].ID {
			t.Fatalf("[%s] upsert 更新分支回填的主键 %d 应等于已存在行的主键 %d", b.name, second[1].ID, first[2].ID)
		}
		// 数据本身也要真的更新了。
		got, err := orm.SelectById[itBUItem](ctx, db, first[0].ID)
		if err != nil {
			t.Fatalf("[%s] 回查失败: %v", b.name, err)
		}
		if got.Name != "n1-updated" {
			t.Fatalf("[%s] upsert 更新未生效，name=%q", b.name, got.Name)
		}
	})
}

// itBUMany 多列模型：把每批行数压小，验证「回填 + 按参数上限分批」叠加正确。
type itBUMany struct {
	ID  int64  `db:"id,pk,autoincrement"`
	C1  string `db:"c1"`
	C2  string `db:"c2"`
	C3  string `db:"c3"`
	C4  string `db:"c4"`
	C5  string `db:"c5"`
	C6  string `db:"c6"`
	C7  string `db:"c7"`
	C8  string `db:"c8"`
	C9  string `db:"c9"`
	C10 string `db:"c10"`
}

func (itBUMany) TableName() string { return "it_bu_many" }

func TestBatchUpsertBackfillAcrossChunks(t *testing.T) {
	forEachBackend(t, func(t *testing.T, db *orm.DB, b backend) {
		ctx := context.Background()
		dropIt := func() {
			_, _ = orm.RawExec(ctx, db, "DROP TABLE IF EXISTS it_bu_many")
		}
		dropIt()
		t.Cleanup(dropIt)
		if err := db.AutoMigrate(ctx, &itBUMany{}); err != nil {
			t.Fatalf("[%s] AutoMigrate 失败: %v", b.name, err)
		}
		// 11 可写列 → SQLite 每批 ~2977 行、PG/MySQL ~5952 行；取 6001 行保证跨批。
		const total = 6001
		ents := make([]itBUMany, 0, total)
		for i := 0; i < total; i++ {
			ents = append(ents, itBUMany{C1: "x", C2: "x", C3: "x", C4: "x", C5: "x",
				C6: "x", C7: "x", C8: "x", C9: "x", C10: "x"})
		}
		if err := orm.BatchUpsert(ctx, db, ents, nil); err != nil {
			t.Fatalf("[%s] BatchUpsert 失败: %v", b.name, err)
		}
		seen := make(map[int64]struct{}, total)
		for i, e := range ents {
			if e.ID == 0 {
				t.Fatalf("[%s] 第 %d 行主键未回填", b.name, i)
			}
			if _, dup := seen[e.ID]; dup {
				t.Fatalf("[%s] 主键 %d 被回填到多行（错位回填）", b.name, e.ID)
			}
			seen[e.ID] = struct{}{}
		}
	})
}

// TestAutoMigrateCompositeUnknownColumnPanic 复合索引成员拼错 → 解析期 panic（模型级错误）。
func TestAutoMigrateCompositeUnknownColumnPanic(t *testing.T) {
	type badCompMember struct {
		A int64 `db:"a,unique:no_such_col"`
	}
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("成员列拼错应 panic")
		}
		if msg := fmt.Sprint(r); !strings.Contains(msg, "不是模型中的列") {
			t.Fatalf("panic 应指出成员列不存在，实际: %v", r)
		}
	}()
	_ = orm.NewQuery[badCompMember]() // 触发模型解析 → 校验复合索引成员
}
