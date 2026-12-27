package orm

import (
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// fieldInfo 结构体字段的元数据。
type fieldInfo struct {
	goName    string
	colName   string
	pk        bool
	autoInc   bool
	ignore    bool
	json      bool // true 表示字段以 JSON 形式读写（db tag 含 ",json"）
	vector    bool // true 表示字段为向量列（db tag 含 ",vector"），读写时序列化为文本 [..]
	vectorDim int  // 向量维度（db tag 含 ",vector(N)" 时解析出 N；0 表示未指定维度）
	logic     bool // true 表示该字段是逻辑删除列（db tag 含 ",logic"）
	nologic   bool // true 表示显式退出约定软删除匹配（db tag 含 ",nologic"）
	version   bool // true 表示该字段是乐观锁版本列（db tag 含 ",version"）
	noversion bool // true 表示显式退出约定版本列的匹配（db tag 含 ",noversion"）
	unique    bool // true 表示该列需唯一约束（db tag 含 ",unique"），仅 AutoMigrate 使用
	index     bool // true 表示该列需二级索引（db tag 含 ",index"），仅 AutoMigrate 使用
	// uniqueWith / indexWith 是**复合**唯一索引 / 二级索引的后续成员列（不含本列自身）。
	// db tag 形如 `,unique:org_id+user_id` / `,index:a+b+c`，成员按 tag 列 + 列表顺序排列；
	// 仅 AutoMigrate 使用。设置了 With 的列不再享有单列 `,unique` 的内联 UNIQUE 语义。
	uniqueWith []string
	indexWith  []string
	typ       reflect.Type
	rawTag    string // 原始 struct tag 字符串（仅用于 StrictTagCheck 模式下的格式校验）
	// idx 是该字段相对模型根结构体的 reflect 路径。普通字段为单级（[i]），
	// 匿名嵌入结构体被扁平化展开后为多级（[嵌入字段下标, 内层下标, ...]）。
	// 取值 / 赋值一律走 FieldByIndex，因此 meta.fields 的下标不再等于结构体字段下标。
	idx []int
}

// modelMeta 一张表的模型元数据（字段、列、主键）。
type modelMeta struct {
	table         string
	explicitTable bool // true 表示表名来自 TableName() 显式指定，前缀不再叠加
	fields        []fieldInfo
	columns       []string // 所有非忽略列
	// pks 是全部主键列（按声明顺序）。单列主键 len==1，复合主键 len>1，无主键 len==0。
	// 按主键操作的代码必须走 pks，不能假设只有一列。
	pks []*fieldInfo
	// pk 只在**单列主键**时指向该字段；复合主键时故意为 nil —— 防止旧代码
	// 「拿 meta.pk 当唯一主键」静默只取其中一列（WHERE 少条件会命中并改写多行）。
	// 自增回填路径只认单列自增主键（meta.pk != nil && meta.pk.autoInc）。
	pk            *fieldInfo
	logicCol      *fieldInfo // 逻辑删除列（db tag 含 ",logic" 时非空）
	logicIsTime   bool       // true 表示逻辑列是 time.Time/*time.Time，未删除判定为 IS NULL；否则 = 0
	versionCol    *fieldInfo // 乐观锁版本列（db tag 含 ",version" 时非空）
	// 是否已在 StrictTagCheck 模式下校验过 tag 格式（避免重复校验）。
	// 用 atomic 而不是 bool：多个 goroutine 首次取同一个模型时会并发读写它
	// （metaCache 只保证 map 本身安全，被取出的是同一个 *modelMeta），
	// 普通 bool 的并发读写是数据竞态（-race 可复现）。
	tagChecked atomic.Bool

	// 行映射计划缓存（按结果集列签名索引）。惰性初始化，首次查询时填充。
	scanMu        sync.RWMutex
	scanPlans     map[uint64][]*scanPlan
	scanPlanCount int // 已缓存计划总数，用于封顶（见 maxScanPlansPerModel）
}

var metaCache sync.Map

// strictTagCheck 为 true 时，模型解析阶段会对 db tag 做严格格式校验
// （无引号的 `db:col,pk` 会直接 panic）。默认 false（兼容旧行为，不校验）。
// 仅增不减：只要进程内任一 Open 开启了 StrictTagCheck，全局即进入严格模式
// （越严格越安全，且避免缓存命中的模型漏校验）。
var strictTagCheck atomic.Bool

type tableNamer interface{ TableName() string }

// getMeta 解析类型 T 的模型元数据（带缓存）。
func getMeta[T any]() *modelMeta {
	typ := reflect.TypeOf((*T)(nil)).Elem()
	return getMetaByType(typ)
}

func getMetaOf(v reflect.Value) *modelMeta {
	typ := v.Type()
	for typ.Kind() == reflect.Ptr {
		typ = typ.Elem()
	}
	return getMetaByType(typ)
}

func getMetaByType(typ reflect.Type) *modelMeta {
	if v, ok := metaCache.Load(typ); ok {
		m := v.(*modelMeta)
		// 严格模式开启后，若此前以非严格模式缓存过（未校验），补校验一次。
		if strictTagCheck.Load() && !m.tagChecked.Load() {
			for _, f := range m.fields {
				if f.rawTag != "" {
					validateDbTag(f.rawTag, typ.Name(), f.goName)
				}
			}
			m.tagChecked.Store(true)
		}
		return m
	}
	m := parseMeta(typ)
	metaCache.Store(typ, m)
	return m
}

func parseMeta(typ reflect.Type) *modelMeta {
	tbl, explicit := resolveTable(typ)
	m := &modelMeta{table: tbl, explicitTable: explicit}
	// 主键 / 逻辑列 / 版本列先收集字段下标，循环体结束后再统一取地址 ——
	// 循环里直接 `&m.fields[len(m.fields)-1]` 并不安全：后续 append 触发扩容时，
	// 已保存的指针会指向**旧底层数组**的副本，值当时是对的但与 m.fields 断开同步。
	var pkIdxs []int
	logicIdx, versionIdx := -1, -1
	// seen 记录已占用的列名 → 字段来源，用于检出列名冲突（含嵌入展开后与外层撞名）。
	// 静默让其中一个胜出会把「这一列到底是谁」变成猜谜，故解析期直接报错。
	seen := make(map[string]string)
	// register 把一个字段登记进元数据：追加到 fields、维护列清单，并收集
	// pk / logic / version 的下标。匿名嵌入展开出来的字段也走这里，
	// 因此它们与外层字段被同等对待（嵌入里的 ,pk / ,logic / ,version 同样生效）。
	register := func(fi fieldInfo) {
		m.fields = append(m.fields, fi)
		if fi.ignore {
			return
		}
		if prev, ok := seen[fi.colName]; ok {
			panic(fmt.Errorf("orm: 结构体 %s 的列 %q 被重复声明（%s 与 %s）："+
				"请用 db tag 给其中一个指定不同的列名，或用 `db:\"-\"` 跳过不需要的那个",
				typ.Name(), fi.colName, prev, fi.goName))
		}
		seen[fi.colName] = typ.Name() + "." + fi.goName
		m.columns = append(m.columns, fi.colName)
		if fi.pk {
			pkIdxs = append(pkIdxs, len(m.fields)-1)
		}
		if fi.logic {
			logicIdx = len(m.fields) - 1
			m.logicIsTime = isTimeType(fi.typ)
		}
		if fi.version {
			versionIdx = len(m.fields) - 1
		}
	}
	// 字段收集（含匿名嵌入结构体的扁平化展开）见 collectFields。
	for _, fi := range collectFields(typ, nil, 0) {
		register(fi)
	}
	// tag 修饰符决定生成什么样的 SQL，此前却没有任何一处校验字段类型 ——
	// 「修饰符打在类型不支持的字段上」一律表现为静默做错事（详见函数注释）。
	// 与 compositePKAutoIncPanic / validateDbTag 同一口径：这是模型定义错误，解析期硬失败。
	validateFieldModifiers(typ, m.fields)
	// 未显式声明主键时，沿用「字段名 ID / Id」的约定推断。
	if len(pkIdxs) == 0 {
		for i := range m.fields {
			if m.fields[i].goName == "ID" || m.fields[i].goName == "Id" {
				m.fields[i].pk = true
				pkIdxs = append(pkIdxs, i)
				break
			}
		}
	}
	if len(pkIdxs) > 0 {
		m.pks = make([]*fieldInfo, 0, len(pkIdxs))
		for _, i := range pkIdxs {
			m.pks = append(m.pks, &m.fields[i])
		}
	}
	if len(pkIdxs) == 1 {
		m.pk = m.pks[0]
	}
	// 复合主键不能含自增列：三方言都不支持「自增列作为复合主键成员」的通用语义
	// （SQLite 只允许单列 INTEGER PRIMARY KEY AUTOINCREMENT、自增回填也只对单列有意义）。
	// 其余复合主键形态（普通列组合）完全支持。
	if len(pkIdxs) > 1 {
		var autoCols []string
		for _, i := range pkIdxs {
			if m.fields[i].autoInc {
				autoCols = append(autoCols, m.fields[i].colName)
			}
		}
		if len(autoCols) > 0 {
			panic(compositePKAutoIncPanic(typ, m.pkColNames(), autoCols))
		}
	}
	if logicIdx >= 0 {
		m.logicCol = &m.fields[logicIdx]
	}
	if versionIdx >= 0 {
		m.versionCol = &m.fields[versionIdx]
	}
	m.tagChecked.Store(strictTagCheck.Load())
	return m
}

// maxEmbedDepth 限制嵌入结构体的展开层数。Go 的值类型嵌套本就不可能无限深
// （会编译失败），这里仍加一道闸，避免异常嵌套把解析拖死。
const maxEmbedDepth = 8

// collectFields 递归收集 typ 的可映射字段，顺序与声明顺序一致。
//
// **匿名嵌入的结构体会被扁平化展开**：内层字段与外层字段一起出现在列清单里
// （如 `Base` 里的 `CreatedAt` 直接成为模型的 created_at 列），取值路径记录在
// fieldInfo.idx —— 一条 reflect 的多级索引，读写与行映射据此定位到嵌入结构体里的字段。
//
// 在这之前框架把嵌入字段当成**一个普通列**：AutoMigrate 建出伪列（Base → `base TEXT`）、
// Insert 把整个结构体当参数绑定（驱动报 unsupported type）、Col 因匿名字段与外层结构体
// 同地址而返回伪列名 —— 最后这条最危险：不报错，却生成指向错误列的查询条件。
// 后来改成解析期 panic 以堵住静默错误，代价是这类模型直接不可用（升级即崩）。
// 扁平化才是用户真正想要的语义：GORM 的 `gorm:"embedded"` 也是这个方向。
//
// prefix 是到达 typ 的字段路径（最外层为 nil），depth 是当前嵌入层数。
func collectFields(typ reflect.Type, prefix []int, depth int) []fieldInfo {
	var out []fieldInfo
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if f.PkgPath != "" { // 非导出字段
			continue
		}
		tag := f.Tag.Get("db")
		raw := string(f.Tag)
		// guard（仅 StrictTagCheck 模式）：db tag 必须用引号包裹（标准 struct tag 格式
		// `db:"col,pk"`）。写成 `db:col,pk`（无引号）时 reflect 读不到 key，Tag.Get("db")
		// 返回空，字段会退化成「仅按字段名映射」，pk/autoincrement 等全部丢失，导致自增主键
		// 被当成普通列写入 0 值 —— 这类问题很难排查。默认关闭以兼容旧行为；开启后启动即 panic。
		if strictTagCheck.Load() {
			validateDbTag(raw, typ.Name(), f.Name)
		}
		idx := make([]int, 0, len(prefix)+1)
		idx = append(append(idx, prefix...), i)

		// 匿名嵌入：结构体就地展开；指针暂不支持（见下）；其它 Kind
		// （如匿名嵌入的命名基本类型 `type MyInt int`）按普通列处理，
		// 与 Go 提升字段的语义一致。
		if f.Anonymous && tag != "-" {
			switch f.Type.Kind() {
			case reflect.Struct:
				if depth >= maxEmbedDepth {
					panic(fmt.Errorf("orm: 结构体 %s 的嵌入层数超过 %d 层，请检查是否有异常嵌套",
						typ.Name(), maxEmbedDepth))
				}
				out = append(out, collectFields(f.Type, idx, depth+1)...)
				continue
			case reflect.Ptr:
				panic(fmt.Errorf("orm: 结构体 %s 匿名嵌入了指针类型 %s，暂不支持："+
					"行映射要在扫描时按需 new、取连接键要先判空，nil 指针的读写语义未定义；"+
					"请改为值嵌入 %s，或把需要的字段平铺声明在 %s 上",
					typ.Name(), f.Type.String(), f.Type.Elem().String(), typ.Name()))
			}
		}
		if tag == "-" {
			out = append(out, fieldInfo{goName: f.Name, ignore: true, rawTag: raw, idx: idx})
			continue
		}
		out = append(out, parseFieldInfo(f, idx))
	}
	return out
}

