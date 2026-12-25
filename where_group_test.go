package orm

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func whereGroupCols() (name, age ColExpr) {
	return Col[User](func(u *User) *string { return &u.Name }),
		Col[User](func(u *User) *int { return &u.Age })
}

// TestWhereGroupNestedSQL 精确断言嵌套括号的 SQL 形状与占位符实参顺序。
// 括号优先级是唯一判据：去掉括号或把递归渲染扁平化都会直接转红。
func TestWhereGroupNestedSQL(t *testing.T) {
	name, age := whereGroupCols()
	ctx := context.Background()

	cases := []struct {
		name     string
		q        *Query[User]
		wantSQL  string
		wantArgs []any
	}{
		{
			name: "AND with nested OR",
			q: NewQuery[User]().WithDialect(PG).
				Eq(age, 30).
				Where(func(w *WhereGroup[User]) {
					w.Eq(name, "alice").Or().Eq(name, "bob")
				}),
			wantSQL:  `SELECT * FROM "users" WHERE "age" = $1 AND ("name" = $2 OR "name" = $3)`,
			wantArgs: []any{30, "alice", "bob"},
		},
		{
			name: "OR with nested AND",
			q: NewQuery[User]().WithDialect(PG).
				Eq(age, 30).Or().
				Where(func(w *WhereGroup[User]) {
					w.Eq(name, "alice").Eq(age, 18)
				}),
			wantSQL:  `SELECT * FROM "users" WHERE ("age" = $1 OR ("name" = $2 AND "age" = $3))`,
			wantArgs: []any{30, "alice", 18},
		},
		{
			name: "two nested OR groups",
			q: NewQuery[User]().WithDialect(PG).
				Where(func(w *WhereGroup[User]) {
					w.Eq(name, "a").Or().Eq(name, "b")
				}).
				Where(func(w *WhereGroup[User]) {
					w.Gt(age, 10).Or().Lt(age, 5)
				}),
			wantSQL:  `SELECT * FROM "users" WHERE ("name" = $1 OR "name" = $2) AND ("age" > $3 OR "age" < $4)`,
			wantArgs: []any{"a", "b", 10, 5},
		},
		{
			name: "three levels of nesting",
			q: NewQuery[User]().WithDialect(PG).
				Eq(age, 30).
				Where(func(w *WhereGroup[User]) {
					w.Eq(name, "a").Or().Where(func(inner *WhereGroup[User]) {
						inner.Ge(age, 18).Eq(name, "b")
					})
				}),
			wantSQL:  `SELECT * FROM "users" WHERE "age" = $1 AND ("name" = $2 OR ("age" >= $3 AND "name" = $4))`,
			wantArgs: []any{30, "a", 18, "b"},
		},
		{
			name: "If inside group and at top level",
			q: NewQuery[User]().WithDialect(PG).
				If(true, func(q *Query[User]) { q.Eq(age, 30) }).
				Where(func(w *WhereGroup[User]) {
					w.If(true, func(w *WhereGroup[User]) { w.Eq(name, "a") }).
						If(false, func(w *WhereGroup[User]) { w.Eq(name, "ignored") }).
						Or().If(true, func(w *WhereGroup[User]) { w.Eq(name, "b") })
				}),
			wantSQL:  `SELECT * FROM "users" WHERE "age" = $1 AND ("name" = $2 OR "name" = $3)`,
			wantArgs: []any{30, "a", "b"},
		},
		{
			name: "empty group emits no parens",
			q: NewQuery[User]().WithDialect(PG).
				Eq(age, 30).
				Where(func(w *WhereGroup[User]) {
					w.If(false, func(w *WhereGroup[User]) { w.Eq(name, "x") })
				}),
			wantSQL:  `SELECT * FROM "users" WHERE "age" = $1`,
			wantArgs: []any{30},
		},
		{
			name: "empty group inside Or is dropped cleanly",
			q: NewQuery[User]().WithDialect(PG).
				Where(func(w *WhereGroup[User]) {
					w.Eq(name, "a").Or().Where(func(inner *WhereGroup[User]) {
						inner.If(false, func(inner *WhereGroup[User]) { inner.Eq(age, 1) })
					})
				}),
			wantSQL:  `SELECT * FROM "users" WHERE ("name" = $1)`,
			wantArgs: []any{"a"},
		},
		{
			name: "NotIn empty fold inside nested group",
			q: NewQuery[User]().WithDialect(PG).
				Eq(age, 30).
				Where(func(w *WhereGroup[User]) {
					w.Eq(name, "a").Or().NotIn(age, nil)
				}),
			wantSQL:  `SELECT * FROM "users" WHERE "age" = $1 AND ("name" = $2)`,
			wantArgs: []any{30, "a"},
		},
		{
			name: "MySQL placeholders",
			q: NewQuery[User]().WithDialect(MySQL).
				Eq(age, 30).
				Where(func(w *WhereGroup[User]) {
					w.Eq(name, "a").Or().Eq(name, "b")
				}),
			wantSQL:  "SELECT * FROM `users` WHERE `age` = ? AND (`name` = ? OR `name` = ?)",
			wantArgs: []any{30, "a", "b"},
		},
		{
			name: "SQLite placeholders",
			q: NewQuery[User]().WithDialect(SQLite).
				Eq(age, 30).
				Where(func(w *WhereGroup[User]) {
					w.Eq(name, "a").Or().Eq(name, "b")
				}),
			wantSQL:  `SELECT * FROM "users" WHERE "age" = ? AND ("name" = ? OR "name" = ?)`,
			wantArgs: []any{30, "a", "b"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotSQL, gotArgs := tc.q.ToSQL()
			if gotSQL != tc.wantSQL {
				t.Fatalf("SQL 不符\n want: %s\n  got: %s", tc.wantSQL, gotSQL)
			}
			if !reflect.DeepEqual(gotArgs, tc.wantArgs) {
				t.Fatalf("实参不符\n want: %v\n  got: %v", tc.wantArgs, gotArgs)
			}
		})
	}

	// 包围号语义的另一半：空组不应让无条件守卫误放行。
	if _, _, err := RemoveQuery(ctx, newMockDB(t), NewQuery[User]().Where(func(w *WhereGroup[User]) {
		w.If(false, func(w *WhereGroup[User]) { w.Eq(name, "x") })
	})); err == nil || !strings.Contains(err.Error(), "必须有条件") {
		t.Fatalf("仅含空括号组的 RemoveQuery 应被无条件守卫拦下，实际: %v", err)
	}
}

