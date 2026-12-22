package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// ---- 复合主键 ----
//
// 覆盖：解析期元数据（pks 顺序 / pk 留 nil / 含自增列仍 panic）、三方言建表 DDL、
// 按主键 CRUD 的 SQL 形状与参数顺序、元组 API（ByKeys / ByKeySets）、实体路径
// （UpdateById / Save / Upsert / BatchUpsert / UpdateByIds）、Remove 审计事件、
// 单列 API 在复合模型上的明确报错、Preload 守卫、OmitZero 与主键保护。

type Membership struct {
	TenantId int64  `db:"tenant_id,pk"`
	UserId   int64  `db:"user_id,pk"`
	Role     string `db:"role"`
	Score    int    `db:"score"`
}

func (Membership) TableName() string { return "memberships" }

type MembershipVersioned struct {
	TenantId int64  `db:"tenant_id,pk"`
	UserId   int64  `db:"user_id,pk"`
	Role     string `db:"role"`
	Version  int64  `db:"version,version"`
}

func (MembershipVersioned) TableName() string { return "membership_versions" }

type MembershipSoft struct {
	TenantId int64  `db:"tenant_id,pk"`
	UserId   int64  `db:"user_id,pk"`
	Role     string `db:"role"`
	Deleted  int    `db:"deleted,logic"`
}

func (MembershipSoft) TableName() string { return "membership_softs" }

type TenantDoc struct {
	TenantId string `db:"tenant_id,pk"`
	DocId    string `db:"doc_id,pk"`
	Title    string `db:"title,index"`
}

func (TenantDoc) TableName() string { return "tenant_docs" }

// ---- 解析期 ----

func TestParseMetaCompositePK(t *testing.T) {
	m := parseMeta(reflect.TypeOf(Membership{}))
	if !m.hasPK() || !m.compositePK() {
		t.Fatalf("应为复合主键模型，实际 hasPK=%v compositePK=%v", m.hasPK(), m.compositePK())
	}
	if m.pk != nil {
		t.Fatalf("复合主键时 meta.pk 必须为 nil（防止旧代码静默只取一列），实际 %+v", m.pk)
	}
	if got := m.pkColNames(); len(got) != 2 || got[0] != "tenant_id" || got[1] != "user_id" {
		t.Fatalf("主键列应按声明顺序为 [tenant_id user_id]，实际 %v", got)
	}
	if len(m.pks) != 2 || m.pks[0] != &m.fields[0] || m.pks[1] != &m.fields[1] {
		t.Fatalf("pks 应指向 m.fields 的元素本身，实际 %+v", m.pks)
	}
}

func TestParseMetaCompositePKOrderFollowsDeclaration(t *testing.T) {
	type triple struct {
		A int64 `db:"a,pk"`
		B int64 `db:"b"`
		C int64 `db:"c,pk"`
		D int64 `db:"d,pk"`
	}
	m := parseMeta(reflect.TypeOf(triple{}))
	if got := m.pkColNames(); len(got) != 3 || got[0] != "a" || got[1] != "c" || got[2] != "d" {
		t.Fatalf("三列复合主键顺序应为 [a c d]，实际 %v", got)
	}
	if m.pk != nil {
		t.Fatal("三列复合主键 meta.pk 也必须为 nil")
	}
}

// TestParseMetaCompositePKWithAutoIncPanics 复合主键混入自增列仍要拦截，且诊断信息点名列。
func TestParseMetaCompositePKWithAutoIncPanics(t *testing.T) {
	type mixed struct {
		TenantId int64 `db:"tenant_id,pk"`
		UserId   int64 `db:"user_id,pk,autoincrement"`
	}
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("复合主键含 autoincrement 列应 panic，实际没有")
		}
		msg := fmt.Sprint(r)
		for _, want := range []string{"tenant_id", "user_id", "复合主键", "autoincrement"} {
			if !strings.Contains(msg, want) {
				t.Fatalf("panic 信息应包含 %q，实际: %s", want, msg)
			}
		}
	}()
	parseMeta(reflect.TypeOf(mixed{}))
}

// TestParseMetaSinglePKUnaffected 单列主键路径行为不变。
func TestParseMetaSinglePKUnaffected(t *testing.T) {
	type single struct {
		Id   int64  `db:"id,pk,autoincrement"`
		Name string `db:"name"`
	}
	m := parseMeta(reflect.TypeOf(single{}))
	if m.pk == nil || m.pk.colName != "id" {
		t.Fatalf("pk 应指向 id 列，实际 %+v", m.pk)
	}
	if !m.pk.autoInc {
		t.Fatal("id 列应保留 autoincrement 标记")
	}
	if !m.hasPK() || m.compositePK() {
		t.Fatalf("单列主键应 hasPK=true compositePK=false，实际 %v/%v", m.hasPK(), m.compositePK())
	}
	if len(m.pks) != 1 || m.pks[0] != m.pk {
		t.Fatalf("单列主键 pks 应只有一个元素且等于 pk，实际 %+v", m.pks)
	}
	// 主键指针必须直接指向 m.fields 的元素：旧实现是循环内 `&m.fields[len-1]`，
	// 一旦后续 append 触发扩容就会指向**旧底层数组的副本**，从此与 m.fields 脱钩。
	if m.pk != &m.fields[0] {
		t.Fatal("pk 应指向 m.fields[0] 本身，而不是它的副本")
	}
}