// parseFieldInfo 解析单个字段的 db tag（列名与 pk / autoincrement / json / vector /
// logic / version / unique / index 等修饰符）。idx 是该字段相对模型根结构体的路径。
func parseFieldInfo(f reflect.StructField, idx []int) fieldInfo {
	fi := fieldInfo{goName: f.Name, typ: f.Type, rawTag: string(f.Tag), idx: idx}
	tag := f.Tag.Get("db")
	if tag != "" {
		parts := strings.Split(tag, ",")
		fi.colName = parts[0]
		for _, p := range parts[1:] {
			if strings.HasPrefix(p, "vector") {
				fi.vector = true
				if n := parseVectorDim(p); n > 0 {
					fi.vectorDim = n
				}
				continue
			}
			if strings.HasPrefix(p, "unique") || strings.HasPrefix(p, "index") {
				// `,unique` / `,index` 与带参形式 `,unique:a+b` / `,index:a+b+c`：
				// 成员列用 + 连接（tag 本身按逗号切分，不能再用逗号列成员）。
				// 复合索引的完整列序 = 本列 + 列表中的成员，按声明顺序排列。
				isUniq := strings.HasPrefix(p, "unique")
				var rest string
				if isUniq && len(p) > 6 && p[6] == ':' {
					rest = p[7:] // "unique:xxx" → 冒号后
				} else if !isUniq && len(p) > 5 && p[5] == ':' {
					rest = p[6:] // "index:xxx" → 冒号后
				} else if p != "unique" && p != "index" {
					panic(fmt.Errorf("orm: 无法识别的 db tag 修饰符 %q（字段 %s）—— 唯一/索引修饰符只支持 "+
						"`,unique` / `,index` / `,unique:列A+列B` / `,index:列A+列B`", p, f.Name))
				}
				if rest == "" {
					if isUniq {
						fi.unique = true
					} else {
						fi.index = true
					}
				} else {
					members := strings.Split(rest, "+")
					for i := range members {
						members[i] = strings.TrimSpace(members[i])
					}
					if isUniq {
						fi.uniqueWith = members
					} else {
						fi.indexWith = members
					}
				}
				continue
			}
			switch p {
			case "pk":
				fi.pk = true
			case "autoincrement", "autoinc", "auto_increment":
				fi.autoInc = true
			case "json":
				fi.json = true
			case "logic":
				fi.logic = true
			case "nologic":
				fi.nologic = true
			case "version":
				fi.version = true
			case "noversion":
				// 显式退出「约定字段名」的乐观锁匹配（对标 ,nologic）。
				// 全局 Config.OptimisticField 会按名字命中同名但语义无关的字段
				// （如 `Version string` 存的是语义化版本号），用它局部关掉。
				fi.noversion = true
			}
		}
	}
	if fi.colName == "" {
		fi.colName = toSnake(f.Name)
	}
	return fi
}

