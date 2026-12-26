package orm

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// where 一条动态过滤条件。
type where struct {
	col  string
	op   string // = != > >= < <= LIKE IN NOT IN BETWEEN IS NULL IS NOT NULL
	vals []any
	raw  bool // true 时 op 为完整片段（如 "IS NULL"），无占位符
	// JSON 相关：jsonPath 非空表示按路径查询 JSON 列；jsonContains 表示 @>/JSON_CONTAINS 包含查询
	jsonPath     string
	jsonContains bool
	aggFn        string // HAVING 专用：非空表示左侧是 FN(col) 形式的聚合表达式
	sub          [][]where // 非空时本条代表一个嵌套括号表达式（组内 OR、组间 AND，与顶层同构）
}

// order 排序项；vec=true 表示按向量距离排序。
type order struct {
	col string
	asc bool
	vec bool
}

// join 一条联表子句。kind 为 INNER/LEFT/RIGHT；table 为被联接表名（白名单校验）；
// alias 为表别名（可选）；on 为 ON 条件原文——因跨表列无法用 T 的 Col[T] 表示，
// 故 ON 为可信列引用的原文拼接，调用方需自行使用正确的引号（PG 用 "col"，MySQL 用 `col`）。
type join struct {
	kind  string
	table string
	alias string
	on    string
}

// selItem 是 SELECT 投影里的一项。
//
// 刻意不接受任意 SQL 片段 —— 只允许三种由框架拼出的形态：
//  1. 普通列：fn 为空 → 渲染被引号包裹的列名（可带表别名前缀 "u.name"）；
//  2. 聚合列：fn 为白名单里的聚合函数名 → 渲染 FN(col)，col 为空时渲染 FN(*)；
//     若 distinct 为 true 则渲染 FN(DISTINCT col)（目前只有 COUNT 用到）；
//  3. 别名：alias 非空 → 追加 AS "alias"。
//
// fn 与 col 都不由调用方以字符串形式给出：fn 取自框架内部的聚合白名单，
// col 来自 ColExpr（列表达式），alias 需通过标识符规则校验（见 isValidAlias）。
type selItem struct {
	fn       string // 聚合函数名（SUM / AVG / MAX / MIN / COUNT），空表示普通列
	col      string // 列名；fn 非空且 col 为空时渲染 FN(*)
	alias    string // AS 之后的列名，空表示不起别名
	distinct bool   // true 时渲染 FN(DISTINCT col)，仅对 COUNT 有意义
}

// sql 渲染单个投影项。表达式中的列名与别名一律走方言引号，不做字符串拼接。
func (it selItem) sql(d Dialect) string {
	var s string
	switch {
	case it.fn == "":
		s = quoteIdentPath(d, it.col)
	case it.col == "":
		s = it.fn + "(*)"
	default:
		arg := quoteIdentPath(d, it.col)
		if it.distinct {
			arg = "DISTINCT " + arg
		}
		s = it.fn + "(" + arg + ")"
	}
	if it.alias != "" {
		s += " AS " + d.QuoteIdent(it.alias)
	}
	return s
}

// Query[T] 泛型查询构造器，对标 MyBatis-Plus 的 LambdaQueryWrapper。
// 字段通过 Col[T](picker) 选择，条件方法链调用，自动处理占位符与 AND/OR 拼接。
type Query[T any] struct {
	dialect       Dialect
	table         string
	tableExplicit bool   // true 表示 .Table() 显式指定，前缀不再叠加
	prefix        string // 来自 DB 的表前缀（仅在自动推导名上生效）
	selects       []selItem
	aggFn         string    // 聚合函数名（SUM / AVG / MAX / MIN / COUNT），非空时投影整体替换为 FN(aggCol)
	aggCol        string    // 聚合列名；aggFn 为 COUNT 且此处为空时渲染 FN(*)
	noVecCol      bool      // true 表示投影已完全确定，不要再追加向量距离列（聚合 / Pluck 使用）
	selOne        bool      // true 表示投影固定为常量 1（Count 的子查询内层用，见 countBuild）
	groups        [][]where // 每组内部 OR 连接，组间 AND 连接
	orMode        bool      // 下一个条件是否与前一个 OR
	orders        []order
	groupBy       []string
	havings       []where
	limit         int
	offset        int
	forUpdate     bool   // 悲观锁：SELECT 末尾追加 FOR UPDATE（SQLite 自动降级为空）
	last          string // 自定义 SQL 结尾（原样拼接，对标 MyBatis-Plus 的 last()）
	unscoped      bool   // true 时关闭逻辑删除自动过滤（Unscoped / 物理删除逃生通道）
	distinct      bool   // true 时 SELECT 改为 SELECT DISTINCT
	hasVector     bool
	vecCol        string
	vector        any
	vecK          int  // 向量近邻条数上限（Nearest 的 k）：与分页 limit 分开存放，见 Nearest
	vecOrder      bool // true 时按距离排序（只有 Nearest / NearestBy 置位），并据此决定是否投影 dist 列
	vecFilterOn   bool
	vecFilter     float64
	vectorMetric  VectorMetric   // 向量距离度量，默认 L2
	alias         string         // 主表别名（FROM "users" u），便于在 ON / 条件里引用
	joins         []join         // 联表子句（JOIN ... ON ...）
	sets          map[string]any // 部分更新字段（UpdateSets / UpdatePartial 使用）
}

// NewQuery 创建针对类型 T 对应表的查询构造器。
// 表名优先取 T 的 TableName()（若实现 tableNamer 接口），否则按结构体名自动推导（如 User → users）。
// 如需覆盖（如联表、分表、视图），可链式调用 .Table(name)。
func NewQuery[T any]() *Query[T] {
	meta := getMeta[T]()
	return &Query[T]{dialect: PG, table: meta.table, tableExplicit: meta.explicitTable}
}

// Table 覆盖查询所使用的表名（默认取自 T 的 TableName() / 自动推导）。
// 显式指定的表名视为物理全名，DB 前缀不再叠加（避免 t_t_users 双前缀）。
func (q *Query[T]) Table(name string) *Query[T] {
	q.table = name
	q.tableExplicit = true
	return q
}

// WithPrefix 设置表前缀（通常从 DB 自动带入）。仅在自动推导的表名上生效；
// 若本查询已通过 .Table() 显式指定表名，则前缀被忽略。
func (q *Query[T]) WithPrefix(prefix string) *Query[T] {
	q.prefix = prefix
	return q
}

// finalTable 结合前缀得到最终物理表名。
func (q *Query[T]) finalTable() string {
	return applyPrefix(q.table, q.prefix, q.tableExplicit)
}

// WithDialect 设置方言（Postgres/MySQL/SQLite），影响引号与占位符。
func (q *Query[T]) WithDialect(d Dialect) *Query[T] {
	q.dialect = d
	return q
}

// Alias 给主表设置别名（FROM "users" u），便于在 JOIN 的 ON 或条件里引用。
// 别名只能由字母/数字/下划线组成，非法值直接 panic（属编程期错误）。
func (q *Query[T]) Alias(alias string) *Query[T] {
	if !identRe.MatchString(alias) {
		panic(fmt.Sprintf("orm: 非法表别名 %q：只能由字母/数字/下划线组成", alias))
	}
	q.alias = alias
	return q
}

// Join 系列：联表查询（对标 SQL 的 JOIN ... ON ...）。表名经白名单校验并引用；
// ON 条件为原文拼接（跨表列无法用 T 的 Col[T] 表示），调用方需自行使用正确引号。
//   - Join / LeftJoin / RightJoin(table, on)：被联接表无别名；
//   - JoinAs / LeftJoinAs / RightJoinAs(table, alias, on)：被联接表带别名（如 "d"）。
//
// 例：
//
//	orm.NewQuery[User]().
//	  LeftJoin("departments", `"users"."dept_id" = "departments"."id"`).
//	  Select("users.name", "departments.dept_name")
func (q *Query[T]) Join(table, on string) *Query[T]      { return q.join("INNER", table, "", on) }
func (q *Query[T]) LeftJoin(table, on string) *Query[T]  { return q.join("LEFT", table, "", on) }
func (q *Query[T]) RightJoin(table, on string) *Query[T] { return q.join("RIGHT", table, "", on) }
func (q *Query[T]) JoinAs(table, alias, on string) *Query[T] {
	return q.join("INNER", table, alias, on)
}
func (q *Query[T]) LeftJoinAs(table, alias, on string) *Query[T] {
	return q.join("LEFT", table, alias, on)
}
func (q *Query[T]) RightJoinAs(table, alias, on string) *Query[T] {
	return q.join("RIGHT", table, alias, on)
}

func (q *Query[T]) join(kind, table, alias, on string) *Query[T] {
	if !identRe.MatchString(table) {
		panic(fmt.Sprintf("orm: 非法表名 %q：表名只能由字母/数字/下划线组成，且不能以数字开头", table))
	}
	if alias != "" && !identRe.MatchString(alias) {
		panic(fmt.Sprintf("orm: 非法表别名 %q：只能由字母/数字/下划线组成", alias))
	}
	if strings.TrimSpace(on) == "" {
		panic("orm: Join 的 ON 条件不能为空")
	}
	q.joins = append(q.joins, join{kind: kind, table: table, alias: alias, on: on})
	return q
}