// TestParseMetaInferredPK 「无 ,pk 时按字段名 ID 推断」这条路径同样要填好 pk。
func TestParseMetaInferredPK(t *testing.T) {
	type inferred struct {
		Id   int64
		Name string
	}
	m := parseMeta(reflect.TypeOf(inferred{}))
	if m.pk == nil || m.pk.colName != "id" {
		t.Fatalf("推断路径应填好 pk，实际 %+v", m.pk)
	}
	if !m.fields[0].pk {
		t.Fatal("被推断为主键的字段应置 pk=true")
	}
	if m.pk != &m.fields[0] {
		t.Fatal("推断出的主键指针也应指向 m.fields 的元素本身")
	}
}

// TestParseMetaNoPK 无主键模型不得误填 pk（DeleteById 等要据此报错）。
func TestParseMetaNoPK(t *testing.T) {
	type noPK struct {
		Name string `db:"name"`
		Age  int    `db:"age"`
	}
	m := parseMeta(reflect.TypeOf(noPK{}))
	if m.pk != nil || m.hasPK() || len(m.pks) != 0 {
		t.Fatalf("无主键模型应 pk=nil 且 pks 为空，实际 pk=%+v pks=%v", m.pk, m.pks)
	}
}

// ---- 建表 DDL ----

func TestCompositePKDDL(t *testing.T) {
	meta := getMeta[Membership]()
	cases := []struct {
		name      string
		d         Dialect
		pkClause  string
		tenantDef string // 列定义片段（确认没有内联 PRIMARY KEY）
	}{
		{"sqlite", SQLite, `PRIMARY KEY ("tenant_id", "user_id")`, `"tenant_id" BIGINT,`},
		{"postgres", PG, `PRIMARY KEY ("tenant_id", "user_id")`, `"tenant_id" BIGINT,`},
		{"mysql", MySQL, "PRIMARY KEY (`tenant_id`, `user_id`)", "`tenant_id` BIGINT,"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stmts := migrateStatements(meta, c.d, "")
			create := stmts[0]
			if !strings.Contains(create, c.pkClause) {
				t.Fatalf("建表语句应含表级复合主键约束 %q，实际:\n%s", c.pkClause, create)
			}
			if !strings.Contains(create, c.tenantDef) {
				t.Fatalf("复合主键列不应内联 PRIMARY KEY，期望列定义 %q，实际:\n%s", c.tenantDef, create)
			}
			if strings.Count(strings.ToUpper(create), "PRIMARY KEY") != 1 {
				t.Fatalf("建表语句应恰有一个 PRIMARY KEY，实际:\n%s", create)
			}
		})
	}
}

func TestCompositePKDDLWithIndex(t *testing.T) {
	stmts := migrateStatements(getMeta[TenantDoc](), SQLite, "")
	if len(stmts) != 2 {
		t.Fatalf("应有建表 + 1 条索引，实际 %d 条: %v", len(stmts), stmts)
	}
	if !strings.Contains(stmts[0], `PRIMARY KEY ("tenant_id", "doc_id")`) {
		t.Fatalf("缺复合主键约束:\n%s", stmts[0])
	}
	if !strings.Contains(stmts[1], `CREATE INDEX IF NOT EXISTS "idx_tenant_docs_title" ON "tenant_docs" ("title")`) {
		t.Fatalf("索引 SQL 错误: %s", stmts[1])
	}
}

// ---- 写路径 SQL（实体携带主键）----

func newCompositeMockDB(t *testing.T, d Dialect) *DB {
	t.Helper()
	sqlDB, err := sql.Open("ormmock", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	return NewDB(sqlDB, d)
}

func TestCompositePKInsert(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)
	recQuery, recArgs = "", nil
	m := &Membership{TenantId: 7, UserId: 9, Role: "admin", Score: 5}
	if err := Insert(ctx, db, m); err != nil {
		t.Fatalf("Insert 失败: %v", err)
	}
	if !strings.Contains(recQuery, `INSERT INTO "memberships" ("tenant_id", "user_id", "role", "score") VALUES (?, ?, ?, ?)`) {
		t.Fatalf("Insert SQL 错误: %s", recQuery)
	}
	if len(recArgs) != 4 || recArgs[0] != int64(7) || recArgs[1] != int64(9) || recArgs[2] != "admin" {
		t.Fatalf("Insert 参数错误: %v", recArgs)
	}
	if m.TenantId != 7 || m.UserId != 9 {
		t.Fatalf("复合主键不应被回填改写: %+v", *m)
	}
}