// validateDbTag 检查 struct tag 原始字符串里是否出现了「无引号的 db tag」笔误。
// 标准 struct tag 格式要求 `db:"col,pk"`（双引号包裹）；写成 `db:col,pk`（无引号）
// 时 reflect 读不到 db key，Tag.Get("db") 返回空，pk/autoincrement 等修饰符全部
// 丢失，自增主键会被当成普通列写入零值，且不会报任何错。这里在模型解析阶段直接 panic，
// 把问题暴露在启动第一时间（go vet 也能静态拦这类笔误，但很多项目并不跑 vet）。
func validateDbTag(raw, typeName, fieldName string) {
	if raw == "" || !strings.Contains(raw, "db:") || strings.Contains(raw, `db:"`) {
		return
	}
	panic(fmt.Errorf("orm: 结构体 %s 字段 %s 的 db tag 格式错误：缺少引号，正确写法是 `db:\"col,pk,autoincrement\"`，而不是 `db:col,pk`",
		typeName, fieldName))
}

// compositePKAutoIncPanic 在复合主键里混入自增列时构造 panic 值。
//
// 自增列做复合主键成员在三方言里没有通用语义：SQLite 只允许单列
// INTEGER PRIMARY KEY AUTOINCREMENT；MySQL 要求自增列是某个索引的首列；
// 而框架的主键回填（Insert / Upsert 后回写 LastInsertId / RETURNING）本身
// 只针对单列自增主键设计。这类模型此前会被当成「多主键不支持」直接拦下，
// 现在复合主键已支持，但仍要拦下这一种组合 —— 否则建表会静默降级或直接报数据库错。
func compositePKAutoIncPanic(typ reflect.Type, cols, autoCols []string) error {
	name := typ.Name()
	if name == "" {
		name = typ.String() // 匿名结构体没有 Name()
	}
	return fmt.Errorf("orm: 结构体 %s 的复合主键（%s）包含自增列 %q：复合主键不支持 autoincrement "+
		"（SQLite 只允许单列 INTEGER PRIMARY KEY AUTOINCREMENT，自增回填也只针对单列主键）；"+
		"请去掉该列的 ,autoincrement（主键值由调用方赋值），或改为单列自增主键",
		name, strings.Join(cols, ", "), strings.Join(autoCols, ", "))
}

// validateFieldModifiers 校验 tag 修饰符与字段的 Go 类型是否配套。
//
// 四类修饰符都会决定生成什么样的 SQL，而在此之前没有任何一处检查字段类型，
// 于是「修饰符打在类型不支持的字段上」一律表现为**静默做错事**：
//   - `,logic` 打在 string 上 → `WHERE "state" = 0`：PG 报错，MySQL / SQLite
//     静默返回 0 行（SQLite 更隐蔽：把解析不出的双引号标识符兜底成字符串字面量，
//     条件恒 false，连报错都没有）；DeleteById 同样静默失效；
//   - `,version` 打在 string 上 → `SET "ver" = "ver" + 1`：MySQL 静默把字符串转 0
//     再 +1（版本从 "abc" 变成 1），冲突检测形同虚设，PG 则到运行时才报错；
//   - `,vector` 打在 int 上 → AutoMigrate 照样建出 vector(N) 列，Insert 把 int
//     原样写进去（SQLite 静默，PG 到写入时才报类型错）；
//   - `,autoincrement` 打在 string 主键上 → 自增回填静默跳过，主键永远是零值。
//
// 这些都是模型定义错误，且在运行期没有任何线索可循，故在解析期硬失败。
func validateFieldModifiers(typ reflect.Type, fields []fieldInfo) {
	for i := range fields {
		f := fields[i]
		if f.ignore {
			continue
		}
		switch {
		case f.logic && !isLogicCapable(f.typ):
			panic(modifierTypePanic(typ, f, ",logic",
				"软删除列必须是 time.Time（未删除 = IS NULL）、bool（= false）或整型（= 0），含指针形式",
				"把该字段改成上述类型之一，或去掉 ,logic"))
		case f.version && !isIntType(f.typ):
			panic(modifierTypePanic(typ, f, ",version",
				"乐观锁版本列必须是整型（int / int64 / uint 等，含指针形式），因为框架用 version + 1 自增",
				"把该字段改成整型，或去掉 ,version"))
		case f.vector && !isVectorCapable(f.typ):
			panic(modifierTypePanic(typ, f, ",vector",
				"向量列必须是 string（文本形式 [1,2,3]）或数值元素的切片 / 数组（[]float32 / []float64 / [3]float64 …）",
				"把该字段改成上述类型之一，或去掉 ,vector"))
		case f.autoInc && !isIntType(f.typ):
			panic(modifierTypePanic(typ, f, ",autoincrement",
				"自增列必须是整型（int / int64 / uint 等，含指针形式）：LastInsertId 返回 int64，非整型无法回填",
				"把该字段改成整型，或去掉 ,autoincrement"))
		}
	}
	validateCompositeIndexes(typ, fields)
}