// Set 为「部分更新」设置单个字段值（与 UpdateSets / UpdatePartial 配合）。
// 同一字段多次 Set 后者覆盖前者；条件（WHERE）仍由 Eq/In 等链式方法提供。
//
// 例：
//
//	orm.UpdateSets(ctx, db, orm.NewQuery[User]().Eq(orm.Col[User](func(u *User) *int64 { return &u.Id }), 1).Set("name", "bob"))
func (q *Query[T]) Set(col ColExpr, val any) *Query[T] {
	if q.sets == nil {
		q.sets = make(map[string]any)
	}
	q.sets[col.name] = val
	return q
}

// Select 指定返回列；不调用则默认 *。向量检索时会自动追加距离列。
//
// 每个参数必须是**单个**列名，可带表别名前缀（如 "u.name"）。不支持把多个列名写在
// 同一个字符串里：每个参数都会作为整体标识符加引号，Select("name, age") 会拼出
// `name, age` 这样一段非法列名 —— 框架自己不报错，只在数据库侧以 unknown column
// 暴露，错误信息也指不回调用处。
// 多列请逐个传入：Select("name", "age")；表达式列请改用原生 SQL（RawQuery）。
func (q *Query[T]) Select(cols ...string) *Query[T] {
	for _, c := range cols {
		if c == "" || strings.ContainsAny(c, ", \t\r\n()") {
			panic(fmt.Sprintf("orm: Select 的每个参数必须是单个列名（可带前缀，如 \"u.name\"），"+
				"不能为空、也不能把多列写在同一个字符串里：收到 %q。"+
				"请改为逐个传入，例如 Select(\"name\", \"age\")", c))
		}
	}
	// 注意这里是「覆盖」而非 append：Select 表达的是「本次就只要这些列」，
	// 与只有在调用方显式追加语义的聚合投影（SelectSum 等）不同。
	q.selects = make([]selItem, 0, len(cols))
	for _, c := range cols {
		q.selects = append(q.selects, selItem{col: c})
	}
	return q
}

func (q *Query[T]) addWhere(col, op string, vals []any) *Query[T] {
	return q.appendWhere(where{col: col, op: op, vals: vals})
}

func (q *Query[T]) addRaw(col, frag string) *Query[T] {
	return q.appendWhere(where{col: col, op: frag, raw: true})
}

// appendWhere 把一条条件加入当前条件组（受 Or() 影响：组内 OR、组间 AND）。
func (q *Query[T]) appendWhere(w where) *Query[T] {
	if q.orMode && len(q.groups) > 0 {
		q.groups[len(q.groups)-1] = append(q.groups[len(q.groups)-1], w)
	} else {
		q.groups = append(q.groups, []where{w})
	}
	q.orMode = false
	return q
}

func (q *Query[T]) Eq(col ColExpr, val any) *Query[T] { return q.addWhere(col.name, "=", []any{val}) }
func (q *Query[T]) Ne(col ColExpr, val any) *Query[T] { return q.addWhere(col.name, "!=", []any{val}) }
func (q *Query[T]) Gt(col ColExpr, val any) *Query[T] { return q.addWhere(col.name, ">", []any{val}) }
func (q *Query[T]) Ge(col ColExpr, val any) *Query[T] { return q.addWhere(col.name, ">=", []any{val}) }
func (q *Query[T]) Lt(col ColExpr, val any) *Query[T] { return q.addWhere(col.name, "<", []any{val}) }
func (q *Query[T]) Le(col ColExpr, val any) *Query[T] { return q.addWhere(col.name, "<=", []any{val}) }

// Like 包含匹配（模糊查询），内部自动在两侧加 %，调用方无需自己拼接百分号。
// 等价于 LIKE '%val%'。若 val 本身含 % 或 _，则按 LIKE 通配符规则解释。
func (q *Query[T]) Like(col ColExpr, val string) *Query[T] {
	return q.addWhere(col.name, "LIKE", []any{"%" + val + "%"})
}

// LikeRight 前缀匹配（以 val 开头），内部自动在右侧加 %。等价于 LIKE 'val%'。
func (q *Query[T]) LikeRight(col ColExpr, val string) *Query[T] {
	return q.addWhere(col.name, "LIKE", []any{val + "%"})
}

// LikeLeft 后缀匹配（以 val 结尾），内部自动在左侧加 %。等价于 LIKE '%val'。
func (q *Query[T]) LikeLeft(col ColExpr, val string) *Query[T] {
	return q.addWhere(col.name, "LIKE", []any{"%" + val})
}

// NotLike 反向包含匹配，等价于 NOT LIKE '%val%'。
func (q *Query[T]) NotLike(col ColExpr, val string) *Query[T] {
	return q.addWhere(col.name, "NOT LIKE", []any{"%" + val + "%"})
}

// NotLikeRight 反向前缀匹配，等价于 NOT LIKE 'val%'。
func (q *Query[T]) NotLikeRight(col ColExpr, val string) *Query[T] {
	return q.addWhere(col.name, "NOT LIKE", []any{val + "%"})
}

// NotLikeLeft 反向后缀匹配，等价于 NOT LIKE '%val'。
func (q *Query[T]) NotLikeLeft(col ColExpr, val string) *Query[T] {
	return q.addWhere(col.name, "NOT LIKE", []any{"%" + val})
}

// In 集合匹配。**空切片（或 nil）不是错误输入**：按「空集合的成员判定恒为假」的集合
// 语义折叠为恒假条件（1 = 0），即「没有任何行匹配」—— 这正是动态多选条件「一个都没勾」
// 时期望的结果，且不会生成非法的 `IN ()`（MySQL 1064 / PG 42601 / SQLite 1）。
//
// 注意：折叠后不绑定任何参数。若不带条件地用在 Update / Delete 上，会因「无条件」
// 被直接拒绝（禁止全表更新/删除），而不是把整表数据当成命中集合。
func (q *Query[T]) In(col ColExpr, vals []any) *Query[T] {
	return q.addWhere(col.name, "IN", vals)
}

// NotIn 反向集合匹配。空切片（或 nil）同样不是错误输入：`NOT IN ()` 是非法 SQL，
// 按集合语义折叠为恒真条件（「所有行都匹配」），即整条条件被省略。
func (q *Query[T]) NotIn(col ColExpr, vals []any) *Query[T] {
	return q.addWhere(col.name, "NOT IN", vals)
}
func (q *Query[T]) Between(col ColExpr, lo, hi any) *Query[T] {
	return q.addWhere(col.name, "BETWEEN", []any{lo, hi})
}
func (q *Query[T]) IsNull(col ColExpr) *Query[T]    { return q.addRaw(col.name, "IS NULL") }
func (q *Query[T]) IsNotNull(col ColExpr) *Query[T] { return q.addRaw(col.name, "IS NOT NULL") }

// 比较运算符白名单：Json / Having 的 op 是**原样拼进 SQL** 的，不经过占位符，
// 因此只能是白名单里的值 —— 一旦 op 来自配置或用户输入（"= 1 OR 1=1 --" 之类），
// 任意拼接就是一条注入口子。构造期拦住，报错还能指回调用处。
//
// 两者范围不同：whereSQL 对 IN / NOT IN 有专门的渲染分支（多个占位符），
// Json 因此额外接受它们；HAVING 的左侧是聚合表达式，只接受二元比较。
var (
	jsonCompareOps   = []string{"=", "!=", "<>", ">", ">=", "<", "<=", "LIKE", "NOT LIKE", "IN", "NOT IN"}
	havingCompareOps = []string{"=", "!=", "<>", ">", ">=", "<", "<=", "LIKE", "NOT LIKE"}
)

// normalizeCompareOp 校验 op 是否在白名单内，并返回归一化形式（去空白、关键字大写）。
func normalizeCompareOp(op, who string, allowed []string) string {
	norm := strings.Join(strings.Fields(strings.ToUpper(op)), " ")
	for _, a := range allowed {
		if norm == a {
			return norm
		}
	}
	panic(fmt.Sprintf("orm: %s 的运算符 %q 不在白名单内（允许：%s）。"+
		"op 会原样拼进 SQL、不经过占位符，故不接受任意片段 —— 运算符若来自配置或用户输入，"+
		"请先在调用方把它映射到白名单里的值，否则这就是一条注入口子",
		who, op, strings.Join(allowed, " / ")))
}

// Json 在 JSON 列上按路径做比较（路径串形如 "a.b.c"，无法用结构体字段 picker 选取，故为字符串）。
// 支持的 op：= != > >= < <= LIKE NOT LIKE IN NOT IN（白名单校验，非法值直接 panic）。
// 渲染按方言展开：
// PG → "col"->'a'->>'b' = $1；MySQL/SQLite → JSON_EXTRACT("col", '$.a.b') = ?。
func (q *Query[T]) Json(col ColExpr, path, op string, val any) *Query[T] {
	return q.appendWhere(where{col: col.name, op: normalizeCompareOp(op, "Json", jsonCompareOps),
		vals: []any{val}, jsonPath: path})
}

