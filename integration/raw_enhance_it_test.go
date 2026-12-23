package integration

import (
	"context"
	"fmt"
	"strings"
	"testing"

	orm "github.com/wusenshan/gobreath-orm"
)

// Raw SQL 增强项（切片展开 / map 结果集 / RawIter 流式游标）的真库走查。
//
// mock 用例只能证明「生成了什么 SQL」，下面这些必须真库才能证伪：
//   - 空切片在三条方言上改写为 `IN (NULL) IS TRUE` / `IN (NULL) IS NOT FALSE` 后能执行（且 IN / NOT IN 语义正确）；
//   - PG 的 $n 重编号后服务器接受参数个数与位置；MySQL / SQLite 的 ? 展开顺序一致；
//   - map[string]any 结果在 PG 的 pgx / lib/pq 两条驱动上值形态一致（[]byte 归一化为 string）；
//   - RawIter 提前 break 后游标被及时关闭（SQLite maxOpen=1 时连接泄漏会让下一条查询直接失败）。

// itPh 返回本后端计数占位符。
func itPh(b backend, n int) string {
	if b.dialect == orm.PG {
		return fmt.Sprintf("$%d", n)
	}
	return "?"
}

func TestRawEnhanceSliceExpansionOnRealDB(t *testing.T) {
	forEachBackend(t, func(t *testing.T, db *orm.DB, b backend) {
		ctx := context.Background()
		users := seedUsers(t, db)

		// IN (?) 非空切片 → 精确命中 2 行（PG 用 $1，其余用 ?）。
		ids := []int64{users[0].ID, users[2].ID}
		q := fmt.Sprintf("SELECT name FROM it_users WHERE id IN (%s) ORDER BY id", itPh(b, 1))
		names, err := orm.RawQuery[string](ctx, db, q, ids)
		if err != nil {
			t.Fatalf("[%s] RawQuery IN 切片展开失败：%v", b.name, err)
		}
		if len(names) != 2 || names[0] != "alice" || names[1] != "carol" {
			t.Errorf("[%s] IN (?) 命中 %v；期望 [alice carol]", b.name, names)
		}

		// IN 后还有其它参数：展开不得打乱后续占位符的顺序 / 编号。
		ph1, ph2 := itPh(b, 1), itPh(b, 2)
		q2 := fmt.Sprintf("SELECT name FROM it_users WHERE id IN (%s) AND age > %s ORDER BY id", ph1, ph2)
		names2, err := orm.RawQuery[string](ctx, db, q2, ids, 30)
		if err != nil {
			t.Fatalf("[%s] IN + 标量参数展开失败：%v", b.name, err)
		}
		if len(names2) != 1 || names2[0] != "carol" {
			t.Errorf("[%s] IN+标量命中 %v；期望 [carol]（alice 30 不满足 >30，carol 35 满足）", b.name, names2)
		}

		// 空切片 → 恒假 / 恒真谓词改写：IN 恒假（0 行）、NOT IN 恒真（全部 4 行）。
		empty, err := orm.RawQuery[string](ctx, db,
			fmt.Sprintf("SELECT name FROM it_users WHERE id IN (%s)", itPh(b, 1)), []int64{})
		if err != nil {
			t.Fatalf("[%s] 空切片 IN 执行失败：%v", b.name, err)
		}
		if len(empty) != 0 {
			t.Errorf("[%s] IN 空切片返回 %d 行；期望 0", b.name, len(empty))
		}
		notIn, err := orm.RawQuery[string](ctx, db,
			fmt.Sprintf("SELECT name FROM it_users WHERE id NOT IN (%s) ORDER BY id", itPh(b, 1)), []int64(nil))
		if err != nil {
			t.Fatalf("[%s] 空切片 NOT IN 执行失败：%v", b.name, err)
		}
		if len(notIn) != 4 {
			t.Errorf("[%s] NOT IN 空切片返回 %v；期望 4 行全保留", b.name, notIn)
		}

		// []byte 是标量，不做切片展开（真库验证绑定仍按单值处理）。
		got, err := orm.RawOne[string](ctx, db, "SELECT "+itPh(b, 1), []byte("bob"))
		if err != nil || got != "bob" {
			t.Errorf("[%s] []byte 标量绑定失败：got=%q err=%v", b.name, got, err)
		}

		// RawExec 同样走展开：一次改 2 行。
		upd := fmt.Sprintf("UPDATE it_users SET city = %s WHERE id IN (%s)", itPh(b, 1), itPh(b, 2))
		res, err := orm.RawExec(ctx, db, upd, "moved", ids)
		if err != nil {
			t.Fatalf("[%s] RawExec 切片展开失败：%v", b.name, err)
		}
		if n, _ := res.RowsAffected(); n != 2 {
			t.Errorf("[%s] RawExec RowsAffected = %d；期望 2", b.name, n)
		}
		if n, _ := orm.Count(ctx, db, orm.NewQuery[User]().Eq(uCity, "moved")); n != 2 {
			t.Errorf("[%s] 更新后 city=moved 共 %d 行；期望 2", b.name, n)
		}

		// 参数个数与占位符数不匹配必须显式报错，不能被理解为 SQL 语法错误以外的静默行为。
		if _, err := orm.RawExec(ctx, db,
			fmt.Sprintf("UPDATE it_users SET city = %s WHERE id IN (%s)", itPh(b, 1), itPh(b, 2)),
			"x", []int64{users[0].ID}, "extra"); err == nil {
			t.Errorf("[%s] 多余实参应报错", b.name)
		}
	})
}