// validateCompositeIndexes 校验 `,unique:a+b` / `,index:a+b` 复合索引声明：
//   - 成员列必须是模型里的真实列（拼错的列名 AutoMigrate 会把它原样拼进 CREATE INDEX，
//     到数据库才报 "column does not exist"，指不回调用处 —— 与 checkConflictCols 同一哲学）；
//   - 成员不得与 tag 列自身重复（会渲染成 (a, a) 的非法索引），成员之间不得重复；
//   - 同一字段同时声明 `,unique` 与 `,unique:...`（或 index 同理）视为歧义，直接失败：
//     「单列唯一」与「复合唯一索引」是两种不同的约束形态，猜哪个都不该由框架来猜。
func validateCompositeIndexes(typ reflect.Type, fields []fieldInfo) {
	byCol := make(map[string]struct{}, len(fields))
	for i := range fields {
		if !fields[i].ignore {
			byCol[fields[i].colName] = struct{}{}
		}
	}
	name := typ.Name()
	if name == "" {
		name = typ.String()
	}
	for i := range fields {
		f := fields[i]
		for _, spec := range []struct {
			mod     string
			members []string
		}{
			{",unique:" + strings.Join(f.uniqueWith, "+"), f.uniqueWith},
			{",index:" + strings.Join(f.indexWith, "+"), f.indexWith},
		} {
			if spec.members == nil {
				continue
			}
			seen := map[string]struct{}{f.colName: {}}
			for _, m := range spec.members {
				if m == "" {
					panic(fmt.Errorf("orm: 结构体 %s 字段 %s（列 %q）的 %s 含空成员列："+
						"成员用 + 连接，如 `,unique:org_id+user_id`", name, f.goName, f.colName, spec.mod))
				}
				if m == f.colName {
					panic(fmt.Errorf("orm: 结构体 %s 字段 %s（列 %q）的 %s 包含了本列自身 —— "+
						"复合索引的完整列序 = 本列 + 成员列表，不需要重复写本列", name, f.goName, f.colName, spec.mod))
				}
				if _, dup := seen[m]; dup {
					panic(fmt.Errorf("orm: 结构体 %s 字段 %s（列 %q）的 %s 成员 %q 重复", name, f.goName, f.colName, spec.mod, m))
				}
				seen[m] = struct{}{}
				if _, ok := byCol[m]; !ok {
					panic(fmt.Errorf("orm: 结构体 %s 字段 %s（列 %q）的 %s 成员 %q 不是模型中的列 —— "+
						"拼错的列名会被 AutoMigrate 原样拼进 CREATE INDEX，到数据库才报错且指不回调用处", name, f.goName, f.colName, spec.mod, m))
				}
			}
		}
		if (f.unique && len(f.uniqueWith) > 0) || (f.index && len(f.indexWith) > 0) {
			panic(fmt.Errorf("orm: 结构体 %s 字段 %s（列 %q）同时声明了单列与复合的唯一/索引修饰符 —— "+
				"两者是不同的约束形态，请二选一：单列用 `,unique` / `,index`，复合用 `,unique:列A+列B` / `,index:列A+列B`",
				name, f.goName, f.colName))
		}
	}
}

// modifierTypePanic 构造「修饰符与字段类型不配套」的 panic 值。
func modifierTypePanic(typ reflect.Type, f fieldInfo, modifier, want, fix string) error {
	name := typ.Name()
	if name == "" {
		name = typ.String()
	}
	return fmt.Errorf("orm: 结构体 %s 的字段 %s（列 %q）声明了 %s，但字段类型是 %s：%s。"+
		"请%s —— 类型不配套在运行期是静默做错事（查不到数据 / 版本不自增 / 主键不回填），不会报错",
		name, f.goName, f.colName, modifier, f.typ, want, fix)
}

// isLogicCapable 判断字段类型能否承载软删除语义（time / bool / 整型，均含指针形式）。
func isLogicCapable(t reflect.Type) bool {
	return isTimeType(t) || isBoolType(t) || isIntType(t)
}

// isVectorCapable 判断字段类型能否承载向量列。
//
// 与 serializeVector 的支持面保持同一口径：string（原样文本）、数值元素的
// 切片 / 定长数组（逐元素格式化成 [1,2,3]），以及实现了 fmt.Stringer 的自定义
// 向量类型（如 pgvector.Vector —— 它底层就是 []float32，走切片分支）。
func isVectorCapable(t reflect.Type) bool {
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.String:
		return true
	case reflect.Slice, reflect.Array:
		e := t.Elem()
		for e.Kind() == reflect.Ptr {
			e = e.Elem()
		}
		switch e.Kind() {
		case reflect.Float32, reflect.Float64,
			reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			return true
		}
		return false
	}
	// 自定义向量类型（如实现了 String() 的结构体）
	stringer := reflect.TypeOf((*fmt.Stringer)(nil)).Elem()
	return t.Implements(stringer) || reflect.PointerTo(t).Implements(stringer)
}

// resolveTable 返回逻辑表名，以及该表名是否来自 TableName() 显式指定。
// 显式指定的表名视为物理全名，后续前缀不再叠加；自动推导的才需要加前缀。
func resolveTable(typ reflect.Type) (string, bool) {
	v := reflect.New(typ)
	if tn, ok := v.Interface().(tableNamer); ok {
		return tn.TableName(), true
	}
	if tn, ok := v.Elem().Interface().(tableNamer); ok {
		return tn.TableName(), true
	}
	return plural(toSnake(typ.Name())), false
}

// applyPrefix 仅对「自动推导且未显式指定」的表名加前缀；显式名或空前缀原样返回。
// 兼容 schema 限定（如 public.users → public.t_users），避免在 schema 上错误拼接。
func applyPrefix(name, prefix string, explicit bool) string {
	if explicit || prefix == "" {
		return name
	}
	if i := strings.LastIndex(name, "."); i >= 0 {
		return name[:i+1] + prefix + name[i+1:]
	}
	return prefix + name
}

// finalTable 结合 DB 前缀得到最终物理表名。
func (m *modelMeta) finalTable(prefix string) string {
	return applyPrefix(m.table, prefix, m.explicitTable)
}

// hasPK 模型是否声明了主键（单列或复合）。
func (m *modelMeta) hasPK() bool { return len(m.pks) > 0 }

// compositePK 是否复合主键（多于一个主键列）。
func (m *modelMeta) compositePK() bool { return len(m.pks) > 1 }

// pkColNames 按声明顺序返回全部主键列名（副本，调用方可随意修改）。
func (m *modelMeta) pkColNames() []string {
	out := make([]string, len(m.pks))
	for i, f := range m.pks {
		out[i] = f.colName
	}
	return out
}

func plural(s string) string {
	if s == "" {
		return s
	}
	if strings.HasSuffix(s, "y") &&
		!strings.HasSuffix(s, "ay") && !strings.HasSuffix(s, "ey") &&
		!strings.HasSuffix(s, "oy") && !strings.HasSuffix(s, "uy") {
		return s[:len(s)-1] + "ies"
	}
	switch {
	case strings.HasSuffix(s, "s"), strings.HasSuffix(s, "x"),
		strings.HasSuffix(s, "ch"), strings.HasSuffix(s, "sh"):
		return s + "es"
	}
	return s + "s"
}

// ---- 结构体 ↔ 行 映射 ----
//
// 列映射在列表查询的热路径上：50 行 × 9 列要建 100 个 map、做 900 次 map 查找、
// 并调 50 次 rows.Columns()。但这些开销只与「列集合」有关，与「行」无关 ——
// 同一个查询的每一行，列序与目标字段的对应关系完全相同。
// 所以把它按「结果集列签名」缓存到模型元数据上：每个查询解析一次，而不是每行一次。

