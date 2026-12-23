package orm

import (
	"context"
	"fmt"
	"reflect"
)

// 实体级生命周期钩子（与 SQL 生命周期级的 Hook / RemoveListener 区分）：
//
//   - SQL 级 Hook（executor.go）观察**每一条下发的 SQL**（Query / Exec 的 before/after），
//     适合日志、指标、慢查询审计；
//   - 实体级钩子绑定在实体的 **生命周期语义**上（Create / Update / Delete），
//     没有下发 SQL 的操作不会触发（例如 Delete 条件不合法直接报错），且能直接拿到
//     **实体指针**做字段加工（如填充 created_at / 规范化枚举 / 校验业务不变量）。
//
// 用法：在模型（或其指针接收者）上实现需要的阶段即可，未实现的阶段自动跳过，无需注册：
//
//	type User struct { ... }
//	func (u *User) BeforeCreate(ctx context.Context, db *orm.DB) error {
//	    if u.Name == "" { return errors.New("name 不能为空") }
//	    u.Name = strings.TrimSpace(u.Name)
//	    return nil
//	}
//	func (u *User) AfterCreate(ctx context.Context, db *orm.DB) error {
//	    log.Printf("created user id=%d", u.Id)
//	    return nil
//	}
//
// 触发范围（哪些入口会调用）：
//
//	Create 组：Insert / BatchInsert / Upsert / BatchUpsert / Save（主键全零走插入分支时）
//	Update 组：UpdateById / Update / UpdateByIds（逐行）/ Save（主键非零走更新分支时）
//	Delete 组：DeleteById / ForceDeleteById / DeleteByIds / ForceDeleteByIds /
//	           DeleteByKeys / ForceDeleteByKeys
//
// 不触发的入口：map 形式的部分更新（UpdateSets / UpdatePartial / UpdateByIdSets /
// UpdateByKeySets / UpdateByIdsSets / UpdateByKeysSets）、按条件批量删除
// （Delete(q) / ForceDelete(q)）、Remove 家族（它有自己的行级 RemoveListener）、
// 以及 Raw* 原生 SQL —— 这些都没有「单个实体」参与。批量入口（BatchInsert /
// BatchUpsert / DeleteByIds / DeleteByKeys 等）对每个实体逐个调用钩子。
//
// 时机与错误语义：
//   - Before* 在拼装 SQL **之前**调用：可以修改实体字段，改动会写入本次 SQL
//     （OmitZero 等选项按钩子修改后的字段值判断）。返回非 nil error 立即中止本次操作，
//     不下发任何 SQL；错误用 %w 包装，调用方可用 errors.Is 判别原始错误。
//     Batch* 入口先依次跑完全部实体的 Before*，再执行 SQL —— 任何一行 Before*
//     失败则整批不发 SQL。
//   - After* 只在 SQL 执行成功后调用（自增主键 / 乐观锁版本号已回填，可放心读取）。
//     After* 返回错误时 SQL 已经生效（在事务里则由外层 Transaction 按你返回的错误决定
//     回滚）；错误同样用 %w 包装返回。
//   - 钩子内收到的 db 即本次操作使用的 *DB：在 db.Transaction 内就是事务句柄，
//     用同一个 db 读写会落在同一事务里；在事务外就是普通 *DB。
//   - 钩子里的 panic 不做 recover，原样向上抛出（与 SQL 级 Hook 口径一致）。
//   - Upsert / BatchUpsert 无论数据库最终走了插入还是更新分支，都触发 Create 组钩子
//     （「写入了这个实体」；两种分支在各方言上的返回信号不一致，无法可靠区分）。
//
// 删除钩子的接收者注意：DeleteById / DeleteByIds / DeleteByKeys 等入口只拿到主键参数，
// 钩子收到的是**由主键值构造的实体**——只保证主键列已填充，其余字段是零值；
// 且删除目标由主键参数固定，BeforeDelete 里修改字段不会改变 WHERE 条件（适合做校验、
// 写审计日志或阻止删除）。需要整行快照请在 BeforeDelete 里自行查询，或改用 Remove
// （RemoveListener 会把被删行的完整快照交回）。
//
// 逻辑删除同样触发 Delete 组钩子（DeleteById 对软删模型执行的是 UPDATE 逻辑列，
// 但从 API 语义上它就是一次删除）。

// BeforeCreateHook 在创建类操作（Insert / BatchInsert / Upsert / BatchUpsert /
// Save 插入分支）执行 SQL 之前调用；可以修改实体字段，返回 error 中止操作。
type BeforeCreateHook interface {
	BeforeCreate(ctx context.Context, db *DB) error
}

// AfterCreateHook 在创建类操作的 SQL 成功之后调用（主键已回填）。
type AfterCreateHook interface {
	AfterCreate(ctx context.Context, db *DB) error
}

// BeforeUpdateHook 在更新类操作（UpdateById / Update / UpdateByIds / Save 更新分支）
// 执行 SQL 之前调用；可以修改实体字段，返回 error 中止操作。
type BeforeUpdateHook interface {
	BeforeUpdate(ctx context.Context, db *DB) error
}

// AfterUpdateHook 在更新类操作的 SQL 成功之后调用（乐观锁版本号已回填）。
type AfterUpdateHook interface {
	AfterUpdate(ctx context.Context, db *DB) error
}