func TestCompositePKUpdateById(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)
	recQuery, recArgs = "", nil
	m := &Membership{TenantId: 7, UserId: 9, Role: "editor", Score: 3}
	if err := UpdateById(ctx, db, m); err != nil {
		t.Fatalf("UpdateById 失败: %v", err)
	}
	if !strings.Contains(recQuery, `UPDATE "memberships" SET "role" = ?, "score" = ? WHERE "tenant_id" = ? AND "user_id" = ?`) {
		t.Fatalf("UpdateById SQL 错误: %s", recQuery)
	}
	want := []any{"editor", int64(3), int64(7), int64(9)}
	assertArgs(t, recArgs, want)
}

func TestCompositePKUpdateByIdVersioned(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)
	recQuery, recArgs = "", nil
	m := &MembershipVersioned{TenantId: 7, UserId: 9, Role: "editor", Version: 4}
	if err := UpdateById(ctx, db, m); err != nil {
		t.Fatalf("UpdateById(version) 失败: %v", err)
	}
	if !strings.Contains(recQuery, `SET "role" = ?, "version" = "version" + 1 WHERE "tenant_id" = ? AND "user_id" = ? AND "version" = ?`) {
		t.Fatalf("带乐观锁的 UpdateById SQL 错误: %s", recQuery)
	}
	assertArgs(t, recArgs, []any{"editor", int64(7), int64(9), int64(4)})
	if m.Version != 5 {
		t.Fatalf("版本号应回写为 5，实际 %d", m.Version)
	}
}

func TestCompositePKUpsertDialects(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		d      Dialect
		frag   string
		arg1   any // 第三个参数（role）的占位形式仅用于确认参数顺序
		hasArg bool
	}{
		{
			"sqlite", SQLite,
			`INSERT INTO "memberships" ("tenant_id", "user_id", "role", "score") VALUES (?, ?, ?, ?) ON CONFLICT("tenant_id", "user_id") DO UPDATE SET "role" = excluded."role", "score" = excluded."score"`,
			"admin", true,
		},
		{
			"postgres", PG,
			`INSERT INTO "memberships" ("tenant_id", "user_id", "role", "score") VALUES ($1, $2, $3, $4) ON CONFLICT ("tenant_id", "user_id") DO UPDATE SET "role" = EXCLUDED."role", "score" = EXCLUDED."score"`,
			"admin", true,
		},
		{
			"mysql", MySQL,
			"INSERT INTO `memberships` (`tenant_id`, `user_id`, `role`, `score`) VALUES (?, ?, ?, ?) ON DUPLICATE KEY UPDATE `role` = VALUES(`role`), `score` = VALUES(`score`)",
			"admin", true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			db := newCompositeMockDB(t, c.d)
			recQuery, recArgs = "", nil
			m := &Membership{TenantId: 7, UserId: 9, Role: "admin", Score: 5}
			if err := Upsert(ctx, db, m, nil); err != nil {
				t.Fatalf("Upsert 失败: %v", err)
			}
			if recQuery != c.frag {
				t.Fatalf("Upsert SQL 不符\n期望: %s\n实际: %s", c.frag, recQuery)
			}
			assertArgs(t, recArgs, []any{int64(7), int64(9), "admin", int64(5)})
		})
	}
}

func TestCompositePKBatchUpsert(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)
	recQuery, recArgs = "", nil
	ents := []Membership{
		{TenantId: 1, UserId: 2, Role: "a", Score: 1},
		{TenantId: 3, UserId: 4, Role: "b", Score: 2},
	}
	if err := BatchUpsert(ctx, db, ents, nil); err != nil {
		t.Fatalf("BatchUpsert 失败: %v", err)
	}
	if !strings.Contains(recQuery, `INSERT INTO "memberships" ("tenant_id", "user_id", "role", "score") VALUES (?, ?, ?, ?), (?, ?, ?, ?) ON CONFLICT("tenant_id", "user_id") DO UPDATE SET "role" = excluded."role", "score" = excluded."score"`) {
		t.Fatalf("BatchUpsert SQL 错误: %s", recQuery)
	}
	if len(recArgs) != 8 {
		t.Fatalf("BatchUpsert 参数应为 8 个，实际 %d: %v", len(recArgs), recArgs)
	}
}

