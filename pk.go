package orm

import (
	"fmt"
	"reflect"
	"strings"
)

// 复合主键的公共工具：取值、零值校验、WHERE 片段、元组校验。
//
// 约定：所有按主键操作的 SQL 条件都按 meta.pks 的**声明顺序**生成与绑定参数；
// 单列主键保持历史 SQL 形状（`"id" = ?` / `"id" IN (?, ?)`），复合主键用
// `"a" = ? AND "b" = ?` 或 `("a" = ? AND "b" = ?) OR ("a" = ? AND "b" = ?)`
// （OR-of-AND 三方言通用，不依赖行值 IN 的方言差异）。

// pkValuesFromEntity 按主键列声明顺序取出实体上各主键列的值（走 argFor 绑定口径）。
func pkValuesFromEntity(meta *modelMeta, ev reflect.Value) ([]any, error) {
	vals := make([]any, len(meta.pks))
	for i, f := range meta.pks {
		v, err := argFor(meta, ev, f.colName)
		if err != nil {
			return nil, fmt.Errorf("orm: 读取主键列 %q 失败：%w", f.colName, err)
		}
		vals[i] = v
	}
	return vals, nil
}

// pkZeroCols 返回实体上取值为零的主键列名（按声明顺序）；全部非零返回 nil。
func pkZeroCols(meta *modelMeta, ev reflect.Value) []string {
	var zero []string
	for _, f := range meta.pks {
		if ev.FieldByIndex(f.idx).IsZero() {
			zero = append(zero, f.colName)
		}
	}
	return zero
}

// pkAllZero 判断实体是否全部主键列都为零值（Save 用它区分插入 / 更新）。
func pkAllZero(meta *modelMeta, ev reflect.Value) bool {
	for _, f := range meta.pks {
		if !ev.FieldByIndex(f.idx).IsZero() {
			return false
		}
	}
	return true
}

// pkValuesDisplay 返回实体主键的展示文本（错误信息用）：
// 单列主键为 `id = 1`，复合主键为 `(tenant_id=1, user_id=2)`。
func pkValuesDisplay(meta *modelMeta, ev reflect.Value) string {
	if len(meta.pks) == 1 {
		f := meta.pks[0]
		return fmt.Sprintf("%s = %v", f.colName, ev.FieldByIndex(f.idx).Interface())
	}
	parts := make([]string, len(meta.pks))
	for i, f := range meta.pks {
		parts[i] = fmt.Sprintf("%s=%v", f.colName, ev.FieldByIndex(f.idx).Interface())
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

// pkEqWhere 生成「按全部主键列等值匹配」的 WHERE 片段（消费 nextPh 的占位符序列）：
// 单列主键 `"id" = ?`，复合主键 `"a" = ? AND "b" = ?`。
// 绑定参数必须按主键列声明顺序追加（与占位符出现顺序一致）。
func pkEqWhere(meta *modelMeta, d Dialect, nextPh func() string) string {
	conds := make([]string, len(meta.pks))
	for i, f := range meta.pks {
		conds[i] = fmt.Sprintf("%s = %s", d.QuoteIdent(f.colName), nextPh())
	}
	return strings.Join(conds, " AND ")
}

// pkTupleWhere 生成「任一主键元组命中」的 WHERE 片段与按占位符顺序排列的参数，
// 占位符从 startPh 起连续编号：
//   - 单列主键：`"id" IN (?, ?, ...)`（与 SelectByIds 历史 SQL 形状一致）
//   - 复合主键：`("a" = ? AND "b" = ?) OR ("a" = ? AND "b" = ?)`
//
// keys 中每个元组的长度必须等于主键列数（调用方先经 checkPKTupleShape 校验）。
func pkTupleWhere(meta *modelMeta, d Dialect, keys [][]any, startPh int) (string, []any) {
	if len(meta.pks) == 1 {
		args := make([]any, 0, len(keys))
		phs := make([]string, 0, len(keys))
		for i, k := range keys {
			phs = append(phs, d.Placeholder(startPh+i))
			args = append(args, k[0])
		}
		return fmt.Sprintf("%s IN (%s)", d.QuoteIdent(meta.pks[0].colName), strings.Join(phs, ", ")), args
	}
	groups := make([]string, 0, len(keys))
	args := make([]any, 0, len(keys)*len(meta.pks))
	ph := startPh
	for _, k := range keys {
		conds := make([]string, 0, len(meta.pks))
		for j, pf := range meta.pks {
			conds = append(conds, fmt.Sprintf("%s = %s", d.QuoteIdent(pf.colName), d.Placeholder(ph)))
			args = append(args, k[j])
			ph++
		}
		groups = append(groups, "("+strings.Join(conds, " AND ")+")")
	}
	return strings.Join(groups, " OR "), args
}

// validatePKTuple 校验一个主键元组的长度与主键列数一致。
func validatePKTuple(meta *modelMeta, api string, key []any) error {
	if len(key) == len(meta.pks) {
		return nil
	}
	return fmt.Errorf("orm: %s 需要 %d 个主键值（主键列：%s，按声明顺序），%w：收到 %d 个",
		api, len(meta.pks), strings.Join(meta.pkColNames(), ", "), ErrInvalidArgument, len(key))
}

// validatePKTuples 校验按主键元组批量操作的 keys 参数：
// 非空、且每个元组长度的等于主键列数。
func validatePKTuples(meta *modelMeta, api string, keys [][]any) error {
	if len(keys) == 0 {
		return fmt.Errorf("orm: %s: %w：空主键列表", api, ErrInvalidArgument)
	}
	for i, k := range keys {
		if len(k) != len(meta.pks) {
			return fmt.Errorf("orm: %s 第 %d 个主键需要 %d 个值（主键列：%s，按声明顺序），%w：收到 %d 个",
				api, i, len(meta.pks), strings.Join(meta.pkColNames(), ", "), ErrInvalidArgument, len(k))
		}
	}
	return nil
}

// pkArgCountErr 构造「按主键传参个数与主键列数不符」的错误。
func pkArgCountErr(meta *modelMeta, api string, got int) error {
	if meta.compositePK() {
		return fmt.Errorf("orm: %s 是复合主键（%s），%s 需要按主键列声明顺序传入 %d 个值，%w：收到 %d 个",
			meta.table, strings.Join(meta.pkColNames(), ", "), api, len(meta.pks), ErrInvalidArgument, got)
	}
	return fmt.Errorf("orm: %s 的主键是单列 (%s)，%s 需要 1 个主键值，%w：收到 %d 个",
		meta.table, meta.pks[0].colName, api, ErrInvalidArgument, got)
}

// compositePKNotSupportedErr 构造「单值主键 API 被用在复合主键模型上」的明确错误，
// 指明可用的替代函数。
func compositePKNotSupportedErr(meta *modelMeta, api, alternative string) error {
	return fmt.Errorf("orm: %s 是复合主键（%s），%s 只接受单列主键；%s",
		meta.table, strings.Join(meta.pkColNames(), ", "), api, alternative)
}