// BeforeDeleteHook 在按主键删除类操作执行 SQL 之前调用；返回 error 中止删除。
// 接收者只填充了主键列（见包内说明）。
type BeforeDeleteHook interface {
	BeforeDelete(ctx context.Context, db *DB) error
}

// AfterDeleteHook 在按主键删除类操作的 SQL 成功之后调用；接收者只填充了主键列。
type AfterDeleteHook interface {
	AfterDelete(ctx context.Context, db *DB) error
}

func invokeBeforeCreate(ctx context.Context, db *DB, entity any) error {
	h, ok := entity.(BeforeCreateHook)
	if !ok {
		return nil
	}
	if err := h.BeforeCreate(ctx, db); err != nil {
		return fmt.Errorf("orm: %T.BeforeCreate 钩子返回错误：%w", entity, err)
	}
	return nil
}

func invokeAfterCreate(ctx context.Context, db *DB, entity any) error {
	h, ok := entity.(AfterCreateHook)
	if !ok {
		return nil
	}
	if err := h.AfterCreate(ctx, db); err != nil {
		return fmt.Errorf("orm: %T.AfterCreate 钩子返回错误：%w", entity, err)
	}
	return nil
}

func invokeBeforeUpdate(ctx context.Context, db *DB, entity any) error {
	h, ok := entity.(BeforeUpdateHook)
	if !ok {
		return nil
	}
	if err := h.BeforeUpdate(ctx, db); err != nil {
		return fmt.Errorf("orm: %T.BeforeUpdate 钩子返回错误：%w", entity, err)
	}
	return nil
}

func invokeAfterUpdate(ctx context.Context, db *DB, entity any) error {
	h, ok := entity.(AfterUpdateHook)
	if !ok {
		return nil
	}
	if err := h.AfterUpdate(ctx, db); err != nil {
		return fmt.Errorf("orm: %T.AfterUpdate 钩子返回错误：%w", entity, err)
	}
	return nil
}

func invokeBeforeDelete(ctx context.Context, db *DB, entity any) error {
	h, ok := entity.(BeforeDeleteHook)
	if !ok {
		return nil
	}
	if err := h.BeforeDelete(ctx, db); err != nil {
		return fmt.Errorf("orm: %T.BeforeDelete 钩子返回错误：%w", entity, err)
	}
	return nil
}

func invokeAfterDelete(ctx context.Context, db *DB, entity any) error {
	h, ok := entity.(AfterDeleteHook)
	if !ok {
		return nil
	}
	if err := h.AfterDelete(ctx, db); err != nil {
		return fmt.Errorf("orm: %T.AfterDelete 钩子返回错误：%w", entity, err)
	}
	return nil
}

// entityFromPK 用主键参数构造一个只填充主键列的实体，作为删除钩子的接收者。
func entityFromPK[T any](meta *modelMeta, pk []any) (*T, error) {
	entity := new(T)
	ev := reflect.ValueOf(entity).Elem()
	for i, f := range meta.pks {
		if err := setField(ev.FieldByIndex(f.idx), pk[i]); err != nil {
			return nil, fmt.Errorf("orm: 无法用主键列 %q 的值（%T）构造删除钩子实体：%w", f.colName, pk[i], err)
		}
	}
	return entity, nil
}

// deleteHookSession 承载一次删除操作的 BeforeDelete / AfterDelete 钩子：
//   - 未实现任何删除钩子的模型 beginDeleteHooks 返回 nil（零额外分配）；
//   - 只实现 AfterDelete 时不调用 Before；
//   - finish 仅在 SQL 成功后调用，逐个触发 AfterDelete。
type deleteHookSession[T any] struct {
	ctx      context.Context
	db       *DB
	entities []*T
}

// beginDeleteHooks 为一次删除操作准备实体并触发 BeforeDelete。
// keys 中每个元素是一组按主键列声明顺序排列的主键值。
func beginDeleteHooks[T any](ctx context.Context, db *DB, meta *modelMeta, keys [][]any) (*deleteHookSession[T], error) {
	probe := any(new(T))
	_, hasBefore := probe.(BeforeDeleteHook)
	_, hasAfter := probe.(AfterDeleteHook)
	if !hasBefore && !hasAfter {
		return nil, nil
	}
	s := &deleteHookSession[T]{ctx: ctx, db: db}
	if hasAfter {
		s.entities = make([]*T, 0, len(keys))
	}
	for _, pk := range keys {
		entity, err := entityFromPK[T](meta, pk)
		if err != nil {
			return nil, err
		}
		if hasBefore {
			if err := invokeBeforeDelete(ctx, db, entity); err != nil {
				return nil, err
			}
		}
		if hasAfter {
			s.entities = append(s.entities, entity)
		}
	}
	return s, nil
}

// finish 触发 AfterDelete；s 为 nil（模型未实现删除钩子）时安全无操作。
func (s *deleteHookSession[T]) finish() error {
	if s == nil {
		return nil
	}
	for _, entity := range s.entities {
		if err := invokeAfterDelete(s.ctx, s.db, entity); err != nil {
			return err
		}
	}
	return nil
}

// deleteKeysFromIDs 把单列主键的 ID 列表包成 beginDeleteHooks 需要的元组列表。
func deleteKeysFromIDs(ids []any) [][]any {
	keys := make([][]any, len(ids))
	for i, id := range ids {
		keys[i] = []any{id}
	}
	return keys
}