func TestCompositePKUpdateByIds(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)
	recQuery, recArgs = "", nil
	ents := []Membership{
		{TenantId: 1, UserId: 2, Role: "a"},
		{TenantId: 1, UserId: 3, Role: "b"},
	}
	if err := UpdateByIds(ctx, db, ents); err != nil {
		t.Fatalf("UpdateByIds 失败: %v", err)
	}
	if !strings.Contains(recQuery, `WHERE "tenant_id" = ? AND "user_id" = ?`) {
		t.Fatalf("最后一条 Update SQL 应带全部主键列: %s", recQuery)
	}
	assertArgs(t, recArgs, []any{"b", int64(0), int64(1), int64(3)})

	// 任一主键列零值都必须报错并点名缺的列。
	err := UpdateByIds(ctx, db, []Membership{{TenantId: 1, UserId: 0, Role: "x"}})
	if err == nil || !strings.Contains(err.Error(), "复合主键") || !strings.Contains(err.Error(), "user_id") {
		t.Fatalf("复合主键零值应报错并点名 user_id，实际: %v", err)
	}
}

func TestCompositePKSave(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)

	// 全部主键列为零 → Insert
	recQuery = ""
	if err := Save(ctx, db, &Membership{Role: "new"}); err != nil {
		t.Fatalf("Save(零主键) 失败: %v", err)
	}
	if !strings.HasPrefix(recQuery, `INSERT INTO "memberships"`) {
		t.Fatalf("Save(全零主键) 应走 Insert，实际: %s", recQuery)
	}

	// 任一主键列非零 → Update（WHERE 带全部主键列）
	recQuery = ""
	if err := Save(ctx, db, &Membership{TenantId: 1, UserId: 2, Role: "upd"}); err != nil {
		t.Fatalf("Save(非零主键) 失败: %v", err)
	}
	if !strings.Contains(recQuery, `UPDATE "memberships" SET "role" = ?, "score" = ? WHERE "tenant_id" = ? AND "user_id" = ?`) {
		t.Fatalf("Save(非零主键) 应走全列更新，实际: %s", recQuery)
	}
}

func TestCompositePKOmitZeroKeepsPK(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)
	recQuery, recArgs = "", nil
	// OmitZero 下 role/score 零值都被跳过，但主键列永不剔除（INSERT 必须有完整主键）。
	if err := Insert(ctx, db, &Membership{TenantId: 1, UserId: 2}, OmitZero()); err != nil {
		t.Fatalf("Insert OmitZero 失败: %v", err)
	}
	if recQuery != `INSERT INTO "memberships" ("tenant_id", "user_id") VALUES (?, ?)` {
		t.Fatalf("OmitZero 应保留主键列、跳过零值 role/score: %s", recQuery)
	}
	assertArgs(t, recArgs, []any{1, 2})
}

// ---- 按主键单条 API（变参）----

// assertArgs 按「归一化键」比较绑定参数：驱动/mock 会把 Go int 规范成 int64，
// 直接 != 比较会把 int(1) 与 int64(1) 判为不等（keyOf 统一成 "n:1"）。
func assertArgs(t *testing.T, got, want []any) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("参数个数不符：期望 %d 个 %v，实际 %d 个 %v", len(want), want, len(got), got)
	}
	for i := range want {
		gk, gok := keyOf(got[i])
		wk, wok := keyOf(want[i])
		same := gok == wok && ((gok && gk == wk) || (!gok && reflect.DeepEqual(got[i], want[i])))
		if !same {
			t.Fatalf("第 %d 个参数不符：期望 %v，实际 %v（全部：%v）", i, want[i], got[i], got)
		}
	}
}

func TestCompositePKSelectById(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)
	registerRemoveRows(t, `SELECT * FROM "memberships" WHERE "tenant_id" = ? AND "user_id" = ?`,
		[]string{"tenant_id", "user_id", "role", "score"},
		[][]driver.Value{{int64(7), int64(9), "admin", int64(5)}})
	recQuery, recArgs = "", nil
	m, err := SelectById[Membership](ctx, db, 7, 9)
	if err != nil {
		t.Fatalf("SelectById 失败: %v", err)
	}
	if m.TenantId != 7 || m.UserId != 9 || m.Role != "admin" || m.Score != 5 {
		t.Fatalf("扫描结果错误: %+v", *m)
	}
	assertArgs(t, recArgs, []any{int64(7), int64(9)})
	if !strings.Contains(recQuery, `WHERE "tenant_id" = ? AND "user_id" = ?`) {
		t.Fatalf("SelectById SQL 错误: %s", recQuery)
	}
}

func TestCompositePKSelectByIdPGPlaceholders(t *testing.T) {
	ctx := context.Background()
	db := newCompositeMockDB(t, PG)
	recQuery, recArgs = "", nil
	_, err := SelectById[Membership](ctx, db, 7, 9)
	if err != nil && !errors.Is(err, ErrNotFound) {
		t.Fatalf("SelectById(PG) 意外错误: %v", err)
	}
	if !strings.Contains(recQuery, `WHERE "tenant_id" = $1 AND "user_id" = $2`) {
		t.Fatalf("PG 占位符应连续编号: %s", recQuery)
	}
	assertArgs(t, recArgs, []any{int64(7), int64(9)})
}

