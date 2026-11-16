package orm_test

// 这组 Example 会被 pkg.go.dev 直接渲染成「可运行的示例」。
//
// 为什么专门写它们：Go 用户评估一个库的第一站是 pkg.go.dev，那里没有可执行示例
// 的库基本没人点开第二页。而数据库库的示例通常卡在「需要真库才能跑」——
// 这里选的全是 ToSQL 路径：不入库、纯字符串构建，Output 断言可以精确到空格，
// 读者一眼能看到「我写这行代码，框架到底发出什么 SQL」。

import (
	"fmt"

	orm "github.com/wusenshan/gobreath-orm"
)

type User struct {
	ID   int64  `db:"id,pk,autoincrement"`
	Name string `db:"name"`
	Age  int    `db:"age"`
}

type Doc struct {
	ID        int64     `db:"id,pk,autoincrement"`
	Title     string    `db:"title"`
	Embedding []float32 `db:"embedding,vector"`
}

// 列名不是字符串常量，而是从 db tag 推导出来的：字段改名，调用点跟着编译期报错。
func ExampleCol() {
	name := orm.Col[User](func(u *User) *string { return &u.Name })

	fmt.Println("column:", name.Name())

	// Output:
	// column: name
}

// 链式条件 + 排序 + 分页，不连数据库就能看到最终 SQL 与参数。
func ExampleNewQuery() {
	age := orm.Col[User](func(u *User) *int { return &u.Age })
	name := orm.Col[User](func(u *User) *string { return &u.Name })

	q := orm.NewQuery[User]().
		Ge(age, 18).
		OrderBy(name, false). // false = DESC
		Limit(10)

	sql, args := q.ToSQL()
	fmt.Println(sql)
	fmt.Println(args)

	// Output:
	// SELECT * FROM "users" WHERE "age" >= $1 ORDER BY "name" DESC LIMIT 10
	// [18]
}

// Or() 等价于 MyBatis-Plus 的 .or()：让下一个条件与前一个用 OR 连接，框架自己补括号。
func ExampleQuery_Or() {
	name := orm.Col[User](func(u *User) *string { return &u.Name })
	age := orm.Col[User](func(u *User) *int { return &u.Age })

	q := orm.NewQuery[User]().
		Like(name, "ali").
		Or().
		Eq(age, 30)

	sql, args := q.ToSQL()
	fmt.Println(sql)
	fmt.Println(args)

	// Output:
	// SELECT * FROM "users" WHERE ("name" LIKE $1 OR "age" = $2)
	// [%ali% 30]
}

// 向量近邻检索：[,vector] 标记的列 + NearestBy，距离表达式与排序由方言生成。
// 同一行代码在 Postgres 上生成 <=>，在 MySQL 上生成 VECTOR_DISTANCE(...)。
func ExampleQuery_NearestBy() {
	emb := orm.Col[Doc](func(d *Doc) *[]float32 { return &d.Embedding })

	q := orm.NewQuery[Doc]().NearestBy(emb, []float32{0.1, 0.2}, 5, orm.Cosine)

	sql, args := q.ToSQL()
	fmt.Println(sql)
	fmt.Println(args)

	// Output:
	// SELECT *, "embedding" <=> $1 AS dist FROM "docs" ORDER BY "embedding" <=> $1 ASC LIMIT 5
	// [[0.1,0.2]]
}

// 普通过滤条件与向量排序可以写在同一个查询里 —— 这正是「RAG 但还要业务过滤」的日常形态。
func ExampleQuery_WithinDistance() {
	emb := orm.Col[Doc](func(d *Doc) *[]float32 { return &d.Embedding })

	// 只做距离阈值过滤：不排序、不附加 dist 列，因此不为排序白付全表距离计算。
	q := orm.NewQuery[Doc]().WithinDistance(emb, []float32{0.1, 0.2}, 0.3)

	sql, args := q.ToSQL()
	fmt.Println(sql)
	fmt.Println(args)

	// Output:
	// SELECT * FROM "docs" WHERE "embedding" <-> $1 < $2
	// [[0.1,0.2] 0.3]
}