// JsonContains 查询「JSON 列包含给定 JSON 片段」（最常用的 jsonb 场景）。
// PG → "col" @> $1::jsonb；MySQL → JSON_CONTAINS("col", ?)；SQLite → json_contains("col", ?)。
// val 可为 map/struct/slice，或已序列化的 []byte/string/json.RawMessage。
func (q *Query[T]) JsonContains(col ColExpr, val any) *Query[T] {
	return q.appendWhere(where{col: col.name, vals: []any{toJSONRaw(val)}, jsonContains: true})
}

// toJSONRaw 把任意值规整成可直接作为 JSON 参数的字节（已是字节/字符串则原样使用）。
func toJSONRaw(v any) any {
	switch x := v.(type) {
	case json.RawMessage:
		return x
	case []byte:
		return x
	case string:
		return []byte(x)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			panic(fmt.Sprintf("orm: JsonContains 参数无法序列化: %v", err))
		}
		return b
	}
}

// Or 使下一个条件与前一个用 OR 连接（MyBatis-Plus .or() 语义）。
func (q *Query[T]) Or() *Query[T] {
	q.orMode = true
	return q
}

// If 当 cond 为 true 时才执行 apply，否则整段条件被忽略。
// 等价于 MyBatis-Plus 的三参数条件（如 eq(boolean, R, Object)）语义；
// Go 不支持方法重载，故用「条件块」统一实现，可覆盖任意组合的条件，无需为每个方法各写 twin 版本。
func (q *Query[T]) If(cond bool, apply func(*Query[T])) *Query[T] {
	if cond {
		apply(q)
	}
	return q
}

// WhereGroup 嵌套括号条件组，由 Query[T].Where / WhereGroup[T].Where 的闭包提供。
// 用法与顶层链式条件完全一致：连续条件 AND，Or() 切 OR，可继续嵌套 Where(...)。
// 它只收集条件，不提供任何执行方法；闭包结束后由外层包成一对括号，作为一个整体
// 参与外层的 AND / OR。
type WhereGroup[T any] struct {
	q *Query[T]
}

// Where 把闭包内的条件打成一个括号组 `( ... )`，作为一个整体参与外层 AND / OR。
//
// 组内连续条件默认 AND，调用 Or() 与前一个条件 OR，可多层嵌套：
//
//	q.Eq(age, 30).Where(func(w *orm.WhereGroup[User]) {
//	    w.Eq(name, "alice").Or().Eq(name, "bob")
//	})
//	// WHERE "age" = $1 AND ("name" = $2 OR "name" = $3)
//
// 与 Or() 组合可表达 `a OR (b AND c)`：
//
//	q.Eq(age, 30).Or().Where(func(w *orm.WhereGroup[User]) {
//	    w.Eq(name, "alice").Eq(status, "active")
//	})
//
// 空组（例如所有条件被 If(false) 跳过）不会拼出空括号 "()"。
func (q *Query[T]) Where(apply func(w *WhereGroup[T])) *Query[T] {
	sub := &Query[T]{}
	apply(&WhereGroup[T]{q: sub})
	if len(sub.groups) > 0 {
		q.appendWhere(where{sub: sub.groups})
	}
	return q
}

func (w *WhereGroup[T]) Eq(col ColExpr, val any) *WhereGroup[T]  { w.q.Eq(col, val); return w }
func (w *WhereGroup[T]) Ne(col ColExpr, val any) *WhereGroup[T]  { w.q.Ne(col, val); return w }
func (w *WhereGroup[T]) Gt(col ColExpr, val any) *WhereGroup[T]  { w.q.Gt(col, val); return w }
func (w *WhereGroup[T]) Ge(col ColExpr, val any) *WhereGroup[T]  { w.q.Ge(col, val); return w }
func (w *WhereGroup[T]) Lt(col ColExpr, val any) *WhereGroup[T]  { w.q.Lt(col, val); return w }
func (w *WhereGroup[T]) Le(col ColExpr, val any) *WhereGroup[T]  { w.q.Le(col, val); return w }
func (w *WhereGroup[T]) Like(col ColExpr, val string) *WhereGroup[T] {
	w.q.Like(col, val)
	return w
}
func (w *WhereGroup[T]) LikeRight(col ColExpr, val string) *WhereGroup[T] {
	w.q.LikeRight(col, val)
	return w
}
func (w *WhereGroup[T]) LikeLeft(col ColExpr, val string) *WhereGroup[T] {
	w.q.LikeLeft(col, val)
	return w
}
func (w *WhereGroup[T]) NotLike(col ColExpr, val string) *WhereGroup[T] {
	w.q.NotLike(col, val)
	return w
}
func (w *WhereGroup[T]) NotLikeRight(col ColExpr, val string) *WhereGroup[T] {
	w.q.NotLikeRight(col, val)
	return w
}
func (w *WhereGroup[T]) NotLikeLeft(col ColExpr, val string) *WhereGroup[T] {
	w.q.NotLikeLeft(col, val)
	return w
}
func (w *WhereGroup[T]) In(col ColExpr, vals []any) *WhereGroup[T]    { w.q.In(col, vals); return w }
func (w *WhereGroup[T]) NotIn(col ColExpr, vals []any) *WhereGroup[T] { w.q.NotIn(col, vals); return w }
func (w *WhereGroup[T]) Between(col ColExpr, lo, hi any) *WhereGroup[T] {
	w.q.Between(col, lo, hi)
	return w
}
func (w *WhereGroup[T]) IsNull(col ColExpr) *WhereGroup[T]    { w.q.IsNull(col); return w }
func (w *WhereGroup[T]) IsNotNull(col ColExpr) *WhereGroup[T] { w.q.IsNotNull(col); return w }
func (w *WhereGroup[T]) Json(col ColExpr, path, op string, val any) *WhereGroup[T] {
	w.q.Json(col, path, op, val)
	return w
}
func (w *WhereGroup[T]) JsonContains(col ColExpr, val any) *WhereGroup[T] {
	w.q.JsonContains(col, val)
	return w
}

// Or 使组内下一个条件与前一个用 OR 连接（与 Query[T].Or 同义，仅作用于本括号组）。
func (w *WhereGroup[T]) Or() *WhereGroup[T] { w.q.Or(); return w }

// If 当 cond 为 true 时才在组内执行 apply（与 Query[T].If 同义）。
func (w *WhereGroup[T]) If(cond bool, apply func(*WhereGroup[T])) *WhereGroup[T] {
	if cond {
		apply(w)
	}
	return w
}

// Where 在括号内继续嵌套一层括号组，支持多级 AND / OR 组合。
func (w *WhereGroup[T]) Where(apply func(*WhereGroup[T])) *WhereGroup[T] {
	w.q.Where(apply)
	return w
}

func (q *Query[T]) OrderBy(col ColExpr, asc bool) *Query[T] {
	q.orders = append(q.orders, order{col: col.name, asc: asc})
	return q
}

func (q *Query[T]) GroupBy(col ColExpr) *Query[T] {
	q.groupBy = append(q.groupBy, col.name)
	return q
}

// Having 追加一条 HAVING 条件（对分组后的结果过滤，通常配合 GroupBy）。
// op 只允许白名单里的二元比较符：= != <> > >= < <= LIKE NOT LIKE（见 normalizeCompareOp）。
// 对聚合结果过滤请用 HavingCount / HavingSum / HavingAvg / HavingMax / HavingMin。
func (q *Query[T]) Having(col ColExpr, op string, val any) *Query[T] {
	q.havings = append(q.havings, where{col: col.name,
		op: normalizeCompareOp(op, "Having", havingCompareOps), vals: []any{val}})
	return q
}

// ---- 聚合投影与聚合 HAVING（GROUP BY 检索专用）----
//
// 这一组 API 是「把分组结果映射回结构体」缺的另一半：Select / Having 只能表达
// `GROUP BY "dept"`，表达不出 `SELECT SUM("amount") AS total ... HAVING SUM("amount") > ?`。
//
// 注入面控制：聚合函数名取自框架内部常量，列名来自 ColExpr（结构体 db tag 白名单），
// 别名要过 isValidAlias —— 三者都没有接受任意字符串的路径，所以这里不引入新的注入面
// （与 Select 的列名、Last 的尾片段保持同一口径）。

// SelectCol 追加一个由列表达式指定的列，是 Select 的类型安全版本。
//
// GroupBy / Having / 聚合投影都收 ColExpr（列来自结构体 db tag 白名单），
// Select 收裸字符串是历史 API；两者并存时建议优先用这一个，写错列名由列表达式拦，
// 而不是等到 SQL 执行时数据库报 unknown column。
func (q *Query[T]) SelectCol(col ColExpr) *Query[T] {
	q.selects = append(q.selects, selItem{col: col.name})
	return q
}

