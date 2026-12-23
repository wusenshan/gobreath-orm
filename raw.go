package orm

import (
	"context"
	"database/sql"
	"fmt"
	"iter"
	"reflect"
	"strings"
	"time"
)

// RawQuery 执行任意原生 SQL（JOIN、子查询、报表、方言专属语法均可），
// 并把结果集自动扫描为 []T。复杂查询的兜底出口，定位对标 MyBatis-Plus 交给 XML 的那部分。
//
// T 既可以是表结构体，也可以是任意"视图结构体"（DTO）或 map：
//   - 字段无 db tag 时，列名按字段名的 snake_case 匹配（UserName → user_name）；
//   - 结果集中未匹配的列直接忽略，DTO 只需声明关心的列；
//   - SQL 里写了别名（AS xxx）时，别名即返回列名，按 snake_case 命名即可命中字段；
//   - T 为 map[string]any 时按「列名 → 值」逐行返回（NULL 为 nil，[]byte 统一转 string；
//     结果集有重名列会直接报错，因为同名键会互相覆盖）；
//   - T 为标量类型（int64 / string / time.Time 等）时按单列扫描。
//
// 参数只走占位符绑定，不拼接；SQL 日志 / 慢查询与普通 CRUD 走同一管线；
// 传入事务内的 *DB 即在事务中执行。
//
// 切片参数会自动展开为占位符列表，省去手拼 `IN (?, ?, ?)`：
//
//	users, err := orm.RawQuery[User](ctx, db,
//		`SELECT * FROM users WHERE id IN (?) AND status = ?`, ids, 1)
//
// 规则见 expandRawArgs：空切片仅可用于 IN 列表占位符（改写为恒假 / 恒真谓词，
// IN 恒假、NOT IN 恒真），其它位置报 ErrInvalidArgument；[]byte 与
// driver.Valuer 不当切片；`?`（MySQL/SQLite）与 `$n`（PG）占位符都支持；
// 字符串字面量 / 注释 / 引号标识符里的占位符不会误展开。
func RawQuery[T any](ctx context.Context, db *DB, query string, args ...any) ([]T, error) {
	kind, err := classifyRawTarget[T]()
	if err != nil {
		return nil, err
	}
	query, args, err = expandRawArgs(db, query, args)
	if err != nil {
		return nil, err
	}
	rows, err := db.queryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sc, err := newRawScanner[T](rows, kind)
	if err != nil {
		return nil, err
	}
	var out []T
	for rows.Next() {
		var t T
		if err := sc.scanInto(rows, &t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RawOne 同 RawQuery，但只取首行；无结果时返回 ErrNotFound。
// T 为标量类型时可直接查 COUNT(*) / MAX(x) 等：
//
//	n, err := orm.RawOne[int64](ctx, db, "SELECT COUNT(*) FROM users WHERE age > ?", 18)
func RawOne[T any](ctx context.Context, db *DB, query string, args ...any) (T, error) {
	var zero T
	kind, err := classifyRawTarget[T]()
	if err != nil {
		return zero, err
	}
	query, args, err = expandRawArgs(db, query, args)
	if err != nil {
		return zero, err
	}
	rows, err := db.queryContext(ctx, query, args...)
	if err != nil {
		return zero, err
	}
	defer rows.Close()
	if !rows.Next() {
		if e := rows.Err(); e != nil {
			return zero, e
		}
		return zero, ErrNotFound
	}
	sc, err := newRawScanner[T](rows, kind)
	if err != nil {
		return zero, err
	}
	var t T
	if err := sc.scanInto(rows, &t); err != nil {
		return zero, err
	}
	return t, nil
}

// RawExec 执行原生增删改 / DDL（CREATE INDEX、TRUNCATE、批量 UPDATE ... JOIN 等），
// 返回 sql.Result。参数同样只走绑定；切片参数与 RawQuery 一样自动展开
// （例如 `UPDATE users SET status = ? WHERE id IN (?)`）。
func RawExec(ctx context.Context, db *DB, query string, args ...any) (sql.Result, error) {
	query, args, err := expandRawArgs(db, query, args)
	if err != nil {
		return nil, err
	}
	return db.execContext(ctx, query, args...)
}

// RawIter 是原生 SQL 的流式游标版本：逐行产出（*T, nil），面向大结果集 / ETL
// 等「不想把全量行拉进内存」的场景。扫描规则与 RawQuery 完全一致（表结构体 / DTO /
// map[string]any / 标量），切片参数同样自动展开。
//
//	for u, err := range orm.RawIter[User](ctx, db, `SELECT * FROM users WHERE id IN (?)`, ids) {
//	    if err != nil {
//	        return err
//	    }
//	    process(u)
//	}
//
// 语义与 QueryIter 对齐：出错时产出（nil, err）一次后终止；空结果集零行零错；
// 提前 break 立即关闭游标归还连接；游标占用连接的代价与方言隔离说明见 QueryIter。
func RawIter[T any](ctx context.Context, db *DB, query string, args ...any) iter.Seq2[*T, error] {
	return func(yield func(*T, error) bool) {
		kind, err := classifyRawTarget[T]()
		if err != nil {
			yield(nil, err)
			return
		}
		query, args, err := expandRawArgs(db, query, args)
		if err != nil {
			yield(nil, err)
			return
		}
		rows, err := db.queryContext(ctx, query, args...)
		if err != nil {
			yield(nil, err)
			return
		}
		defer rows.Close()
		sc, err := newRawScanner[T](rows, kind)
		if err != nil {
			yield(nil, err)
			return
		}
		for rows.Next() {
			var t T
			if err := sc.scanInto(rows, &t); err != nil {
				yield(nil, err)
				return
			}
			if !yield(&t, nil) {
				return
			}
		}
		if err := rows.Err(); err != nil {
			yield(nil, err)
		}
	}
}

// ---- 原生 SQL 结果扫描 ----

var (
	rawTimeType = reflect.TypeOf(time.Time{})
	rawAnyType  = reflect.TypeOf((*any)(nil)).Elem()
)

// rawTargetKind 是原生 SQL 结果目标 T 的扫描路径分类。
type rawTargetKind int

const (
	rawTargetScalar rawTargetKind = iota // 标量 / time.Time / 指针：交给 database/sql 的 rows.Scan
	rawTargetStruct                      // 表结构体或 DTO：复用行扫描器（列名映射与重名列守卫）
	rawTargetMap                         // map[string]any：列名到值的映射
)

// classifyRawTarget 判定 T 的扫描路径。
// map 只接受 map[string]any —— 其他 map 类型（值类型各异的转换规则、NULL 语义）
// 没有明确约定，显式拒绝比给出半吊子转换更安全；错误在查询前就暴露，空结果集也不例外。
func classifyRawTarget[T any]() (rawTargetKind, error) {
	typ := reflect.TypeOf((*T)(nil)).Elem()
	if typ.Kind() == reflect.Ptr {
		// 指针目标维持历史行为（走 database/sql 标量 Scan，不支持的形态由驱动报错）。
		return rawTargetScalar, nil
	}
	if typ.Kind() == reflect.Struct && typ != rawTimeType {
		return rawTargetStruct, nil
	}
	if typ.Kind() == reflect.Map {
		if typ.Key().Kind() == reflect.String && typ.Elem() == rawAnyType {
			return rawTargetMap, nil
		}
		return rawTargetScalar, fmt.Errorf("orm: map 结果集仅支持 map[string]any，实际为 %s：%w", typ, ErrInvalidArgument)
	}
	return rawTargetScalar, nil
}

// rawRowScanner 是三类结果目标的统一扫描接口（*rowScanner 天然满足）。
type rawRowScanner interface {
	scanInto(rows *sql.Rows, dest any) error
}

// rawScalarScanner 标量路径：直接把行扫描进 &t。
type rawScalarScanner struct{}

func (rawScalarScanner) scanInto(rows *sql.Rows, dest any) error { return rows.Scan(dest) }

// newRawScanner 按目标分类构造扫描器：结构体/DTO 复用 rowScanner（与 SelectList 同一套
// 列映射计划与重名列守卫），map 走 rawMapScanner，标量直接 rows.Scan。
func newRawScanner[T any](rows *sql.Rows, kind rawTargetKind) (rawRowScanner, error) {
	switch kind {
	case rawTargetStruct:
		return newRowScanner(rows, (*T)(nil))
	case rawTargetMap:
		return newRawMapScanner(rows)
	default:
		return rawScalarScanner{}, nil
	}
}

// rawMapScanner 把结果集逐行写入 map[string]any，复用扫描缓冲（每查询构造一次）。
type rawMapScanner struct {
	cols []string
	vals []any
	ptrs []any
}

func newRawMapScanner(rows *sql.Rows) (*rawMapScanner, error) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	// 重名列直接报错：map 里同名键只能留一个，后一列会静默覆盖前一列
	// （多表 JOIN 后 SELECT * 时两表都有 id，留下哪一个完全取决于列顺序）。
	if dup := dupRawColumns(cols); len(dup) > 0 {
		return nil, fmt.Errorf("orm: 结果集中列名 %s 重复出现，无法写入 map[string]any（同名键会互相覆盖）："+
			"请用 AS 起唯一别名", "`"+strings.Join(dup, "`, `")+"`")
	}
	s := &rawMapScanner{cols: cols, vals: make([]any, len(cols)), ptrs: make([]any, len(cols))}
	for i := range s.vals {
		s.ptrs[i] = &s.vals[i]
	}
	return s, nil
}

func (s *rawMapScanner) scanInto(rows *sql.Rows, dest any) error {
	if err := rows.Scan(s.ptrs...); err != nil {
		return err
	}
	mv := reflect.ValueOf(dest).Elem()
	if mv.IsNil() {
		mv.Set(reflect.MakeMap(mv.Type()))
	}
	for i, c := range s.cols {
		v := s.vals[i]
		// 驱动差异归一：lib/pq 把文本/数值交给 []byte，pgx 给 string。
		// map 里统一成 string，否则同一句 SQL 在两条 PG 驱动下值形态不同。
		if b, ok := v.([]byte); ok {
			v = string(b)
		}
		slot := reflect.New(rawAnyType).Elem()
		if v != nil {
			slot.Set(reflect.ValueOf(v))
		}
		mv.SetMapIndex(reflect.ValueOf(c), slot)
	}
	return nil
}

// dupRawColumns 返回结果集中重复出现的列名（按首次重复的顺序去重）。
func dupRawColumns(cols []string) []string {
	seen := make(map[string]struct{}, len(cols))
	reported := make(map[string]struct{})
	var dup []string
	for _, c := range cols {
		if _, ok := seen[c]; ok {
			if _, done := reported[c]; !done {
				dup = append(dup, c)
				reported[c] = struct{}{}
			}
			continue
		}
		seen[c] = struct{}{}
	}
	return dup
}
