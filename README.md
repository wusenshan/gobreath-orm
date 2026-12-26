# gobreath-orm

[![Go Reference](https://pkg.go.dev/badge/github.com/wusenshan/gobreath-orm.svg)](https://pkg.go.dev/github.com/wusenshan/gobreath-orm)
[![Go Report Card](https://goreportcard.com/badge/github.com/wusenshan/gobreath-orm)](https://goreportcard.com/report/github.com/wusenshan/gobreath-orm)
[![CI](https://github.com/wusenshan/gobreath-orm/actions/workflows/ci.yml/badge.svg)](https://github.com/wusenshan/gobreath-orm/actions/workflows/ci.yml)
[![codecov](https://codecov.io/gh/wusenshan/gobreath-orm/branch/main/graph/badge.svg)](https://codecov.io/gh/wusenshan/gobreath-orm)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
![Go](https://img.shields.io/badge/go-1.23%2B-00ADD8)

**English** | [简体中文](README.zh-CN.md)

### Type-safe SQL for Go — with vector search built in.

No column-name strings. No hand-written `pgvector` SQL. Postgres · MySQL · SQLite, one API.
Zero dependencies beyond the database driver.

```go
age := orm.Col[User](func(u *User) *int { return &u.Age })
name := orm.Col[User](func(u *User) *string { return &u.Name })

users, err := orm.SelectList(ctx, db,
	orm.NewQuery[User]().
		Ge(age, 18).
		OrderBy(name, false). // false = DESC
		Limit(10),
)
// → SELECT * FROM "users" WHERE "age" >= $1 ORDER BY "name" DESC LIMIT 10
```

---

## Two problems this library exists to solve

### 1. Column names are still strings

In most Go query builders, a typo in a column name is a **runtime** error — or worse, a silent
empty result set. Rename a field, and nothing tells you which of your 60 queries just broke.

```go
// before: the compiler has no idea "nmae" is wrong, and it fails at runtime
db.Where("nmae = ?", "alice")

// gobreath-orm: the column comes from the struct tag, through a typed closure
name := orm.Col[User](func(u *User) *string { return &u.Name })
q.Eq(name, "alice") // rename User.Name → the tag moves with it → every call site is checked again
```

`ormgen` can generate `UserCols.Name` so the call site is just `UserCols.Name.Eq("alice")`.
Code generation is **optional** — the closure form works out of the box.

### 2. RAG in Go means hand-writing `pgvector` SQL

If you want semantic search today, you write the placeholder yourself, serialize `[]float32`
into a `'[0.1,0.2,...]'` literal, scan 1536 floats back per row, and re-map them to your struct.
Then you discover MySQL and Postgres need completely different distance functions.

```go
// pgvector-go + raw SQL: your code, your problem
rows, err := db.Query(`SELECT id, title FROM docs ORDER BY embedding <=> $1 LIMIT 5`, vecLiteral)

// gobreath-orm: dialect dispatch, serialization and scanning are the framework's job
docs, err := orm.SelectList(ctx, db,
    orm.NewQuery[Doc]().NearestBy(embCol, vec, 5, orm.Cosine),
)
```

The `,vector` struct tag is all the schema you need — `[]float32` in, `[]float32` out,
`<=>` on Postgres and `VECTOR_DISTANCE(...)` on MySQL generated for you.

---

## How it compares

Honest version, because the choice matters more than the feature list.

| | gobreath-orm | GORM | ent | sqlc | pgvector-go |
|---|---|---|---|---|---|
| Column names compile-time checked | ✅ closures or `ormgen` | ❌ strings are idiomatic | ✅ generated predicates | ✅ generated from SQL | — |
| Code generation | **optional** | not needed | **required** (schema DSL) | **required** | not needed |
| Vector search built in | ✅ `NearestBy` / `WithinDistance` | ❌ raw SQL | ❌ raw SQL / community ext | ❌ you write it | ❌ (it *is* the driver type) |
| Schema definition | struct tags | struct tags | Go schema DSL | SQL DDL | — |
| Migrations | `AutoMigrate` + `PlanMigrate`/`ApplyMigrate` + versioned `Migrate` | `AutoMigrate` | Atlas integration | external tool | — |
| Query style | chainable, lambda conditions | chainable, string conditions | fluent generated | you write SQL | — |
| Maturity | v0.1.x, young | very mature | mature | mature | mature |

**When to pick this:** you want type-safe column references *without* adopting a code-generation
pipeline, and/or you need vector search in the same query API as your regular filters
(price < X **and** nearest to this embedding).

**When not to:** you need a battle-tested ORM with a huge ecosystem, association cascade writes,
or Stack Overflow answers for every error. GORM and ent are better at that today.

---

## 60-second quickstart

```bash
go get github.com/wusenshan/gobreath-orm
```

```go
package main

import (
	"context"

	orm "github.com/wusenshan/gobreath-orm"
	_ "modernc.org/sqlite"
)

type User struct {
	ID   int64  `db:"id,pk,autoincrement"`
	Name string `db:"name"`
	Age  int    `db:"age"`
}

func main() {
	ctx := context.Background()

	// User → "users" (snake_case + plural), no TableName() needed
	db, err := orm.Open(orm.Config{Driver: "sqlite", DSN: "file:demo.db"})
	if err != nil {
		panic(err)
	}
	if err := db.AutoMigrate(ctx, &User{}); err != nil {
		panic(err)
	}

	u := &User{Name: "Alice", Age: 28}
	if err := orm.Insert(ctx, db, u); err != nil { // u.ID is filled in automatically
		panic(err)
	}

	users, err := orm.SelectList(ctx, db, orm.NewQuery[User]())
	if err != nil {
		panic(err)
	}
	_ = users
}
```

Swap `Driver` / `DSN` for `mysql` or `postgres` and the rest of the code is unchanged.
Prefer a guided walkthrough? → [Beginner quickstart](README.quickstart.en.md).

---

## Vector search (the RAG case)

```go
type Doc struct {
	ID        int64     `db:"id,pk,autoincrement"`
	Title     string    `db:"title"`
	Embedding []float32 `db:"embedding,vector"` // ,vector → pgvector vector(N) / MySQL VECTOR(N)
}

embCol := orm.Col[Doc](func(d *Doc) *[]float32 { return &d.Embedding })

// cosine nearest neighbours — the default choice for semantic search
docs, err := orm.SelectList(ctx, db,
	orm.NewQuery[Doc]().NearestBy(embCol, vec, 5, orm.Cosine),
)

// distance threshold only: no ORDER BY, no dist column, pays no sorting cost
near := orm.SelectList(ctx, db, orm.NewQuery[Doc]().WithinDistance(embCol, vec, 0.3))
```

| Metric | Constant | Postgres | MySQL |
|---|---|---|---|
| Cosine | `orm.Cosine` | `<=>` | `COSINE` |
| Euclidean | `orm.L2` | `<->` | `EUCLIDEAN` |
| Inner product | `orm.InnerProduct` | `<#>` | `DOT` |
| Manhattan | `orm.L1` | `<+>` | — (Postgres only) |

Full guide, trade-offs and the go-live checklist → [VECTOR.en.md](VECTOR.en.md).

> ⚠️ **MySQL caveat, read before you build on it:** `VECTOR_DISTANCE()` and `VECTOR INDEX` exist
> only in **MySQL HeatWave on OCI / MySQL AI**. Community and standard commercial builds can create
> `VECTOR(N)` columns and store vectors, but distance queries fail with
> `FUNCTION VECTOR_DISTANCE does not exist`. Postgres + pgvector has no such restriction.

---

## What you get

<details>
<summary><b>Conditions, <code>Or</code> / nested parentheses and MyBatis-Plus style <code>If</code></b></summary>

```go
age := orm.Col[User](func(u *User) *int { return &u.Age })
name := orm.Col[User](func(u *User) *string { return &u.Name })

q := orm.NewQuery[User]().
	Ge(age, 18).
	If(keyword != "", func(x *orm.Query[User]) { // condition omitted entirely when empty
		x.Like(name, keyword)
	})

// Or() joins the next condition with OR — MyBatis-Plus .or() semantics, brackets added for you
q.Like(name, "ali").Or().Eq(age, 30)
// → WHERE ("name" LIKE $1 OR "age" = $2)

// Where(...) groups conditions in parentheses — arbitrary nesting, no codegen
orm.NewQuery[User]().Eq(age, 30).Where(func(w *orm.WhereGroup[User]) {
    w.Like(name, "a").Or().Eq(name, "b")
})
// → WHERE "age" = $1 AND ("name" LIKE $2 OR "name" = $3)
```
Operators: `Eq / Ne / Gt / Ge / Lt / Le / Like / NotLike / In / NotIn / Between / IsNull / IsNotNull` — all available on both `Query[T]` and `WhereGroup[T]`.
</details>

<details>
<summary><b>CRUD, batch, paging, aggregates</b></summary>

`Insert / BatchInsert / SelectById / SelectByIds / SelectList / SelectOne / QueryIter / Page /
Count / Exists / UpdateById / Save / Update / DeleteById / DeleteByIds / Delete`, plus
`Sum / Avg / Max / Min` (and typed `*Of` variants) and `Pluck`.

`BatchInsert` and all batch primary-key APIs (`SelectByIds`, `DeleteByIds`, `ForceDeleteByIds`,
`UpdateByIdsSets`, `SelectByKeys`, `DeleteByKeys`, `ForceDeleteByKeys`, `UpdateByKeysSets`) chunk
automatically based on the dialect's bind-parameter limit — you don't guess row counts.
</details>

<details>
<summary><b>Cross-table typed columns in JOINs (<code>ColAs</code>)</b></summary>

```go
uid := orm.ColAs[Order]("o", func(o *Order) *int64 { return &o.UserID })
amt := orm.TColAs[Order]("o", func(o *Order) *int64 { return &o.Amount })
q := orm.NewQuery[User]().Alias("u").
    LeftJoinAs("orders", "o", `"o"."user_id" = "u"."id"`).
    Eq(uid, 7).OrderBy(amt.ColExpr, false)
// → WHERE "o"."user_id" = $1 ORDER BY "o"."amount" DESC
```
Column names still come from the struct's `db` tag; only the alias is supplied by the caller.
Works in `WHERE`, `ORDER BY`, `GROUP BY`, `HAVING`, `SelectCol` and `PluckCol`. (`ON` remains raw
SQL — see the Joins section.)
</details>

<details>
<summary><b>SQL preview without touching the database</b></summary>

```go
sql, args := q.ToSQL()      // what will actually be sent
sql, args := orm.DryRun(db, q) // same, but with db-level prefix/config applied
```
Both are assertable in unit tests and reviewable by a DBA.
</details>

<details>
<summary><b>JOIN, Upsert, composite keys, partial update, optimistic lock</b></summary>

- `Join / LeftJoin / RightJoin` (+ `As` aliases), table names whitelisted, `u.name` projection.
- `Upsert / BatchUpsert` — `ON CONFLICT ... DO UPDATE` on Postgres/SQLite, `ON DUPLICATE KEY UPDATE` on MySQL; the conflict key defaults to all primary-key columns.
- Composite primary keys via multiple `,pk` columns: `SelectById` / `DeleteById` take one variadic value per key column, `SelectByKeys / DeleteByKeys / UpdateByKeySets / UpdateByKeysSets` work on key tuples.
- `Query.Set(col, val)` / `UpdatePartial` / `UpdateByIdSets` with `map[string]any` — never a full-table update.
- `db:"version,version"` → `WHERE version = ? ... SET version = version + 1`, conflict returns `ErrOptimisticLock`.
</details>

<details>
<summary><b>Transactions, hooks, read/write splitting</b></summary>

```go
err := db.Transaction(ctx, func(tx *orm.DB) error { /* ... */ return nil })

// Isolation / read-only, and nested transactions via SAVEPOINT:
err = db.TransactionWithOptions(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable},
    func(tx *orm.DB) error {
        return tx.Transaction(ctx, func(inner *orm.DB) error { /* error rolls back to savepoint only */ return nil })
    })

db = db.WithHooks(auditHook{})          // On(HookEvent) around every exec/query
db = db.WithRemoveListener(auditPrint)  // row-level snapshot of hard deletes
// or implement BeforeCreate / AfterCreate / BeforeUpdate / ... on the model itself — no registration
```
`Config.ReadWrite` routes writes to the primary and reads to replicas round-robin;
`SELECT ... FOR UPDATE` is detected and sent to the primary too.
</details>

<details>
<summary><b>Auditable hard delete (bypasses soft delete)</b></summary>

```go
rows, n, err := orm.Remove(ctx, db, &u1, &u2)             // by entity
rows, n, err := orm.RemoveQuery(ctx, db, q)               // by condition
rows, n, err := orm.RemoveSQL[User](ctx, db, selectSQL)   // by SELECT
```
It selects the rows first, then deletes by captured primary key — so what your listener/log sees
is exactly what was deleted. Guards (zero PK, no WHERE, LIMIT/OFFSET) fail before any SQL is sent.
</details>

<details>
<summary><b>JSON columns, migrations, Preload, Distinct, raw SQL</b></summary>

- `db:"meta,json"` — maps a struct/map field to a JSON column, with path queries and
  `JSON_CONTAINS` / `@>` containment across all three dialects.
- `db.AutoMigrate(ctx, &User{}, &Order{})` — idempotent create-table, missing-column `ADD COLUMN`,
  and secondary indexes; `vector(N)` / `json` / `unique` / `index` tags are understood.
- `orm.PlanMigrate` / `orm.ApplyMigrate` — reviewable migration plan (`[]SchemaOp` with the SQL it
  will run) for column type changes, renames (`MigrateOptions.Renames`), drops and adds; destructive
  ops are blocked unless `AllowDestructive` is set; SQLite handles type changes/drops via table rebuild.
- `orm.Migrate` / `orm.AppliedMigrations` — versioned migrations (`Up` SQL + optional `UpFunc`), one
  transaction per version, applied versions skipped, history in `orm_schema_migrations`.
- `orm.Preload(ctx, db, &users, "Articles")` — has_many / has_one / belongs_to in batched queries (no N+1).
- `Distinct()`, and raw escape hatches `RawQuery / RawOne / RawExec / RawIter` with struct / DTO /
  `map[string]any` / scalar scanning; slice arguments expand `IN (?)` → `IN (?, ?, ...)`, and
  `RawIter` streams large results without loading them into memory.
- Entity-level lifecycle hooks — implement any of `BeforeCreate / AfterCreate / BeforeUpdate /
  AfterUpdate / BeforeDelete / AfterDelete` on a model; `Before*` can mutate fields or veto with no
  SQL issued, `After*` runs after key / version write-back.
</details>

<details>
<summary><b>Injection safety by construction</b></summary>

Three layers: values are always bound as parameters; column names can only come from struct-tag
whitelists; table names are whitelisted and quoted. A column name is not a string you can
concatenate at the call site, so there is no place for user input to become SQL.
</details>

---

## Documentation

| | |
|---|---|
| 📘 **Full reference (English)** | [README_EN.md](README_EN.md) |
| 📗 **完整中文文档** | [README.zh-CN.md](README.zh-CN.md) |
| 🧑‍💻 **Beginner quickstart** | [English](README.quickstart.en.md) · [中文](README.quickstart.zh-CN.md) |
| 🧠 **Vector search / RAG guide** | [VECTOR.en.md](VECTOR.en.md) · [中文](VECTOR.md) |
| 📝 **Changelog** | [CHANGELOG.en.md](CHANGELOG.en.md) · [中文](CHANGELOG.md) |
| ⚡ **Benchmarks** | [bench/README.en.md](bench/README.en.md) |
| 🧪 **Integration tests (real databases)** | [integration/README.en.md](integration/README.en.md) |

---

## Requirements

- Go 1.23+
- Postgres (with `pgvector` for vector search) / MySQL 8+ (MySQL 9+ for `VECTOR`) / SQLite
- No runtime dependencies. `ormgen` (code generator, optional) is a separate binary.

## Known limitations

Being explicit is cheaper than you finding out at 2am:

- **v0.1.x** — the API is still moving. `OnlyColumns` changed signature in v0.1.16; breaking changes
  are listed in the [changelog](CHANGELOG.en.md) with migration notes.
- **MySQL vector search requires HeatWave on OCI or MySQL AI** (see the caveat above).
- **No association cascade writes.** `Preload` reads relations; it does not create/update/delete
  children for you the way GORM's `Association` does.
- **Entity hooks only fire for entity-based entries.** `Before*/After*` run on entity CRUD, batch
  entity writes, and key-based deletes; map-based partial updates, conditional bulk deletes,
  `Remove*`, and `Raw*` do not trigger them (use SQL-level `Hook` or `RemoveListener` there).
- **Migrations stay explicit about destructive changes.** `AutoMigrate` only creates tables, adds
  missing columns and indexes. Type changes, renames and drops go through `PlanMigrate` /
  `ApplyMigrate` and require setting `AllowDestructive` once a plan includes them; `Migrate` runs
  versioned scripts without locking, so use a single runner (or an external lock) with several
  instances. MySQL DDL commits implicitly, so a failed migration containing DDL may leave partial
  changes there.
- **Small ecosystem.** Fewer blog posts, fewer Stack Overflow answers. Issues on this repo are the
  fastest path.

## License

MIT — see [LICENSE](LICENSE).