// isValidAlias 校验 AS 之后的别名：只允许 SQL 普通标识符形态（字母 / 下划线开头，
// 其余字符为字母、数字、下划线）。别名会以方言引号拼进 SQL，放宽松了就是注入口子。
func isValidAlias(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '_', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9':
			if i == 0 {
				return false // 不允许数字开头
			}
		default:
			return false
		}
	}
	return true
}

// SelectCount 追加 COUNT(*) AS alias。
func (q *Query[T]) SelectCount(alias string) *Query[T] {
	return q.appendAgg(selItem{fn: "COUNT", alias: alias})
}

// SelectCountDistinct 追加 COUNT(DISTINCT col) AS alias：统计该列**去重后**的非 NULL 值个数。
//
// 它与 Distinct() 不是一回事：Distinct() 作用于整行（SELECT DISTINCT），
// 这里只对单列去重后计数。最常见的用法是分组里数「有多少个不同的客户」：
//
//	stats, err := orm.Aggregate[DeptStat](ctx, db, orm.NewQuery[Sale]().
//	    SelectCol(saleCols.Dept).
//	    SelectCountDistinct(saleCols.Customer, "customers").
//	    GroupBy(saleCols.Dept))
//
// 按 SQL 语义，COUNT(DISTINCT col) **不计 NULL**：想单独统计 NULL 那一组，
// 用 GroupBy 把该列作为分组键。
func (q *Query[T]) SelectCountDistinct(col ColExpr, alias string) *Query[T] {
	return q.appendAgg(selItem{fn: "COUNT", col: col.name, alias: alias, distinct: true})
}

// SelectSum 追加 SUM(col) AS alias。
func (q *Query[T]) SelectSum(col ColExpr, alias string) *Query[T] {
	return q.appendAgg(selItem{fn: "SUM", col: col.name, alias: alias})
}

// SelectAvg 追加 AVG(col) AS alias。
func (q *Query[T]) SelectAvg(col ColExpr, alias string) *Query[T] {
	return q.appendAgg(selItem{fn: "AVG", col: col.name, alias: alias})
}

// SelectMax 追加 MAX(col) AS alias。
func (q *Query[T]) SelectMax(col ColExpr, alias string) *Query[T] {
	return q.appendAgg(selItem{fn: "MAX", col: col.name, alias: alias})
}

// SelectMin 追加 MIN(col) AS alias。
func (q *Query[T]) SelectMin(col ColExpr, alias string) *Query[T] {
	return q.appendAgg(selItem{fn: "MIN", col: col.name, alias: alias})
}

// appendAgg 追加一个聚合投影项。
//
// alias 是**必填**的：不带别名时各方言给聚合列起的结果集列名不一致
// （PG 是 `sum`，MySQL 是整段 `SUM(...)`,SQLite 又是一种写法），
// 调用方无法用一个稳定的字段名把结果扫回结构体 —— 强校验好过映射落空、字段恒零。
func (q *Query[T]) appendAgg(it selItem) *Query[T] {
	if !isValidAlias(it.alias) {
		panic(fmt.Sprintf("orm: 聚合投影必须给定一个合法的别名（收到 %q）："+
			"别名只能是字母或下划线开头、由字母数字下划线组成。各方言对无名聚合列的命名不一致，"+
			"不起别名的话结果无法稳定映射到结构体字段", it.alias))
	}
	q.selects = append(q.selects, it)
	return q
}

// HavingCount 追加 HAVING COUNT(*) op val。
//
// COUNT 同样要带 fn：HAVING 左侧的渲染依赖它区分「聚合表达式」与「列名」，
// fn 为空会让 COUNT(*) 退化成对空列名加引号（HAVING "" >= ? 这种非法片段）。
func (q *Query[T]) HavingCount(op string, val any) *Query[T] {
	return q.havingAgg("COUNT", "", op, val)
}

// HavingSum 追加 HAVING SUM(col) op val。
func (q *Query[T]) HavingSum(col ColExpr, op string, val any) *Query[T] {
	return q.havingAgg("SUM", col.name, op, val)
}

// HavingAvg 追加 HAVING AVG(col) op val。
func (q *Query[T]) HavingAvg(col ColExpr, op string, val any) *Query[T] {
	return q.havingAgg("AVG", col.name, op, val)
}

// HavingMax 追加 HAVING MAX(col) op val。
func (q *Query[T]) HavingMax(col ColExpr, op string, val any) *Query[T] {
	return q.havingAgg("MAX", col.name, op, val)
}

// HavingMin 追加 HAVING MIN(col) op val。
func (q *Query[T]) HavingMin(col ColExpr, op string, val any) *Query[T] {
	return q.havingAgg("MIN", col.name, op, val)
}

// havingAgg 追加一条聚合 HAVING 条件。fn 为空表示 COUNT(*)。
//
// op 必须是白名单里的二元比较符（原来由调用方保证合法性、框架原样拼接，
// op 一旦来自配置就是注入口子），空值同样拒绝 —— 空 op 曾渲染出
// `HAVING "" >= $1`（对空列名加引号）。
func (q *Query[T]) havingAgg(fn, col, op string, val any) *Query[T] {
	if op == "" {
		panic(fmt.Sprintf("orm: Having 的运算符不能为空（聚合函数 %s）", fn))
	}
	if fn == "" {
		panic("orm: havingAgg 内部错误：缺少聚合函数名（COUNT 也要显式给出）")
	}
	q.havings = append(q.havings, where{aggFn: fn, col: col,
		op: normalizeCompareOp(op, "Having", havingCompareOps), vals: []any{val}})
	return q
}

// Nearest 向量近邻检索：按默认度量（L2 欧几里得）生成距离排序并 LIMIT k。
// 文本语义相似度检索（如 RAG）建议改用 NearestBy(..., Cosine)。
//
// k 必须为正整数：k <= 0 会被跳过 LIMIT 生成，退化成「全表逐行算距离 + 全量排序」，
// 大表上直接把 CPU 与临时空间打满（而且查询「成功」返回，没有任何提示）。
// 确需无上限的全量距离排序，请写明一个明确上限，或用原生 SQL（RawQuery）表达。
func (q *Query[T]) Nearest(col ColExpr, vec any, k int) *Query[T] {
	if k <= 0 {
		panic(fmt.Sprintf("orm: Nearest/NearestBy 的 k 必须为正整数（收到 %d）：k <= 0 会让查询退化为「无 LIMIT 的全表距离排序」，"+
			"大表上会打满 CPU 与临时空间；请传入明确的上限（如 k = 100）", k))
	}
	q.guardLastPaging("Nearest 的 k")
	q.hasVector = true
	q.vecCol = col.name
	q.vector = vec
	// k 存进 vecK 而不是 limit：limit 是「调用方的分页」，会被 Page / Offset 改写，
	// 也会在 Count 里被清掉（分页不该影响总数）。k 是近邻检索自身的上限，
	// 必须独立于分页存在 —— 否则 Count 会把近邻查询的总数算成全表行数。
	q.vecK = k
	q.vecOrder = true
	q.orders = append(q.orders, order{vec: true, asc: true})
	return q
}

// NearestBy 与 Nearest 相同，但显式指定距离度量（Cosine / L2 / InnerProduct / L1）。
func (q *Query[T]) NearestBy(col ColExpr, vec any, k int, m VectorMetric) *Query[T] {
	q.vectorMetric = m
	return q.Nearest(col, vec, k)
}

// WithVectorMetric 设置后续向量检索（Nearest / WithinDistance）使用的距离度量，默认 L2。
func (q *Query[T]) WithVectorMetric(m VectorMetric) *Query[T] {
	q.vectorMetric = m
	return q
}

// WithinDistance 增加向量距离阈值过滤（默认 L2）：仅返回距离小于 threshold 的行。
//
// 它**只管过滤**，不改投影、也不排序 —— 生成的是
// `SELECT * FROM t WHERE 距离 < ?`，没有 dist 列、没有 ORDER BY。
// 需要「先按距离排序再取前 k 条」请连上 Nearest / NearestBy。
//
// 早先的实现在单独使用时也会追加 `距离 AS dist` 并兜底 `ORDER BY 距离`，
// 代价是纯过滤场景白付一次全表距离计算 + 排序；且 dist 列会让
// SELECT DISTINCT 失效、与分页总数口径打架。现已改正（见 CHANGELOG v0.1.15）。
func (q *Query[T]) WithinDistance(col ColExpr, vec any, threshold float64) *Query[T] {
	q.hasVector = true
	q.vecCol = col.name
	q.vector = vec
	q.vecFilterOn = true
	q.vecFilter = threshold
	return q
}

// WithinDistanceBy 与 WithinDistance 相同，但显式指定距离度量。
func (q *Query[T]) WithinDistanceBy(col ColExpr, vec any, threshold float64, m VectorMetric) *Query[T] {
	q.vectorMetric = m
	return q.WithinDistance(col, vec, threshold)
}