// scanSetter 把一个已扫描出的驱动值写入目标字段。
// 由构建计划时按字段类型选定，省掉逐行的类型 switch。
type scanSetter func(fv reflect.Value, val any) error

// scanPlan 一次查询的「结果列 → 字段」映射计划。构建完成后即视为不可变，
// 可被多个并发查询共享。
type scanPlan struct {
	cols   []string // 构建时的列清单，用于哈希碰撞时逐项复核
	fields []int32  // 结果列下标 → meta.fields 下标；-1 表示该列不映射到任何字段
	set    []scanSetter
	// dupCols 记录「同名且都映射到字段」的重复列（按出现顺序去重）。
	// 非空表示结果集有歧义：第 2 个同名列会覆盖第 1 个的值，调用方必须报错，
	// 详见 newRowScannerMeta。
	dupCols []string
}

func (p *scanPlan) matches(cols []string) bool {
	if len(p.cols) != len(cols) {
		return false
	}
	for i := range cols {
		if p.cols[i] != cols[i] {
			return false
		}
	}
	return true
}

// hashCols 对列清单做 FNV-1a，用作「列签名 → 映射计划」的缓存键。
// 用哈希而非拼接后的字符串做键，是为了避开每次查询一次 key 字符串分配。
//
// 它只求分布均匀，**不承担正确性**：哈希碰撞由 scanPlanFor 里的逐列
// p.matches(cols) 复核兜底，撞了也只是多比几次。别把它当唯一标识用。
func hashCols(cols []string) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for _, c := range cols {
		for i := 0; i < len(c); i++ {
			h ^= uint64(c[i])
			h *= prime64
		}
		// 列边界再乘一次：让 ["ab","c"] 与 ["a","bc"] 的字节流走向不同。
		// （早先这里写的是 `h ^= 0`，注释声称是「分隔符」——异或 0 是空操作。）
		h *= prime64
	}
	return h
}

// maxScanPlansPerModel 单个模型缓存的映射计划上限。
//
// 列签名由 SQL 决定，正常程序里是有限个（结构体列集合就那么几种）；
// 但 Select(cols...) 允许拼动态列清单，极端情况下组合数可能失控。
// 到顶后不再缓存（退化成「每次查询重建一次计划」，即改动前的开销），
// 用轻微的性能回退换内存不无限增长。
const maxScanPlansPerModel = 128

// scanPlanFor 取（必要时构建）列清单对应的映射计划。
func (m *modelMeta) scanPlanFor(cols []string) *scanPlan {
	h := hashCols(cols)
	m.scanMu.RLock()
	for _, p := range m.scanPlans[h] {
		if p.matches(cols) {
			m.scanMu.RUnlock()
			return p
		}
	}
	m.scanMu.RUnlock()

	p := m.buildScanPlan(cols)
	m.scanMu.Lock()
	if m.scanPlans == nil {
		m.scanPlans = make(map[uint64][]*scanPlan, 1)
	}
	// 并发构建时可能已有人写入等价计划：不追加重复项。
	for _, old := range m.scanPlans[h] {
		if old.matches(cols) {
			m.scanMu.Unlock()
			return old
		}
	}
	if m.scanPlanCount >= maxScanPlansPerModel {
		m.scanMu.Unlock()
		return p
	}
	m.scanPlans[h] = append(m.scanPlans[h], p)
	m.scanPlanCount++
	m.scanMu.Unlock()
	return p
}

func (m *modelMeta) buildScanPlan(cols []string) *scanPlan {
	p := &scanPlan{
		cols:   append([]string(nil), cols...),
		fields: make([]int32, len(cols)),
		set:    make([]scanSetter, len(cols)),
	}
	for i, c := range cols {
		p.fields[i] = -1
		for j := range m.fields {
			f := &m.fields[j]
			if f.ignore || f.colName != c {
				continue
			}
			// 与旧实现一致：同名列取**最后**一个匹配字段。
			p.fields[i] = int32(j)
			p.set[i] = setterFor(f)
		}
	}
	// 复查重名列：JOIN 多表后 SELECT *（两张表都有 id / name）时，结果集会带两列同名，
	// 上面「取最后一个匹配字段」会让后一列静默覆盖前一列的值 —— 数据级错误且毫无提示。
	// 这里把「同名 + 至少映射到一个字段」的列记下来，交由 newRowScannerMeta 返回错误。
	// 只在确有字段映射时才记录：不映射到任何字段的重复列（如自定义投影里重复出现的
	// 计算列）不会造成错值，保持原有宽松行为。
	if len(cols) > 1 {
		count := make(map[string]int, len(cols))
		for _, c := range cols {
			count[c]++
		}
		seen := make(map[string]bool, len(cols))
		for i, c := range cols {
			if count[c] > 1 && p.fields[i] >= 0 && !seen[c] {
				seen[c] = true
				p.dupCols = append(p.dupCols, c)
			}
		}
	}
	return p
}

// setterFor 按字段类型选定赋值函数。
//
// 先按列语义分流：`,vector` 列交给 setVectorField（驱动交回来的是 "[1,0,0]" 文本，
// 通用兜底会直接报「无法把 string 赋给 []float32」），JSON 列交给 jsonUnmarshalVal。
// 剩下的标量（字符串 / 整数 / 无符号 / 浮点 / 布尔，含其指针形式）做类型特化；
// 其余类型（结构体、切片、map 等）一律回落到通用的 setField，行为与未特化时一致。
func setterFor(f *fieldInfo) scanSetter {
	if f.vector {
		// 向量列必须走专用 setter：驱动交回来的是 "[1,0,0]" 这样的**文本**，
		// 落到 []float32 / [3]float32 字段上，通用兜底只会报
		// "orm: 无法把 string 赋给 []float32 字段"。
		dim := f.vectorDim
		return func(fv reflect.Value, val any) error { return setVectorField(fv, val, dim) }
	}
	if f.json {
		return jsonUnmarshalVal
	}
	t := f.typ
	if t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.String:
		return setStringField
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return setIntField
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return setUintField
	case reflect.Float32, reflect.Float64:
		return setFloatField
	case reflect.Bool:
		return setBoolField
	}
	return setField
}

// rowScanner 绑定一次结果集：复用扫描缓冲，逐行写入目标结构体。
//
// 每个**查询**构造一次（而不是每行一次）是关键 —— 缓冲与映射计划都与行无关。
// 注意它持有可变状态（vals），不可跨 goroutine 共享。
type rowScanner struct {
	plan *scanPlan
	meta *modelMeta // 用于按 fieldInfo.idx 定位字段（嵌入字段的路径是多级的）
	vals []any
	ptrs []any
}

// newRowScanner 构造行扫描器。sample 只用于取模型元数据，传 *T 或值为 nil 的 *T 均可。
func newRowScanner(rows *sql.Rows, sample any) (*rowScanner, error) {
	return newRowScannerMeta(rows, getMetaOf(reflect.ValueOf(sample)))
}