// TestWhereGroupForwardedOperators 验证 WhereGroup 转发的比较 / LIKE / 集合 / JSON 操作符。
func TestWhereGroupForwardedOperators(t *testing.T) {
	name, age := whereGroupCols()
	q := NewQuery[User]().WithDialect(PG).
		Where(func(w *WhereGroup[User]) {
			w.Ne(name, "x").
				In(age, []any{1, 2}).
				Between(age, 10, 20).
				Like(name, "ali").
				LikeRight(name, "a").
				LikeLeft(name, "b").
				NotLike(name, "c").
				NotLikeRight(name, "d").
				NotLikeLeft(name, "e").
				IsNotNull(name).
				IsNull(name).
				Json(name, "a.b", "=", "v").
				JsonContains(name, map[string]any{"k": 1})
		})
	gotSQL, gotArgs := q.ToSQL()
	for _, frag := range []string{
		`"name" != $1`, `"age" IN ($2, $3)`, `"age" BETWEEN $4 AND $5`,
		`"name" LIKE $6`, `"name" LIKE $7`, `"name" LIKE $8`,
		`"name" NOT LIKE $9`, `"name" NOT LIKE $10`, `"name" NOT LIKE $11`,
		`"name" IS NOT NULL`, `"name" IS NULL`,
		`"name"->'a'->>'b' = $12`, `"name" @> $13::jsonb`,
	} {
		if !strings.Contains(gotSQL, frag) {
			t.Fatalf("缺少片段 %q，实际 SQL: %s", frag, gotSQL)
		}
	}
	if len(gotArgs) != 13 {
		t.Fatalf("实参数量期望 13，实际 %d: %v", len(gotArgs), gotArgs)
	}
}

// TestWhereGroupReusedByCountAndUpdateSets 验证 whereSQL 被 Count / UpdateSets 复用时
// 嵌套括号与占位符编号同样正确（Update 的 SET 先占编号，WHERE 从 $n 续排）。
func TestWhereGroupReusedByCountAndUpdateSets(t *testing.T) {
	name, age := whereGroupCols()
	ctx := context.Background()
	db := newMockDB(t)

	q := NewQuery[User]().Eq(age, 30).Where(func(w *WhereGroup[User]) {
		w.Eq(name, "a").Or().Gt(age, 18)
	})

	if _, err := Count(ctx, db, q); err != nil {
		t.Fatalf("Count 出错: %v", err)
	}
	// Count / UpdateSets 使用 db 的方言（mockDB 为 SQLite），占位符统一是 ?。
	wantCount := `SELECT COUNT(*) FROM "users" WHERE "age" = ? AND ("name" = ? OR "age" > ?)`
	if recQuery != wantCount {
		t.Fatalf("Count SQL 不符\n want: %s\n  got: %s", wantCount, recQuery)
	}
	// 驱动把 int 归一化为 int64（recArgs 来自 driver.Value）。
	if !reflect.DeepEqual(recArgs, []any{int64(30), "a", int64(18)}) {
		t.Fatalf("Count 实参不符: %v", recArgs)
	}

	if _, err := UpdateSets(ctx, db, q.Set(name, "bob")); err != nil {
		t.Fatalf("UpdateSets 出错: %v", err)
	}
	wantUpdate := `UPDATE "users" SET "name" = ? WHERE "age" = ? AND ("name" = ? OR "age" > ?)`
	if recQuery != wantUpdate {
		t.Fatalf("UpdateSets SQL 不符\n want: %s\n  got: %s", wantUpdate, recQuery)
	}
	if !reflect.DeepEqual(recArgs, []any{"bob", int64(30), "a", int64(18)}) {
		t.Fatalf("UpdateSets 实参不符: %v", recArgs)
	}
}