func TestCompositePKSelectByIdArgCount(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)
	if _, err := SelectById[Membership](ctx, db, 7); err == nil {
		t.Fatal("复合主键只传 1 个值应报错")
	} else if !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("应包装 ErrInvalidArgument，实际: %v", err)
	} else {
		for _, want := range []string{"tenant_id", "user_id", "2 个值", "1 个"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("错误信息应含 %q，实际: %v", want, err)
			}
		}
	}
	if _, err := SelectById[Membership](ctx, db, 7, 9, 11); err == nil {
		t.Fatal("复合主键传 3 个值应报错")
	}
	if _, err := SelectById[User](ctx, db); err == nil {
		t.Fatal("单列主键不传值应报错")
	}
}

func TestCompositePKDeleteById(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)
	recQuery, recArgs = "", nil
	if err := DeleteById[Membership](ctx, db, 7, 9); err != nil {
		t.Fatalf("DeleteById 失败: %v", err)
	}
	if recQuery != `DELETE FROM "memberships" WHERE "tenant_id" = ? AND "user_id" = ?` {
		t.Fatalf("DeleteById SQL 错误: %s", recQuery)
	}
	assertArgs(t, recArgs, []any{int64(7), int64(9)})

	recQuery, recArgs = "", nil
	if err := ForceDeleteById[Membership](ctx, db, 7, 9); err != nil {
		t.Fatalf("ForceDeleteById 失败: %v", err)
	}
	if recQuery != `DELETE FROM "memberships" WHERE "tenant_id" = ? AND "user_id" = ?` {
		t.Fatalf("ForceDeleteById SQL 错误: %s", recQuery)
	}
	if err := DeleteById[Membership](ctx, db, 7); err == nil {
		t.Fatal("DeleteById 参数个数不符应报错")
	}
	if err := ForceDeleteById[Membership](ctx, db, 7); err == nil {
		t.Fatal("ForceDeleteById 参数个数不符应报错")
	}
}

func TestCompositePKDeleteByIdSoft(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)
	recQuery, recArgs = "", nil
	if err := DeleteById[MembershipSoft](ctx, db, 7, 9); err != nil {
		t.Fatalf("DeleteById(软删) 失败: %v", err)
	}
	if recQuery != `UPDATE "membership_softs" SET "deleted" = ? WHERE "tenant_id" = ? AND "user_id" = ? AND "deleted" = 0` {
		t.Fatalf("软删 SQL 错误: %s", recQuery)
	}
	// SET 的删除值占参数 1，主键按声明顺序跟在后面。
	if len(recArgs) != 3 {
		t.Fatalf("软删参数个数错误: %v", recArgs)
	}
	assertArgs(t, recArgs[1:], []any{7, 9})
}

// ---- 元组批量 API ----

func TestCompositePKSelectByKeys(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)
	// mock 结果集为空，只要不报错即可拿到 SQL/参数。
	recQuery, recArgs = "", nil
	if _, err := SelectByKeys[Membership](ctx, db, []any{1, 2}, []any{3, 4}); err != nil {
		t.Fatalf("SelectByKeys 失败: %v", err)
	}
	if recQuery != `SELECT * FROM "memberships" WHERE ("tenant_id" = ? AND "user_id" = ?) OR ("tenant_id" = ? AND "user_id" = ?)` {
		t.Fatalf("SelectByKeys SQL 错误: %s", recQuery)
	}
	assertArgs(t, recArgs, []any{1, 2, 3, 4})

	// 空列表 / 元组长度不符
	if _, err := SelectByKeys[Membership](ctx, db); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("空 keys 应返回 ErrInvalidArgument，实际 %v", err)
	}
	if _, err := SelectByKeys[Membership](ctx, db, []any{1}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("元组长度不符应返回 ErrInvalidArgument，实际 %v", err)
	}
}

func TestCompositePKSelectByKeysPGAndSingle(t *testing.T) {
	ctx := context.Background()
	pg := newCompositeMockDB(t, PG)
	recQuery, recArgs = "", nil
	_, _ = SelectByKeys[Membership](ctx, pg, []any{1, 2}, []any{3, 4})
	if !strings.Contains(recQuery, `WHERE ("tenant_id" = $1 AND "user_id" = $2) OR ("tenant_id" = $3 AND "user_id" = $4)`) {
		t.Fatalf("PG 复合元组占位符错误: %s", recQuery)
	}
	assertArgs(t, recArgs, []any{1, 2, 3, 4})

	// 单列主键模型：元组 API 退化为 IN 查询（与 SelectByIds 同形）。
	db := newMockDB(t)
	recQuery, recArgs = "", nil
	if _, err := SelectByKeys[User](ctx, db, []any{1}, []any{2}); err != nil {
		t.Fatalf("SelectByKeys(单列) 失败: %v", err)
	}
	if recQuery != `SELECT * FROM "users" WHERE "id" IN (?, ?)` {
		t.Fatalf("单列主键元组查询应生成 IN：%s", recQuery)
	}
	assertArgs(t, recArgs, []any{1, 2})
}

