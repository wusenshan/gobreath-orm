# gobreath-orm

[![Go Reference](https://pkg.go.dev/badge/github.com/wusenshan/gobreath-orm.svg)](https://pkg.go.dev/github.com/wusenshan/gobreath-orm)
[![Go Report Card](https://goreportcard.com/badge/github.com/wusenshan/gobreath-orm)](https://goreportcard.com/report/github.com/wusenshan/gobreath-orm)
[![CI](https://github.com/wusenshan/gobreath-orm/actions/workflows/ci.yml/badge.svg)](https://github.com/wusenshan/gobreath-orm/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
![Go](https://img.shields.io/badge/go-1.23%2B-00ADD8)

**简体中文** | [English](README.md)

> 用了这个 ORM，查询数据就像呼吸一样简单。

`gobreath-orm` 是一个 **AI 原生（AI-ready）、类型安全、零魔法字符串** 的 Go ORM——**内置向量检索，让 RAG / 语义搜索开箱即用**，同时保留 MyBatis-Plus 式 `LambdaQueryWrapper` 的零字段名查询体验：调用点绝不出现手写列名 / 关键字 / 占位符，从根本上避免拼 SQL 写错字段、写错 `AND` 位置、出现 SQL 注入等常见问题。

支持 Postgres（pgvector）/ MySQL 9+（原生 VECTOR）/ SQLite 三种方言；**向量一套 API 跨库通用、零额外依赖**（不引入 pgvector-go）。其中 **Postgres 向量检索开箱即用**；**MySQL 的向量检索函数 `VECTOR_DISTANCE` 与向量索引仅由 HeatWave on OCI / MySQL AI 提供，社区版/商业版只能建 `VECTOR(N)` 列、能存不能查**（上线前用 [VECTOR.md §7](VECTOR.md) 自检）。想直接用上向量能力，看 [向量检索专文档 →](VECTOR.md)。

> 🤖 **为 AI / RAG 而生**：只要你的业务要做「知识库问答 / 语义搜索 / 相似推荐 / 文本去重」，第一步就是把文本变成向量存进数据库再近邻检索。`gobreath-orm` 把这一步做成一行 `NearestBy(...)`，Postgres 与 MySQL 同一套代码——向量逻辑、检索效果与接入 AI 向量模型的布置，见 [VECTOR.md](VECTOR.md)。

---

## 特性

- 🌟 **AI 原生 · 向量检索（核心卖点）**：内置 `Nearest / WithinDistance`，**一套 API 同时适配 Postgres(pgvector) 与 MySQL 9+**，支持 Cosine/L2/InnerProduct/L1 四种度量；零依赖、无需 `pgvector-go`，`[]float32` 自动序列化为 `[..]`。让 RAG 检索、语义搜索、相似推荐、文本去重直接落地——完整逻辑、效果演示与接入 AI 向量模型的布置见 [VECTOR.md](VECTOR.md)。<br>*注：MySQL 的向量检索函数 `VECTOR_DISTANCE` / 向量索引仅 HeatWave on OCI 与 MySQL AI 提供，社区版/商业版只能建列、能存不能查；且 MySQL 距离函数只支持 `COSINE`/`DOT`/`EUCLIDEAN`，**`orm.L1`（曼哈顿）仅 Postgres 可用**——上线前用 VECTOR.md §7 自检。*
- 🦭 **零字段名字符串**：用 `orm.Col[T](func(u *T) *F { return &u.Name })` 选字段，列名从结构体 `db` tag 自动推导；配合 `ormgen` 代码生成器可进一步缩成 `UserCols.Age`，编译期就能发现字段用错。
- 🧩 **泛型 + 链式条件**：`Eq / Ne / Gt / Ge / Lt / Le / Like / In / NotIn / Between / IsNull / IsNotNull`，自动处理 `AND/OR` 拼接与占位符。
- 🪄 **MyBatis-Plus 式条件块**：`Or()` 与 `If(cond, func(q))` 对标 MP 的 `.or()` 与三参数条件（Go 不支持重载，用条件块统一实现）。
- 🗂 **自动表名推导**：`User` → `users`（蛇形 + 复数），也可实现 `TableName()` 显式指定；支持 DB 级表前缀（`t_users`）。
- 🧱 **完整 CRUD**：`Insert / BatchInsert / SelectById / SelectByIds / SelectList / SelectOne / QueryIter / Count / Exists / Page / UpdateById / Save / Update / DeleteById / DeleteByIds / Delete`，自增主键自动回填；另有聚合 `Sum / Avg / Max / Min`（+ 强类型 `*Of` 版本）与单列取值 `Pluck / PluckCol`。
- 🔎 **预览 SQL**：`Query.ToSQL()` 与 `orm.DryRun(db, q)` 在不访问数据库的前提下拿到最终 SQL 与参数（对标 GORM 的 DryRun），单测断言与 DBA 复核都用得上。
- 🔒 **原生事务**：`db.Transaction(ctx, func(tx *orm.DB) error)`。
- 📦 **JSON 字段**：`db:"meta,json"` 即可把结构体字段（map / struct）自动与 JSON 列互转；支持按路径查询与 `JSON_CONTAINS / @>` 包含查询，三方言全适配。
- 🛡 **三层防注入**：值参数化绑定 + 列名仅取自结构体 tag 白名单 + 表名白名单校验与引号转义。
- ⚡ **原生 SQL 出口**：`RawQuery / RawOne / RawExec / RawIter` 执行任意 SQL 并自动扫描结果，支持字段别名、非表 DTO、`map[string]any` 与标量；切片参数自动展开 `IN (?)` → `IN (?, ?, ...)`（PG `$n` 自动重编号），`RawIter` 提供流式游标（对标 MP 交给 XML 的复杂查询）。
- ⚙️ **结构体配置**：`orm.Open(orm.Config{...})` 具名传参一次配齐驱动 / 前缀 / 日志 / 连接池，也兼容 `Open(driver, dsn)` 旧写法。
- 🔗 **联表查询（JOIN）**：`Join / LeftJoin / RightJoin`（+ `As` 别名变体）+ 主表 `Alias()`，表名白名单校验，ON 条件原文拼接；`Select` 支持 `u.name` 带别名列。
- 🔁 **Upsert（插入或更新）**：`Upsert / BatchUpsert`，方言分发——Postgres / SQLite 走 `ON CONFLICT ... DO UPDATE`，MySQL 走 `ON DUPLICATE KEY UPDATE`；冲突键默认主键，可覆盖；自增主键自动回填（PG/SQLite 用 `RETURNING`，MySQL 用 `LAST_INSERT_ID(id)`；批量 `BatchUpsert` 同样回填——PG/SQLite 多行 `RETURNING` 按行序回写，MySQL 需要回填时整批退化为逐行 Upsert）。
- 🎯 **部分更新（多字段 / map）**：`Query.Set(col, val)` 链式 + `UpdateSets`，或 `UpdatePartial / UpdateByIdSets` 以 `map[string]any` 指定字段；强制带 WHERE，禁止全表更新。
- 🔐 **乐观锁**：`db:"version,version"`（或 `Config.OptimisticField` 约定）标记版本列；`UpdateById / UpdateByIdSets` 自动 `WHERE version = ?` 并 `SET version = version + 1`，冲突时返回 `ErrOptimisticLock`。
- 🪝 **SQL 生命周期钩子（Hook）**：`Config.Hooks` 或 `db.WithHooks(...)` 注册实现 `Hook` 接口的对象；每次 `exec` / `query` 的 before / after 阶段都会触发 `On(HookEvent)`，可零侵入地做审计、限流、链路追踪。未配置则不触发、零开销。
- 🪝 **实体级生命周期钩子**：在模型上按需实现 `BeforeCreate / AfterCreate / BeforeUpdate / AfterUpdate / BeforeDelete / AfterDelete`，无需注册；`Before*` 可加工字段并中止操作，`After*` 在主键 / 版本回填后执行。与 SQL 级 `Hook` 互补。
- 🌐 **读写分离 / 多数据源**：`Config.ReadWrite`（或等价的 `Config.MultiSource`）声明主库 + 只读副本；框架按 SQL 前缀自动把写操作路由主库、读操作 round-robin 到副本，事务内自动回落主库；**`SELECT ... FOR UPDATE` / `FOR SHARE` 等悲观锁读也会识别并路由主库**，避免锁落在只读副本上失效。*`*readWriteRouter` 内部加锁，并发安全。
- 🗃 **AutoMigrate（数据库迁移）**：`db.AutoMigrate(ctx, &User{}, &Order{})` 幂等建表（`CREATE TABLE IF NOT EXISTS`）+ **补齐已有表缺失的列**（`ALTER TABLE ADD COLUMN`，只增不减）+ 二级索引（PG/SQLite 用 `CREATE INDEX IF NOT EXISTS`；MySQL 不支持该子句，改由忽略「索引已存在」错误保证幂等），三方言自动生成 DDL；自动识别 `,vector(N)`（PG `vector(N)` / MySQL `VECTOR(N)` / SQLite `TEXT`）与 `,json`（PG `JSONB` / MySQL `JSON` / SQLite `TEXT`）、单列 `,unique` / `,index` 与**复合唯一/复合索引** `,unique:列A+列B` / `,index:列A+列B`；可选 `Config.StrictTypeCheck` 对已有列做**类型漂移检测**（不一致显式报错，默认关闭）；无需引入迁移工具即可让表结构与结构体对齐。
- 🔗 **关联预加载（Preload）**：`orm.Preload(ctx, db, &users, "Articles")` 一次性批量加载 **has_many / has_one / belongs_to** 关联，避免 N+1 查询；默认外键约定 `<类型名>_id`（如 `User` → `user_id`），可用 `orm:"has_many;fk:user_id"` / `orm:"belongs_to;fk:xxx"` 覆盖；软删除过滤对子查询同样生效。
- 🔑 **复合主键**：多列 `,pk` 声明复合主键（DDL 生成表级 `PRIMARY KEY (a, b)`），按主键条件按声明顺序生成、三方言通用；`SelectById / DeleteById / ForceDeleteById` 变参传齐、`SelectByKeys / DeleteByKeys / ForceDeleteByKeys / UpdateByKeySets / UpdateByKeysSets` 元组批量；`Upsert` 默认冲突键即全部主键列；复合主键不能含 `,autoincrement`。
- 🧭 **迁移计划 + 版本化迁移**：`PlanMigrate` 只读对比库与模型、返回带 SQL 的 `[]SchemaOp`（改列类型 / 重命名 / 删列 / 补列 / 补索引）；`ApplyMigrate` 在破坏性门禁（`AllowDestructive`）保护下按序执行，支持 PG / MySQL / SQLite（SQLite 重建表）；`Migrate` 按版本执行 `Up` 语句与 `UpFunc`（每版本独立事务、已应用自动跳过、历史表 `orm_schema_migrations`），`AppliedMigrations` 查看历史。
- ⋇ **Distinct 去重查询**：`orm.NewQuery[T]().Distinct()` 生成 `SELECT DISTINCT`，可搭配 `Select` / 条件 / 排序 / 分页照常使用。⚠️ **不能与按距离排序（`Nearest` / `NearestBy`）同时使用** —— 距离列 `dist` 每行都不同，加上它之后 `DISTINCT` 会静默失效（去重彻底不起作用）；不追加 `dist` 又会让 `SELECT DISTINCT` 的 `ORDER BY` 非法（PG 一律拒绝，MySQL 在排序列不在投影里时拒绝，SQLite 接受 —— 跨方言口径无法统一）。这个组合在 `SelectList` / `Count` / `Page` / 聚合上**一律 panic**，不给数据库留报语法错误的机会。**只做阈值过滤的 `WithinDistance` 不受影响**：它既不排序也不投影 `dist`，`SELECT DISTINCT * FROM t WHERE 距离 < ?` 完全合法（「邻域内去重后有多少条」照常可算）。

---

## 安装

```bash
go get github.com/wusenshan/gobreath-orm
```

要求 Go 1.23+。

**30 秒体验**：仓库自带一个零依赖（纯 Go SQLite 驱动）的可运行示例，不需要装任何数据库：

```bash
git clone https://github.com/wusenshan/gobreath-orm.git
cd gobreath-orm/examples/quickstart
go run .
```

示例覆盖了建表、插入（主键回填 + JSON 列）、闭包条件查询、原生 SQL + DTO 聚合、事务更新，看一遍就能上手。

---

## 数据库驱动（使用前必读）

Go 的 `database/sql` 是**驱动无关**的：本框架只负责生成 SQL 与方言处理，**不内置任何数据库驱动**。具体驱动需要你在**自己的 `main`/应用包**里做一次「空导入」（blank import），驱动包会在其 `init()` 里调用 `sql.Register` 把自己注册给标准库。漏掉这一步会在首次查询时报：

```
sql: unknown driver "mysql" (forgotten import?)
```

（框架刻意不替你导入驱动——否则会把 pgx / mysql / sqlite3 全变成硬依赖，而 sqlite3 还依赖 CGO，反而污染你的工程。）

按你实际用的数据库，导入对应的一个即可：

```go
import (
    // PostgreSQL（二选一）
    _ "github.com/lib/pq"                 // 驱动名 "postgres"
    // _ "github.com/jackc/pgx/v5/stdlib" // 驱动名 "pgx"（更现代，推荐）

    // MySQL
    _ "github.com/go-sql-driver/mysql"    // 驱动名 "mysql"

    // SQLite（二选一）
    // _ "github.com/mattn/go-sqlite3"    // 驱动名 "sqlite3"（需 CGO）
    // _ "modernc.org/sqlite"             // 驱动名 "sqlite"（纯 Go，无需 CGO）
)
```

驱动名与方言的对应关系（`orm.Open` 的 `Driver` 参数 / `orm.Config` 的 `Driver` 字段）：

| 驱动包 | 驱动名（driver） | 本框架方言 |
|---|---|---|
| `github.com/lib/pq` | `postgres` | Postgres |
| `github.com/jackc/pgx/v5/stdlib` | `pgx` | Postgres |
| `github.com/go-sql-driver/mysql` | `mysql` | MySQL |
| `github.com/mattn/go-sqlite3` | `sqlite3` | SQLite |
| `modernc.org/sqlite` | `sqlite` | SQLite |

> 占位符规则由方言自动处理：Postgres 用 `$1/$2…`，MySQL / SQLite 用 `?`，业务代码无需关心。

---

## 快速开始

### 1. 定义模型

```go
package main

import "github.com/yourname/gobreath-orm"

// 注意：所有需要映射的字段必须导出（首字母大写）。
// 非导出字段会被直接忽略。
type User struct {
    ID      int64           `db:"id,pk,autoincrement"` // 主键 + 自增
    Name    string          `db:"name"`
    Age     int             `db:"age"`
    Email   string          `db:"email"`
    Status  int             `db:"status"` // 0 禁用 1 启用
    Profile map[string]any  `db:"profile,json"` // JSON 列，自动 marshal/unmarshal
}

// 可选：显式指定表名（推荐）。不写则按结构体名自动推导为 users。
// 注意：只要实现了 TableName()，DB 前缀便不会再叠加到该名字上。
func (User) TableName() string { return "users" }
```

`db` tag 支持的修饰符：

| 写法 | 含义 |
|---|---|
| `db:"id,pk"` | 该列为主键；多个列声明 `,pk` 即**复合主键**（见下方说明） |
| `db:"id,pk,autoincrement"` | 主键且自增，插入后自动回填（**字段须为整型**） |
| `db:"profile,json"` | 以 JSON 文本读写该列 |
| `db:"embedding,vector(1536)"` | 向量列，序列化为 `[1,2,3]` 文本（**字段须为 string 或数值切片/数组**） |
| `db:"deleted_at,logic"` | 逻辑删除列（**字段须为 time / bool / 整型**） |
| `db:"version,version"` | 乐观锁版本列（**字段须为整型**） |
| `db:"state,nologic"` / `db:"v,noversion"` | 显式退出 `SoftDeleteField` / `OptimisticField` 的约定名匹配 |
| `db:"-"` | 忽略该字段（不参与任何 SQL） |
| `db:"user_name"` | 自定义列名（不写则按蛇形自动推导，如 `UserName` → `user_name`） |

> 若字段名为 `ID` 或 `Id` 且未声明 `pk`，框架会自动把它当作主键。

> ⚠️ **带类型语义的修饰符（`autoincrement` / `vector` / `logic` / `version`）与字段类型不配套时，模型解析阶段即 panic。**
> 这四类修饰符决定生成什么样的 SQL，但此前没有任何一处检查字段类型，于是「修饰符打在类型不支持的字段上」
> 一律表现为**静默做错事**，且运行期没有任何线索：
>
> | 写法 | 字段类型 | 修之前的实际后果 |
> |---|---|---|
> | `,logic` | `string` | 生成 `WHERE "state" = 0`：MySQL / SQLite **不报错地返回 0 行**（表建好了、数据插进去了，就是永远查不出来），PG 报 `operator does not exist: text = integer` 但指不回模型定义；`DeleteById` 同样静默失效 |
> | `,version` | `string` | `SET "ver" = "ver" + 1`：MySQL 静默把字符串转成 0 再 +1，**冲突检测形同虚设** |
> | `,vector` | `int` | AutoMigrate 照样建出 `vector(3)` 列，Insert 把 int 原样写进去（SQLite 静默、PG 到写入时才报类型错） |
> | `,autoincrement` | `string` | `LastInsertId` 返回 int64 无法回填，**静默留零值**：Insert 返回 nil，而后续 `UpdateById` / `DeleteById` 拿着零值主键去操作 |
>
> 现在统一提前到启动期失败（同样是模型解析期硬失败），错误信息点名结构体、字段、列名与该怎么改。
> `SoftDeleteField` / `OptimisticField` 的**约定名匹配**同样校验类型：命中了同名但类型不支持的字段时
> 此前是「静默不启用」（软删除 / 乐观锁对该表永久失效），现在也改为 panic，逃生口分别是 `,nologic` 与 `,noversion`。

> 🔑 **复合主键（多个 `,pk` 列）**：给两列及以上声明 `,pk` 即复合主键，`AutoMigrate` / `PlanMigrate` 生成表级 `PRIMARY KEY (a, b)`；主键条件按声明顺序生成（`"tenant_id" = ? AND "user_id" = ?`），批量元组用 OR-of-AND，不依赖行值 `IN` 的方言差异。单列主键的 SQL 形状保持一字不变。
> - **按主键 API 变参传齐**：`SelectById / DeleteById / ForceDeleteById(ctx, db, 1, 10)`，个数不等于主键列数返回 `ErrInvalidArgument`；批量按主键用元组入口 `SelectByKeys / DeleteByKeys / ForceDeleteByKeys(ctx, db, []any{1, 10}, ...)` 与 `UpdateByKeySets(ctx, db, []any{1, 10}, sets)` / `UpdateByKeysSets(ctx, db, [][]any{{1, 10}, {1, 20}}, sets)`；`SelectByIds / DeleteByIds / UpdateByIds` 等单值主键 API 用在复合主键模型上直接报错并指向替代入口。
> - **`Upsert / BatchUpsert`**：`conflictCols` 传 `nil` 时默认**全部主键列**。
> - **`Save`**：主键全零走 INSERT，否则按全部主键列 UPDATE 全列，命中 0 行返回 `ErrNotFound`。
> - **硬边界**：复合主键不能含 `,autoincrement`（三方言都不支持复合自增键，解析期 panic）；`Preload` 的 has_many / has_one / belongs_to 要求父表（或 belongs_to 目标）为单列主键（外键约定 `<type>_id` 猜不出复合外键，调用时显式报错）。

> ⚠️ **最常见的坑：`db` tag 必须用双引号包裹。**
> 正确：`db:"id,pk,autoincrement"`（引号包裹）
> 错误：`db:id,pk,autoincrement`（无引号）
>
> Go 的 struct tag 标准格式是 `key:"value"`。写成无引号的 `db:col,pk` 时，
> `reflect` 读不到 `db` 这个 key，`Tag.Get("db")` 返回空字符串 —— 字段会退化成
> 「只按字段名（蛇形）映射」，而你写的 `pk` / `autoincrement` 全部丢失。
> 典型症状：**自增主键列被当成普通列、插入时写入 `0`**，SQL 形如
> `INSERT INTO t (id, name) VALUES (0, 'x')`，且不会报任何错，极难排查。
>
> **防呆开关（默认关闭）**：从 v0.1.8 起，可在 `orm.Open(orm.Config{StrictTagCheck: true})`
> 中开启严格校验。开启后，解析模型时遇到无引号 `db` tag 会**主动 panic** 并提示：
> `orm: 结构体 User 字段 Id 的 db tag 格式错误：缺少引号，正确写法是 db:"col,pk,autoincrement"`。
> 默认关闭是为了兼容旧行为（不校验）；一旦任一 `Open` 开启，全局进入严格模式（越严越安全）。
> `go vet` 也能静态拦截同类笔误，此开关作为运行时兜底，建议在 CI / 启动阶段开启以便第一时间暴露。

> ✅ **嵌入结构体（公共字段复用）会被扁平化展开。**
> `Base` / `AuditFields` 这类公共字段复用是 Go 的常规写法（对标 GORM 的 `gorm:"embedded"`），
> 框架把**匿名嵌入**的字段直接展开成外层的列，读写与查询构造都用真实列名：
>
> ```go
> type Audit struct {
>     CreatedAt time.Time `db:"created_at"`
>     UpdatedAt time.Time `db:"updated_at"`
> }
>
> type User struct {
>     ID   int64  `db:"id,pk,autoincrement"`
>     Name string `db:"name"`
>     Audit // 展开为 created_at / updated_at 两列，而不是一个叫 audit 的列
> }
> ```
>
> 于是 `AutoMigrate` 建出的是两个真列，`orm.Col[User](func(u *User) *time.Time { return &u.CreatedAt })`
> 解析出 `created_at`、读回的值写进 `u.Audit.CreatedAt`。嵌入里的字段同样可以写
> `,pk` / `,logic` / `,json` / `,vector` 等修饰符。
>
> 三条边界：① **未导出**的嵌入类型（`audit`）不参与映射，静默跳过；② 显式 `db:"-"`
> 跳过整组嵌入字段；③ 匿名嵌入**指针类型**（`*Audit`）暂不支持、解析时直接报错
> （nil 指针的读写语义未定义），请改用值嵌入。展开后若与外层字段撞列名，
> 解析期直接报错，而不是静默二选一。

### 2. 打开连接

推荐用结构体配置（`orm.Config`），字段具名、顺序无关，前缀 / 日志等一次性配齐：

```go
ctx := context.Background()

db, err := orm.Open(orm.Config{
    Driver: "postgres", // postgres/pgx → Postgres；mysql → MySQL；sqlite/sqlite3 → SQLite
    DSN:    "postgres://user:pass@localhost:5432/demo?sslmode=disable",
    // Prefix:        "t_",                          // 表前缀（仅对自动推导的表名生效）
    // Logger:        orm.DefaultLogger(os.Stdout),  // SQL 日志输出
    // LogLevel:      orm.Info,                      // 日志等级
    // SlowThreshold: 200 * time.Millisecond,        // 慢查询阈值

    // 连接池参数（不填保持 database/sql 默认行为）
    // MaxOpenConns:    20,                // 最大打开连接数（默认不限制）
    // MaxIdleConns:    20,                // 最大空闲连接数（默认 2）
    // ConnMaxLifetime: time.Hour,         // 连接最长存活时间（默认永不回收）
    // ConnMaxIdleTime: 10 * time.Minute,  // 连接最长空闲时间（默认永不回收）
})
if err != nil {
    panic(err)
}
```

也兼容旧的两参数写法（`Driver` / `DSN` 位置传参）：

```go
db, err := orm.Open("postgres", "postgres://user:pass@localhost:5432/demo?sslmode=disable")
// 需要前缀 / 日志时再链式补：
// db = db.WithPrefix("t_")
```

> `Config` 里没填的可选项（`Prefix` / `Logger` / `LogLevel` / `SlowThreshold` / 连接池四项）保持默认值，也可事后用 `WithXxx` 链式方法补配（连接池参数除外，见下）。

**连接池调优提示**：`database/sql` 默认 `ConnMaxLifetime` 永不回收，连 MySQL 时若超过服务端 `wait_timeout`（默认 8h），会随机报 `invalid connection` / `driver: bad connection`——建议把 `ConnMaxLifetime` 设成略小于 `wait_timeout` 的值（如 `time.Hour`）。

更冷门的池参数或统计信息可通过逃生舱拿到底层连接再调：

```go
sqlDB := db.SQL()               // 返回底层 *sql.DB（事务副本/非 *sql.DB 底层时为 nil）
sqlDB.SetMaxIdleConns(0)        // 例如显式关闭空闲连接
_ = sqlDB.Stats()               // 连接池统计
_ = db.Close()                  // 退出时关掉所有池（含读写分离的副本池）
```

> 连接池参数属于 `database/sql` 原生能力，框架在 `Open` 后自动透传设置；`orm.Open` 之外的构建方式（如 `NewDB`）可自行通过 `db.SQL()` 配置。
>
> 配置了读写分离时，`db.SQL()` 返回的是**主库池、且与路由实际使用的池是同一个对象**（不是另开的第二份），
> 四个连接池参数也同时作用于每个副本池。`db.SQL().Close()` 只关得掉主库，**退出请用 `db.Close()`**。

### 3. 一个最小可运行示例

把上面的模型与连接串起来，一个最基础的「增 → 查 → 改 → 删」流程（包级 API 版）：

```go
func main() {
    ctx := context.Background()

    // 实际使用前需在本文件的 import 里空导入对应驱动（详见上文「数据库驱动」一节）。
    // 本例用 "sqlite" 驱动名，对应纯 Go 的 _ "modernc.org/sqlite"（无需 CGO）。
    // 生产换成真实 DSN 即可，例如 _ "github.com/go-sql-driver/mysql" + orm.Open("mysql", dsn)。
    db, err := orm.Open("sqlite", ":memory:")
    if err != nil {
        panic(err)
    }

    // 增：插入后自增主键自动回填到 u.ID
    u := &User{Name: "Alice", Age: 18, Status: 1}
    if err := orm.Insert(ctx, db, u); err != nil {
        panic(err)
    }

    // 查：按主键
    got, err := orm.SelectById[User](ctx, db, u.ID)
    if err != nil {
        panic(err)
    }

    // 改：用查出来的实体更新
    got.Status = 0
    if err := orm.UpdateById(ctx, db, got); err != nil {
        panic(err)
    }

    // 查：分页（返回通用分页结构）
    pr, err := orm.Page(ctx, db, orm.NewQuery[User](), 1, 10)
    if err != nil {
        panic(err)
    }
    fmt.Printf("共 %d 条，本页 %d 条\n", pr.Total, len(pr.List))

    // 删：按主键
    if err := orm.DeleteById[User](ctx, db, u.ID); err != nil {
        panic(err)
    }
}
```

> 若更偏好「免写 `[User]`」的仓储风格，把上面的 `orm.Xxx[User](...)` 换成
> `users := orm.NewRepo[User](db); users.Insert(ctx, u)` 即可，详见下方「仓储模式」一节。

---

## 增删改查完整 Demo

下面用一套连贯的示例覆盖所有常用操作。先抽取列选择器，避免重复书写：

```go
nameCol    := orm.Col[User](func(u *User) *string       { return &u.Name })
ageCol     := orm.Col[User](func(u *User) *int          { return &u.Age })
statusCol  := orm.Col[User](func(u *User) *int          { return &u.Status })
profileCol := orm.Col[User](func(u *User) *map[string]any { return &u.Profile })
```

### 新增（Insert）

```go
u := &User{
    Name:    "Alice",
    Age:     18,
    Email:   "alice@example.com",
    Status:  1,
    Profile: map[string]any{"city": "Shanghai", "tags": []string{"vip"}},
}
if err := orm.Insert(ctx, db, u); err != nil {
    panic(err)
}
// 插入成功后，自增主键已自动回填到 u.ID
fmt.Println("new id =", u.ID)
```

> 💡 **自增主键回填的方言差异**：MySQL / SQLite 走标准 `sql.Result.LastInsertId()` 回填；
> **PostgreSQL（pgx 经 `database/sql`）不支持 `LastInsertId()`**，框架会自动改用
> `INSERT ... RETURNING "id"` + 扫描单行回填，对调用方透明——无需任何额外代码。
> 注意：`BatchInsert` 因签名为值切片（无法回写元素），不回填自增主键；单条 `Insert` 才回填。

### 批量新增（BatchInsert）

```go
users := []User{
    {Name: "Bob",   Age: 20, Status: 1},
    {Name: "Carol", Age: 25, Status: 1},
}
if err := orm.BatchInsert(ctx, db, users); err != nil {
    panic(err)
}
```

> **大批次会自动分片**：`BatchInsert` / `BatchUpsert` 按「方言参数上限 ÷ 每行列数」把实体切成多批，
> 每批一条 `INSERT`；批量主键 API（`SelectByIds` / `DeleteByIds` / `ForceDeleteByIds` /
> `UpdateByIdsSets`，以及 `*ByKeys` 系列）同样按方言参数上限自动切分 `IN` / 主键元组列表
> （SQLite 32766 个变量、PG / MySQL 65535 个参数 —— 不分片的话几万行就是一条
> `too many SQL variables` / `Error 1390` 硬报错）。分片只保证**单条语句**的原子性，**跨批不保证**：
> 需要「要么全成功要么全不写入」请自己开事务（在 `db.Transaction` 里调用，多批就都在同一事务内）。

### 按主键查询（SelectById）

```go
u, err := orm.SelectById[User](ctx, db, 1)
if errors.Is(err, orm.ErrNotFound) {
    // 记录不存在
}
```

### 批量按主键（SelectByIds / DeleteByIds / UpdateByIdsSets / UpdateByIds）

service 层最常见的「按 ID 列表批量查 / 删 / 改」有现成入口，逻辑删除语义与单数版完全一致（存在生效的逻辑删除列时走逻辑删除）：

```go
// 批量查询（自动过滤已逻辑删除的行）；返回顺序与 ids 传入顺序无关
users, err := orm.SelectByIds[User](ctx, db, 1, 2, 3)

// 批量删除：返回受影响行数（软删模型走逻辑删除，ForceDeleteByIds 物理删除）
n, err := orm.DeleteByIds[User](ctx, db, 4, 5)

// 批量部分更新（map 形态：同一份 sets 套给多行，与 UpdateByIdSets 同语义）
n, err := orm.UpdateByIdsSets[User](ctx, db,
    []any{int64(4), int64(5)},
    map[string]any{"status": 2, "reviewed_by": "admin"})

// 逐条按主键更新实体（每行值各不相同：走 UpdateById 的口径，全列更新）
err = orm.UpdateByIds[User](ctx, db, users) // 逐条执行、不隐式开事务、遇错即停

// 需要「要么全成功要么全回滚」时自己套事务
err = db.Transaction(ctx, func(tx *orm.DB) error {
    return orm.UpdateByIds(ctx, tx, users)
})
```

> ⚠️ **空 ID 列表返回 `ErrInvalidArgument`**：`IN ()` 不是合法 SQL，把空列表折叠成恒真条件
> 等价于全表查询 / 删除 —— 这类调用几乎总是漏传参数的笔误，框架显式失败而不是静默查全表。
> ID 数量超过各方言占位符上限（PG / MySQL 65535、SQLite 32766）时自动分片为多条语句执行，
> 与 `BatchInsert` 同口径；需要整体原子请自己包 `db.Transaction`。
> 批量更新不支持乐观锁版本列（多行版本各不相同，无法用单个 `WHERE version = ?` 表达），
> sets 含版本列时直接报错。
>
> `UpdateByIds`（传 `[]T`）与上面三个 API 的差异要留意：它**逐条发 SQL**（每行 SET 值不同，
> 合并只能拼 `CASE WHEN`），所以不要拿它跟 `BatchInsert` 的吞吐类比；它**不隐式开事务**，
> 中途失败前面已更新的行不回滚；**主键为零值直接报错**（批量更新不做插入，主键为零通常是
> 实体组装出错）；空切片是空操作（返回 nil）。好处是它完整支持乐观锁 —— 逐行比对、逐行
> 自增版本，任一行冲突即中断并返回 `ErrOptimisticLock`。
>
> **复合主键模型**：`SelectById / DeleteById / ForceDeleteById` 变参传齐各主键列（如 `SelectById[Member](ctx, db, 1, 10)`），批量走元组入口 `SelectByKeys / DeleteByKeys / ForceDeleteByKeys` 与 `UpdateByKeySets / UpdateByKeysSets`（每个元组按主键列声明顺序给出）；`SelectByIds / DeleteByIds / UpdateByIdsSets` 等单值主键入口用在复合主键模型上会直接报错并给出替代函数。

### 条件查询列表（SelectList）

```go
list, err := orm.SelectList(ctx, db,
    orm.NewQuery[User]().
        Eq(statusCol, 1).              // status = 1
        Gt(ageCol, 18).                // AND age > 18
        OrderBy(ageCol, false).        // ORDER BY age DESC
        Limit(10).                     // LIMIT 10
        Offset(0),
)
```

> `Limit` / `Offset` **不接受负数**：负 `LIMIT` 在各家数据库里语义恰好相反（PG / MySQL 直接报错，
> SQLite 解释为「无上限」），而框架此前会静默地不生成子句 —— `Limit(-1)` 看起来设了限制，实际返回全表。
> 需要「不限制行数」请不要调用 `Limit`。

### 流式遍历大表（QueryIter）

导出、清洗、ETL 这类「百万行全表处理」场景，`SelectList` 会把整个结果集拉进内存。
`QueryIter` 用**单游标逐行产出**，内存占用恒定：

```go
for u, err := range orm.QueryIter[User](ctx, db, orm.NewQuery[User]().OrderBy(idCol, false)) {
    if err != nil {
        return err // 行映射或网络错误，终止遍历
    }
    if process(u) {
        break // 立即关闭游标并归还连接，后面的行不再读取
    }
}

// Repo 同名包装
for u, err := range repo.QueryIter(ctx, q) { ... }
```

实现语义与代价：

- **单游标，不是分批 OFFSET 翻页**：OFFSET 翻页在没有稳定排序或遍历期间有写入时会跳行 / 重复行，
  框架无法替调用方保证排序键稳定；单游标的语义就是「这一条 SQL 的结果集」。
- **游标占用一个连接**直到遍历结束 / break / return —— 连接池小时大量并发遍历会互相等连接。
- 逻辑删除过滤与 `SelectList` 完全一致（`Unscoped` 例外）；`Limit` / `OrderBy` / `GroupBy` /
  `Distinct` 由传入的 `q` 决定（遍历到 `Limit` 就停）。
- 遍历期间对同表写入后继续读的行为取决于方言隔离级别，需要跨方言一致语义请自己包事务。

### 查首条（SelectOne）

```go
u, err := orm.SelectOne(ctx, db,
    orm.NewQuery[User]().Eq(nameCol, "Alice"),
)
if errors.Is(err, orm.ErrNotFound) {
    // 没有叫 Alice 的人
}
```

### 分页（Page）

`Page` 返回通用分页结构 `PageResult[T]`，同时携带本页数据与分页元信息：

```go
// 返回：*PageResult[User]、错误
pr, err := orm.Page(ctx, db,
    orm.NewQuery[User]().Eq(statusCol, 1),
    1,   // 第几页，从 1 开始（非法值自动归正为 1）
    10,  // 每页大小（非法值自动归正为 10）
)
// pr.List    []User   本页数据
// pr.Total   int64    符合条件的总条数
// pr.Pages   int      总页数
// pr.Page    int      当前页
// pr.Size    int      每页大小
// pr.HasNext bool     是否有下一页
// pr.HasPrev bool     是否有上一页
fmt.Printf("total=%d pages=%d hasNext=%v\n", pr.Total, pr.Pages, pr.HasNext)
```

> `Page` 内部会先 `Count` 一次拿到 `Total`，再用 `LIMIT/OFFSET` 取本页；`Total` 与 `Pages`/`HasNext`/`HasPrev` 一次性算好，无需前端自行计算。

### 仓储模式（把类型绑定到 DB）

若嫌每次写 `orm.SelectById[User](...)` 里的 `[User]` 啰嗦，可先把 `*DB` 与实体类型 `T` 绑成一个 `Repo[T]` 句柄（类似 DAO / Repository）。之后方法调用**免写类型参数**：

```go
// 创建针对 User 的仓储句柄（Go 不支持泛型方法，故用函数式 NewRepo[T]）
users := orm.NewRepo[User](db)

u, err := users.SelectById(ctx, 1)                              // 免写 [User]
list, err := users.SelectList(ctx, orm.NewQuery[User]().Eq(statusCol, 1))
pr, err := users.Page(ctx, orm.NewQuery[User](), 1, 10)
n, err := users.Count(ctx, orm.NewQuery[User]().Gt(ageCol, 18))

// 事务回调同样绑定到 T，回调内也免写类型参数
err := users.Transaction(ctx, func(tx *orm.Repo[User]) error {
    if _, e := tx.SelectById(ctx, 1); e != nil {
        return e
    }
    return tx.UpdateById(ctx, u)
})
```

`Repo[T]` 完整转发：`Insert / BatchInsert / SelectById / SelectByIds / SelectList / SelectOne / QueryIter / Page / Count / Exists / UpdateById / UpdateByIds / Save / Update / DeleteById / DeleteByIds / ForceDeleteByIds / UpdateByIdsSets / Delete / ForceDelete / Remove / RemoveQuery / RemoveSQL / Transaction`，底层与包级泛型函数完全一致，只是把 `T` 提前固定了。

### 按主键更新（UpdateById）

```go
u, _ := orm.SelectById[User](ctx, db, 1)
u.Status = 0
if err := orm.UpdateById(ctx, db, u); err != nil {
    panic(err)
}
```

### 按主键判断插入或更新（Save）

```go
// 主键为零值 → Insert（自增主键照常回填）
u := &User{Name: "erin", Age: 28}
if err := orm.Save[User](ctx, db, u); err != nil { ... }

// 主键非零 → 全列更新（与 UpdateById 口径一致）
u.Age = 99
if err := orm.Save[User](ctx, db, u); err != nil { ... }

// 主键非零但记录不存在（或已被逻辑删除）→ ErrNotFound
if errors.Is(err, orm.ErrNotFound) {
    // 不静默、也不退回 Insert：拿着非零主键却插入新行，
    // 通常意味着主键被意外清零或并发删除，需要真 upsert 请用 Upsert
}
```

> `Save` 的更新是**全列写回**：未赋值字段被写回零值（含 `created_at` 等审计列）。
> 只想改部分字段请用 `UpdateByIdSets` / `UpdatePartial`，或 `OnlyColumns(...)` 限定列。

### 条件更新（Update）

> 第二个参数是「新值来源」，用它的非主键字段作为 `SET`；**必须带 WHERE 条件**，否则返回错误（禁止全表更新）。

```go
// 把所有叫 Alice 的用户状态改为 0
update := &User{Status: 0}
err := orm.Update(ctx, db,
    orm.NewQuery[User]().Eq(nameCol, "Alice"),
    update,
)
```

### 按主键删除（DeleteById）

```go
if err := orm.DeleteById[User](ctx, db, 1); err != nil {
    panic(err)
}
```

### 条件删除（Delete）

> **必须带 WHERE 条件**，禁止无条件全表删除。

```go
err := orm.Delete(ctx, db, orm.NewQuery[User]().Eq(nameCol, "Bob"))
```

### 计数 / 存在性（Count / Exists）

```go
n, err := orm.Count(ctx, db, orm.NewQuery[User]().Gt(ageCol, 18))
hasVip, err := orm.Exists(ctx, db,
    orm.NewQuery[User]().JsonContains(profileCol, map[string]any{"tags": []string{"vip"}}),
)
```

### 聚合（Sum / Avg / Max / Min）

```go
total, err := orm.Sum(ctx, db,
    orm.NewQuery[Order]().Eq(statusCol, "paid"),
    orm.Col[Order](func(o *Order) *int64 { return &o.Amount }),
)
avg, err := orm.Avg(ctx, db, q, amountCol)
maxAge, err := orm.Max(ctx, db, orm.NewQuery[User](), ageCol) // 返回 any（驱动原生类型）
```

聚合列同样来自结构体 `db` tag（`orm.Col` / `orm.TCol` / ormgen 列集），写不出字符串列名；口径与
`Count` 完全一致：自动带软删除过滤，并计入 JOIN、主表别名与 db 级表前缀。

- **空结果集**：`Sum / Avg` 返回 0（SQL 的 NULL 已归一），不报错；
- **返回类型**：`Max / Min` 的类型随列而定，故返回 `any`（数值 → `int64`/`float64`/`string`，时间列 → `time.Time`，
  PG 的 numeric 已由 `[]byte` 归一为 `string`）。要确定的类型就用强类型版本：

```go
// 时间列取最新值：MaxOf 直接扫成 time.Time，不必自己断言
last, err := orm.MaxOf(ctx, db, q, orm.TCol(func(u *User) *time.Time { return &u.CreatedAt }))
```

- **带 GROUP BY / HAVING 会直接报错**：那类查询返回多行，单值接口只能取到第一行，静默返回部分结果比报错危险。
  分组聚合请用 `SelectSum` / `SelectCount` 等聚合投影 + `orm.Aggregate[DTO]`，把结果扫进自定义结构体
  （见「分组聚合（GroupBy / Having）」一节）。

### 单列取值（Pluck）

只查一列、直接拿到强类型切片，不必查全表再循环取值：

```go
// 推荐：类型全部推导，无需写类型参数
ids, err := orm.Pluck(ctx, db, orm.NewQuery[User]().Eq(statusCol, 1),
    orm.TCol(func(u *User) *int64 { return &u.Id }))

// 用 ormgen 生成的列集（类型是 orm.ColExpr，不带字段类型）：元素类型需显式给出
ids, err = orm.PluckCol[User, int64](ctx, db, q, UserCols.Id)
```

`F` 应为标量类型；列值为 NULL 时该位置填 `F` 的零值，保持下标与结果集对齐。
与聚合不同，`Pluck` 是普通查询 —— `OrderBy / Limit / Offset / Join` 照常生效。

> **为什么是两个函数**：Go 无法从接口类型的参数推导类型参数。`Pluck` 的参数是带字段类型的
> `orm.TColExpr`，因此能全推导；`PluckCol` 接受任意列表达式（含 ormgen 的 `ColExpr`），代价是元素类型必须写明。

### 预览 SQL（ToSQL / DryRun）

```go
sql, args := q.ToSQL()          // 只看查询构造器自身状态，不访问数据库
sql, args = orm.DryRun(db, q)   // 补上 db 的方言 / 表前缀 / 软删除条件 —— 真正会执行的那条语句
```

`ToSQL` 适合单测断言 SQL 与快速排查；`DryRun` 会带上 db 级配置（对标 GORM 的 DryRun），
适合把语句交给 DBA 复核慢查询。

### 复用查询（`Query` 可以安全复用）

`Query[T]` 是可复用的：所有查询入口（`SelectList` / `SelectOne` / `Count` / `Exists` /
`Page` / 聚合 / `Pluck` / `DryRun`）都只在**内部副本**上补本次查询的上下文 —— db 的方言、
表前缀、软删除条件，以及内部自身需要的 `LIMIT` —— 不会修改你传入的 `q`。

```go
q := orm.NewQuery[Post]().LikeRight(postTitle, "go ")

first, _ := orm.SelectOne(ctx, db, q)   // 内部补 LIMIT 1；q 本身不受影响
n, _ := orm.Count(ctx, db, q)           // 仍是「全部匹配行」的数量
all, _ := orm.SelectList(ctx, db, q)    // 仍能取到全部匹配行，不会只剩 1 行
p, _ := orm.Page(ctx, db, q, 1, 10)     // 分页的 LIMIT / OFFSET 同样只作用于本次调用
```

因此 `q.ToSQL()` 在任何入口调用前后都**逐字不变**（它只反映查询构造器自身的状态，不补
db 级方言与表前缀）；要看「这条查询在某个 db 上真正会执行什么」，用 `orm.DryRun(db, q)`。

**写入入口同样遵守这条契约**：`UpdatePartial(db, q, sets)` 的 `sets` 只经参数传递、
不会写进 `q` —— 之后在同一 `q` 上继续链 `.Set()` / 再跑 `UpdateSets`，不会被上一轮的
残留字段污染。另外，按条件写入的入口（`Update` / `UpdateSets` / `Delete` / `ForceDelete`）
与读路径一样尊重 `q.Table()`：分表场景下同一个 `q` 查哪张表就写哪张表，不会静默落到
默认表上。

### 事务（Transaction）

```go
err := db.Transaction(ctx, func(tx *orm.DB) error {
    if err := orm.Insert(ctx, tx, &User{Name: "Dave", Age: 30, Status: 1}); err != nil {
        return err // 返回 error 自动回滚；panic 也会回滚后原样重抛
    }
    if err := orm.UpdateById(ctx, tx, &modifiedUser); err != nil {
        return err
    }
    return nil // 全部成功才提交
})
```

`TransactionWithOptions` 额外支持指定隔离级别 / 只读模式（`Repo[T]` 同样提供两个方法）；在已有事务内再次调用 `Transaction` 会自动降级为 **SAVEPOINT 嵌套事务** —— 内层返回 error 或 panic 只回滚到本保存点，外层事务继续可用，成功则由最外层统一提交：

```go
err := db.TransactionWithOptions(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable},
    func(tx *orm.DB) error {
        if err := orm.Insert(ctx, tx, &User{Name: "outer"}); err != nil {
            return err
        }
        return tx.Transaction(ctx, func(inner *orm.DB) error {
            return orm.Insert(ctx, inner, &User{Name: "inner"}) // 出错仅回滚 inner
        })
    },
)
```

> 嵌套调用若传入非空 `opts` 会直接报错：SAVEPOINT 无法更改已开启事务的隔离级别/只读属性。

---

## 可空列与零值处理（OmitZero / 指针）

写入时「字段零值（0 / "" / false）要不要进库」是 ORM 的经典歧义。gobreath-orm 提供两套互补能力，按场景选：

### 1. 指针字段：精确表达 NULL（推荐，类型安全）

把可空列声明为指针类型，由「指针是否为 nil」精确区分「未设置（NULL）」与「显式零值」：

```go
type Product struct {
    Id    int   `db:"id,pk,autoincrement"`
    Name  string `db:"name"`
    Score *int   `db:"score"` // 可空：nil → NULL，Ptr(0) → 0
}
```

写入路径 `argFor` 直接透传字段值，database/sql 会把 **nil 指针自动转为 SQL NULL**，非 nil 指针解引用写值——无需任何框架魔法，零值语义无歧义。配合 `orm.Ptr` 便捷构造：

```go
e := Product{ Score: orm.Ptr(0) }   // 显式存 0
e2 := Product{}                       // Score=nil → INSERT score=NULL
orm.Insert(ctx, db, &e)
```

> 注意：`OmitZero` **不会**跳过指针字段（它的 NULL/值语义由 nil 决定），只有值类型才会被跳过。

### 2. OmitZero：值类型下跳过零值列（便捷）

若不想全员指针，可在 Insert / Update 时开启 `OmitZero()`，框架跳过「值为类型零值」的可写列（主键除外），让数据库默认值或 NULL 生效：

```go
// 仅写 Name；Age=0 被跳过，数据库列默认值 / NULL 生效
orm.Insert(ctx, db, &User{Name: "alice", Age: 0}, orm.OmitZero())

// 更新时只覆盖非空的字段，不把其他列冲成 0 / ""
orm.UpdateById(ctx, db, &User{Id: 1, Name: "bob"}, orm.OmitZero())
```

Repo 层同样支持：`repo.Insert(ctx, &User{Name: "alice"}, orm.OmitZero())`。

行为要点与取舍：
- 字面 `0` / `""` / `false` / 零时间 在启用 `OmitZero` 时会被跳过；**若需显式写入这些零值，请用指针字段，或不要启用该选项**。
- 指针 / 接口 / 切片 / 映射 字段永不被跳过（NULL 语义交给 driver）。
- `OmitZero` 是**用户主动开启**的，默认行为不变（零值照常入库），确定性优先。

### 3. OnlyColumns：只更新指定列（精确、不猜）

`OmitZero` 的判据是「值是否为零」，而有时你想表达的是「本次只动这几列，别的一律不碰」—— 两者并不等价。`UpdateById` / `Update` 默认写入**全部**可写列，实体上没赋值的字段会被一并写回：

```go
type Article struct {
    Id        int64     `db:"id,pk,autoincrement"`
    Title     string    `db:"title"`
    Body      string    `db:"body"`
    CreatedAt time.Time `db:"created_at"`
}

// 只想改标题，但 CreatedAt 是零值 —— 这一句会把 created_at 抹成 0001-01-01
orm.UpdateById(ctx, db, &Article{Id: 1, Title: "新标题"})

// 用白名单明确表达意图（列来自类型安全的列表达式，调用点不手写字符串）
orm.UpdateById(ctx, db, &Article{Id: 1, Title: "新标题"},
    orm.OnlyColumns(orm.Col[Article](func(a *Article) *string { return &a.Title })))
// UPDATE "articles" SET "title" = ? WHERE "id" = ?

// 用 ormgen 生成器时，直接用生成的列闭包，与查询构造器完全同构
orm.UpdateById(ctx, db, &Article{Id: 1, Title: "新标题"}, orm.OnlyColumns(ArticleCols.Title))

// 列名来自配置 / 变量等动态场景：字符串逃生舱（框架仍会在执行前校验）
orm.UpdateById(ctx, db, &Article{Id: 1, Title: "新标题"}, orm.OnlyColumnsRaw(dynamicCols...))
```

行为要点：

- 列必须是模型的真实可写列。**拼错、或指向主键 / 自增 / 逻辑删除列时直接报错**，不做静默忽略 —— 静默忽略会让「我以为更新了 name，其实 SQL 里根本没有它」一直藏着。`OnlyColumns` 的列来自 `ColExpr`，字段改名在编译期暴露；字符串逃生舱 `OnlyColumnsRaw` 也会在执行前校验。
- 与 `OmitZero` 叠加时先取白名单、再按零值过滤：`OnlyColumns(ArticleCols.Title, ArticleCols.Body)` + `OmitZero()` 只会写入其中非零值的那几列。
- 白名单内的重复列名自动去重，不报错；传空（`OnlyColumns()`）会报「白名单为空」，而不是发出没有 SET 子句的 SQL。
- 适用于把「本次更新哪些字段」当作业务语义显式表达出来的场景（例如 PATCH 接口只允许改若干字段），而不是依赖「零值跳过」这类隐式规则去猜。

### 4. ormgen 从 DDL 自动出指针

用 `ormgen -ddl` 生成模型时，对 **可空且无默认值** 的列会自动生成指针类型（如 `*int`、`*time.Time`），天然贴合「可空 = 可能 NULL」语义；`NOT NULL` 或带 `DEFAULT` 的列仍生成值类型：

```bash
ormgen -ddl schema.sql -type Product
```

---

## 查询构造器详解

### 条件方法一览

| 方法 | 生成 SQL（示意） |
|---|---|
| `Eq(col, v)` | `col = ?` |
| `Ne(col, v)` | `col != ?` |
| `Gt / Ge / Lt / Le` | `col > / >= / < / <= ?` |
| `Like(col, "x")` | `col LIKE '%x%'`（**内部自动加 %**，无需手写） |
| `LikeRight(col, "x")` | `col LIKE 'x%'`（前缀匹配） |
| `LikeLeft(col, "x")` | `col LIKE '%x'`（后缀匹配） |
| `NotLike(col, "x")` | `col NOT LIKE '%x%'` |
| `NotLikeRight / NotLikeLeft` | 反向前缀 / 后缀匹配 |
| `In(col, []any{...})` | `col IN (?, ?)` |
| `NotIn(col, []any{...})` | `col NOT IN (?, ?)` |
| `Between(col, lo, hi)` | `col BETWEEN ? AND ?` |
| `IsNull(col)` | `col IS NULL` |
| `IsNotNull(col)` | `col IS NOT NULL` |

### 列名代码生成（ormgen）：从手写闭包到 `UserCols.Age`

`orm.Col[T](func(u *T) *F { return &u.Age })` 写法零风险，但链式条件里同一个字段反复出现会很啰嗦。框架提供 `ormgen` 生成器，给每个模型生成一个列名集合结构体，调用点变成真正的字段访问：

```go
//go:generate go run github.com/wusenshan/gobreath-orm/cmd/ormgen -type User -out user_cols.go -dir .

type User struct { ... }
```

执行后生成 `user_cols.go`：

```go
type UserColumnSet struct {
    Id   orm.ColExpr
    Name orm.ColExpr
    Age  orm.ColExpr
}

var UserCols = UserColumnSet{
    Id:   orm.ColOf[User]("Id"),
    Name: orm.ColOf[User]("Name"),
    Age:  orm.ColOf[User]("Age"),
}
```

然后查询条件可以写成：

```go
q := orm.NewQuery[User]().
    Ge(UserCols.Age, 10).
    Le(UserCols.Age, 20)
```

比手写闭包短很多，而且 `UserCols.Age` 拼错会在编译期报错。`ColOf[T]` 按 Go 字段名匹配，也回退支持 db tag 列名；不存在的字段会在运行时 panic，和 `Col` 一样。

> 推荐：每个模型文件顶上加一行 `//go:generate`，保存或 CI 时跑 `go generate ./...`，列名集合会自动保持同步。

### 从 DDL 生成（ormgen -ddl）与 Web 生成器（ormgen serve）

除了给已有结构体补列闭包，`ormgen` 还能**直接从建表语句生成模型 + 列闭包**（适合已有库、不想手搓 struct 的新手）：

```bash
# 从建表语句生成（自动嗅探 PG/MySQL/SQLite 方言，不依赖扩展名）
go run github.com/wusenshan/gobreath-orm/cmd/ormgen -ddl schema.sql -pkg model -mode perType -dir ./generated
```

- 支持单文件内多张表、`serial`/`bigserial`/`AUTO_INCREMENT`/`AUTOINCREMENT` 自增、`vector(N)` → `[]float32` + `,vector(N)`、引号标识符与 `schema.表` 限定名。
- `-mode`：`perType`（每表 `xxx.go`+`xxx_cols.go`，默认）/`twoFiles`（合并 `models.go`+`columns.go`）/`singleFile`（合并 `models_gen.go`，结构体与闭包同文件）。

也可以启动**本地 Web 生成器**：粘贴 Go 结构体或 DDL、左右分屏预览、一键复制 / 下载、还能复制等价 CLI 命令：

```bash
go run github.com/wusenshan/gobreath-orm/cmd/ormgen -serve   # 默认 http://127.0.0.1:8080（只监听本机）
```

> 默认只监听 `127.0.0.1`，局域网内其它设备无法访问。确需局域网访问时显式 `-addr 0.0.0.0:8080` —— 代价是同一网络内任何人都能调用生成 / 保存 API（保存虽只允许输出目录下的 `.go` 文件名，但仍会写盘），请只在可信网络使用。

> 生成器仅做文本解析、零依赖、绝不执行上传内容；输出不保证可直接编译，命名 / 包冲突由开发自行处理。

### OR 与条件块

```go
// status = 1 AND (name = 'Alice' OR age > 30)
q := orm.NewQuery[User]().
    Eq(statusCol, 1).
    Or().
    Gt(ageCol, 30)
// 注意：先 Eq 再 Or()，表示下一条条件与前一条用 OR 连接（组内 OR，组间 AND）
```

### 嵌套括号条件组（`Where`）

`Or()` 解决的是一层 OR 组；需要把一组条件用括号包起来、作为一个整体参与外层 `AND` / `OR` 时，用 `Where(func(w *orm.WhereGroup[T]) { ... })`。括号可任意层嵌套，`WhereGroup[T]` 支持与 `Query[T]` 一致的全部条件方法（以及 `Or` / `If` / `Where`），无需代码生成。

```go
// age = 30 AND (name = 'Alice' OR name = 'Bob')
q := orm.NewQuery[User]().
    Eq(ageCol, 30).
    Where(func(w *orm.WhereGroup[User]) {
        w.Eq(nameCol, "Alice").Or().Eq(nameCol, "Bob")
    })

// age = 30 OR (name = 'Alice' AND status = 1)
q = orm.NewQuery[User]().
    Eq(ageCol, 30).Or().
    Where(func(w *orm.WhereGroup[User]) {
        w.Eq(nameCol, "Alice").Eq(statusCol, 1)
    })

// 三层嵌套：status = 1 AND (age > 18 OR (city = 'bj' AND name = 'Alice'))
q = orm.NewQuery[User]().
    Eq(statusCol, 1).
    Where(func(w *orm.WhereGroup[User]) {
        w.Gt(ageCol, 18).Or().Where(func(inner *orm.WhereGroup[User]) {
            inner.Eq(cityCol, "bj").Eq(nameCol, "Alice")
        })
    })
```

空组（例如条件全被 `If(false, ...)` 跳过）会被整段省略，不会拼出多余的 `()`，也不会绕过 `Update` / `Delete` / `RemoveQuery` 的无条件守卫。`Where` 复用与 `Build` / `Count` / `Page` / `Update` / `RemoveQuery` 同一套 `whereSQL`，占位符编号与方言引号在各入口保持一致。

### If 条件块（对标 MyBatis-Plus 三参数）

Go 不支持方法重载，因此用「条件块」统一实现。当 `cond` 为 `false` 时整段条件被忽略：

```go
// 仅当 keyword 非空时才按名字模糊匹配
keyword := ""
q := orm.NewQuery[User]().
    Eq(statusCol, 1).
    If(keyword != "", func(q *orm.Query[User]) {
        q.Like(nameCol, keyword) // 内部自动包成 %keyword%
    })
```

也可以直接用普通的 `if` 语句（方法都返回 `*Query[T]` 且原地修改）：

```go
q := orm.NewQuery[User]().Eq(statusCol, 1)
if keyword != "" {
    q.Like(nameCol, keyword) // 包含匹配，等价于 LIKE '%keyword%'
}
if prefix != "" {
    q.LikeRight(nameCol, prefix) // 前缀匹配，等价于 LIKE 'prefix%'
}
```

### 分组聚合（GroupBy / Having）

**只按分组列取值**（不需要聚合值）时，用 `Select` + `GroupBy` 扫回原模型即可：

```go
// SELECT "status" FROM users GROUP BY "status" HAVING "status" > ?
// （HAVING 作用在**列**上，分组本身已保证该列在每组内唯一）
rows, err := orm.SelectList(ctx, db,
    orm.NewQuery[User]().
        SelectCol(statusCol).
        GroupBy(statusCol).
        Having(statusCol, ">", 1),
)
```

**要算 `SUM` / `COUNT` 这类聚合值时**，`Select` 出于防注入刻意不接受表达式（见下方安全说明），
请改用一组专用的聚合投影构造器，并把结果扫进自定义的结构体：

```go
// 结果 DTO：字段名 / db tag 对上 SelectSum / SelectCount 起的别名即可命中。
type DeptStat struct {
    Dept  string  `db:"dept"`
    Total float64 `db:"total"`
    Cnt   int64   `db:"cnt"`
}

// SELECT "dept", SUM("amount") AS "total", COUNT(*) AS "cnt"
//   FROM sales GROUP BY "dept" HAVING SUM("amount") > ? ORDER BY "dept" ASC
stats, err := orm.Aggregate[DeptStat](ctx, db,
    orm.NewQuery[Sale]().
        SelectCol(deptCol).                  // 分组列（也可用 Select("dept")）
        SelectSum(amountCol, "total").       // SUM("amount") AS "total"
        SelectCount("cnt").                  // COUNT(*) AS "cnt"
        GroupBy(deptCol).
        HavingSum(amountCol, ">", 100).      // HAVING SUM("amount") > ?
        OrderBy(deptCol, true),
)
```

| API | 作用 |
|---|---|
| `SelectCol(col ColExpr)` | 追加一个分组列（类型安全版 `Select`，列名来自 `db` tag 白名单） |
| `SelectSum / SelectAvg / SelectMax / SelectMin(col, alias)` | 追加 `FN(col) AS alias` |
| `SelectCount(alias)` | 追加 `COUNT(*) AS alias` |
| `SelectCountDistinct(col, alias)` | 追加 `COUNT(DISTINCT col) AS alias`（单列去重计数，**不计 NULL**；与整行的 `Distinct()` 不是一回事） |
| `HavingCount(op, val)` | `HAVING COUNT(*) op ?`（其余同理：`HavingSum` / `HavingAvg` / `HavingMax` / `HavingMin`） |
| `Aggregate[DTO](ctx, db, q)` | 执行并把分组结果逐行扫进 DTO（第二个类型参数由 `*Query[T]` 推导） |

几点约定：

- **别名必填**：不带别名时各方言给聚合列起的名字不一致（PG 是 `sum`，MySQL 是整段 `SUM(...)`），
  DTO 无法用一个稳定的字段名把它接住。别名只允许字母 / 下划线开头、由字母数字下划线组成，
  否则构造期 panic（框架最终会按方言给它加引号，所以这一步同时也是防注入的一环）。
- **DTO 不需要任何新的元数据**：既有行映射本就按「结果集列名 == 字段的 `db` 列名」匹配，
  而带 `AS` 的聚合列交给 `rows.Columns()` 的正是别名 —— 落到同一套逻辑上，也不需要给实体模型
  加「只读列」tag（`db:"-"` 会同时让它不进 INSERT，反而更绕）。
- **NULL 会静默变成零值**：分组结果里的 NULL（例如某组 `SUM` 全为 NULL）落到非指针字段时
  保留零值 —— `float64` 字段**无法区分**「该组总和为 0」与「该组无数据」。要区分就把 DTO 字段
  声明成 `*float64`，指针会被置 `nil`。单值聚合（`Sum` / `Avg`）同一口径：空结果集返回 0 而不报错。
- **分组列请自行 `GroupBy` 补齐**：MySQL 默认开 `ONLY_FULL_GROUP_BY`、PG 强制要求非聚合投影列
  必须出现在 `GROUP BY` 里，缺了会由数据库报错 —— 框架不替你猜分组键。
- 处理后的行数 / 分页：`Count` 在这类带 `GROUP BY` 或 `DISTINCT` 的查询上会自动改成子查询计数
  （``SELECT COUNT(*) FROM (<原查询>) "_t"``），所以 `Page` 的 `Total` 与列表行数口径一致。**

---

### 悲观锁与自定义结尾（ForUpdate / Last）

**`ForUpdate`** 在 `SELECT` 末尾追加悲观行锁 `FOR UPDATE`，用于「先查后改」防并发覆盖：

```go
// PG / MySQL 生成：SELECT * FROM users WHERE id = $1 FOR UPDATE
// SQLite 无行级锁，自动降级为空串（不生成任何锁子句）
u, err := orm.SelectOne(ctx, db,
    orm.NewQuery[User]().Eq(idCol, 1).ForUpdate(),
)
```

- 方言感知：Postgres / MySQL 生成 `" FOR UPDATE"`；**SQLite 自动降级为空**（避免老版本直接报语法错）。
- 必须在**事务内**才真正生效，建议配合 `db.Transaction` 使用。

**`Last`** 在生成的 SQL **最末尾**原样拼接一段自定义片段（对标 MyBatis-Plus 的 `last()`），典型用于方言特有语法：

```go
// 跳过已被其他事务锁住的行（Postgres / Oracle 支持）
// SELECT * FROM users WHERE status = $1 FOR UPDATE SKIP LOCKED
orm.NewQuery[User]().
    Eq(statusCol, 1).
    ForUpdate().
    Last("SKIP LOCKED")

// 其他方言特有尾语法：窗口函数提示、数据库 hint 等（MySQL 的执行时间上限）
orm.NewQuery[User]().Eq(statusCol, 1).Last("/*+ MAX_EXECUTION_TIME(1000) */")
```

> ⚠️ **安全提示**：`Last` 的内容**不经占位符参数化、直接拼接进 SQL**，只允许放可信 / 静态片段，**切勿拼接任何用户输入**，否则会造成 SQL 注入。

`ForUpdate` 与 `Last` 的拼接顺序固定为：`... LIMIT/OFFSET → FOR UPDATE → Last`，即 `Last` 永远在最末尾。

> ⚠️ **`Last` 与框架分页互斥**：`Last` 片段里若自带 `LIMIT` / `OFFSET` / `FETCH` 分页子句，就
> 不能再调 `Limit` / `Offset`（含 `Nearest` 的 k）—— 两者会拼出两段分页子句
> （形如 `... LIMIT 10 ORDER BY id DESC LIMIT 1`），数据库只报语法错误、定位不到调用处。
> 现改为**构造期即 panic**。自定义分页请二选一：要么用 `Limit` / `Offset`；要么把整段
> （含 `ORDER BY` 与 `LIMIT/OFFSET`）写进 `Last` 而不要再调 `Limit` / `Offset`。
> `SKIP LOCKED`、`FOR SHARE`、数据库 hint 这类**非分页**尾片段与 `Limit` 同用不受影响
> （队列式抢锁的 `FOR UPDATE SKIP LOCKED LIMIT 1` 正是推荐写法）。

---

## 原生 SQL（Raw SQL）

单表构造器覆盖不到的场景（JOIN、子查询、报表、方言专属语法）交给 `RawQuery / RawOne / RawExec / RawIter`——对标 MyBatis-Plus 把复杂 SQL 交给 XML 的那部分。参数只走占位符绑定，SQL 日志 / 慢查询与普通 CRUD 走同一管线；传入事务内的 `*DB` 即在事务中执行。

```go
// 多行：JOIN / 子查询随便写，结果自动扫描进 []T
users, err := orm.RawQuery[User](ctx, db,
    "SELECT * FROM users WHERE age > ? AND status = ?", 18, 1)

// 切片参数自动展开：IN (?) → IN (?, ?, ...)（PG 的 $n 自动重编号）
users, err := orm.RawQuery[User](ctx, db,
    "SELECT * FROM users WHERE id IN (?) AND status = ?", []int64{7, 9}, 1)

// 增删改 / DDL
res, err := orm.RawExec(ctx, db, "UPDATE users SET status = ? WHERE id IN (?)", 1, []int64{7, 9})

// 命名参数：database/sql 原生支持，直接用
u, err := orm.RawOne[User](ctx, db, "SELECT * FROM users WHERE id = :id", sql.Named("id", 7))
```

### 切片参数批量展开（`IN (?)`）

四个入口（`RawQuery / RawOne / RawExec / RawIter`）共用同一套展开规则：

- **只在实际传入切片时解析 SQL**：没有切片参数时原样透传（零解析开销，已有调用方行为不变）。
- **占位符风格**：`?`（MySQL / SQLite）按出现顺序消耗参数；`$n`（PG）按首次出现顺序重编号，支持乱序与重复引用（`$1 ... $1` 复用同一组编号）。
- **词法感知**：字符串字面量、引号标识符、注释、PG `dollar-quoted` / `E'...'` 里的 `?` / `$1` 不会被误展开（按方言规则处理 MySQL 反斜杠转义与 `#` 注释、SQLite `[col]` 标识符、PG 嵌套块注释）。
- **不当作切片**：`[]byte`（及任意元素为 `uint8` 的切片/数组）与实现 `driver.Valuer` 的类型按标量原样绑定；`?NNN`（SQLite 编号占位符）与展开混用返回 `ErrNotSupported`。
- **空切片 = 空集合**：仅允许出现在 `IN` 列表位置（`IN (?)` / `IN ?` 及 `NOT IN` 变体），展开时把整个谓词改写为 `IN (NULL) IS TRUE`（正）或 `IN (NULL) IS NOT FALSE`（`NOT IN`，连同 `NOT` 一起替换）—— IN 恒假、NOT IN 恒真，且不依赖列类型（三方言实测通过）。空切片出现在其它位置（如 `SELECT ?`）或混在 `IN (?, ?)` 中返回 `ErrInvalidArgument`，不会拼出坏 SQL。
- **错误显式**：占位符数量与参数个数不一致、`$n` 越界 / 未被引用、展开后编号冲突等都返回包装 `ErrInvalidArgument` 的错误。

### `map[string]any` 结果集

`T` 为 `map[string]any` 时按「列名 → 值」逐行返回，适合列集合动态的报表 / 探索式查询：

```go
rows, err := orm.RawQuery[map[string]any](ctx, db,
    "SELECT id, name, meta FROM users WHERE city IN (?)", []string{"bj", "sh"})
// rows[0]["name"] 的类型一定是 string（PG pgx 的 string 与 lib/pq 的 []byte 已统一归一化）
```

- **`[]byte` 统一转 `string`**：抹平 PG pgx 与 lib/pq 的驱动形态差异，跨驱动得到一致的值类型；
- **NULL 为 `nil`**；其它驱动值保持 `database/sql` 原样；
- **结果集重名列直接报错**（同名键会互相覆盖，不静默丢数据）；
- 只支持 `map[string]any` 这一种 map 类型，其它 map 类型在触库前返回 `ErrInvalidArgument`。

### 流式游标 `RawIter`

大结果集 / 导出 / ETL 场景用 `RawIter` 逐行消费，不把全量行拉进内存：

```go
for u, err := range orm.RawIter[User](ctx, db,
    "SELECT * FROM users WHERE id IN (?) ORDER BY id", ids) {
    if err != nil {
        return err
    }
    process(u)
}
```

语义与 `QueryIter` 对齐：扫描规则与 `RawQuery` 完全一致（表结构体 / DTO / `map[string]any` / 标量），同样支持切片展开；出错时产出一次 `(nil, err)` 后终止，空结果集零行零错，提前 `break` / `return` 立即关闭游标归还连接（游标占用连接的代价与隔离级别说明见 `QueryIter`）。

### 字段别名与 DTO（非表结构体）接收结果

`T` 不要求是表结构体——任何普通 struct 都能当"视图对象"用，**不需要 `db` tag、不需要 `TableName()`**：

```go
type UserDeptVO struct {   // 纯 DTO，只声明关心的列
    UserName string        // 无 tag → 按字段名 snake_case 匹配列 user_name
    DeptName string        // ← 匹配列 dept_name
}

vos, err := orm.RawQuery[UserDeptVO](ctx, db, `
    SELECT u.name AS user_name, d.name AS dept_name
    FROM users u JOIN dept d ON d.id = u.dept_id
    WHERE u.age > ?`, 18)
```

映射规则：

- **列名精确匹配**：优先 `db` tag，无 tag 时用字段名的 snake_case；SQL 里 `AS` 别名即返回列名，按 snake_case 起名即可命中字段。
- **未匹配的列直接忽略**：`SELECT u.*` 带出的多余列不会报错，DTO 只放需要的字段。
- **标量类型直接查**：`RawOne[int64](ctx, db, "SELECT COUNT(*) ...")`、`RawQuery[string](...)` 取单列。
- **map 结果集**：`RawQuery[map[string]any](ctx, db, ...)` 按列名取值（见上文「`map[string]any` 结果集」）。

两个约定（写进团队规范即可避免）：

1. **别名一律用 snake_case**：`AS deptName` 在 PostgreSQL 会折叠成 `deptname`，与 `dept_name` 匹配不上；MySQL 虽保留大小写但 `deptName` ≠ `dept_name`。
2. **JOIN 出现同名列时必须用别名消歧**：`SELECT u.id, d.id` 两列都会落进 `Id` 字段，后者覆盖前者。

`Repo[T]` 提供同名透传（`repo.RawQuery / RawOne / RawExec / RawIter`，绑定到 T）；结果类型不是 T 时用包级函数 `orm.RawQuery[DTO](ctx, repo.DB(), ...)`。

> 防注入底线不变：SQL 文本由你负责（它是 raw 的意义所在），**参数永远走 `?` / `$1` 绑定**，不要字符串拼接。

---

## JSON 字段支持

### 存储映射

结构体里把某个字段标成 `db:"...,json"`，读写时框架自动 `json.Marshal / Unmarshal`：

```go
type Doc struct {
    ID      int64           `db:"id,pk,autoincrement"`
    Title   string          `db:"title"`
    Meta    map[string]any  `db:"meta,json"` // 自动与 JSON 列互转
}
```

- **插入 / 更新**：`Meta` 被 `json.Marshal` 成文本写入 `meta` 列。
- **查询**：数据库返回的 JSON 文本自动 `Unmarshal` 回 `map[string]any`（指针字段会自动分配底层对象）。

### 按路径查询 JSON 内部

路径串用 `"a.b.c"` 形式（嵌套 JSON 键无法用 Go 字段 picker 选取，故传字符串）：

```go
// PG:    "profile"->'city'->>'city' = $1
// MySQL: JSON_EXTRACT(`profile`, '$.city') = ?
// SQLite: json_extract("profile", '$.city') = ?
list, err := orm.SelectList(ctx, db,
    orm.NewQuery[User]().Json(profileCol, "city", "=", "Shanghai"),
)
```

> `Json` 的 op 只接受白名单：`= != <> > >= < <= LIKE NOT LIKE IN NOT IN`。op 是**原样拼进 SQL** 的
> （列名/路径能参数化，运算符不能），所以框架不接受任意片段 —— 运算符来自配置或用户输入时，
> 请在调用方先映射到白名单里的值。`Having`（含 `HavingCount` / `HavingSum` …）同理，
> 只是它不支持 `IN` / `NOT IN`（左侧是聚合表达式，只做二元比较）。

### 包含查询（最常用）

```go
// PG:    "profile" @> $1::jsonb
// MySQL: JSON_CONTAINS(`profile`, ?)
// SQLite: json_contains("profile", ?)
list, err := orm.SelectList(ctx, db,
    orm.NewQuery[User]().JsonContains(profileCol, map[string]any{"status": "active"}),
)
```

> 参数可为 `map` / `struct` / `slice`，或已序列化的 `[]byte` / `string` / `json.RawMessage`。

---

## 表前缀

前缀挂在 **DB 实例**上（而非全局变量），多库 / 多租户各自前缀互不干扰，且只在最终生成 SQL 时拼接：

```go
db := orm.Open("mysql", dsn).WithPrefix("t_")
```

规则（与主流框架约定一致）：

| 场景 | 结果 |
|---|---|
| 模型无 `TableName()`，`db` 前缀 `t_` | `User` → `t_users` |
| 模型实现 `TableName() string { return "users" }` | `users`（**不加**前缀，尊重显式命名） |
| 查询里 `.Table("my_orders")` | `my_orders`（**不加**前缀，显式即物理全名） |

事务内前缀自动继承：`db.WithExecutor(tx)` 会拷贝前缀。

---

## 逻辑删除（Soft Delete）

给模型字段加 `,logic` 标记即可启用逻辑删除（对标 MyBatis-Plus 的 `@TableLogic`）。

- **time 类型**（`time.Time` / `*time.Time`）列：未删除判定为 `IS NULL`，删除时写入当前时间。
- **int 类型**列：未删除判定为 `= 0`，删除时写入 `1`。
- **bool 类型**列：未删除判定为 `= false`，删除时写入 `true`。

启用后，**所有读操作自动过滤已删除数据**（`SelectById` / `SelectList` / `SelectOne` / `Count` / `Exists` / `Page` / `Update` / `UpdateById` 都会追加 `未删除条件`）；**`Delete` / `DeleteById` 自动改为 `UPDATE ... SET 逻辑列 = ...` 软删除**，不再物理删行。

```go
type User struct {
    Id        int64      `db:"id,pk,autoincrement"`
    Name      string     `db:"name"`
    DeletedAt *time.Time `db:"deleted_at,logic"` // 逻辑删除列
}
```

```go
// 自动：SELECT * FROM "users" WHERE "id" = ? AND "deleted_at" IS NULL
u, _ := orm.SelectById[User](ctx, db, 1)

// 自动软删：UPDATE "users" SET "deleted_at" = ? WHERE "id" = ? AND "deleted_at" IS NULL
orm.DeleteById[User](ctx, db, 1)

// 查询已删除数据 / 物理删除：用 Unscoped 或 ForceDelete
orm.SelectList(ctx, db, orm.NewQuery[User]().Unscoped())      // 不过滤已删除
orm.Delete(ctx, db, orm.NewQuery[User]().Unscoped().Eq(...))  // 物理删（无视逻辑列）
orm.ForceDeleteById[User](ctx, db, 1)                         // 物理删（Repo 同样有 ForceDelete/ForceDeleteById）
```

### 带审计的物理删除：`Remove`（穿透软删 + 行级钩子）

`ForceDelete*` 是**盲删**：一条 `DELETE` 下发，只有 `RowsAffected` 一个数字，删了哪些行没人知道。要在硬删之前留档（打日志 / 推下游 / 事后追溯），用 `Remove` 家族：**先 `SELECT` 把将被删除的行完整捞出来（含已被软删的行，穿透软删），再按捕获到的主键物理删除，每批 `DELETE` 之后把行快照交给 `RemoveListener`**。

```go
db := orm.Open(orm.Config{
    Driver: "postgres", DSN: dsn,
    RemoveListeners: []orm.RemoveListener{orm.RemoveAuditLogger(os.Stdout)}, // 开箱即用
})

// 单个 / 多个实体
n, err := orm.Remove(ctx, db, &u)
n, err = orm.Remove(ctx, db, &u1, &u2)

// 按查询条件（返回被删行快照）
rows, n, err := orm.RemoveQuery(ctx, db, orm.NewQuery[User]().Lt(
    orm.Col[User](func(u *User) *time.Time { return &u.CreatedAt }), cutoff))

// 自定义 SELECT 圈定范围（只接受 SELECT；任意 DELETE 请用 RawExec —— 那是盲删）
rows, n, err := orm.RemoveSQL[User](ctx, db,
    "SELECT * FROM users WHERE last_login < ? AND deleted_at IS NOT NULL", cutoff)

// 自己的审计逻辑：事件里带完整行快照、主键列表、实际下发的 DELETE 与行数
db = db.WithRemoveListener(func(ev orm.RemoveEvent) {
    log.Printf("硬删 %s %d 行: pks=%v sql=%s", ev.Table, ev.Count, ev.PKs, ev.SQL)
    deleted := ev.Rows.([]*User) // 需要行内容时断言回具体类型
    _ = deleted
})
```

| 要点 | 说明 |
|---|---|
| **先查后删** | 钩子看到的行 == 实际 `DELETE` 的主键集合（不是「猜出来的条件命中行」：条件与 `DELETE` 之间行可能变动，按捕获主键删消灭了这个窗口） |
| **穿透软删** | 捕获与删除都不带「未删除」条件，已软删的行同样物理消失 —— 这正是「清库 / 合规硬删」要的语义 |
| **分片** | 单条 `DELETE` 最多 500 个主键（对齐 preload 的参数上限口径），**每片独立发一个事件**，`Count` 为该片行数 |
| **守卫先于 SQL** | 零主键、空实体列表、无条件、带 `Limit`/`Offset`、`RemoveSQL` 的 SELECT 表与实体不一致、投影缺主键 —— 全部在**任何 `DELETE` 下发之前**报错 |
| **不隐式开事务** | 捕获与删除是两条语句；需要「查出来的一定还在」请自行包 `db.Transaction`（两语句会走同一事务连接） |
| **与既有钩子的分工** | `Hook`（`HookKindExec`）看的是 SQL 文本；行级快照只走 `RemoveListener`，两者互不替代 |

`Repo[T]` 同步转发 `Remove / RemoveQuery / RemoveSQL`。

### 约定软删除字段名（免 tag）

如果项目里每张表都用同一个软删除列名（如 `deleted_at` / `deleted` / `is_del`），不想给每个模型都写 `,logic`，可在 `orm.Open` 时配置 `SoftDeleteField`：**只要实体存在列名或 Go 字段名等于该值、且类型为 time/int/bool 的字段，就自动启用软删除**：

```go
db := orm.Open(orm.Config{
    Driver: "postgres", DSN: dsn,
    SoftDeleteField: "deleted_at", // 约定软删除列名
})

type Order struct {
    Id        int64      `db:"id,pk,autoincrement"`
    Title     string     `db:"title"`
    DeletedAt *time.Time `db:"deleted_at"` // 没有 ,logic，但列名命中约定 → 自动软删
}
```

- **优先级**：`db:"...,logic"` 显式声明 > `SoftDeleteField` 约定匹配 > 都没有则**物理删除**。
- **匹配规则**：列名（`db` tag 第一项）或 Go 字段名等于 `SoftDeleteField` 即命中；类型必须是 `time` / `int` / `bool`（含指针形式）。
- **类型不配套一律在解析模型时 panic**（两条路径都是）：`SoftDeleteField` 命中了同名但类型不支持的字段时，此前是**静默不启用软删除** —— 删掉的行照常出现在查询结果里，且没有任何线索；改用 `,logic` 打在 string 字段上则生成 `WHERE "state" = 0`，MySQL / SQLite 同样**不报错地返回 0 行**。两种都是「静默做错事」，故统一提前到启动期失败。逃生口是下面的 `,nologic`。
- **显式退出**：实体不想要软删除时，加 `,nologic` 即可退出约定匹配，退化为物理删除：

```go
type Log struct {
    Id        int64      `db:"id,pk,autoincrement"`
    Body      string     `db:"body"`
    DeletedAt *time.Time `db:"deleted_at,nologic"` // 命中约定名但显式退出 → 物理删除
    State     string     `db:"state,nologic"`     // 命中约定名但类型不支持 → 显式退出，不 panic
}
```

> 也可用链式 `db.WithSoftDeleteField("deleted_at")` 设置；该配置会随 `WithPrefix` / `WithLogger` 等一并继承。

**注意**：逻辑列不参与 `Insert` / `Update` 的实体赋值（交由数据库默认值 `NULL` / `0` / `false`），避免零值写入破坏「未删除」判定；请确保该列在表结构上有对应默认值。

---

## SQL 执行日志

内建轻量级 SQL 日志：输出每条 SQL、绑定参数、耗时与执行错误，并按日志等级过滤。默认 **Silent**（不打印），按需开启。

### 快速开启

```go
db := orm.Open("postgres", dsn).
    WithLogger(orm.DefaultLogger(os.Stdout)). // 输出到 stdout（默认 os.Stderr）
    WithLogLevel(orm.Info)                    // Info=全部, Warn=慢查询+错误, Error=仅错误
```

> 这三项也可以在 `orm.Open(orm.Config{...})` 时直接以 `Logger` / `LogLevel` / `SlowThreshold` 字段传入，等价且更集中。

输出示例：

```
2026-08-24 17:20:00 INFO  (   1.2ms) SELECT * FROM users WHERE id = $1 args=[1]
2026-08-24 17:20:01 ERROR (   3.4ms) SELECT * FROM x: err=ERROR: relation "x" does not exist
```

### 日志等级

| 等级 | 输出范围 |
|---|---|
| `Silent`（默认） | 不输出 |
| `Info` | 全部 SQL |
| `Warn` | 仅慢查询与执行错误 |
| `Error` | 仅执行错误 |

事件严重度规则：

- 普通执行成功 → `Info` 级；
- 执行出错 → `Error` 级；
- 耗时超过 `WithSlowThreshold(d)` 阈值（且 >0）→ 提升为 `Warn` 级。

### 接到自己的日志库

`LogFunc` 是回调，可无缝接到 zap / logrus / slog 等：

```go
db := orm.Open("mysql", dsn).WithLogger(func(level orm.LogLevel, query string, args []any, dur time.Duration, err error) {
    // 例如用 zap：
    // logger.Debug("sql", zap.String("query", query), zap.Any("args", args), zap.Duration("dur", dur), zap.Error(err))
})
```

> 事务（`db.Transaction`）与前缀副本（`WithPrefix` / `WithExecutor`）都会自动继承日志配置，无需重复设置。

---

## 向量检索（AI / RAG 场景的核心卖点）

> 完整的能力说明、距离度量数学直觉、检索效果演示，以及「如何接入 OpenAI / Ollama 等 AI 向量模型」的端到端布置，单独写在 [VECTOR.md](VECTOR.md)——建议先读它再回来对照下面这段速览。

gobreath-orm 内置向量近邻检索，**一套 API 同时适配 Postgres（pgvector）与 MySQL 9+（原生 VECTOR 类型）**——SQL 由方言自动分发，业务代码不用关心底层差异：

> ⚠️ **MySQL 跨库可用性前提**：`VECTOR_DISTANCE()` 与 `VECTOR INDEX` 仅由 **MySQL HeatWave on OCI** / **MySQL AI** 提供，社区版 / 商业版发行包**不包含**（dev.mysql.com 官方 Note 原话）。社区版能建 `VECTOR(N)` 列、能 `STRING_TO_VECTOR()` 存取，但距离查询会报 `FUNCTION VECTOR_DISTANCE does not exist`。接入前务必用 [VECTOR.md §7](VECTOR.md) 的自检命令确认目标库能力。
>
> ⚠️ **MySQL 侧还有两个容易踩的前提（均为真库实测）**：① 驱动必须用 **`go-sql-driver/mysql` ≥ v1.9.0** —— VECTOR 是 MySQL 9.0 新增的字段类型码 242（`MYSQL_TYPE_VECTOR`），v1.8.x 不认识它，读向量列直接报 `unknown field type 242`（错在驱动层，只升服务端没用）；② `VECTOR` 列底层是 BLOB，`SELECT` 回来是**小端序 float32 裸字节**而非 `"[1,2,3]"` 文本，框架已按载荷形态自动分派（文本 / 二进制），调用方无需处理。

| 数据库 | 启用方式 | 框架生成的检索语法 |
|---|---|---|
| **Postgres + pgvector** | `CREATE EXTENSION vector;` + `vector(N)` 列 | `"embedding" <=> $1`（运算符 `<=>`/`<->`/`<#>`/`<+>`） |
| **MySQL 9+（仅 HeatWave / MySQL AI）** | `VECTOR(N)` 列 | `VECTOR_DISTANCE(\`embedding\`, STRING_TO_VECTOR(?), 'COSINE')`（社区版会报函数不存在） |

向量字段用 `[]float32` / `[]float64` 即可，框架自动序列化为 `[..]` 文本参数化绑定——**无需引入 `pgvector-go` 之类的第三方包**，零额外依赖。

```go
type Doc struct {
    Id        int64     `db:"id,pk,autoincrement"`
    Title     string    `db:"title"`
    Embedding []float32 `db:"embedding,vector"` // ,vector 标记向量列（Insert/Update 自动序列化）
}

embCol := orm.Col[Doc](func(d *Doc) *[]float32 { return &d.Embedding })

// 余弦近邻（文本语义相似度首选，RAG 检索默认就用它）
list, err := orm.SelectList(ctx, db,
    orm.NewQuery[Doc]().NearestBy(embCol, vec, 5, orm.Cosine),
)

// 欧几里得（默认度量，等价于旧版 Nearest）+ 距离阈值：距离 < 0.3 才返回
q := orm.NewQuery[Doc]().Nearest(embCol, vec, 10).WithinDistance(embCol, vec, 0.3)

// 只做阈值过滤：不加 Nearest 时它不排序、也不附带 dist 列
only := orm.NewQuery[Doc]().WithinDistance(embCol, vec, 0.3)
```

> **`WithinDistance` 是纯过滤**：单独使用时生成 `SELECT * FROM docs WHERE 距离 < ?`，
> **既不会按距离排序、也不会投影 `dist` 列**（需要排序请连 `Nearest` / `NearestBy`）。
> 这样设计是因为纯过滤场景不应为一个排序白付全表距离计算；顺带的好处是它能与 `Distinct()` 共存
> —— `SELECT DISTINCT * FROM docs WHERE 距离 < ?` 是合法 SQL，而带距离排序的 `DISTINCT` 在三方言上口径不一致（见 Distinct 一节）。
> 如果你是从 v0.1.14 及更早版本升上来，旧行为是「自动排序并附带 `dist` 列」，升级时请检查依赖该顺序的调用点。

**距离度量**（`orm.VectorMetric`，默认 `L2`）：

| 度量 | 常量 | Postgres 运算符 | MySQL 度量名 | 典型用途 |
|---|---|---|---|---|
| 欧几里得 | `orm.L2` | `<->` | `EUCLIDEAN` | 图像/音频等已归一化前的几何距离 |
| 余弦 | `orm.Cosine` | `<=>` | `COSINE` | **文本嵌入相似度（推荐）** |
| 内积 | `orm.InnerProduct` | `<#>`（负内积） | `DOT` | 向量已归一化时最快 |
| 曼哈顿 | `orm.L1` | `<+>` | **MySQL 不支持**（MySQL 距离函数仅 `COSINE`/`DOT`/`EUCLIDEAN`，无 `MANHATTAN`） | 稀疏向量（仅 Postgres） |

> **注意**：`Nearest` / `WithinDistance` 不指定度量时沿用旧版默认 `L2`；做语义检索请显式 `NearestBy(..., orm.Cosine)`。
> SQLite 无原生向量类型，仅能生成语法（用于离线拼 SQL），真正检索请换 PG / MySQL。

**k 与分页的关系**：k 是**召回上限**，与 `Limit` / `Page` 的页大小是两回事 —— 两者并存时取更严格的那个
（`Nearest(col, vec, 3)` + `Page(..., size = 10)` 只返回 3 行）。`Count` / `Page` 的 `Total` 同样是
「邻域内有多少条」（`min(k, 匹配行数)`），而不是全表行数：

```go
q := orm.NewQuery[Doc]().NearestBy(embCol, vec, 5, orm.Cosine)
total, _ := orm.Count(ctx, db, q) // 最多 5，不会是表里的总行数
```

**完整可运行示例**：见 [`examples/vector-search`](examples/vector-search)，无需装数据库即可看到 PG / MySQL 两种方言生成的 SQL。

**性能提示**：百万级向量请用向量索引——PG `CREATE INDEX ON docs USING hnsw (embedding vector_cosine_ops);`，MySQL `CREATE VECTOR INDEX idx ON docs(embedding);`（向量索引同样仅 HeatWave / MySQL AI，社区版无）。框架生成的 `ORDER BY 距离 ASC LIMIT k` 能直接命中这些索引。

---

## 联表 / Upsert / 部分更新 / 乐观锁

### 联表查询（JOIN）

`Join / LeftJoin / RightJoin` 各对应 SQL 的 `INNER/LEFT/RIGHT JOIN`；带 `As` 的变体（如 `LeftJoinAs(table, alias, on)`）可给被联接表起别名。主表用 `Alias()` 起别名后，即可在 ON 与 `Select` 里用 `u.name` 形式引用。

```go
// 左联部门表，取用户名与部门名（ON 为原文拼接，见下方说明）
list, err := orm.SelectList(ctx, db, orm.NewQuery[User]().
    Alias("u").
    LeftJoin("departments", `"u"."dept_id" = "departments"."id"`).
    Select("u.name", "departments.dept_name").
    Eq(orm.Col[User](func(u *User) *int { return &u.Age }), 18),
)
```

> ⚠️ **ON 条件为原文拼接**，框架只校验表名（白名单 + 引号），不解析 ON 内的列引用。请按当前方言使用正确的引号（PG `"col"`、MySQL `` `col` ``），勿拼接任何用户输入，否则有注入风险。结果集出现同名列时务必用别名消歧（如 `SELECT u.id, d.id AS dept_id`）。

#### 跨表类型安全列：`ColAs` / `TColAs`

`WHERE` / `ORDER BY` / `GROUP BY` / `HAVING` / `SelectCol` / `PluckCol` 不必手敲被联接表的列名字符串 —— `ColAs` 从另一个结构体的 `db` tag 反查列名，再拼上别名：

```go
uid := orm.ColAs[Order]("o", func(o *Order) *int64 { return &o.UserID })
amt := orm.TColAs[Order]("o", func(o *Order) *int64 { return &o.Amount })
q := orm.NewQuery[User]().Alias("u").
    LeftJoinAs("orders", "o", `"o"."user_id" = "u"."id"`).
    Eq(uid, 7).OrderBy(amt.ColExpr, false)
// → SELECT * FROM "users" "u" LEFT JOIN "orders" "o" ON "o"."user_id" = "u"."id"
//   WHERE "o"."user_id" = $1 ORDER BY "o"."amount" DESC

amounts, err := orm.PluckCol[User, int64](ctx, db, q, amt.ColExpr)
```

列名仍来自结构体 tag（字段改名/删除编译期即报错），只有别名由调用方给出并经过标识符白名单校验。带别名的列通过独立 `alias.column` 校验放行聚合 / Pluck 白名单，裸字符串列名依旧被拒绝。

### Upsert（插入或更新）

`Upsert / BatchUpsert` 一套 API 适配三种方言；冲突键**默认全部主键列**（单列主键即那一列，复合主键为按声明顺序的全部 `,pk` 列），也可经第 4 个参数 `conflictCols []string` 覆盖（需对应唯一索引）。更新列 = 全部可写列减去冲突键；无可更新列时退化为 `DO NOTHING`（PG/SQLite）或等价无操作（MySQL）。

```go
// PG: INSERT ... ON CONFLICT ("id") DO UPDATE SET "name" = EXCLUDED."name", ...
// MySQL: INSERT ... ON DUPLICATE KEY UPDATE `name` = VALUES(`name`), ...
err := orm.Upsert(ctx, db, &User{Id: 1, Name: "neo", Age: 30}, nil)
```

两个容易踩的点，框架都替你处理了：

- **冲突键是自增主键时，该列会被写进 INSERT 列清单**（只要实体上已赋非零值）。否则 INSERT 里没有 `"id"`，`ON CONFLICT ("id")` 永远命不中，「存在则更新」会静默退化成「新增一行」。
- **自增主键会被回填**，与 `Insert` 一致：PG / SQLite 走 `RETURNING`，MySQL 用 `LAST_INSERT_ID(id)` 技巧（`ON DUPLICATE KEY UPDATE` 走到更新分支时，裸 `LAST_INSERT_ID()` 并不指向该行）。`BatchUpsert` 同样回填：PG / SQLite 走多行 `RETURNING` 按行序回写（返回行数与 VALUES 行数不一致时显式报错，绝不错位回填）；MySQL 需要回填时整批退化为逐行 Upsert（`LAST_INSERT_ID` 无法在多行下逐行对应）——语句数变多换正确性，主键已赋值时仍走单条多行 VALUES。`BatchInsert` 保持不回填。

主键留零值时语义就是「插入新行、主键交给数据库」，此时不会写 `id` 列。`BatchUpsert` 因多行 `VALUES` 必须列数一致，按整批决策：整批都赋了主键才带上该列，只赋了部分会**直接报错**而不是猜。

> ⚠️ **`conflictCols` 必须是模型里的真实列名**（空串 / 重复 / 未映射列一律返回 `ErrInvalidArgument`，且不下发 SQL）。
> 这条校验主要为了兜住 MySQL：它的 `ON DUPLICATE KEY UPDATE` **语法里没有冲突键位置，会完全忽略 `conflictCols`**，
> 一律按表上已有的唯一索引判定 —— 冲突键拼错在 MySQL 上不会报任何错，只会静默按另一个唯一键插入或更新。
> PG / SQLite 会把冲突键原样拼进 `ON CONFLICT (...)`，拼错由数据库报错但指不回调用处。
> 反过来也要记住：**MySQL 上「冲突键写对了」也不代表它生效**，真正决定行为的是表上的唯一索引。

### 部分更新（多字段 / map）

不想整行更新时，用 `Query.Set(col, val)` 链式 + `UpdateSets`，或以 `map[string]any` 传 `UpdatePartial` / `UpdateByIdSets`。**强制带 WHERE 条件，禁止全表更新**；向量列同样自动序列化绑定。

```go
// 链式：只改 name / age
_, _ = orm.UpdateSets(ctx, db, orm.NewQuery[User]().
    Eq(orm.Col[User](func(u *User) *int64 { return &u.Id }), 1).
    Set(orm.Col[User](func(u *User) *string { return &u.Name }), "bob").
    Set(orm.Col[User](func(u *User) *int { return &u.Age }), 30))

// map：按主键改部分字段
_, _ = orm.UpdateByIdSets[User](ctx, db, int64(1), map[string]any{"name": "bob"})
```

> ⚠️ **`UpdateSets` / `UpdatePartial` 不许写乐观锁版本列**：这两个入口是**按条件**更新，命中的是多行、各行版本互不相同，
> 把调用方手里的单个值写进所有行等于一次性抹平版本差异 —— 之后任何带 `WHERE version = ?` 的更新都匹配不上，
> 并发冲突检测彻底失效且不报错。`sets` 里出现版本列时直接返回 `ErrInvalidArgument`。
> 需要单行乐观锁用 `UpdateByIdSets`（`sets` 带版本值即触发校验），需要按条件批量更新并让版本自增用实体路径的 `Update`。
> 反过来说：这两个 entry **不会**替你 bump 版本列（与 `UpdateByIdSets` 的「sets 不带版本列就不碰版本列」同口径）。

### 乐观锁

实体加 `db:"version,version"`（或 `orm.Open` 配 `OptimisticField: "version"` 约定）标记版本列。`UpdateById / UpdateByIdSets` 自动追加 `WHERE version = ?` 并在 `SET` 里 `version = version + 1`；若期望版本与数据库当前值不一致（被别的事务改过），受影响行数为 0，返回 `ErrOptimisticLock`，调用方据此重试或提示。

```go
type Order struct {
    Id      int64  `db:"id,pk,autoincrement"`
    Status  string `db:"status"`
    Version int    `db:"version,version"` // 乐观锁版本列
}

// 并发修改：只有 version 仍为 5 时才更新成功
err := orm.UpdateById(ctx, db, &Order{Id: 1, Status: "paid", Version: 5})
if err == orm.ErrOptimisticLock {
    // 版本冲突，记录已被他人修改，需重试
}
```

**更新成功后版本会回写到实体**（`order.Version` 变成 6），所以同一个实体可以连续更新，不会撞上「自己跟自己冲突」的假 `ErrOptimisticLock`：

```go
order.Status = "paid"
_ = orm.UpdateById(ctx, db, &order) // Version: 5 → 6（实体同步 +1）
order.Status = "shipped"
_ = orm.UpdateById(ctx, db, &order) // 带 version = 6 去比对，正常成功
```

四点注意事项：

- **版本列必须是整型**（`int` / `int64` / `uint` …，含指针形式）。字符串版本列上的 `version + 1` 在 MySQL 会把文本静默转成 0 再 +1（PG 直接报错），冲突检测形同虚设。现在这条校验**提前到模型解析期**：`db:"version,version"` 打在非整型字段上、或 `OptimisticField` 约定名命中了非整型字段，都直接 panic（不再等到执行时才报错 —— 那样 MySQL 上已经脏写完了）；约定名撞上语义无关的同名字段（如存语义化版本号的 `Version string`）时，用 `,noversion` 显式退出匹配；
- **按条件的批量 `Update` 不加 `WHERE version`**（它更新的是多行），但 `SET version = version + 1` 照旧 —— 即各行按自己的当前值自增，而不是被统一改成实体里那个值；
- `UpdateByIdSets`（map 形式）**只有 sets 里带了版本列**才走乐观锁语义，否则不碰版本列；
- `UpdateSets` / `UpdatePartial` / `UpdateByIdSets` 的 `SET` 列按**列名排序**生成 —— 传入的是 `map`，遍历顺序随机会让同一份代码每次产出不同列顺序的 SQL，依赖 prepared statement 的驱动因此每次都要重新 Prepare，慢查询日志也无法逐字比对。

---

## SQL 生命周期钩子（Hook）

`Hook` 是一个接口，实现 `On(HookEvent)` 即可在每次 SQL 执行的前/后拿到查询、参数、耗时与错误：

```go
type Hook interface {
    On(event HookEvent)
}
// HookEvent.Kind  : HookKindExec | HookKindQuery
// HookEvent.Phase : HookPhaseBefore | HookPhaseAfter
// HookEvent 字段   : Query / Args / Duration / Err
```

注册方式二选一：

```go
// 1) 打开时配置
db, _ := orm.Open(orm.Config{Driver: "sqlite", DSN: "file.db", Hooks: []orm.Hook{&MyAuditHook{}}})

// 2) 运行中追加（返回新 DB 副本，不修改原实例）
db = db.WithHooks(&MyAuditHook{})
```

`Args` 在触发时已被框架拷贝，钩子内读取安全；未注册任何 Hook 时完全不触发、不分配，零运行时开销。

---

## 实体级生命周期钩子

`Hook`（上面）是 SQL 级的；实体级钩子绑定在 Create / Update / Delete 语义上，直接在模型上按需实现（指针接收者），**无需注册**：

```go
func (u *User) BeforeCreate(ctx context.Context, db *orm.DB) error {
    u.Name = strings.TrimSpace(u.Name) // 字段加工会写入本次 SQL
    return nil
}
func (u *User) AfterCreate(ctx context.Context, db *orm.DB) error {
    return notifyUserCreated(ctx, db, u.ID) // 主键 / 版本号已回填
}
```

六个可选接口：`BeforeCreateHook / AfterCreateHook / BeforeUpdateHook / AfterUpdateHook / BeforeDeleteHook / AfterDeleteHook`，方法签名统一为 `Method(ctx context.Context, db *DB) error`，只实现关心的阶段即可。

触发范围：

| 组 | 触发的入口 |
|---|---|
| Create | `Insert / BatchInsert / Upsert / BatchUpsert / Save`（插入分支） |
| Update | `UpdateById / Update / UpdateByIds / Save`（更新分支） |
| Delete | `DeleteById / ForceDeleteById / DeleteByIds / ForceDeleteByIds / DeleteByKeys / ForceDeleteByKeys`（逻辑删除同样触发） |

语义要点：

- `Before*` 在拼装 SQL 之前执行，可修改实体字段（`OmitZero` 等按修改后的值判断）；返回错误立即中止，**不下发任何 SQL**，错误经 `%w` 包装可用 `errors.Is` 判别。
- `After*` 只在 SQL 成功后执行（自增主键 / 乐观锁版本号已回填）；返回错误时 SQL 已生效，事务内由外层 `Transaction` 决定是否回滚。
- 批量入口顺序：全部 `Before*` → SQL → 全部 `After*`；任一行 `Before*` 失败则整批不发 SQL。
- `Upsert / BatchUpsert` 无论数据库走插入还是更新分支都触发 Create 组钩子。
- 删除钩子收到的是**由主键构造的实体**（只填主键列，其余为零值），适合校验 / 审计 / 阻止删除；`BeforeDelete` 修改字段不会改变 WHERE（删除目标由主键参数固定）。需要整行快照请用 `Remove` + `RemoveListener`。
- 钩子拿到的 `db` 在 `db.Transaction` 内即事务句柄，用同一个 `db` 读写会落在同一事务里。
- 不触发：map 形式部分更新（`UpdateSets / UpdatePartial / UpdateByIdSets / UpdateByIdsSets` 等）、按条件批量删除（`Delete(q) / ForceDelete(q)`）、`Remove` 家族、`Raw*`，以及未实现任何钩子的模型（零开销）。

## 读写分离 / 多数据源

声明主库与只读副本，框架自动按 SQL 类型路由：

```go
db, _ := orm.Open(orm.Config{
    Driver: "mysql", DSN: "user:pass@tcp(primary:3306)/app",
    ReadWrite: &orm.ReadWriteConfig{
        Replicas: []orm.DataSource{
            {Driver: "mysql", DSN: "user:pass@tcp(replica1:3306)/app"},
            {Driver: "mysql", DSN: "user:pass@tcp(replica2:3306)/app"},
        },
    },
})
```

- 写操作（`INSERT/UPDATE/DELETE/...`）走 `Primary`；读操作（`SELECT`）round-robin 走 `Replicas`。
- 副本为空时所有请求回落主库；`MultiSourceConfig` 与本配置**完全等价**（仅别名），当前统一走同一套路由。
- 事务内（`db.Transaction`）自动回落主库，避免读副本造成的不一致。
- 路由选择内部加锁（`sync.Mutex`），并发安全。
- **主库只开一个连接池**：`ReadWrite.Primary` 与 `Config.Driver` / `DSN` 同源时（最常见写法 —— 只配副本），
  框架复用同一个池，`db.SQL()` 拿到的就是路由实际在用的主库池，`Stats()` / 运行期 `SetMaxOpenConns` /
  `Ping` 看到的都是真实流量。`Primary` 指向另一个数据源时以它为准（事务也开在它上面，不会出现
  「事务在主库 A、查询在主库 B」）。
- **连接池参数对每个池都生效**：`MaxOpenConns` / `MaxIdleConns` / `ConnMaxLifetime` / `ConnMaxIdleTime`
  会应用到主库与每个副本；退出前用 `db.Close()` 一次性关掉所有池。
- **判定细节**：判定前会剥掉 SQL 开头的注释（`/* */`、`--`、MySQL 的 `#`），所以
  `/* trace-id */ UPDATE ...` 这类带前导注释的写语句不会被误判成读。悲观锁读
  （`FOR UPDATE` 等）走主库。
- **CTE（`WITH ...`）单独按词法判定**：前缀永远是 `WITH`，分不出只读还是「CTE + 写」，
  因此对整条语句做一次词法扫描 —— 跳过字符串字面量、引号标识符与注释、按**词**比对写关键字，
  任一处命中即判写；**只有纯粹不包含写关键字的 CTE 才走副本**。所以
  `WITH x AS (SELECT insert_count FROM t) SELECT ...`（`insert_count` 是标识符）与
  `WITH x AS (SELECT ... WHERE name = 'UPDATE') SELECT ...`（`UPDATE` 在字符串里）
  都仍判为读；而 PG 的 `WITH m AS (DELETE ... RETURNING *) INSERT ...`（写在 CTE 内部、
  主句仍是 `SELECT`）正确判为写。字符串 / 注释未闭合等无法可靠判定的情况，一律保守判写。

---

## AutoMigrate（数据库迁移）

`AutoMigrate` 让表结构与 Go 结构体保持一致，**幂等、可重复执行**，策略是「**只增不减**」：

1. 表不存在 → `CREATE TABLE IF NOT EXISTS` 建出全部列；
2. 表已存在 → 先读一遍已有列（PG / MySQL 查 `information_schema.columns`，SQLite 查 `pragma_table_info`），**只补缺失的列**（`ALTER TABLE ADD COLUMN`）；
3. 最后补二级索引（必定排在补列之后 —— 缺的列若带 `,index`，先建索引会撞「列不存在」）。

建索引语句按方言分派 —— PG / SQLite 用 `CREATE INDEX IF NOT EXISTS`，MySQL（含 8.x）不支持该子句（那是 MariaDB 扩展，带上会 `Error 1064`），故生成朴素 `CREATE INDEX`，幂等性由执行时忽略「索引已存在」错误兜住。它直接读结构体的 `db` tag，**不扩展 `Dialect` 接口**（用方言类型 switch 生成 DDL），三方言（PG / MySQL / SQLite）都能正确产出对应语法。

```go
type Product struct {
    Id        int64           `db:"id,pk,autoincrement"`
    SKU       string          `db:"sku,unique"`              // 单列唯一索引
    OrgID     int64           `db:"org_id,unique:user_id"`   // 复合唯一 (org_id, user_id)
    UserID    int64           `db:"user_id"`
    Name      string          `db:"name,index"`              // 普通二级索引
    TenantID  int64           `db:"tenant_id,index:org_id"`  // 复合索引 (tenant_id, org_id)
    Meta      map[string]any  `db:"meta,json"`               // JSON 列
    Embedding []float32       `db:"embedding,vector(1536)"` // 向量列（带维度）
}

ctx := context.Background()
// 幂等：表/索引用 IF NOT EXISTS，重复执行安全（不删列、不重建）
if err := db.AutoMigrate(ctx, &Product{}, &User{}, &Order{}); err != nil {
    panic(err)
}
```

- **向量列**：`db:"embedding,vector(1536)"` → PG 生成 `embedding vector(1536)`；MySQL 生成 `embedding VECTOR(1536)`；SQLite 无原生向量类型，退化为 `TEXT`（仍保留数据，检索请换 PG / MySQL）。
- **JSON 列**：PG → `JSONB`，MySQL → `JSON`，SQLite → `TEXT`。
- **主键 + 自增**：PG `BIGSERIAL PRIMARY KEY`；MySQL `BIGINT AUTO_INCREMENT PRIMARY KEY`；SQLite `INTEGER PRIMARY KEY AUTOINCREMENT`。
- **索引**：单列 `,unique` 生成唯一约束（内联 `UNIQUE`）/ `,index` 生成普通二级索引；**复合**用 `,unique:列A+列B` / `,index:列A+列B`——完整列序 = 本列 + 成员列表（成员用 `+` 连接，因为 tag 按逗号切分），生成 `CREATE (UNIQUE) INDEX`。成员列拼错、成员重复、同时声明单列与复合形态，都在**模型解析期直接 panic**（不等到数据库才报 `column does not exist`）。索引名确定性生成（`idx_<表>_<列1>_<列2>…`），幂等依赖「同名即已存在」判定。列类型未显式声明维度时向量默认 1536。

**类型漂移检测（`Config.StrictTypeCheck`，默认关闭）**：

框架只补列不改列——已有列被人工 `ALTER` 过类型、或建表没走 AutoMigrate，与模型声明不一致时框架原本毫无感知（列还在，读写照样走，坑留到运行期：int64 写进 int 列截断等）。开启后 AutoMigrate 每次执行前比对「模型期望的列类型」与「数据库实际声明类型」，不一致**显式报错并列出全部漂移列**：

```go
db, _ := orm.Open(orm.Config{Driver: "postgres", DSN: dsn, StrictTypeCheck: true})
```

比对按语义类别归一（`TEXT` 与 `VARCHAR`、`BIGSERIAL` 与 `bigint` 同类不算漂移），`vector(N)` 额外比对维度（PG 用 `format_type` 还原带参类型；SQLite 落 `TEXT` 无维度可查，只做类别比对）。认不出的类型跳过比对——误报比漏报更伤迁移主路径。默认关闭：库里存在手工建的「类型不同但兼容」的列时会不会误报，由调用方决定。

**补列时的两条硬边界（都会返回错误，不会静默放过）**：

- **主键 / 自增列缺失 → 报错**：在已有表上补主键要给存量行凭空造唯一值，SQLite 的 `ADD COLUMN` 更是明确不接受 `PRIMARY KEY` / `AUTOINCREMENT`。请手工迁移或重建表。
- **`,unique` 列补齐时建的是 `CREATE UNIQUE INDEX` 而不是内联 `UNIQUE` 约束**：SQLite 的 `ADD COLUMN` 同样不接受 `UNIQUE` 修饰。唯一性保证等价，但报错文案与 `ON CONFLICT` 的目标名与内联约束不同。

> 当前 AutoMigrate **不会删除结构体里已移除的列**、**也不会修改已有列的类型 / 长度**（保守策略，避免误删数据）。需要改列类型 / 重命名 / 删列请用下方 `PlanMigrate / ApplyMigrate`（带破坏性门禁与逐条 SQL 的迁移计划）；数据回填等有状态演进用 `Migrate` 版本化迁移。开启 `Config.StrictTypeCheck` 后至少会把类型漂移**显式报出来**（见上文「类型漂移检测」），报错不会自动 ALTER。
>
> 另注：读取表结构的元数据查询**走主库**（读写分离下不会发到副本）——副本的 DDL 可能滞后于主库，在副本上看列会得出与真实结构相反的结论。自实现方言若不声明 `DialectKinder`、也不是内置三方言，框架无从知道它的系统表长什么样，会退化为「仅建表」。

### 迁移计划（PlanMigrate / ApplyMigrate）：改类型 / 重命名 / 删列

`AutoMigrate` 刻意「只增不减」。模型演进需要**改列类型、列重命名或删列**时，先用 `PlanMigrate` 看差异（只读、返回将执行的 SQL），确认后用 `ApplyMigrate` 按序执行（单个事务）：

```go
opts := orm.MigrateOptions{
    // 重命名无法从模型推断，必须显式声明；不声明时旧列会被当多余列删掉、新列当缺失列补出，旧数据就丢了
    Renames: []orm.ColumnRename{{Table: "users", From: "name", To: "full_name"}},
}
ops, err := orm.PlanMigrate(ctx, db, opts, &User{}) // 只读：只发系统表自省查询，返回 []orm.SchemaOp
if err != nil {
    panic(err)
}
for _, op := range ops {
    fmt.Println(op.Kind, op.Table, op.Column, op.Destructive, op.SQL)
}

// 计划含破坏性操作（删列、SQLite 重建表）时，未设置 AllowDestructive 会拒绝执行任何 DDL
ops, err = orm.ApplyMigrate(ctx, db, orm.MigrateOptions{
    Renames:          opts.Renames,
    AllowDestructive: true, // 确认允许丢失数据后打开
}, &User{})
```

- **操作顺序固定**：建表 → 重命名 → 删列 → 补列 → 改类型 → 补索引；`SchemaOp{Kind, Table, Column, From, To, Detail, SQL, Destructive}`，`Kind` 取值 `create_table / rename_column / drop_column / add_column / alter_column_type / rebuild_table / create_index`。
- **破坏性门禁**：计划里只要有一条 `Destructive` 操作（`drop_column`、SQLite 的 `rebuild_table`），`ApplyMigrate` 默认**一条 DDL 都不执行**，返回计划与列出危险操作的错误。
- **重命名幂等**：`ColumnRename.Table` 是含前缀的物理表名（大小写不敏感）；表不存在、或目标列已在库中（重命名已应用）时自动跳过，同一份 opts 可在每次启动反复调用。
- **方言差异**：PG `ALTER TABLE ... RENAME COLUMN` / `ALTER COLUMN ... TYPE ... USING col::T`；MySQL `RENAME COLUMN` / `MODIFY COLUMN`（保留可空性、默认值、自增、排序规则与 `ON UPDATE`）；SQLite 没有 `ALTER COLUMN`，删列与改类型合并为一条 `rebuild_table`（建临时表 → 复制数据 → 删旧表 → 改名 → 重建模型声明的索引，新增列取默认值或 NULL）。
- **边界**：索引只增不删（与 AutoMigrate 同口径）；重命名后旧索引名不会自动跟随；PG / SQLite 失败整体回滚，MySQL 的 DDL 隐式提交（失败后需人工核对）；自定义方言未实现 `DialectKinder` 时返回包装 `ErrNotSupported` 的错误。
- **pgx 驱动的预编译语句缓存**：表结构变更（`ApplyMigrate` / 原生 DDL）后，同一连接池上已缓存过的同一条 `SELECT *` 首次执行会报 `cached plan must not change result type`（pgx 借此把失效语句移出缓存），重试一次即成功；不想处理可在 DSN 加 `default_query_exec_mode=exec`，或迁移后重建连接池。`lib/pq` 无此缓存。

### 版本化迁移（Migrate / AppliedMigrations）

数据回填、约束调整等无法从模型推导的**有状态演进**，用带版本号的迁移脚本：

```go
migrations := []orm.Migration{
    {Version: "20261222_01_add_email", Name: "加 email 列", Up: []string{
        "ALTER TABLE \"users\" ADD COLUMN \"email\" TEXT",
    }},
    {Version: "20261222_02_backfill_email", Name: "回填 email", UpFunc: func(ctx context.Context, tx *orm.DB) error {
        _, err := orm.RawExec(ctx, tx, "UPDATE users SET email = ? WHERE email IS NULL", "noreply@example.com")
        return err
    }},
}
err := orm.Migrate(ctx, db, migrations...)
applied, err := orm.AppliedMigrations(ctx, db) // 按 Version 升序的 []orm.AppliedMigration{Version, Name, AppliedAt}
```

- 按传入顺序依次执行（不按 Version 排序，调用方自己排好）；已应用的 Version 自动跳过 —— 幂等来自历史表 `orm_schema_migrations`（`orm.MigrationTable`），不依赖 DDL 的 `IF NOT EXISTS`。
- 每条迁移在**独立事务**中执行：`Up` 语句 → `UpFunc` → 写历史记录（`applied_at` 以 RFC3339Nano 文本存储）；任一步失败整体回滚且不记入历史、后续版本不再执行，修复后重跑从失败那条继续。
- 参数校验：Version 非空且不重复、`Up` 与 `UpFunc` 至少提供一个，否则返回 `ErrInvalidArgument` 且不触库；空迁移列表直接返回 nil。
- **注意**：MySQL 的 DDL 隐式提交（无法回滚），含 DDL 的迁移在 MySQL 上失败时可能已留下部分变更；并发执行不加锁，多实例部署请用分布式锁或单实例执行。

## 表结构自省（TableExists / ColumnExists / DescribeTable）

AutoMigrate 之外的「治理」侧能力：插件式脚本、动态建表、迁移检查、导出 / 审计前的结构核对。

```go
// 表是否存在（可带 schema. 前缀，口径与 AutoMigrate 一致）
ok, err := orm.TableExists(ctx, db, "users")

// 列是否存在（大小写不敏感，与 AutoMigrate 的列名归一同一口径）
ok, err = orm.ColumnExists(ctx, db, "users", "Created_At")

// 全部列元信息，顺序即建列顺序
cols, err := orm.DescribeTable(ctx, db, "users")
for _, c := range cols {
    fmt.Printf("%s %s nullable=%v pk=%v autoinc=%v default=%v\n",
        c.Name, c.DataType, c.Nullable, c.PrimaryKey, c.AutoIncrement, c.Default)
}
// → id bigint nullable=false pk=true autoinc=true
```

`ColumnMeta` 的字段取自数据库系统表的原样文本：`DataType` 是方言自己的类型名（PG 的 `bigint` / MySQL 的 `varchar` / SQLite 的声明类型）；`Default` 是默认值表达式（无默认值为 `nil`）。三方言（PG 走 `information_schema`，MySQL 走 `information_schema`，SQLite 走 `pragma_table_info`）统一由框架翻译，调用方无需写任何方言分支。

> 元数据查询一律**走主库**（同 AutoMigrate 的理由：副本 DDL 可能滞后）。
> 方言不支持自省（未声明 `DialectKinder` 且非内置三方言）时返回**错误**而不是 `false` ——
> 「不知道」伪装成「不存在」会让调用方据此重复建表。

---

## 关联预加载（Preload）

`Preload` 一次性批量加载父子 / 主从关联，**避免逐对象查询造成的 N+1 问题**。支持三类关系：

| 关系 | 父字段形态 | 默认外键列 | 含义 |
|---|---|---|---|
| `has_many` | 切片 `[]Child` | `<父类型名>_id`（如 `User` → `user_id`） | 子表持有指向父主键的外键 |
| `has_one` | 结构体 / 指针 | 同上 | 同 has_many，每个父最多一个 |
| `belongs_to` | 结构体 / 指针 | `<子类型名>_id`（如 `Account` → `account_id`） | 父表上持有指向子表主键的外键 |

```go
type User struct {
    Id       int64      `db:"id,pk,autoincrement"`
    Name     string     `db:"name"`
    Articles []Article  `db:"-" orm:"has_many"`          // 子表含 user_id 列
    Profile  *Profile   `db:"-" orm:"has_one;fk:user_id"` // 显式指定外键列
}
func (User) TableName() string { return "users" }

type Article struct {
    Id     int64  `db:"id,pk,autoincrement"`
    Title  string `db:"title"`
    UserId int64  `db:"user_id"`
}
func (Article) TableName() string { return "articles" }

// 批量预加载：一次性把 users 的 Articles / Profile 都挂好
users := []User{{Id: 1}, {Id: 2}}
if err := orm.Preload(ctx, db, &users, "Articles", "Profile"); err != nil {
    panic(err)
}

// 单对象版本
u := &User{Id: 1}
if err := orm.PreloadOne(ctx, db, u, "Articles"); err != nil {
    panic(err)
}
```

`belongs_to` 示例（父表持有外键，指向子表主键）：

```go
type Comment struct {
    Id     int64  `db:"id,pk,autoincrement"`
    Body   string `db:"body"`
    UserId int64  `db:"user_id"`
    Author *User  `db:"-" orm:"belongs_to;fk:user_id"` // 指向 User 主键
}
func (Comment) TableName() string { return "comments" }

comments := []Comment{{Id: 10, UserId: 1}, {Id: 11, UserId: 2}}
orm.Preload(ctx, db, &comments, "Author") // 每个 Comment.Author 被填充
```

约定与注意：

- ⚠️ **关联字段务必用 `db:"-"` 标记**，否则会同时参与 CRUD 而报错。
- 外键列默认 `<类型名>_id`（如 `User` → `user_id`、`Account` → `account_id`）；与默认不符时用 `orm:"has_many;fk:user_id"` / `orm:"belongs_to;fk:xxx"` 覆盖。
- 子查询**同样应用软删除过滤**，不会加载已逻辑删除的子对象。
- `Preload` / `PreloadOne` 在 `Repo[T]` 上同名透传（`repo.Preload(ctx, &list, "Articles")`）。

---

## Distinct 去重查询

`Distinct()` 在 `SELECT` 后追加 `DISTINCT`，常用于「按某列去重后统计 / 列举取值」：

```go
cityCol := orm.Col[User](func(u *User) *string { return &u.City })

// SELECT DISTINCT city FROM users WHERE age > ?
cities, err := orm.SelectList(ctx, db,
    orm.NewQuery[User]().Distinct().Select("city").Gt(ageCol, 18),
)
```

`Distinct()` 与 `Select` / `Eq` / `OrderBy` / `Limit` / `Page` 等链式条件完全兼容，顺序随意。

> **不能与按距离排序同时使用。** `Distinct()` + `Nearest` / `NearestBy` 在 `SelectList` /
> `Count` / `Page` / 聚合上**一律 panic**：距离列每行都不同，加上它 `DISTINCT` 会静默失效；
> 不追加距离列，`SELECT DISTINCT` 的 `ORDER BY` 又非法（PG 一律拒绝、MySQL 在排序列不在投影里
> 拒绝、SQLite 接受 —— 跨方言口径无法统一）。需要「去重 + 近邻」请分两步：先用 `GroupBy`
> 或业务键去重，再对结果单独做向量检索。
>
> **只做阈值过滤的 `WithinDistance` 可以用**：它不排序、不投影 `dist`，
> `SELECT DISTINCT * FROM t WHERE 距离 < ?` 在三方言上都合法，「邻域内去重后有多少条」照常能算。

> `Select(cols ...string)` 只接受**列名**（会按方言加引号）。要投影 `SUM(col)`、`COUNT(*)` 这类**聚合表达式**，
> 请用专用的 `SelectSum` / `SelectCount` 等构造器（见「分组聚合（GroupBy / Having）」），或走 `RawQuery`。
> 把表达式塞进 `Select` 会被当成标识符加引号：PostgreSQL 下报「列不存在」，SQLite 下更隐蔽 ——
> `SELECT "COUNT(*)"` 被视为字符串常量，**静默返回字面量而不是计数**。

---

## 安全与防注入

`gobreath-orm` 在三层都做了处理：

1. **值永远参数化**：所有条件值走占位符（`$N` / `?`），绝不字符串拼接。
2. **列名白名单**：列名只从结构体 `db` tag 解析得到，无法构造出 tag 里不存在的列，旁路注入无效。
3. **表名白名单 + 引号转义**：表名无法用占位符绑定，框架用正则校验「字母/数字/下划线、不以数字开头」，再做方言引号（如 `"` / `` ` ``）转义。查询构造路径上的非法表名直接 panic（属编程期错误，不会生成恶意 SQL）；自省 API（`TableExists` / `ColumnExists` / `DescribeTable`）的表名来自调用方入参，属运行时输入，非法时返回 `ErrInvalidArgument` 而不是 panic。

---

## 支持数据库

| 数据库 | `Open` 驱动名 | 默认方言 | 备注 |
|---|---|---|---|
| Postgres | `postgres` / `pgx` | Postgres | 默认；支持 jsonb、向量 `<->`（pgvector） |
| MySQL | `mysql` | MySQL | 支持 `JSON_CONTAINS`；向量类型 `VECTOR(N)` 社区版可建可存（**驱动须 ≥ `go-sql-driver/mysql` v1.9.0**，否则读列报 `unknown field type 242`），但向量检索函数 `VECTOR_DISTANCE` 与向量索引仅 HeatWave on OCI / MySQL AI 提供（社区版查询会报函数不存在），详见 [VECTOR.md §6/§7](VECTOR.md) |
| SQLite | `sqlite` / `sqlite3` | SQLite | 支持 `json_extract`；无 `json_contains` 函数，`JsonContains` 由方言展开为 `json_each` 等价语义；无原生向量类型 |

新增方言只需实现 `Dialect` 接口（`QuoteIdent` / `Placeholder` / `JsonPath` / `JsonContains` / `VectorDistance` / `VectorBind` / `UpsertSuffix` / `SupportsLastInsertID` / `InsertReturning`）并在 `dialectForDriver` 注册。另有 `upsertReturningDialect` / `upsertPKCapturingDialect` 两个**可选**接口（用类型断言探测）用于 `Upsert` 后回填自增主键 —— 不实现它们不会报错，只是不回填。

---

## 测试与 CI

- **单元测试**：根模块 `go test ./...`。仓库内置一个零依赖的纯 Go mock 驱动，断言生成的 SQL 形状与扫描行为；并可用 `go test -run "^$" -bench BenchmarkScanList -benchmem` 度量**纯 ORM 层**开销（不经数据库引擎，`B/op` 与 `allocs/op` 逐字节可复现）。
- **真库集成测试**：[`integration/`](integration/README.md) 是独立子模块（驱动由它导入，根模块保持零依赖），在 SQLite / PostgreSQL(pgvector) / MySQL 上跑同一套用例。mock 验不出的东西 —— 驱动返回类型、方言语法是否真的合法、主键回填的两条路径、事务与锁的真实行为 —— 都在这里覆盖。本地 `docker compose up -d` 起库，CI 里是独立 job（数据库不可用时自动退化为只跑 SQLite）。
- **横向性能基准**：[`bench/`](bench/README.md) 也是独立子模块，用同一张表 / 同一份数据 / 语义相同的 SQL 对照 `database/sql`、GORM 与本库。里面有两层价值：`TestResultParity` / `TestSQLParity` 断言三层**在做同一件事**（进 CI），以及 5 个单表场景 + 分批大小的实测数据（不进 CI —— 共享 runner 的 CPU 噪声会让 ns/op 失去意义；本机单次抖动也可达 ±40%，所以结论一律以 `B/op` / `allocs/op` 为准）。测出来的东西反过来指导实现 —— 「`ListPage` 的行映射偏贵」正是那里读出来的，改完后 50 行列表的分配从 123.6 KB 降到 63.8 KB（详情与读数注意事项见该 README）。

---

## 路线图（Phase 2+）

- ✅ `RawQuery` 体验增强 —— 已落地：`IN` 占位符批量展开（slice → `(?, ?, ...)`，空切片改写为恒假 / 恒真谓词）与 `map[string]any` 结果集
- ✅ 流式遍历大表 —— 已在 v0.1.14 通过 `QueryIter`（单游标 `iter.Seq2`）落地；`RawQuery` 侧的 `RawIter` 已基于同一套 `rowScanner` 补齐
- ✅ 钩子（`BeforeCreate / AfterUpdate` 等实体级回调）—— 已通过六个可选钩子接口落地，与 SQL 生命周期级 `Hook` 互补共存
- ✅ 聚合结果的分组映射 —— 已在 v0.1.13 通过 `SelectSum` / `SelectCount` 聚合投影 + `Aggregate[DTO]` 落地（`SelectCol` 补上了类型安全的列选择；`Select(cols ...string)` 的字符串形式保留兼容）
- ✅ 关联预加载 / 关联映射（relation preload / association mapping）—— 已在 v0.1.7 通过 `Preload` / `PreloadOne` 落地
- ✅ 数据库迁移（migration）—— 已在 v0.1.7 通过 `AutoMigrate` 落地（建表 + 补列 + 二级索引）；改类型 / 重命名 / 删列由 `PlanMigrate / ApplyMigrate`、有状态演进由版本化 `Migrate` 承担

---

## License

MIT