func TestRawEnhanceMapResultsOnRealDB(t *testing.T) {
	forEachBackend(t, func(t *testing.T, db *orm.DB, b backend) {
		ctx := context.Background()
		users := seedUsers(t, db)

		rows, err := orm.RawQuery[map[string]any](ctx, db,
			"SELECT id, name, city, meta, deleted_at FROM it_users ORDER BY id")
		if err != nil {
			t.Fatalf("[%s] RawQuery[map[string]any] 失败：%v", b.name, err)
		}
		if len(rows) != 4 {
			t.Fatalf("[%s] 返回 %d 行；期望 4", b.name, len(rows))
		}
		r0 := rows[0]
		// 关键断言：PG 的 pgx 给 string、lib/pq 给 []byte，框架必须统一归一化为 string。
		if s, ok := r0["name"].(string); !ok || s != "alice" {
			t.Errorf("[%s] name 应为 string \"alice\"，实际 %#v（%T）", b.name, r0["name"], r0["name"])
		}
		if s, ok := r0["meta"].(string); !ok || !strings.Contains(s, `"tag"`) {
			t.Errorf("[%s] meta(JSON) 应归一化为 string 且含 tag，实际 %#v（%T）", b.name, r0["meta"], r0["meta"])
		}
		if v, ok := r0["deleted_at"]; !ok || v != nil {
			t.Errorf("[%s] NULL 列应保留键且值为 nil，实际 ok=%v val=%#v", b.name, ok, v)
		}
		if len(r0) != 5 {
			t.Errorf("[%s] 列数应为 5，实际 %d：%#v", b.name, len(r0), r0)
		}

		// 切片展开 + map 结果集组合。
		byIDs, err := orm.RawQuery[map[string]any](ctx, db,
			fmt.Sprintf("SELECT id, name FROM it_users WHERE id IN (%s) ORDER BY id", itPh(b, 1)),
			[]int64{users[1].ID, users[3].ID})
		if err != nil {
			t.Fatalf("[%s] RawQuery map + IN 切片失败：%v", b.name, err)
		}
		if len(byIDs) != 2 || byIDs[0]["name"] != "bob" || byIDs[1]["name"] != "dave" {
			t.Errorf("[%s] map + IN 结果错误：%#v", b.name, byIDs)
		}

		// RawOne[map[string]any]
		one, err := orm.RawOne[map[string]any](ctx, db,
			fmt.Sprintf("SELECT id, name FROM it_users WHERE id = %s", itPh(b, 1)), users[2].ID)
		if err != nil || one["name"] != "carol" {
			t.Errorf("[%s] RawOne map = %#v, err=%v；期望 carol", b.name, one, err)
		}

		// 空结果集：0 行、无错误。
		none, err := orm.RawQuery[map[string]any](ctx, db,
			fmt.Sprintf("SELECT id, name FROM it_users WHERE id = %s", itPh(b, 1)), -1)
		if err != nil || len(none) != 0 {
			t.Errorf("[%s] 空结果 map：len=%d err=%v；期望 0/nil", b.name, len(none), err)
		}

		// 同名列会让 map 键互相覆盖 → 必须显式报错。
		if _, err := orm.RawQuery[map[string]any](ctx, db,
			"SELECT id, id FROM it_users LIMIT 1"); err == nil {
			t.Errorf("[%s] 重复列名应报错", b.name)
		} else if !strings.Contains(err.Error(), "重复") {
			t.Errorf("[%s] 重复列名错误信息不明确：%v", b.name, err)
		}

		// 不支持的 map 形态在发 SQL 之前就被拒。
		if _, err := orm.RawQuery[map[string]string](ctx, db,
			"SELECT id FROM it_users LIMIT 1"); err == nil {
			t.Errorf("[%s] map[string]string 应被拒绝", b.name)
		}
	})
}