func TestCompositePKDeleteAndForceDeleteByKeys(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)
	recQuery, recArgs = "", nil
	n, err := DeleteByKeys[Membership](ctx, db, []any{1, 2}, []any{3, 4})
	if err != nil || n != 1 {
		t.Fatalf("DeleteByKeys 结果错误: n=%d err=%v", n, err)
	}
	if recQuery != `DELETE FROM "memberships" WHERE ("tenant_id" = ? AND "user_id" = ?) OR ("tenant_id" = ? AND "user_id" = ?)` {
		t.Fatalf("DeleteByKeys SQL 错误: %s", recQuery)
	}
	assertArgs(t, recArgs, []any{1, 2, 3, 4})

	recQuery, recArgs = "", nil
	if _, err := ForceDeleteByKeys[Membership](ctx, db, []any{1, 2}); err != nil {
		t.Fatalf("ForceDeleteByKeys 失败: %v", err)
	}
	if recQuery != `DELETE FROM "memberships" WHERE ("tenant_id" = ? AND "user_id" = ?)` {
		t.Fatalf("ForceDeleteByKeys SQL 错误: %s", recQuery)
	}

	// 软删模型：UPDATE 逻辑列，条件仍是 OR-of-AND，参数顺序 SET 值在前。
	recQuery, recArgs = "", nil
	if _, err := DeleteByKeys[MembershipSoft](ctx, db, []any{1, 2}, []any{3, 4}); err != nil {
		t.Fatalf("DeleteByKeys(软删) 失败: %v", err)
	}
	if !strings.HasPrefix(recQuery, `UPDATE "membership_softs" SET "deleted" = ? WHERE ("tenant_id" = ? AND "user_id" = ?) OR ("tenant_id" = ? AND "user_id" = ?)`) {
		t.Fatalf("软删 DeleteByKeys SQL 错误: %s", recQuery)
	}
	if len(recArgs) != 5 {
		t.Fatalf("软删 DeleteByKeys 参数个数错误: %v", recArgs)
	}
	if k, ok := keyOf(recArgs[0]); !ok || k != "n:1" {
		t.Fatalf("第 1 个参数应为软删标记值 1，实际 %v", recArgs[0])
	}
	assertArgs(t, recArgs[1:], []any{1, 2, 3, 4})

	if _, err := DeleteByKeys[Membership](ctx, db); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("空 keys 应报 ErrInvalidArgument，实际 %v", err)
	}
	if _, err := ForceDeleteByKeys[Membership](ctx, db, []any{1}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("元组长度不符应报 ErrInvalidArgument，实际 %v", err)
	}
}

func TestCompositePKSingleIDAPIsRejected(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)
	if _, err := SelectByIds[Membership](ctx, db, 1, 2); err == nil || !strings.Contains(err.Error(), "SelectByKeys") {
		t.Fatalf("SelectByIds 用于复合主键应报错并指向 SelectByKeys，实际: %v", err)
	}
	if _, err := DeleteByIds[Membership](ctx, db, 1, 2); err == nil || !strings.Contains(err.Error(), "DeleteByKeys") {
		t.Fatalf("DeleteByIds 用于复合主键应报错并指向 DeleteByKeys，实际: %v", err)
	}
	if _, err := ForceDeleteByIds[Membership](ctx, db, 1, 2); err == nil || !strings.Contains(err.Error(), "ForceDeleteByKeys") {
		t.Fatalf("ForceDeleteByIds 用于复合主键应报错并指向 ForceDeleteByKeys，实际: %v", err)
	}
	if _, err := UpdateByIdSets[Membership](ctx, db, 1, map[string]any{"role": "x"}); err == nil || !strings.Contains(err.Error(), "UpdateByKeySets") {
		t.Fatalf("UpdateByIdSets 用于复合主键应报错并指向 UpdateByKeySets，实际: %v", err)
	}
	if _, err := UpdateByIdsSets[Membership](ctx, db, []any{1, 2}, map[string]any{"role": "x"}); err == nil || !strings.Contains(err.Error(), "UpdateByKeysSets") {
		t.Fatalf("UpdateByIdsSets 用于复合主键应报错并指向 UpdateByKeysSets，实际: %v", err)
	}
}