// newRowScannerMeta 与 newRowScanner 同义，只是直接给定模型元数据。
func newRowScannerMeta(rows *sql.Rows, meta *modelMeta) (*rowScanner, error) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	plan := meta.scanPlanFor(cols)
	// 结果集带重名列时立刻报错，而不是「最后一个同名列静默胜出」：
	// 后者会把不想要的那一列的值写进字段（如 JOIN 后 SELECT *，两表都有 id，
	// 结构体的 Id 拿到的是被 JOIN 表的值），既不报错也无任何提示。
	if len(plan.dupCols) > 0 {
		return nil, fmt.Errorf("orm: 结果集中列名 %s 重复出现，无法确定各自映射到哪个字段（多表 JOIN 后 SELECT * 时常见）："+
			"请用 Select 显式指定列，必要时用 AS 起唯一别名",
			"`"+strings.Join(plan.dupCols, "`, `")+"`")
	}
	s := &rowScanner{
		plan: plan,
		meta: meta,
		vals: make([]any, len(cols)),
		ptrs: make([]any, len(cols)),
	}
	for i := range s.vals {
		s.ptrs[i] = &s.vals[i]
	}
	return s, nil
}

// scanInto 扫描当前行并写入 dest（*T）；调用前须已 rows.Next()。
func (s *rowScanner) scanInto(rows *sql.Rows, dest any) error {
	if err := rows.Scan(s.ptrs...); err != nil {
		return err
	}
	rv := reflect.ValueOf(dest).Elem()
	fields, setters, vals := s.plan.fields, s.plan.set, s.vals
	for i, fi := range fields {
		if fi < 0 {
			continue
		}
		// 按 fieldInfo.idx 定位：嵌入字段被扁平化后路径是多级的，
		// fields 里的下标也不再等于结构体字段下标。
		if err := setters[i](rv.FieldByIndex(s.meta.fields[fi].idx), vals[i]); err != nil {
			return err
		}
	}
	return nil
}

// scanStruct 扫描当前行为单个结构体。
// 列表场景请改用 newRowScanner 复用扫描器（省掉逐行的缓冲分配与计划查找）。
func scanStruct(rows *sql.Rows, dest any) error {
	s, err := newRowScanner(rows, dest)
	if err != nil {
		return err
	}
	return s.scanInto(rows, dest)
}

// jsonUnmarshalVal 把驱动返回的 JSON 文本（[]byte/string）反序列化到结构体字段；
// 字段为指针时自动分配底层对象。
func jsonUnmarshalVal(fv reflect.Value, val any) error {
	var data []byte
	switch v := val.(type) {
	case nil:
		if fv.Kind() == reflect.Ptr {
			fv.Set(reflect.Zero(fv.Type()))
		}
		return nil
	case []byte:
		data = v
	case string:
		data = []byte(v)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("orm: 无法序列化 JSON 值: %w", err)
		}
		data = b
	}
	target := fv
	if fv.Kind() == reflect.Ptr {
		if fv.IsNil() {
			fv.Set(reflect.New(fv.Type().Elem()))
		}
		target = fv.Elem()
	}
	return json.Unmarshal(data, target.Addr().Interface())
}

// prepareTarget 处理 NULL 与指针字段，返回真正应当被写入的目标值。
// ok=false 表示值为 NULL 且已处理完毕（指针字段置 nil、非指针保持零值），调用方直接返回。
func prepareTarget(fv reflect.Value, val any) (reflect.Value, bool) {
	if val == nil {
		if fv.Kind() == reflect.Ptr {
			fv.Set(reflect.Zero(fv.Type()))
		}
		return reflect.Value{}, false
	}
	if fv.Kind() == reflect.Ptr {
		if fv.IsNil() {
			fv.Set(reflect.New(fv.Type().Elem()))
		}
		return fv.Elem(), true
	}
	return fv, true
}

// ---- 向量列 ----

// parseVectorText 解析向量列的文本形式（pgvector 的 "[1,2,3]"、以及 MySQL
// STRING_TO_VECTOR / TO_VECTOR 的输出格式），返回各分量。
// 空向量 "[]" 返回空切片（不是错误）。
func parseVectorText(s string) ([]float64, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	parts := strings.Split(s, ",")
	out := make([]float64, len(parts))
	for i, p := range parts {
		f, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil {
			return nil, fmt.Errorf("orm: 向量文本第 %d 个分量 %q 无法解析：%w", i, strings.TrimSpace(p), err)
		}
		out[i] = f
	}
	return out, nil
}

// looksLikeVectorText 判断驱动返回的字节串是文本形式（"[1,2,3]"）还是 MySQL 的二进制形式。
//
// 只看跳过前导空白后的第一个字节是不是 '['：PG 与 MySQL 的 VECTOR_TO_STRING / FROM_VECTOR
// 都产出列表文本；而 MySQL 的 VECTOR 列本身按 BLOB 返回二进制，首字节是某个 float32
// 的最低有效字节，是 '['（0x5B）的概率极低 —— 即便撞上，后续的维度校验也会把它拦下来。
func looksLikeVectorText(b []byte) bool {
	for _, c := range b {
		switch c {
		case ' ', '\t', '\n', '\r':
			continue
		}
		return c == '['
	}
	return false
}

// parseVectorBinary 解码 MySQL 的 VECTOR 二进制形式。
//
// MySQL 的 VECTOR 列底层是 BLOB：N 个小端序 IEEE-754 单精度浮点依次排布
// （官方 worklog 原文 "Field_vector : public Field_blob"，精度 = sizeof(float)）。
// 文档样例可逐字节核对：STRING_TO_VECTOR("[3.14,2024,18]") = 0xC3F548400000FD4400009041
//   - 3.14f = 0x4048F5C3 → 小端字节 C3 F5 48 40
//   - 2024f = 0x44FD0000 → 小端字节 00 00 FD 44
//   - 18f = 0x41900000 → 小端字节 00 00 90 41
//
// 也就是说 MySQL 下 `SELECT emb FROM t` 拿回的是裸字节、而不是 "[..]" 文本 —— 读路径必须
// 自己解码，否则向量列会「写得进去、读不回来」（PG 走文本、MySQL 走二进制，两条路都要通）。
func parseVectorBinary(b []byte, dim int) ([]float64, error) {
	if len(b)%4 != 0 {
		return nil, fmt.Errorf("orm: 向量二进制长度 %d 不是 4 的倍数（MySQL 每个分量 4 字节单精度浮点）", len(b))
	}
	n := len(b) / 4
	if dim > 0 && n != dim {
		return nil, fmt.Errorf("orm: 向量二进制解出 %d 维，与字段声明的 %d 维不符（db tag 的 ,vector(%d)）", n, dim, dim)
	}
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		out[i] = float64(math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:])))
	}
	return out, nil
}

// parseVectorPayload 按载荷形态分派：文本（"[1,2,3]"）走文本解析，其余按 MySQL 的
// VECTOR 二进制解码。空载荷返回空切片（真正的 SQL NULL 由 prepareTarget 在上层处理）。
func parseVectorPayload(b []byte, dim int) ([]float64, error) {
	if len(b) == 0 {
		return nil, nil
	}
	if looksLikeVectorText(b) {
		return parseVectorText(string(b))
	}
	return parseVectorBinary(b, dim)
}