func TestRawEnhanceIterOnRealDB(t *testing.T) {
	forEachBackend(t, func(t *testing.T, db *orm.DB, b backend) {
		ctx := context.Background()
		users := seedUsers(t, db)

		// 结构体迭代 + 切片展开：行序与 ORDER BY 一致。
		ids := []int64{users[0].ID, users[1].ID}
		var got []User
		for u, err := range orm.RawIter[User](ctx, db,
			fmt.Sprintf("SELECT * FROM it_users WHERE id IN (%s) ORDER BY id", itPh(b, 1)), ids) {
			if err != nil {
				t.Fatalf("[%s] RawIter[User] 报错：%v", b.name, err)
			}
			got = append(got, *u)
		}
		if len(got) != 2 || got[0].Name != "alice" || got[1].Name != "bob" {
			t.Errorf("[%s] RawIter[User] 结果错误：%+v", b.name, got)
		}
		if got[0].Meta["tag"] != "hot" {
			t.Errorf("[%s] RawIter[User] JSON 列扫描错误：%#v", b.name, got[0].Meta)
		}

		// 标量迭代：4 行主键。
		var pkCount int
		for id, err := range orm.RawIter[int64](ctx, db, "SELECT id FROM it_users ORDER BY id") {
			if err != nil {
				t.Fatalf("[%s] RawIter[int64] 报错：%v", b.name, err)
			}
			if *id <= 0 {
				t.Errorf("[%s] 非法主键值 %d", b.name, *id)
			}
			pkCount++
		}
		if pkCount != 4 {
			t.Errorf("[%s] RawIter[int64] 产出 %d 行；期望 4", b.name, pkCount)
		}

		// map 迭代。
		var bjNames []string
		for row, err := range orm.RawIter[map[string]any](ctx, db,
			fmt.Sprintf("SELECT id, name FROM it_users WHERE city = %s ORDER BY id", itPh(b, 1)), "bj") {
			if err != nil {
				t.Fatalf("[%s] RawIter[map] 报错：%v", b.name, err)
			}
			name, ok := (*row)["name"].(string)
			if !ok {
				t.Errorf("[%s] map 迭代 name 类型应为 string，实际 %T", b.name, (*row)["name"])
			}
			bjNames = append(bjNames, name)
		}
		if len(bjNames) != 2 || bjNames[0] != "alice" || bjNames[1] != "carol" {
			t.Errorf("[%s] RawIter[map] 结果错误：%v", b.name, bjNames)
		}

		// 提前 break：游标必须关闭；SQLite maxOpen=1 时若泄漏连接，下一条查询会直接失败。
		consumed := 0
		for _, err := range orm.RawIter[int64](ctx, db, "SELECT id FROM it_users ORDER BY id") {
			if err != nil {
				t.Fatalf("[%s] 提前 break 前报错：%v", b.name, err)
			}
			consumed++
			if consumed == 1 {
				break
			}
		}
		if consumed != 1 {
			t.Errorf("[%s] break 前消耗 %d 行；期望 1", b.name, consumed)
		}
		if n, err := orm.Count(ctx, db, orm.NewQuery[User]()); err != nil || n != 4 {
			t.Errorf("[%s] RawIter 提前 break 后连接不可用：Count=%d err=%v", b.name, n, err)
		}

		// 重复列名：只产出一次错误并结束。
		errCount := 0
		var dupErr error
		for _, err := range orm.RawIter[map[string]any](ctx, db, "SELECT id, id FROM it_users LIMIT 1") {
			errCount++
			dupErr = err
		}
		if errCount != 1 || dupErr == nil || !strings.Contains(dupErr.Error(), "重复") {
			t.Errorf("[%s] 重复列应产出恰好 1 次错误，实际 count=%d err=%v", b.name, errCount, dupErr)
		}

		// Repo.RawIter 透传。
		repo := orm.NewRepo[User](db)
		var repoCount int
		for _, err := range repo.RawIter(ctx, "SELECT id FROM it_users") {
			if err != nil {
				t.Fatalf("[%s] Repo.RawIter 报错：%v", b.name, err)
			}
			repoCount++
		}
		if repoCount != 4 {
			t.Errorf("[%s] Repo.RawIter 产出 %d 行；期望 4", b.name, repoCount)
		}
	})
}
