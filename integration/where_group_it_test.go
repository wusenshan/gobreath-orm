package integration

import (
	"context"
	"sort"
	"testing"

	orm "github.com/wusenshan/gobreath-orm"
)

// 嵌套括号条件分组的真库验证：mock 只能断言 SQL 文本，真库才能证明
// AND / OR 优先级在 PG / MySQL / SQLite 上给出完全一致的结果集。
func TestWhereGroupOnRealDB(t *testing.T) {
	forEachBackend(t, func(t *testing.T, db *orm.DB, b backend) {
		ctx := context.Background()
		seedUsers(t, db) // alice(30,bj) bob(25,sh) carol(35,bj) dave(25,gz)

		name := orm.Col[User](func(u *User) *string { return &u.Name })
		age := orm.Col[User](func(u *User) *int { return &u.Age })
		city := orm.Col[User](func(u *User) *string { return &u.City })

		namesOf := func(q *orm.Query[User]) []string {
			t.Helper()
			rows, err := orm.SelectList(ctx, db, q)
			if err != nil {
				t.Fatalf("[%s] SelectList 失败：%v", b.name, err)
			}
			got := make([]string, 0, len(rows))
			for i := range rows {
				got = append(got, rows[i].Name)
			}
			sort.Strings(got)
			return got
		}
		assertNames := func(label string, q *orm.Query[User], want ...string) {
			t.Helper()
			sort.Strings(want)
			got := namesOf(q)
			if len(got) != len(want) {
				t.Fatalf("[%s] %s：期望 %v，实际 %v", b.name, label, want, got)
			}
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("[%s] %s：期望 %v，实际 %v", b.name, label, want, got)
				}
			}
		}

		// 1. city = bj AND (name = alice OR name = bob) → 只有 alice
		//    若无括号会被解析成 (bj AND alice) OR bob，多出 bob。
		assertNames("AND with nested OR",
			orm.NewQuery[User]().Eq(city, "bj").Where(func(w *orm.WhereGroup[User]) {
				w.Eq(name, "alice").Or().Eq(name, "bob")
			}), "alice")

		// 2. name = alice OR (age = 25 AND city = sh) → alice, bob
		assertNames("OR with nested AND",
			orm.NewQuery[User]().Eq(name, "alice").Or().Where(func(w *orm.WhereGroup[User]) {
				w.Eq(age, 25).Eq(city, "sh")
			}), "alice", "bob")

		// 3. 三层嵌套：city = bj OR (age = 25 AND (city = sh OR city = gz))
		//    → alice, bob, carol, dave（覆盖除无匹配外的全部组合优先级）
		assertNames("three levels",
			orm.NewQuery[User]().Where(func(w *orm.WhereGroup[User]) {
				w.Eq(city, "bj").Or().Where(func(inner *orm.WhereGroup[User]) {
					inner.Eq(age, 25).Where(func(deep *orm.WhereGroup[User]) {
						deep.Eq(city, "sh").Or().Eq(city, "gz")
					})
				})
			}), "alice", "bob", "carol", "dave")

		// 4. 空组不产生空括号，也不影响结果
		assertNames("empty group",
			orm.NewQuery[User]().Eq(age, 25).Where(func(w *orm.WhereGroup[User]) {
				w.If(false, func(w *orm.WhereGroup[User]) { w.Eq(name, "alice") })
			}), "bob", "dave")

		// 5. Count / Page 与 SelectList 口径一致
		q := orm.NewQuery[User]().Eq(age, 25).Where(func(w *orm.WhereGroup[User]) {
			w.Eq(city, "sh").Or().Eq(city, "bj")
		})
		total, err := orm.Count(ctx, db, q)
		if err != nil || total != 1 {
			t.Fatalf("[%s] Count：total=%d err=%v", b.name, total, err)
		}
		page, err := orm.Page(ctx, db, q, 1, 10)
		if err != nil || page.Total != 1 || len(page.List) != 1 || page.List[0].Name != "bob" {
			t.Fatalf("[%s] Page：%+v err=%v", b.name, page, err)
		}

		// 6. RemoveQuery 带嵌套条件：只物理删除命中的行
		delRows, n, err := orm.RemoveQuery[User](ctx, db,
			orm.NewQuery[User]().Eq(city, "bj").Where(func(w *orm.WhereGroup[User]) {
				w.Eq(name, "alice").Or().Eq(name, "carol")
			}))
		if err != nil || n != 2 || len(delRows) != 2 {
			t.Fatalf("[%s] RemoveQuery：n=%d rows=%v err=%v", b.name, n, delRows, err)
		}
		assertNames("after RemoveQuery", orm.NewQuery[User](), "bob", "dave")
	})
}