// Limit 设置返回行数上限；与 Last 互斥（见 Last 的说明）。
//
// 负数没有统一语义，故直接拒绝：PostgreSQL 会报 "LIMIT must not be negative"、
// MySQL 同样报错，而 SQLite 把负 LIMIT 解释为「无上限」—— 同一份代码在两个方言上
// 一边报错一边静默返回全表。要「不限制行数」请干脆不要调用 Limit。
func (q *Query[T]) Limit(n int) *Query[T] {
	if n < 0 {
		panic(fmt.Sprintf("orm: Limit 不接受负数（收到 %d）：各方言对负 LIMIT 的语义相反"+
			"（PG / MySQL 直接报错，SQLite 解释为无上限），且框架此前会静默地不生成 LIMIT —— "+
			"于是 Limit(-1) 看起来设了限制，实际返回全表。不限制行数请不要调用 Limit", n))
	}
	q.guardLastPaging("Limit")
	q.limit = n
	return q
}

// Offset 设置跳过行数；与 Last 互斥（见 Last 的说明）。负 OFFSET 同样是静默失效
// （框架只在 offset > 0 时生成子句），故一并拒绝。
func (q *Query[T]) Offset(n int) *Query[T] {
	if n < 0 {
		panic(fmt.Sprintf("orm: Offset 不接受负数（收到 %d）：负 OFFSET 会被静默丢弃"+
			"（框架只在 offset > 0 时生成子句），于是跳过行数的意图无声消失", n))
	}
	q.guardLastPaging("Offset")
	q.offset = n
	return q
}

// Distinct 让本次查询使用 SELECT DISTINCT 去重（对标 SQL 的 SELECT DISTINCT）。
// 常与 GroupBy / 聚合场景配合；与向量检索（Nearest / WithinDistance）同时使用时
// 在 Build 期直接 panic —— 距离列 dist 会让去重静默失效，见 Build 里的说明。
func (q *Query[T]) Distinct() *Query[T] { q.distinct = true; return q }

// ForUpdate 在 SELECT 末尾追加悲观行锁（FOR UPDATE），用于「先查后改」防并发覆盖。
// 方言感知：Postgres / MySQL 生成 " FOR UPDATE"；SQLite 无行级锁，自动降级为空串（避免报错）。
// 注意：FOR UPDATE 必须在事务中才真正生效，建议配合 db.Transaction 使用。
func (q *Query[T]) ForUpdate() *Query[T] {
	q.forUpdate = true
	return q
}

// Last 在生成的 SQL 最末尾原样拼接一段自定义片段（对标 MyBatis-Plus 的 last()）。
// 典型用途：方言特有语法（如 "FOR UPDATE SKIP LOCKED"、"OFFSET ... FETCH ..."、
// 窗口函数尾、数据库提示等）。
//
// ⚠️ 安全提示：Last 的内容不经占位符参数化、直接拼接进 SQL，仅可用于可信/静态片段，
// 切勿拼接任何来自用户输入的字符串，否则会造成 SQL 注入。
//
// Last 与 Limit / Offset（含 Nearest 的 k）互斥：两者都会生成分页子句，同时使用会得到
// 重复/错序的 SQL（如 "... LIMIT 10 ORDER BY id DESC LIMIT 1"），框架此前照拼不误，
// 只有数据库执行时才报语法错误。需要自定义分页时，把整段分页写进 Last 并不要调用
// Limit / Offset。
func (q *Query[T]) Last(sql string) *Query[T] {
	q.guardLastPaging("Last")
	q.last = sql
	return q
}

// guardLastPaging 校验「自定义尾片段（Last）」不与「框架分页（Limit / Offset / Nearest 的 k）」
// 拼出重复分页子句。参数 other 是触发方名称，用于报错定位。
//
// 只在**尾片段自带分页子句**（LIMIT / OFFSET / FETCH）时才判为冲突：
// 那样会拼出 "SELECT ... LIMIT 10 ORDER BY id DESC LIMIT 1" 这类非法 SQL
// （数据库只会报语法错误，错误信息指向不了调用处）。
// 而「SKIP LOCKED」「NOWAIT」「FOR SHARE」这类与分页无关的尾片段和 Limit 同用是合法且常见的
// 写法（队列式抢锁：`FOR UPDATE SKIP LOCKED LIMIT 1`），不做限制。
// 两种书写顺序都能拦到：先 Last 再 Limit、先 Limit 再 Last。
func (q *Query[T]) guardLastPaging(other string) {
	if q.last == "" || (q.limit <= 0 && q.offset <= 0 && q.vecK <= 0) {
		return
	}
	if kw := lastPagingClause(q.last); kw != "" {
		panic(fmt.Sprintf("orm: Last 与 %s 不能同时使用：Last 片段里已有 %s 分页子句，"+
			"框架还会再拼一段 LIMIT/OFFSET，最终 SQL 会出现两个分页子句（形如 "+
			"\"... LIMIT 10 ORDER BY id DESC LIMIT 1\"），数据库只会报语法错误、难以定位到调用处。"+
			"请二选一：自定义分页时把整段（含 ORDER BY 与 LIMIT/OFFSET）写进 Last 并不要再调 Limit/Offset；"+
			"或改用框架分页、把 Last 留给 SKIP LOCKED 这类非分页尾子句", other, kw))
	}
}

// lastPagingClause 返回尾片段中出现的第一处分页关键字（LIMIT / OFFSET / FETCH），无则返回空串。
// 按整词匹配（两侧需为非标识符字符），避免把 SKIP LOCKED 之类的片段误判为分页。
func lastPagingClause(sql string) string {
	up := " " + strings.ToUpper(stripLeadingComments(sql)) + " "
	for _, kw := range []string{"LIMIT", "OFFSET", "FETCH"} {
		idx := 0
		for {
			p := strings.Index(up[idx:], kw)
			if p < 0 {
				break
			}
			p += idx
			before, after := up[p-1], up[p+len(kw)]
			if !isIdentChar(before) && !isIdentChar(after) {
				return kw
			}
			idx = p + len(kw)
		}
	}
	return ""
}

