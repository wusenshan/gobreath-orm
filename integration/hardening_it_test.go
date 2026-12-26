package integration

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	orm "github.com/wusenshan/gobreath-orm"
)

func quotePathForBackend(b backend, p string) string {
	if b.name == "mysql" {
		return "`" + strings.ReplaceAll(p, ".", "`.`") + "`"
	}
	return `"` + strings.ReplaceAll(p, ".", `"."`) + `"`
}

// TestColAsOnRealDB 验证跨表列表达式 ColAs 在真库 JOIN 下的 WHERE / ORDER BY /
// GROUP BY / HAVING / PLUCK 全链路，三方言给出一致结果。
func TestColAsOnRealDB(t *testing.T) {
	forEachBackend(t, func(t *testing.T, db *orm.DB, b backend) {
		ctx := context.Background()
		users := seedUsers(t, db)
		seedOrders(t, db, users) // alice 2 单(100,200) / bob 1 单(50)

		uid := orm.ColAs[Order]("o", func(o *Order) *int64 { return &o.UserID })
		amount := orm.TColAs[Order]("o", func(o *Order) *int64 { return &o.Amount })
		on := fmt.Sprintf("%s = %s", quotePathForBackend(b, "o.user_id"), quotePathForBackend(b, "u.id"))
		base := orm.NewQuery[User]().Alias("u").JoinAs("it_orders", "o", on)

		// WHERE 跨表列 + ORDER BY 跨表列 + Pluck 跨表列
		q := base.Eq(uid, users[0].ID).OrderBy(amount.ColExpr, false)
		got, err := orm.PluckCol[User, int64](ctx, db, q, amount.ColExpr)
		if err != nil {
			t.Fatalf("[%s] Pluck 失败：%v", b.name, err)
		}
		if !reflect.DeepEqual(got, []int64{200, 100}) {
			t.Fatalf("[%s] Pluck 结果不符：want [200 100]，got %v", b.name, got)
		}

		// GROUP BY 跨表列 + HAVING 聚合跨表列：alice 组 300 > 100，bob 组 50 不 > 100
		n, err := orm.Count(ctx, db, base.GroupBy(uid).HavingSum(amount.ColExpr, ">", 100))
		if err != nil {
			t.Fatalf("[%s] Count(GROUP BY + HAVING) 失败：%v", b.name, err)
		}
		if n != 1 {
			t.Fatalf("[%s] Count(GROUP BY + HAVING) = %d，want 1", b.name, n)
		}
	})
}

// TestNestedTransactionOnRealDB 验证嵌套事务走 SAVEPOINT：内层写入回滚后，
// 外层事务继续可用且提交成功；PG/MySQL/SQLite 均原生支持 SAVEPOINT。
func TestNestedTransactionOnRealDB(t *testing.T) {
	forEachBackend(t, func(t *testing.T, db *orm.DB, b backend) {
		ctx := context.Background()
		if err := db.Transaction(ctx, func(tx *orm.DB) error {
			if err := orm.Insert(ctx, tx, &User{Name: "outer", Age: 40, City: "sz", CreatedAt: baseTime}); err != nil {
				return err
			}
			innerErr := tx.Transaction(ctx, func(inner *orm.DB) error {
				if err := orm.Insert(ctx, inner, &User{Name: "inner", Age: 41, City: "sz", CreatedAt: baseTime}); err != nil {
					return err
				}
				return errors.New("rollback inner")
			})
			if innerErr == nil {
				return errors.New("内层事务应返回错误")
			}
			// 内层回滚后，外层刚才插入的 outer 必须仍在，否则说明回滚波及了整个事务。
			cnt, err := orm.Count(ctx, tx, orm.NewQuery[User]().Eq(orm.Col[User](func(u *User) *string { return &u.Name }), "outer"))
			if err != nil {
				return err
			}
			if cnt != 1 {
				return fmt.Errorf("内层回滚后外层数据丢失：COUNT(outer)=%d", cnt)
			}
			return nil
		}); err != nil {
			t.Fatalf("[%s] 外层事务失败：%v", b.name, err)
		}
		rows, err := orm.SelectList(ctx, db, orm.NewQuery[User]())
		if err != nil {
			t.Fatalf("[%s] 查询失败：%v", b.name, err)
		}
		if len(rows) != 1 || rows[0].Name != "outer" {
			t.Fatalf("[%s] 真库结果不符：want 仅 outer，got %+v", b.name, rows)
		}
	})
}

// TestBatchKeyChunkOnRealDB 构造超过 SQLite 变量上限的主键列表，
// 真库验证批量主键 API 自动分片后不会因为 too many SQL variables 报错。
func TestBatchKeyChunkOnRealDB(t *testing.T) {
	forEachBackend(t, func(t *testing.T, db *orm.DB, b backend) {
		ctx := context.Background()
		users := seedUsers(t, db)
		ids := make([]any, 32759)
		for i := range ids {
			ids[i] = int64(100000 + i)
		}
		ids[0], ids[1], ids[2] = users[0].ID, users[1].ID, users[2].ID

		got, err := orm.SelectByIds[User](ctx, db, ids...)
		if err != nil {
			t.Fatalf("[%s] SelectByIds 超长列表失败：%v", b.name, err)
		}
		if len(got) != 3 {
			t.Fatalf("[%s] SelectByIds 命中 %d 行，want 3", b.name, len(got))
		}
		n, err := orm.DeleteByIds[User](ctx, db, ids...)
		if err != nil {
			t.Fatalf("[%s] DeleteByIds 超长列表失败：%v", b.name, err)
		}
		if n != 3 {
			t.Fatalf("[%s] DeleteByIds 影响 %d 行，want 3", b.name, n)
		}
	})
}