func TestCompositePKUpdateByKeySets(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)
	recQuery, recArgs = "", nil
	n, err := UpdateByKeySets[Membership](ctx, db, []any{7, 9}, map[string]any{"role": "boss"})
	if err != nil || n != 1 {
		t.Fatalf("UpdateByKeySets 结果错误: n=%d err=%v", n, err)
	}
	if recQuery != `UPDATE "memberships" SET "role" = ? WHERE "tenant_id" = ? AND "user_id" = ?` {
		t.Fatalf("UpdateByKeySets SQL 错误: %s", recQuery)
	}
	assertArgs(t, recArgs, []any{"boss", 7, 9})

	// 带乐观锁版本列：sets 含 version 时自增并在 WHERE 追加版本比对（参数顺序：SET → 主键 → 旧版本）。
	recQuery, recArgs = "", nil
	if _, err := UpdateByKeySets[MembershipVersioned](ctx, db, []any{7, 9}, map[string]any{"role": "boss", "version": 4}); err != nil {
		t.Fatalf("UpdateByKeySets(version) 失败: %v", err)
	}
	if recQuery != `UPDATE "membership_versions" SET "role" = ?, "version" = "version" + 1 WHERE "tenant_id" = ? AND "user_id" = ? AND "version" = ?` {
		t.Fatalf("UpdateByKeySets(version) SQL 错误: %s", recQuery)
	}
	assertArgs(t, recArgs, []any{"boss", 7, 9, 4})

	// 校验：元组长度不符 / 空 sets / 改主键列
	if _, err := UpdateByKeySets[Membership](ctx, db, []any{7}, map[string]any{"role": "x"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("元组长度不符应报 ErrInvalidArgument，实际 %v", err)
	}
	if _, err := UpdateByKeySets[Membership](ctx, db, []any{7, 9}, nil); err == nil {
		t.Fatal("空 sets 应报错")
	}
	if _, err := UpdateByKeySets[Membership](ctx, db, []any{7, 9}, map[string]any{"tenant_id": 8}); err == nil {
		t.Fatal("修改主键列应被拒绝")
	}
}