// setVectorField 把驱动返回的向量值写回 []float32 / []float64 / 其定长数组字段。
//
// 背景：写方向的序列化（serializeVector：[]float32 → "[..]"）早就有了，读方向却一直
// 缺 —— 于是「向量列能写进去、读不回来」：PG 的 vector 列经驱动交回的是文本，落到
// []float32 字段上会报 `orm: 无法把 string 赋给 []float32 字段`。RAG 场景里检索结果
// 本身就要读向量列（拿去做二次召回 / 展示），这个缺口必须在框架层补上，
// 否则每个调用方都要退回 RawQuery。
//
// dim > 0（db tag 写了 ,vector(N)）时校验维度，不一致直接报错 —— 静默截断/补零
// 只会把问题推迟到更难定位的地方。
func setVectorField(fv reflect.Value, val any, dim int) error {
	target, ok := prepareTarget(fv, val)
	if !ok {
		return nil
	}
	var floats []float64
	switch v := val.(type) {
	case []float64:
		floats = v
	case []float32:
		floats = make([]float64, len(v))
		for i, x := range v {
			floats[i] = float64(x)
		}
	case string:
		parsed, err := parseVectorPayload([]byte(v), dim)
		if err != nil {
			return err
		}
		floats = parsed
	case []byte:
		parsed, err := parseVectorPayload(v, dim)
		if err != nil {
			return err
		}
		floats = parsed
	default:
		return fmt.Errorf("orm: 无法把 %T 解析为向量（期望 \"[..]\" 文本或浮点切片）", val)
	}
	if dim > 0 && len(floats) != dim {
		return fmt.Errorf("orm: 向量维度不匹配：字段声明为 %d 维（db tag 的 ,vector(%d)），数据库返回 %d 维",
			dim, dim, len(floats))
	}

	setElem := func(ev reflect.Value, f float64) {
		if ev.Kind() == reflect.Float32 {
			ev.SetFloat(float64(float32(f)))
			return
		}
		ev.SetFloat(f)
	}
	switch target.Kind() {
	case reflect.Slice:
		out := reflect.MakeSlice(target.Type(), len(floats), len(floats))
		for i, f := range floats {
			setElem(out.Index(i), f)
		}
		target.Set(out)
	case reflect.Array:
		if target.Len() != len(floats) {
			return fmt.Errorf("orm: 向量维度不匹配：字段是 [%d]，数据库返回 %d 维",
				target.Len(), len(floats))
		}
		for i, f := range floats {
			setElem(target.Index(i), f)
		}
	default:
		return fmt.Errorf("orm: 向量列的字段类型应为 []float32 / []float64 或其定长数组，实际 %s", target.Type())
	}
	return nil
}

// ---- 按类别赋值。target 必须已是解引用后、非 NULL 的目标值。----

func assignString(target reflect.Value, val any) error {
	switch v := val.(type) {
	case string:
		target.SetString(v)
	case []byte:
		target.SetString(string(v))
	default:
		target.SetString(fmt.Sprint(v))
	}
	return nil
}

func assignInt(target reflect.Value, val any) error {
	switch v := val.(type) {
	case int64:
		target.SetInt(v)
	case int:
		target.SetInt(int64(v))
	case float64:
		target.SetInt(int64(v))
	case []byte:
		n, err := parseIntLike(string(v), target.Type())
		if err != nil {
			return err
		}
		target.SetInt(n)
	case string:
		n, err := parseIntLike(v, target.Type())
		if err != nil {
			return err
		}
		target.SetInt(n)
	default:
		return fmt.Errorf("orm: 无法把 %T 赋给 int 字段", val)
	}
	return nil
}

// parseIntLike 把数据库交回的文本 / 字节形式解析成整数。
//
// 此前 strconv 的错误被一律丢弃（`n, _ := strconv.ParseInt(...)`），于是
// PostgreSQL NUMERIC(10,2) / MySQL DECIMAL 返回 "9.50" 映射到整型字段时，
// 字段被**静默置 0** —— 不报错、不告警，读出来的数全是 0，排查时只会怀疑数据。
//
// 先按整型解析；失败再按浮点解析，且只接受「数值恰好是整数」的情形（"9.00" → 9，
// lib/pq 把 numeric 交回 []byte 时很常见）。真正带小数的值说明列类型与字段类型
// 不匹配（小数列映射到 int 字段），报错而不是截断 —— 截断同样是静默做错事。
func parseIntLike(s string, target reflect.Type) (int64, error) {
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n, nil
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsInf(f, 0) && f == math.Trunc(f) {
		return int64(f), nil
	}
	return 0, fmt.Errorf("orm: 数据库返回的 %q 无法赋给整型字段（%s）：既不是整数文本，也不是整数值的数值。"+
		"常见原因是 NUMERIC / DECIMAL 这类小数列映射到了整型字段 —— 请把字段类型改成 float64 / string，"+
		"或在 SQL 里显式取整", s, target)
}

// parseUintLike 同 parseIntLike 的无符号版本（负值同样是类型不匹配，一并报错）。
func parseUintLike(s string, target reflect.Type) (uint64, error) {
	if n, err := strconv.ParseUint(s, 10, 64); err == nil {
		return n, nil
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsInf(f, 0) && f == math.Trunc(f) && f >= 0 {
		return uint64(f), nil
	}
	return 0, fmt.Errorf("orm: 数据库返回的 %q 无法赋给无符号整型字段（%s）：既不是非负整数文本，"+
		"也不是整数值的数值。常见原因是 NUMERIC / DECIMAL 这类小数列映射到了整型字段 —— "+
		"请把字段类型改成 float64 / string，或在 SQL 里显式取整", s, target)
}

func assignUint(target reflect.Value, val any) error {
	switch v := val.(type) {
	case int64:
		target.SetUint(uint64(v))
	case uint64:
		target.SetUint(v)
	case float64:
		target.SetUint(uint64(v))
	case []byte:
		n, err := parseUintLike(string(v), target.Type())
		if err != nil {
			return err
		}
		target.SetUint(n)
	case string:
		n, err := parseUintLike(v, target.Type())
		if err != nil {
			return err
		}
		target.SetUint(n)
	default:
		return fmt.Errorf("orm: 无法把 %T 赋给 uint 字段", val)
	}
	return nil
}

func assignFloat(target reflect.Value, val any) error {
	switch v := val.(type) {
	case float64:
		target.SetFloat(v)
	case int64:
		target.SetFloat(float64(v))
	case []byte:
		f, err := strconv.ParseFloat(string(v), 64)
		if err != nil {
			// 与整型同口径：解析失败不能静默置 0（"¥1,234" 这类带符号的文本、
			// 或列类型与字段类型不匹配时，读出来全是 0 且不报错，最难排查）。
			return fmt.Errorf("orm: 数据库返回的 %q 无法赋给浮点字段（%s）：%v", string(v), target.Type(), err)
		}
		target.SetFloat(f)
	case string:
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return fmt.Errorf("orm: 数据库返回的 %q 无法赋给浮点字段（%s）：%v", v, target.Type(), err)
		}
		target.SetFloat(f)
	default:
		return fmt.Errorf("orm: 无法把 %T 赋给 float 字段", val)
	}
	return nil
}