// isIdentChar 判断字节是否可出现在 SQL 标识符/数字里（用于整词匹配）。
func isIdentChar(c byte) bool {
	return c == '_' || c == '"' || c == '`' || c == '[' || c == ']' ||
		(c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

// Unscoped 关闭本次查询/删除的逻辑删除自动过滤，用于查询已删除数据或物理删除。
func (q *Query[T]) Unscoped() *Query[T] {
	q.unscoped = true
	return q
}

// applyLogic 返回一个可能追加了「未删除」过滤条件的新查询：模型存在生效的软删除列
// 且未显式 Unscoped 时追加条件，否则原样复制一份。
// 条件作为独立的 AND 组追加，与原条件正确衔接；新查询标记 unscoped 以防重复叠加。
//
// ⚠️ 无论是否真的加了条件，都**必须返回副本**，不能把 q 原样还回去：
// 调用方（SelectList / SelectOne / Count / 聚合 / DryRun）紧接着链的是**就地修改**的
// WithDialect / WithPrefix / Limit。短路径上返回原对象，这些写入就会落到调用方的 Query 上，
// 于是调用方被上一次查询的方言、表前缀乃至 LIMIT 粘住 —— 例如 SelectOne 之后
// 复用同一个 q 查列表，会静默只返回 1 行（不报错）。
// 这个坑只在「无软删除列 / 已 Unscoped」时出现，带软删除列的模型因为本来就返回副本而免疫。
func (q *Query[T]) applyLogic(meta *modelMeta, db *DB) *Query[T] {
	c := *q
	li := resolveLogic(meta, db)
	if li == nil || c.unscoped {
		return &c
	}
	c.groups = append(append([][]where{}, q.groups...), []where{{
		col: li.col, op: li.notDeletedCond(), raw: true,
	}})
	c.unscoped = true
	return &c
}

// logicInfo 解析后实际生效的软删除列信息。
type logicInfo struct {
	col    string
	isTime bool // time.Time/*time.Time：未删除判定 IS NULL，软删写当前时间
	isBool bool // bool：未删除判定 = false，软删写 true
	// 其余（int 系列）：未删除判定 = 0，软删写 1
}

// notDeletedCond 返回「未删除」判定的 SQL 片段（不含列名）。
func (li *logicInfo) notDeletedCond() string {
	if li.isTime {
		return "IS NULL"
	}
	if li.isBool {
		return "= false"
	}
	return "= 0"
}

// deletedValue 返回软删除时写入逻辑列的值。
func (li *logicInfo) deletedValue() any {
	if li.isTime {
		return time.Now()
	}
	if li.isBool {
		return true
	}
	return 1
}

// resolveLogic 解析模型实际生效的软删除列，优先级：
//  1. db:"...,logic" tag 显式声明（单表级别，不依赖全局配置，总是生效）；
//  2. DB 的约定字段名（Config.SoftDeleteField）：列名或 Go 字段名与其相等、
//     且类型为 time/int/bool 的字段自动启用；命中同名但类型不支持的字段时
//     **硬失败**（此前是静默不启用，详见下方注释），可用 ,nologic 显式退出匹配；
//  3. 都不满足 → 返回 nil，即物理删除。
//
// 第 2 条此前在类型不支持时返回 nil（软删除静默失效）。理由是：全局配了
// SoftDeleteField 就说明意图是启用，模型里同名却类型不对的字段几乎必然是笔误
// 或语义撞名（如 `State string` 撞上约定名），沉默跳过会让这张表的软删除永久失效
// 且没有任何线索 —— 与 `,logic` 打在 string 上「全表查不出且不报错」是同一类事故。
func resolveLogic(meta *modelMeta, db *DB) *logicInfo {
	if meta.logicCol != nil {
		return &logicInfo{col: meta.logicCol.colName, isTime: meta.logicIsTime, isBool: isBoolType(meta.logicCol.typ)}
	}
	name := db.softDeleteField
	if name == "" {
		return nil
	}
	for i := range meta.fields {
		f := &meta.fields[i]
		if f.ignore || f.autoInc || f.nologic {
			continue
		}
		if f.colName != name && f.goName != name {
			continue
		}
		switch {
		case isTimeType(f.typ):
			return &logicInfo{col: f.colName, isTime: true}
		case isBoolType(f.typ):
			return &logicInfo{col: f.colName, isBool: true}
		case isIntType(f.typ):
			return &logicInfo{col: f.colName}
		}
		panic(fmt.Errorf("orm: 结构体 %s 的字段 %s（类型 %s）与约定的软删除字段名 %q 同名，但类型不支持软删除："+
			"必须是 time.Time / bool / 整型。此前这种情况会静默不启用软删除（表里的软删除条件永远不生效，"+
			"删掉的行也照常出现在查询结果里）。请改字段类型、给该字段加 `,nologic` 退出匹配，或修改 Config.SoftDeleteField",
			meta.table, f.goName, f.typ, name))
	}
	return nil
}

// logicSuffix 返回逻辑删除列的「未删除」判定片段（不含 AND 前缀）。
// time 类型 → "col IS NULL"；bool → "col = false"；int → "col = 0"；
// 无生效逻辑列或已 Unscoped 时返回空串。
func logicSuffix(li *logicInfo, d Dialect, unscoped bool) string {
	if li == nil || unscoped {
		return ""
	}
	return d.QuoteIdent(li.col) + " " + li.notDeletedCond()
}

// resolveVersion 解析模型实际生效的乐观锁版本列，优先级：
//  1. db:"...,version" tag 显式声明（单表级别，不依赖全局配置，总是生效）；
//  2. DB 的约定字段名（Config.OptimisticField）：列名或 Go 字段名与其相等、
//     且是整型的字段自动启用（可用 ,noversion 显式退出匹配）；
//  3. 都不满足 → 返回 nil，即不启用乐观锁。
//
// 第 2 条此前**不校验类型**，于是 `Version string`（存语义化版本号的常见字段）
// 会被当成乐观锁列：框架生成 `SET "version" = "version" + 1`，MySQL 静默把字符串
// 转成 0 再 +1，冲突检测形同虚设；PG 则到执行时才报类型错。现在改成硬失败。
func resolveVersion(meta *modelMeta, db *DB) *fieldInfo {
	if meta.versionCol != nil {
		return meta.versionCol
	}
	name := db.optimisticField
	if name == "" {
		return nil
	}
	for i := range meta.fields {
		f := &meta.fields[i]
		if f.ignore || f.noversion {
			continue
		}
		if f.colName != name && f.goName != name {
			continue
		}
		if !isIntType(f.typ) {
			panic(fmt.Errorf("orm: 结构体 %s 的字段 %s（类型 %s）与约定的乐观锁字段名 %q 同名，但不是整型："+
				"框架用 version + 1 自增，string 版本列在 MySQL 上会被静默转成 0 再 +1（冲突检测失效），"+
				"PG 则直接报类型错。请改字段类型、给该字段加 `,noversion` 退出匹配，或修改 Config.OptimisticField",
				meta.table, f.goName, f.typ, name))
		}
		return f
	}
	return nil
}

// contains 判断字符串切片是否包含目标串。
func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// Build 生成最终 SQL 与参数。向量（若有）通常落在第一个占位符上。
func (q *Query[T]) Build() (string, []any) {
	d := q.dialect
	// 兜底再校验一次 Last 与分页互斥：setter（Limit/Offset/Last/Nearest）已经拦过，
	// 这里覆盖直接改字段的路径（如分页辅助函数），保证任何一条构造路径都不会产出
	// 两段分页子句的非法 SQL。
	q.guardLastPaging("Limit/Offset（含 Nearest 的 k）")
	// 投影已被完全指定时（聚合 SUM/AVG/... 或 Pluck 的单列投影），不要再追加向量距离列：
	// 结果集会从 1 列变成 2 列，Scan 单值直接报 "expected 1 destination arguments in Scan"。
	// 另外聚合时的向量排序也要跳过（见下方 ORDER BY），否则是非法 SQL。
	noVecCol := q.noVecCol
	// DISTINCT 与「按距离排序」不能共存，且这个组合此前是**静默做错事**：
	// dist 是每行都不同的表达式列，DISTINCT 作用于整行 → 追加 dist 之后每行必然唯一，
	// 去重彻底失效；而 Count 的内层查询关掉了 dist（noVecCol），那里是真去重 ——
	// 于是「列表行数」与分页总数按两套口径算，分页器与列表对不上且不报错。
	// 也不能靠「DISTINCT 时不追加 dist」绕过：PG 要求 SELECT DISTINCT 的 ORDER BY
	// 表达式必须出现在选择列表里（MySQL 8 同样拒绝），去掉 dist 会让排序非法。
	// 两种语义无法同时满足，故显式失败。
	//
	// 判据是 **vecOrder 而不是 hasVector**：只做距离阈值过滤（WithinDistance）时
	// 既没有 dist 列、也没有距离排序，`SELECT DISTINCT * FROM t WHERE 距离 < ?`
	// 完全合法 ——「邻域内去重后有多少条」是个正常需求，不该被一并拦掉。
	//
	// 闸门**不能**带 !noVecCol（即不能给 Count / Page / 聚合开后门）。早先那版认为
	// 「Count 内层 noVecCol=true 就没有矛盾、照常可用」，这个判断是错的：关掉 dist 列
	// 只影响投影，ORDER BY 依旧由 vecOrder 兜底生成，内层实际拼出
	//
	//	SELECT DISTINCT * FROM "articles" ORDER BY "emb" <-> $1 LIMIT 3
	//
	// 真库实测（2026-10-22，pgvector:pg17 / mysql 8.0.30）的差异：
	//   · PG   —— 一律报 "for SELECT DISTINCT, ORDER BY expressions must appear in
	//            select list"（即使排序列本身在 * 投影里）；
	//   · MySQL—— 只有排序列不在投影里才报 3065；默认 `DISTINCT *` 投影时反而接受；
	//   · SQLite —— 完全接受，静默执行。
	// 也就是说同一条查询「在 PG 上炸、在 MySQL/SQLite 上过」，这正是框架最该避免的
	// 跨方言不一致；再叠上 SelectList 已 panic、Count 却放行的契约缺口，调用方在
	// Page 上只会拿到一个不带调用栈的数据库语法错误。清掉 ORDER BY 也不是出路：
	// 近邻排序一旦消失，LIMIT k 截来的是任意 k 行，Count 会静默给出无意义的数字。
	if q.distinct && q.vecOrder {
		panic("orm: Distinct() 不能与按距离排序（Nearest / NearestBy）同时使用：" +
			"距离列 dist 每行都不同，会让 DISTINCT 静默失效；去掉 dist 又会让 DISTINCT 的排序非法" +
			"（PG 一律拒绝；MySQL 仅在排序列不在投影时才拒绝 —— 同一条 SQL 在不同方言上" +
			"一个报错一个通过，口径无法统一）。Count / Page / 聚合走同一条闸门，不与列表查询" +
			"分叉：否则取列表给清晰 panic、取总数给数据库语法错误。" +
			"只做阈值过滤请改用 WithinDistance（它不排序、不投影 dist，可与 Distinct 共存）；" +
			"需要近邻排序又要去重，请先按业务键查出去重（或改用 GroupBy 分组），再单独做向量检索")
	}
	args := []any{}
	idx := 0
	add := func(v any) int {
		idx++
		args = append(args, v)
		return idx
	}

	// 向量参数「按需」分配 —— 分配参数与写出占位符必须是同一个动作，不能在开头无条件注入。
	//
	// 渲染距离表达式的地方共三处：投影里的 dist 列（受 vecOrder && !noVecCol 控制）、
	// 距离阈值过滤（受 vecFilterOn 控制）、按距离排序（受 vecOrder / orders 控制，
	// 聚合时整段跳过）。三者都可能同时是关的，
	// 于是 SQL 里一个占位符都没有、args 里却多出一个向量：lib/pq 会直接报
	// "bind message supplies 1 parameters, but prepared statement requires 0"，
	// MySQL / SQLite 的 prepared 路径同样失败。
	//
	// 真实触发场景是 Nearest(...) + Count / Sum —— RAG 里「统计某向量邻域内有多少条」：
	// agg 关掉距离列与距离排序，投影只剩 COUNT(*)，这个向量参数本就不该存在。
	//
	// 同一处还要区分占位符是不是「位置型」：PG 的 $n 可以让 dist 列与按距离排序引用同一个
	// $1，MySQL / SQLite 的 ? 则必须按出现次数各传一个（位置型逐个消耗参数），
	// 否则 database/sql 报 "sql: expected 2 arguments, got 1"。
	reuseVec := !positionalPlaceholder(d)
	vecIdx := 0
	vecPH := func() int {
		if vecIdx != 0 && reuseVec {
			return vecIdx
		}
		vecIdx = add(serializeVector(q.vector))
		return vecIdx
	}

	sel := "*"
	switch {
	case q.selOne && len(q.selects) == 0:
		// Count 的子查询内层只关心「行数」：投影一个常量即可。默认投影 "*" 在内层
		// 带 GROUP BY / HAVING 时是非法 SQL（PG 报 must appear in the GROUP BY
		// clause，MySQL 在 ONLY_FULL_GROUP_BY 下同）。
		// 调用方显式 Select 过的列保持原样 —— 那些列能与 GROUP BY 配套（如分组列本身），
		// 换成常量反而丢失信息。
		sel = "1"
	case q.aggFn != "":
		// 聚合投影：SUM/AVG/MAX/MIN/COUNT。列名同样走 quoteIdentPath，
		// 与普通 Select 保持一致（支持 "u.name" 这种带别名的列路径）。
		if q.aggCol == "" {
			sel = q.aggFn + "(*)"
		} else {
			sel = q.aggFn + "(" + quoteIdentPath(d, q.aggCol) + ")"
		}
	case len(q.selects) > 0:
		parts := make([]string, len(q.selects))
		for i, it := range q.selects {
			parts[i] = it.sql(d)
		}
		sel = strings.Join(parts, ", ")
	}
	// dist 列只在「按距离排序」时才有意义：它是给近邻检索结果附带的距离值。
	// 纯阈值过滤（WithinDistance）既不排序也不需要这个列 —— 早先无条件追加，
	// 让 SELECT DISTINCT 失效、让 DTO 凭空多一列、还白算一次距离表达式。
	if q.vecOrder && !noVecCol {
		dist := fmt.Sprintf("%s AS dist", d.VectorDistance(q.vecCol, d.Placeholder(vecPH()), q.vectorMetric))
		if sel == "*" {
			sel = "*" + ", " + dist
		} else {
			sel = sel + ", " + dist
		}
	}
	from := q.fromClause(d)
	kw := "SELECT"
	if q.distinct {
		kw = "SELECT DISTINCT"
	}
	sql := fmt.Sprintf("%s %s FROM %s", kw, sel, from)

	// 是否已经写出 WHERE 必须看**渲染结果**，不能看 len(q.groups)：
	// NotIn(空) 这类条件会被折叠成恒真并在 whereSQL 里整组省略（w == ""），
	// 此时 groups 非空却没有 WHERE —— 再用 len(q.groups) > 0 判断就会拼出
	// `SELECT ... FROM "t" AND "emb" <-> $1 < $2` 这种非法 SQL。
	hasWhere := false
	if w := whereSQL(q.groups, d, add); w != "" {
		sql += " WHERE " + w
		hasWhere = true
	}

	if q.hasVector && q.vecFilterOn {
		clause := fmt.Sprintf("%s < %s", d.VectorDistance(q.vecCol, d.Placeholder(vecPH()), q.vectorMetric), d.Placeholder(add(q.vecFilter)))
		if hasWhere {
			sql += " AND " + clause
		} else {
			sql += " WHERE " + clause
		}
	}

	if len(q.groupBy) > 0 {
		quoted := make([]string, len(q.groupBy))
		for i, c := range q.groupBy {
			quoted[i] = quoteIdentPath(d, c)
		}
		sql += " GROUP BY " + strings.Join(quoted, ", ")
	}
	if len(q.havings) > 0 {
		var hs []string
		for _, w := range q.havings {
			n := add(w.vals[0])
			// 聚合 HAVING 的左侧是表达式而非列名，必须在这里（Build 期）才渲染：
			// 构造器被调用时 WithDialect 可能尚未写入方言，那时渲染会用到错误的引号。
			left := quoteIdentPath(d, w.col)
			if w.aggFn != "" {
				left = selItem{fn: w.aggFn, col: w.col}.sql(d)
			}
			hs = append(hs, fmt.Sprintf("%s %s %s", left, w.op, d.Placeholder(n)))
		}
		sql += " HAVING " + strings.Join(hs, " AND ")
	}

	if len(q.orders) > 0 {
		ords := make([]string, 0, len(q.orders))
		for _, o := range q.orders {
			if o.vec {
				// 聚合查询里「按距离排序」是非法的：距离表达式既不在投影里也不在
				// GROUP BY 里，PG 会直接报 "must appear in the GROUP BY clause or
				// be used in an aggregate function"。聚合场景整段跳过。
				if q.aggFn != "" {
					continue
				}
				ords = append(ords, fmt.Sprintf("%s %s", d.VectorDistance(q.vecCol, d.Placeholder(vecPH()), q.vectorMetric), ascDesc(o.asc)))
			} else {
				ords = append(ords, fmt.Sprintf("%s %s", quoteIdentPath(d, o.col), ascDesc(o.asc)))
			}
		}
		if len(ords) > 0 {
			sql += " ORDER BY " + strings.Join(ords, ", ")
		}
	} else if q.vecOrder && q.aggFn == "" {
		sql += fmt.Sprintf(" ORDER BY %s", d.VectorDistance(q.vecCol, d.Placeholder(vecPH()), q.vectorMetric))
	}

	// 分页：LIMIT 必须写在 OFFSET 之前。「只有 OFFSET 没有 LIMIT」的合法性按方言区分：
	//   - MySQL / SQLite：语法上不允许，必须补一个「不设上限」的 LIMIT
	//     （MySQL 用官方推荐的 18446744073709551615，SQLite 用负数即无上限）
	//   - PostgreSQL：OFFSET 可独立出现，且 PG 拒绝负数 LIMIT（会报
	//     "LIMIT must not be negative"，见 nodeLimit.c recompute_limits），故不补
	// 未知方言按 SQLite 兜底（与 migrate.go 的 dialectKind 策略一致）。
	// Limit(0) 不会被当作「取 0 行」，未设 Limit/Offset 时仍不生成 LIMIT。
	//
	// LIMIT 取「分页 limit」与「近邻 k（vecK）」中更严格的那个：k 是 Nearest 的
	// 召回上限，独立于分页存在（Page / Offset 只改写 limit），两者并存时谁小听谁的。
	lim := q.limit
	if q.vecK > 0 && (lim <= 0 || q.vecK < lim) {
		lim = q.vecK
	}
	if lim > 0 {
		sql += fmt.Sprintf(" LIMIT %d", lim)
	} else if q.offset > 0 {
		// 按方言种类决定补什么（与 migrate.go 的 dialectKind 同一口径）：
		// 自定义方言只要实现 DialectKinder 就能被正确分类，不再一律落到 default。
		switch dialectKind(d) {
		case "mysql":
			sql += " LIMIT 18446744073709551615"
		case "postgres":
			// PG 原生支持独立 OFFSET，且拒绝负数 LIMIT，无需补
		default:
			sql += " LIMIT -1"
		}
	}
	if q.offset > 0 {
		sql += fmt.Sprintf(" OFFSET %d", q.offset)
	}

	if q.forUpdate {
		sql += d.ForUpdateClause()
	}
	if q.last != "" {
		sql += " " + strings.TrimSpace(q.last)
	}
	return sql, args
}

// ToSQL 返回当前查询编译出的 SQL 与参数，不访问数据库，对标 GORM 的 DryRun。
//
// 它只反映查询构造器自身的状态：不会补上 db 级表前缀、方言与软删除条件。
// 要看「这条查询在某个 db 上真正会执行什么」，用 orm.DryRun(db, q)。
func (q *Query[T]) ToSQL() (string, []any) { return q.Build() }

// fromClause 渲染 "表 [别名] [JOIN ...]"，供 Build / Count / 聚合共用。
//
// 历史上 Count 自己手搓了 FROM，把 JOIN 整个漏掉了 —— 带 JOIN 的查询算总数时
// 与 SelectList 的行数口径不一致（分页页码因此对不上）。统一到这里是修那个 bug 的一部分。
func (q *Query[T]) fromClause(d Dialect) string {
	s := quoteTable(q.finalTable(), d)
	if q.alias != "" {
		s += " " + d.QuoteIdent(q.alias)
	}
	for _, j := range q.joins {
		s += fmt.Sprintf(" %s JOIN %s", j.kind, quoteTable(j.table, d))
		if j.alias != "" {
			s += " " + d.QuoteIdent(j.alias)
		}
		s += " ON " + j.on
	}
	return s
}

// countBuild 生成「统计行数」用的 SQL 与参数（Count / Exists / Page 的 total）。
//
// 四种情形之外走 COUNT(*) 快速路径；任一命中，就把原查询整体包进子查询再数外层行数
// （详见函数体里的注释）。
//
// 后者修的是一个真实的错算：此前 Count 把 distinct / groupBy / havings 一律清掉，
// 于是
//
//	· Distinct() 的查询：总数 **不去重**，比列表实际行数多；
//	· GroupBy(...) 的查询：列表返回的是分组数，总数却是**全表行数**（差若干个数量级）。
//
// 两者都直接落在 Page 的 Total 上 —— 分页器显示的页数与列表能对上的行数不符，
// 且全程不报错。
//
// 近邻检索（Nearest 的 k）是同一个回路上的第五个错算：k 此前存在 limit 里，
// 被这里一并清掉，于是「邻域内有多少条」被算成全表行数（真库用例只插 3 行、
// k 恰好也是 3，全表计数与近邻计数相等，所以测不出来）。
//
// orders / limit / offset / forUpdate 相反：它们在 COUNT 里无意义，
// 部分方言还会直接拒绝出现在子查询里。
func (q *Query[T]) countBuild() (string, []any) {
	c := *q
	c.aggFn, c.aggCol = "", ""
	c.noVecCol = true // COUNT 结果只有一列，别追加向量距离列
	// 清掉的是**调用方的分页**：总数不该被第几页截断。
	// vecK（Nearest 的 k）必须留下 —— 它是查询语义的一部分（只召回最近的 k 条），
	// 清掉之后近邻查询的 Total 会变成全表行数，Page 的页数与列表能对上的行数不符。
	c.limit, c.offset = 0, 0
	c.orders, c.forUpdate, c.last = nil, false, ""
	// 走子查询的四种情形：
	//   · Distinct：COUNT(*) 不去重，必须包一层让去重真实发生；
	//   · GroupBy：列表返回的是分组数，总数也必须是分组数；
	//   · havings：快速路径是单行 COUNT(*)，HAVING 挂在它上面既丢过滤
	//     （返回 1 或 0 行，总数失真）又会在无 GROUP BY 时产出含义不明的 SQL；
	//   · vecK：LIMIT 对单行 COUNT(*) 无效，必须放子查询里才能截断。
	needSub := c.distinct || len(c.groupBy) > 0 || len(c.havings) > 0 || c.vecK > 0
	if !needSub {
		c.aggFn = "COUNT"
		return c.Build()
	}
	// 带 GROUP BY / HAVING 时内层投影必须是常量：SELECT * 与 GROUP BY 在 PG /
	// MySQL(ONLY_FULL_GROUP_BY) 下是非法组合。只 DISTINCT / 只有 vecK 时相反 ——
	// 去重与近邻都依赖投影列本身，投影必须保持原样。
	if len(c.groupBy) > 0 || len(c.havings) > 0 {
		c.selOne = true
	}
	inner, args := c.Build()
	// 派生表必须有别名：MySQL 强制要求，PG 同样不允许无名子查询。
	return fmt.Sprintf("SELECT COUNT(*) FROM (%s) %s", inner, c.dialect.QuoteIdent("_t")), args
}

// agg 返回一个「投影被替换成聚合函数」的新查询（原查询不被修改）。
// LIMIT / OFFSET 在聚合场景下会改变语义（只取部分行再聚合），故一并清空。
// vecK（Nearest 的 k）同样是「先截行再聚合」，按同一口径清空；
// 唯一例外是 Count —— 它走 countBuild，k 参与计数（邻域内有多少条）。
func (q *Query[T]) agg(fn, col string) *Query[T] {
	c := *q
	c.aggFn = fn
	c.aggCol = col
	c.noVecCol = true
	c.limit = 0
	c.offset = 0
	c.vecK = 0
	return &c
}

// whereSQL 把条件组渲染成 WHERE 子句（不含前缀 "WHERE"）。各组 AND，组内 OR。
//
// 条件里的 sub 是嵌套括号表达式，递归调用本函数渲染并用一对括号包住，
// 从而在不改变现有 [][]where 结构、也不影响任何调用点（无条件守卫 / 占位符编号）的前提下
// 支持任意深度的 AND / OR 组合。
func whereSQL(groups [][]where, d Dialect, add func(any) int) string {
	if len(groups) == 0 {
		return ""
	}
	var groupStrs []string
	for _, g := range groups {
		var parts []string
		for _, w := range g {
			if len(w.sub) > 0 {
				if s := whereSQL(w.sub, d, add); s != "" {
					// 单个 OR 组本身已带一对括号，避免套出 ((...))；
					// 其余形态（AND 组、多个组）必须再包一层才能作为整体参与外层 OR。
					if wrappedInParens(s) {
						parts = append(parts, s)
					} else {
						parts = append(parts, "("+s+")")
					}
				}
				continue
			}
			if w.raw {
				parts = append(parts, fmt.Sprintf("%s %s", quoteIdentPath(d, w.col), w.op))
				continue
			}
			if w.jsonContains {
				ph := d.Placeholder(add(w.vals[0]))
				parts = append(parts, d.JsonContains(w.col, ph))
				continue
			}
			colExpr := quoteIdentPath(d, w.col)
			if w.jsonPath != "" {
				colExpr = d.JsonPath(w.col, w.jsonPath)
			}
			switch w.op {
			case "IN", "NOT IN":
				// 空集合是动态条件里最常见的边界（多选条件一个都没勾）：
				// `IN ()` / `NOT IN ()` 是非法 SQL（MySQL 1064 / PG 42601 / SQLite 1），
				// 这里按集合语义折叠成常量条件，且不绑定任何参数：
				//   IN(空)     → 恒假：1 = 0（没有任何行匹配）
				//   NOT IN(空) → 恒真：整条条件省略（其所在 OR 组退化为 TRUE，参与 AND 无影响）
				// 与 Go / SQL 里「空集合的成员判定恒为假」一致，也避免「忘记传条件」
				// 直接抛出一条数据库语法错误。折叠不引用该列，故 jsonPath 分支也无副作用。
				if len(w.vals) == 0 {
					if w.op == "NOT IN" {
						continue // 恒真：不产生任何条件
					}
					parts = append(parts, "1 = 0")
					continue
				}
				phs := make([]string, 0, len(w.vals))
				for _, v := range w.vals {
					phs = append(phs, d.Placeholder(add(v)))
				}
				parts = append(parts, fmt.Sprintf("%s %s (%s)", colExpr, w.op, strings.Join(phs, ", ")))
			case "BETWEEN":
				lo := add(w.vals[0])
				hi := add(w.vals[1])
				parts = append(parts, fmt.Sprintf("%s BETWEEN %s AND %s", colExpr, d.Placeholder(lo), d.Placeholder(hi)))
			default:
				n := add(w.vals[0])
				parts = append(parts, fmt.Sprintf("%s %s %s", colExpr, w.op, d.Placeholder(n)))
			}
		}
		if len(parts) == 0 {
			// 组内条件全部被折叠掉（如 NotIn(空) 恒真）：整组省略。
			// 语义上等价于 TRUE，参与外层 AND 不改变结果；
			// 必须在这里 continue —— 否则会拼出一个空的 "()"，那才是真正的非法 SQL。
			continue
		}
		if len(parts) == 1 {
			groupStrs = append(groupStrs, parts[0])
		} else {
			groupStrs = append(groupStrs, "("+strings.Join(parts, " OR ")+")")
		}
	}
	return strings.Join(groupStrs, " AND ")
}

// wrappedInParens 判断整个表达式是否被一对括号包住（而非首尾恰好是两个独立分组的括号）。
func wrappedInParens(s string) bool {
	if len(s) < 2 || s[0] != '(' || s[len(s)-1] != ')' {
		return false
	}
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 && i != len(s)-1 {
				return false
			}
		}
	}
	return depth == 0
}

func ascDesc(asc bool) string {
	if asc {
		return "ASC"
	}
	return "DESC"
}

var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// quoteTable 校验并引用表名（支持 schema.table 两段，各自校验/转义）。
// 表名无法用占位符绑定，故用白名单 + 引号兜底；非法表名直接 panic（属编程期错误）。
func quoteTable(name string, d Dialect) string {
	parts := strings.SplitN(name, ".", 2)
	for i, p := range parts {
		if !identRe.MatchString(p) {
			panic(fmt.Sprintf("orm: 非法表名 %q：表名只能由字母/数字/下划线组成，且不能以数字开头", name))
		}
		parts[i] = d.QuoteIdent(p)
	}
	return strings.Join(parts, ".")
}

// quoteIdentPath 引用可能带表/别名前缀的列名（如 "u.name" / "d.dept_name"），
// 逐段加引号后用 "." 连接；无前缀时退化为单段 QuoteIdent。用于 JOIN 场景的 SELECT 列。
func quoteIdentPath(d Dialect, name string) string {
	if i := strings.LastIndex(name, "."); i >= 0 {
		return d.QuoteIdent(name[:i]) + "." + d.QuoteIdent(name[i+1:])
	}
	return d.QuoteIdent(name)
}