func TestCompositePKUpdateByKeysSets(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)
	recQuery, recArgs = "", nil
	n, err := UpdateByKeysSets[Membership](ctx, db, [][]any{{1, 2}, {3, 4}}, map[string]any{"role": "x", "score": 9})
	if err != nil || n != 1 {
		t.Fatalf("UpdateByKeysSets 结果错误: n=%d err=%v", n, err)
	}
	// SET 列按列名排序（role, score），WHERE 为 OR-of-AND，参数顺序 SET → 元组。
	if recQuery != `UPDATE "memberships" SET "role" = ?, "score" = ? WHERE ("tenant_id" = ? AND "user_id" = ?) OR ("tenant_id" = ? AND "user_id" = ?)` {
		t.Fatalf("UpdateByKeysSets SQL 错误: %s", recQuery)
	}
	assertArgs(t, recArgs, []any{"x", int64(9), 1, 2, 3, 4})

	// 批量形态不支持乐观锁：sets 含版本列直接报错。
	if _, err := UpdateByKeysSets[MembershipVersioned](ctx, db, [][]any{{1, 2}}, map[string]any{"role": "x", "version": 1}); err == nil || !strings.Contains(err.Error(), "版本列") {
		t.Fatalf("批量更新含版本列应报错，实际: %v", err)
	}
	if _, err := UpdateByKeysSets[Membership](ctx, db, nil, map[string]any{"role": "x"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("空 keys 应报 ErrInvalidArgument，实际 %v", err)
	}
	if _, err := UpdateByKeysSets[Membership](ctx, db, [][]any{{1}}, map[string]any{"role": "x"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("元组长度不符应报 ErrInvalidArgument，实际 %v", err)
	}

	// 单列主键模型：WHERE 退化为 IN（与 UpdateByIdsSets 同形）。
	recQuery, recArgs = "", nil
	if _, err := UpdateByKeysSets[User](ctx, db, [][]any{{1}, {2}}, map[string]any{"name": "z"}); err != nil {
		t.Fatalf("UpdateByKeysSets(单列) 失败: %v", err)
	}
	if recQuery != `UPDATE "users" SET "name" = ? WHERE "id" IN (?, ?)` {
		t.Fatalf("单列主键批量更新应生成 IN：%s", recQuery)
	}
	assertArgs(t, recArgs, []any{"z", 1, 2})
}

// ---- Remove（带行级审计的物理删除）----

func TestCompositePKRemove(t *testing.T) {
	ctx := context.Background()
	registerRemoveRows(t,
		`FROM "memberships" WHERE ("tenant_id" = ? AND "user_id" = ?) OR ("tenant_id" = ? AND "user_id" = ?)`,
		[]string{"tenant_id", "user_id", "role", "score"},
		[][]driver.Value{
			{int64(1), int64(2), "a", int64(1)},
			{int64(3), int64(4), "b", int64(2)},
		})
	base := newMockDB(t)
	hook, db := collectRemoveSQL(t, base)
	var events []RemoveEvent
	db = db.WithRemoveListener(func(ev RemoveEvent) { events = append(events, ev) })

	n, err := Remove(ctx, db, &Membership{TenantId: 1, UserId: 2}, &Membership{TenantId: 3, UserId: 4})
	if err != nil {
		t.Fatalf("Remove 出错: %v", err)
	}
	if n != 1 {
		t.Fatalf("受影响行数应为 1（mock 固定报 1），实际 %d", n)
	}
	var selSQL, delSQL string
	for _, e := range hook.events {
		if e.Phase != HookPhaseAfter {
			continue
		}
		if strings.Contains(e.Query, "SELECT * FROM") {
			selSQL = e.Query
		}
		if strings.Contains(e.Query, "DELETE FROM") {
			delSQL = e.Query
		}
	}
	wantWhere := `WHERE ("tenant_id" = ? AND "user_id" = ?) OR ("tenant_id" = ? AND "user_id" = ?)`
	if !strings.HasSuffix(selSQL, wantWhere) {
		t.Fatalf("捕获 SELECT 应按主键元组 OR-of-AND 捞行：%s", selSQL)
	}
	if delSQL != `DELETE FROM "memberships" `+wantWhere {
		t.Fatalf("DELETE 应按捕获到的元组删除：%s", delSQL)
	}
	assertArgs(t, delArgsOf(hook), []any{int64(1), int64(2), int64(3), int64(4)})
	if len(events) != 1 {
		t.Fatalf("应发 1 个 RemoveEvent，实际 %d", len(events))
	}
	ev := events[0]
	rows, ok := ev.Rows.([]*Membership)
	if !ok || len(rows) != 2 || rows[0].TenantId != 1 || rows[1].UserId != 4 {
		t.Fatalf("事件 Rows 错误: %#v", ev.Rows)
	}
	if len(ev.PKs) != 2 || ev.PKs[0] != "n:1|n:2" || ev.PKs[1] != "n:3|n:4" {
		t.Fatalf("复合主键事件 PKs 应为 [n:1|n:2 n:3|n:4]，实际 %v", ev.PKs)
	}

	// 主键任一分量为零 → 报错，不静默跳过。
	if _, err := Remove(ctx, db, &Membership{TenantId: 1, UserId: 0}); err == nil || !strings.Contains(err.Error(), "user_id") {
		t.Fatalf("复合主键零值分量应报错并点名 user_id，实际: %v", err)
	}
}

// ---- Preload 守卫 ----

type compChild struct {
	Id           int64 `db:"id,pk,autoincrement"`
	MembershipId int64 `db:"membership_id"`
}

func (compChild) TableName() string { return "comp_children" }

type compParent struct {
	TenantId int64       `db:"tenant_id,pk"`
	UserId   int64       `db:"user_id,pk"`
	Children []compChild `orm:"has_many"`
}

func (compParent) TableName() string { return "comp_parents" }

type compTarget struct {
	TenantId int64 `db:"tenant_id,pk"`
	ChildId  int64 `db:"child_id,pk"`
}

func (compTarget) TableName() string { return "comp_targets" }

type compOwner struct {
	Id     int64       `db:"id,pk,autoincrement"`
	Target *compTarget `orm:"belongs_to"`
}

func (compOwner) TableName() string { return "comp_owners" }

func TestCompositePKPreloadRejected(t *testing.T) {
	ctx := context.Background()
	db := newMockDB(t)

	parents := []compParent{{TenantId: 1, UserId: 2}}
	err := Preload(ctx, db, &parents, "Children")
	if err == nil || !strings.Contains(err.Error(), "复合主键") || !strings.Contains(err.Error(), "has_many") {
		t.Fatalf("复合主键父模型的 has_many 应明确报错，实际: %v", err)
	}

	owners := []compOwner{{Id: 1}}
	err = Preload(ctx, db, &owners, "Target")
	if err == nil || !strings.Contains(err.Error(), "复合主键") || !strings.Contains(err.Error(), "belongs_to") {
		t.Fatalf("复合主键子模型的 belongs_to 应明确报错，实际: %v", err)
	}
}

// ---- 前缀场景 ----

type prefixedMember struct {
	TenantId int64  `db:"tenant_id,pk"`
	UserId   int64  `db:"user_id,pk"`
	Role     string `db:"role"`
}

func TestCompositePKWithPrefix(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := sql.Open("ormmock", "")
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	// 显式 TableName() 的表名不再叠加前缀；这里用自动推导表名的模型验证前缀链路。
	db := NewDB(sqlDB, SQLite).WithPrefix("t_")
	recQuery, recArgs = "", nil
	_, _ = SelectById[prefixedMember](ctx, db, 1, 2)
	if recQuery != `SELECT * FROM "t_prefixed_members" WHERE "tenant_id" = ? AND "user_id" = ?` {
		t.Fatalf("带前缀表名/条件错误: %s", recQuery)
	}
	assertArgs(t, recArgs, []any{1, 2})
	if _, err := UpdateByKeysSets[prefixedMember](ctx, db, [][]any{{1, 2}}, map[string]any{"role": "x"}); err != nil {
		t.Fatalf("带前缀 UpdateByKeysSets 失败: %v", err)
	}
	if !strings.HasPrefix(recQuery, `UPDATE "t_prefixed_members" SET`) {
		t.Fatalf("带前缀 UPDATE 表名错误: %s", recQuery)
	}
}