func assignBool(target reflect.Value, val any) error {
	switch v := val.(type) {
	case bool:
		target.SetBool(v)
	case int64:
		target.SetBool(v != 0)
	default:
		return fmt.Errorf("orm: 无法把 %T 赋给 bool 字段", val)
	}
	return nil
}

// assignGeneric 兜底：按可赋值 / 可转换处理（结构体、time.Time、自定义类型等）。
func assignGeneric(target reflect.Value, val any) error {
	rv2 := reflect.ValueOf(val)
	if rv2.Type().AssignableTo(target.Type()) {
		target.Set(rv2)
		return nil
	}
	if rv2.Type().ConvertibleTo(target.Type()) {
		target.Set(rv2.Convert(target.Type()))
		return nil
	}
	return fmt.Errorf("orm: 无法把 %T 赋给 %s 字段", val, target.Type())
}

// setField 把数据库驱动返回的原始值（int64/string/[]byte/float64/time.Time 等）
// 安全地赋给结构体字段，处理常见的类型不匹配。
//
// 字段类型已知时，映射计划会直接选到下面那组特化函数，省掉这里的 Kind 判断；
// 本函数是「类型不在特化范围内」时的通用入口，行为与特化前完全一致。
func setField(fv reflect.Value, val any) error {
	target, ok := prepareTarget(fv, val)
	if !ok {
		return nil
	}
	switch target.Kind() {
	case reflect.String:
		return assignString(target, val)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return assignInt(target, val)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return assignUint(target, val)
	case reflect.Float32, reflect.Float64:
		return assignFloat(target, val)
	case reflect.Bool:
		return assignBool(target, val)
	default:
		return assignGeneric(target, val)
	}
}

// ---- 特化 setter：与 setField 的各分支完全同义，只是省掉了逐行的 Kind 判断。----

func setStringField(fv reflect.Value, val any) error {
	target, ok := prepareTarget(fv, val)
	if !ok {
		return nil
	}
	return assignString(target, val)
}

func setIntField(fv reflect.Value, val any) error {
	target, ok := prepareTarget(fv, val)
	if !ok {
		return nil
	}
	return assignInt(target, val)
}

func setUintField(fv reflect.Value, val any) error {
	target, ok := prepareTarget(fv, val)
	if !ok {
		return nil
	}
	return assignUint(target, val)
}

func setFloatField(fv reflect.Value, val any) error {
	target, ok := prepareTarget(fv, val)
	if !ok {
		return nil
	}
	return assignFloat(target, val)
}

func setBoolField(fv reflect.Value, val any) error {
	target, ok := prepareTarget(fv, val)
	if !ok {
		return nil
	}
	return assignBool(target, val)
}

// ---- 元数据辅助 ----

func fieldByCol(ev reflect.Value, meta *modelMeta, col string) reflect.Value {
	for i := range meta.fields {
		if meta.fields[i].colName == col {
			// 嵌入字段扁平化后路径是多级的，且 meta.fields 的下标不再等于结构体字段
			// 下标（忽略字段也占位），必须按记录的 idx 取。
			return ev.FieldByIndex(meta.fields[i].idx)
		}
	}
	return reflect.Value{}
}

// fieldInfoForCol 返回某列对应的字段元数据（用于判断是否为 JSON 字段）。
func fieldInfoForCol(meta *modelMeta, col string) *fieldInfo {
	for i := range meta.fields {
		if meta.fields[i].colName == col {
			return &meta.fields[i]
		}
	}
	return nil
}

// argFor 返回字段在写入（INSERT/UPDATE）时应绑定的参数值。
// JSON 字段先 marshal 成 []byte，再交由驱动以 JSON 文本写入。
func argFor(meta *modelMeta, ev reflect.Value, col string) (any, error) {
	fi := fieldInfoForCol(meta, col)
	fv := fieldByCol(ev, meta, col)
	if fi != nil && fi.json {
		return json.Marshal(fv.Interface())
	}
	if fi != nil && fi.vector {
		return serializeVector(fv.Interface()), nil
	}
	return fv.Interface(), nil
}

func writableCols(meta *modelMeta) []string {
	var cols []string
	for i := range meta.fields {
		f := meta.fields[i]
		if f.ignore || f.autoInc || f.logic {
			continue
		}
		cols = append(cols, f.colName)
	}
	return cols
}

func updateCols(meta *modelMeta) []string {
	var cols []string
	for i := range meta.fields {
		f := meta.fields[i]
		if f.ignore || f.pk || f.autoInc || f.logic {
			continue
		}
		cols = append(cols, f.colName)
	}
	return cols
}

// parseVectorDim 从 db tag 的分段（如 "vector(1536)"）解析向量维度；
// 无括号或非数字时返回 0（表示未指定维度）。
func parseVectorDim(seg string) int {
	seg = strings.TrimSpace(seg)
	open := strings.Index(seg, "(")
	close := strings.Index(seg, ")")
	if open < 0 || close < open+1 {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(seg[open+1 : close]))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// isTimeType 判断字段类型是否为 time.Time（含指针形式），用于决定逻辑删除的「未删除」判定。
func isTimeType(t reflect.Type) bool {
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	return t == reflect.TypeOf(time.Time{})
}

// isBoolType 判断字段类型是否为 bool（含指针形式）。
func isBoolType(t reflect.Type) bool {
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	return t.Kind() == reflect.Bool
}

// isIntType 判断字段类型是否为整数（含指针形式）。
func isIntType(t reflect.Type) bool {
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return true
	}
	return false
}

func quoteCols(cols []string, d Dialect) string {
	q := make([]string, len(cols))
	for i, c := range cols {
		q[i] = d.QuoteIdent(c)
	}
	return strings.Join(q, ", ")
}

// setFieldValue 把自增主键（LastInsertId 返回 int64）回填到字段。
//
// 类型不配套时返回 error 而不是静默跳过：此前非整型主键拿到 id 后什么也不做，
// Insert 返回 nil、实体的主键字段却永远是零值 —— 后续 UpdateById / DeleteById
// 拿着零值主键去操作，要么改不动任何行，要么（条件被折叠时）打到别的行上。
// 解析期的 validateFieldModifiers 已经拦过 `,autoincrement` 打在非整型字段上，
// 这里兜的是「非自增字段但代码路径仍走到回填」的情形（如主键类型后来被改名）。
func setFieldValue(fv reflect.Value, id int64) error {
	if !fv.IsValid() {
		return nil
	}
	if fv.Kind() == reflect.Ptr {
		if fv.IsNil() {
			fv.Set(reflect.New(fv.Type().Elem()))
		}
		fv = fv.Elem()
	}
	switch fv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		fv.SetInt(id)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		fv.SetUint(uint64(id))
	default:
		return fmt.Errorf("orm: 自增主键回填失败：主键字段类型是 %s，无法承接 LastInsertId 返回的 int64。"+
			"请把主键改为整型（int / int64 / uint 等）", fv.Type())
	}
	return nil
}
