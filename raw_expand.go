package orm

import (
	"database/sql/driver"
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// 原生 SQL 的参数展开：把切片参数批量展开成占位符列表（`IN (?)` → `IN (?, ?, ?)`），
// 让 RawQuery / RawOne / RawExec / RawIter 不必再手工拼接 `?, ?, ?`。
//
// 设计要点：
//   - **零侵入**：没有切片参数时完全不解析 SQL（原样透传 query/args），
//     已有调用方的行为与性能不受影响；
//   - **必须做词法跳过**：占位符只在「代码段」里识别，字符串字面量 / 引号标识符 /
//     注释 / PG dollar-quoted 字符串里的 `?`、`$1` 一律不算，否则
//     `WHERE note = 'what?' AND id IN (?)` 会被改写出错位的 SQL；
//   - **方言感知**：MySQL 字符串/标识符支持反斜杠转义与 `#` 行注释、PG 支持嵌套块注释
//     与 `$tag$...$tag$`、SQLite 支持方括号标识符与 `--`/`/* */` —— 按方言跳过才能
//     正确判断「哪些字符在字符串里」；
//   - **两种占位符风格**：`?`（MySQL / SQLite）按出现顺序消耗参数；`$n`（PG）允许
//     乱序与重复引用，展开时统一重编号并重建参数数组；
//   - **空切片 = 空集合**：`IN (?)` 且切片为空时，语义上等价于数学空集 ——
//     IN 恒假、NOT IN 恒真。不能简单写成 `IN (NULL)`（NOT IN 会因三值逻辑恒为
//     UNKNOWN、静默返回 0 行），也不能写成 `IN (SELECT NULL WHERE 1 = 0)`：
//     PostgreSQL 会把子查询里的 NULL 定成 text，`bigint IN (SELECT NULL ...)`
//     直接报 operator does not exist: bigint = text（真库实测）。因此空切片在
//     IN 列表位置被改写为谓词 `IN (NULL) IS TRUE`（正）或 `IN (NULL) IS NOT FALSE`
//     （NOT IN，改写掉 NOT）：`x IN (NULL)` 对任意类型都是 UNKNOWN，`IS TRUE`
//     得假、`IS NOT FALSE` 得真，三方言实测一致，且不依赖列类型。
//     空切片只允许出现在 `IN (?)` / `IN ?`（含 NOT IN）这一种位置；其它位置
//     （如 `SELECT ?`、`IN (?, ?)` 中混有空切片）无法语义等价展开，返回
//     ErrInvalidArgument 而不是拼出非法 SQL。

// expandRawArgs 是原生 SQL 参数展开的统一入口。仅当 args 中存在可展开的切片
// （或定长数组）时才解析 SQL；否则原样返回，不做任何分配与改写。
func expandRawArgs(db *DB, query string, args []any) (string, []any, error) {
	hasSlice := false
	for _, a := range args {
		if isExpandableSliceArg(a) {
			hasSlice = true
			break
		}
	}
	if !hasSlice {
		return query, args, nil
	}
	ph := db.dialect.Placeholder(1)
	dk := dialectKind(db.dialect)
	switch {
	case ph == "?":
		return expandQuestionArgs(query, args, dk)
	case strings.HasPrefix(ph, "$"):
		if !isAllDigits(ph[1:]) {
			return "", nil, fmt.Errorf("orm: 原生 SQL 切片参数展开不支持占位符 %q：%w", ph, ErrNotSupported)
		}
		return expandNumberedArgs(query, args, "$", dk)
	default:
		return "", nil, fmt.Errorf("orm: 原生 SQL 切片参数展开不支持当前方言的占位符 %q：%w", ph, ErrNotSupported)
	}
}

// isExpandableSliceArg 判断一个实参是否按切片展开。
//
// 排除两类「长得像切片、实际是标量」的参数：
//   - 元素为 uint8 的切片/数组（[]byte、json.RawMessage、自定义字节类型）：
//     驱动约定它就是二进制/文本标量，展开成数字列表毫无意义；
//   - 实现 driver.Valuer 的类型：由它自己决定如何交给驱动（如 pgtype、自定义包装），
//     框架不应该替它拆开。
//
// 空切片与 nil 切片都算可展开，展开为空集（见 expandRawArgs 注释）。
func isExpandableSliceArg(a any) bool {
	if a == nil {
		return false
	}
	if _, ok := a.(driver.Valuer); ok {
		return false
	}
	v := reflect.ValueOf(a)
	switch v.Kind() {
	case reflect.Slice, reflect.Array:
		return v.Type().Elem().Kind() != reflect.Uint8
	}
	return false
}

// sliceElems 把切片/数组实参展开成 []any。
func sliceElems(v reflect.Value) []any {
	out := make([]any, v.Len())
	for i := 0; i < v.Len(); i++ {
		out[i] = v.Index(i).Interface()
	}
	return out
}

// rawPlaceholderSpan 描述 query 中的一个占位符区间。
type rawPlaceholderSpan struct {
	start, end int
	num        int // 编号占位符（$n）的序号；? 占位符为 0
}

// rawPlaceholders 词法扫描 query，返回所有代码段里的占位符位置。
// numbered=false 识别 `?`；numbered=true 识别 `$<digits>`（并应用 PG dollar-quote 跳过规则）。
func rawPlaceholders(query string, numbered bool, dk string) ([]rawPlaceholderSpan, error) {
	var out []rawPlaceholderSpan
	n := len(query)
	mysql := dk == "mysql"
	pg := dk == "postgres"
	sqlite := dk == "sqlite"
	for i := 0; i < n; {
		c := query[i]
		switch {
		case c == '\'':
			// PG 的 escaped string（E'...' / e'...'）里反斜杠转义引号；
			// MySQL 默认模式（未开 NO_BACKSLASH_ESCAPES）也支持反斜杠转义；
			// SQLite 与 PG 标准字符串只有 '' 一种转义。
			i = skipSQLQuoted(query, i, '\'', mysql || (pg && isEStringPrefix(query, i)))
		case c == '"':
			i = skipSQLQuoted(query, i, '"', mysql)
		case c == '`':
			i = skipSQLQuoted(query, i, '`', mysql)
		case c == '[' && sqlite:
			// SQLite 的方括号标识符 [col name]：内部不识别转义，遇第一个 ] 结束。
			if j := strings.IndexByte(query[i+1:], ']'); j >= 0 {
				i += j + 2
			} else {
				i = n
			}
		case c == '-' && i+1 < n && query[i+1] == '-':
			i = skipSQLLineComment(query, i+2)
		case c == '#' && mysql:
			i = skipSQLLineComment(query, i+1)
		case c == '/' && i+1 < n && query[i+1] == '*':
			i = skipSQLBlockComment(query, i+2, pg)
		case numbered && c == '$':
			if i+1 < n && isASCIIDigit(query[i+1]) && (i == 0 || !isSQLIdentChar(query[i-1])) {
				j := i + 1
				for j < n && isASCIIDigit(query[j]) {
					j++
				}
				num, err := strconv.Atoi(query[i+1 : j])
				if err != nil || num < 1 {
					return nil, fmt.Errorf("orm: 原生 SQL 中的占位符 %q 不合法：%w", query[i:j], ErrInvalidArgument)
				}
				out = append(out, rawPlaceholderSpan{start: i, end: j, num: num})
				i = j
				continue
			}
			if pg {
				if end, ok := skipPGDollarQuoted(query, i); ok {
					i = end
					continue
				}
			}
			i++
		case !numbered && c == '?':
			out = append(out, rawPlaceholderSpan{start: i, end: i + 1})
			i++
		default:
			i++
		}
	}
	return out, nil
}

// expandQuestionArgs 展开位置型（`?`）占位符 SQL：
// 第 i 个 `?` 对应 args[i]，切片替换为连续 `?`（必要时补外层括号）。
func expandQuestionArgs(query string, args []any, dk string) (string, []any, error) {
	spans, err := rawPlaceholders(query, false, dk)
	if err != nil {
		return "", nil, err
	}
	if len(spans) != len(args) {
		return "", nil, fmt.Errorf("orm: 原生 SQL 占位符数量（%d）与参数个数（%d）不一致：%w",
			len(spans), len(args), ErrInvalidArgument)
	}
	for _, sp := range spans {
		// SQLite 的 ?NNN 编号占位符与顺序展开无法共存：`?2` 在前面的 `?` 展开后序号会整体错位。
		if sp.end < len(query) && isASCIIDigit(query[sp.end]) {
			return "", nil, fmt.Errorf("orm: 原生 SQL 使用了 ?NNN 编号占位符，无法与切片展开混用：%w", ErrNotSupported)
		}
	}
	var b strings.Builder
	b.Grow(len(query) + 16*len(args))
	outArgs := make([]any, 0, len(args))
	last := 0
	for i, sp := range spans {
		arg := args[i]
		if isExpandableSliceArg(arg) {
			items := sliceElems(reflect.ValueOf(arg))
			if len(items) == 0 {
				from, to, repl, err := emptySliceReplacement(query, sp.start, sp.end)
				if err != nil {
					return "", nil, err
				}
				if from < last {
					return "", nil, fmt.Errorf("orm: 空切片占位符改写区间重叠：%w", ErrInvalidArgument)
				}
				b.WriteString(query[last:from])
				b.WriteString(repl)
				last = to
				continue
			}
			b.WriteString(query[last:sp.start])
			inParens := inSQLParens(query, sp.start, sp.end)
			b.WriteString(renderExpandedItems(len(items), inParens, func(int) string { return "?" }))
			outArgs = append(outArgs, items...)
		} else {
			b.WriteString(query[last:sp.start])
			b.WriteString(query[sp.start:sp.end])
			outArgs = append(outArgs, arg)
		}
		last = sp.end
	}
	b.WriteString(query[last:])
	return b.String(), outArgs, nil
}

// expandNumberedArgs 展开编号型（`$n`）占位符 SQL：
// 按首次出现顺序为每个实参（切片逐元素）分配新的连续 $1..$k，并重建 args。
// 同一个 $n 重复出现时复用同一组新编号（与 PG 允许重复引用同一参数的语义一致）。
func expandNumberedArgs(query string, args []any, prefix, dk string) (string, []any, error) {
	spans, err := rawPlaceholders(query, true, dk)
	if err != nil {
		return "", nil, err
	}
	if len(spans) == 0 {
		return "", nil, fmt.Errorf("orm: 原生 SQL 没有占位符，却传入了可展开的切片参数（共 %d 个参数）：%w",
			len(args), ErrInvalidArgument)
	}
	type numberedItem struct {
		isSlice bool
		phs     []string // 非空：元素对应的新占位符；isSlice 且为空：空集合
	}
	seen := make(map[int]numberedItem, len(args))
	outArgs := make([]any, 0, len(args))
	ref := func(old int) (numberedItem, error) {
		if it, ok := seen[old]; ok {
			return it, nil
		}
		if old < 1 || old > len(args) {
			return numberedItem{}, fmt.Errorf("orm: 原生 SQL 的占位符 $%d 超出参数范围（共 %d 个参数）：%w",
				old, len(args), ErrInvalidArgument)
		}
		arg := args[old-1]
		it := numberedItem{}
		if isExpandableSliceArg(arg) {
			it.isSlice = true
			items := sliceElems(reflect.ValueOf(arg))
			it.phs = make([]string, len(items))
			for k, item := range items {
				outArgs = append(outArgs, item)
				it.phs[k] = prefix + strconv.Itoa(len(outArgs))
			}
		} else {
			outArgs = append(outArgs, arg)
			it.phs = []string{prefix + strconv.Itoa(len(outArgs))}
		}
		seen[old] = it
		return it, nil
	}
	var b strings.Builder
	b.Grow(len(query) + 16*len(args))
	last := 0
	for _, sp := range spans {
		it, err := ref(sp.num)
		if err != nil {
			return "", nil, err
		}
		if it.isSlice && len(it.phs) == 0 {
			from, to, repl, err := emptySliceReplacement(query, sp.start, sp.end)
			if err != nil {
				return "", nil, err
			}
			if from < last {
				return "", nil, fmt.Errorf("orm: 空切片占位符改写区间重叠：%w", ErrInvalidArgument)
			}
			b.WriteString(query[last:from])
			b.WriteString(repl)
			last = to
			continue
		}
		b.WriteString(query[last:sp.start])
		inParens := inSQLParens(query, sp.start, sp.end)
		if it.isSlice {
			b.WriteString(renderExpandedItems(len(it.phs), inParens, func(i int) string { return it.phs[i] }))
		} else {
			b.WriteString(it.phs[0])
		}
		last = sp.end
	}
	b.WriteString(query[last:])
	for old := 1; old <= len(args); old++ {
		if _, ok := seen[old]; !ok {
			return "", nil, fmt.Errorf("orm: 原生 SQL 占位符与参数不匹配：%w：第 %d 个参数没有对应的 $%d 占位符",
				ErrInvalidArgument, old, old)
		}
	}
	return b.String(), outArgs, nil
}

// emptySliceReplacement 判定空切片占位符是否处于 IN 列表位置
// （`expr IN (?)` / `expr NOT IN (?)` / `expr IN ?` / `expr NOT IN ?`），
// 返回需整体替换的区间 [from,to) 与替换后的谓词片段。
// 空列表必须作为整个 IN 列表出现：混在 `IN (?, ?)` 里或出现在其它表达式位置时，
// 无法在不了解类型与上下文的前提下语义等价展开，返回 ErrInvalidArgument。
func emptySliceReplacement(query string, start, end int) (from, to int, repl string, err error) {
	bad := func() (int, int, string, error) {
		return 0, 0, "", fmt.Errorf("orm: 空切片参数只能用于 IN 列表占位符（如 id IN (?) / id NOT IN ($1)），"+
			"当前位置（字节 %d）无法语义等价展开：%w", start, ErrInvalidArgument)
	}
	// 向后跳过空白：可选的一对紧邻括号 IN ( ? )
	i := start - 1
	for i >= 0 && isSQLSpace(query[i]) {
		i--
	}
	before := start
	to = end
	if i >= 0 && query[i] == '(' {
		before = i
		j := end
		for j < len(query) && isSQLSpace(query[j]) {
			j++
		}
		if j >= len(query) || query[j] != ')' {
			return bad()
		}
		to = j + 1
	}
	// 括号之前（或无括号占位符之前）必须是关键字 IN
	k := before - 1
	for k >= 0 && isSQLSpace(query[k]) {
		k--
	}
	if k < 0 {
		return bad()
	}
	wordEnd := k + 1
	ws := wordEnd
	for ws > 0 && isASCIIAlpha(query[ws-1]) {
		ws--
	}
	if !strings.EqualFold(query[ws:wordEnd], "IN") ||
		(ws > 0 && isSQLIdentChar(query[ws-1])) ||
		(wordEnd < len(query) && isSQLIdentChar(query[wordEnd])) {
		return bad()
	}
	from = ws
	negated := false
	// IN 之前可选 NOT（完整单词）
	m := ws - 1
	for m >= 0 && isSQLSpace(query[m]) {
		m--
	}
	if m >= 0 {
		notEnd := m + 1
		nws := notEnd
		for nws > 0 && isASCIIAlpha(query[nws-1]) {
			nws--
		}
		if strings.EqualFold(query[nws:notEnd], "NOT") &&
			(nws == 0 || !isSQLIdentChar(query[nws-1])) &&
			(notEnd == len(query) || !isSQLIdentChar(query[notEnd])) {
			negated = true
			from = nws
		}
	}
	if negated {
		return from, to, "IN (NULL) IS NOT FALSE", nil
	}
	return from, to, "IN (NULL) IS TRUE", nil
}

func isASCIIAlpha(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// renderExpandedItems 把 n 个元素渲染成占位符列表。
// inParens 表示占位符本身已被一对括号包住（`IN (?)`）：
// 是则只输出列表内容，否则补上外层括号（`IN ?` → `IN (?, ?)`）。
func renderExpandedItems(n int, inParens bool, ph func(i int) string) string {
	phs := make([]string, n)
	for i := range phs {
		phs[i] = ph(i)
	}
	inner := strings.Join(phs, ", ")
	if inParens {
		return inner
	}
	return "(" + inner + ")"
}

// inSQLParens 判断区间 [start,end) 是否被一对紧邻的括号包住（中间只隔空白）：
// `IN (?)` → true；`IN ?` / `(?) + ?` → false。
// 只用于决定展开时要不要补外层括号，注释夹在括号与占位符之间时不识别（会多补一对，SQL 仍合法）。
func inSQLParens(s string, start, end int) bool {
	i := start - 1
	for i >= 0 && isSQLSpace(s[i]) {
		i--
	}
	if i < 0 || s[i] != '(' {
		return false
	}
	j := end
	for j < len(s) && isSQLSpace(s[j]) {
		j++
	}
	return j < len(s) && s[j] == ')'
}

// ---- 词法辅助 ----

func isASCIIDigit(c byte) bool { return c >= '0' && c <= '9' }

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isASCIIDigit(s[i]) {
			return false
		}
	}
	return true
}

func isSQLSpace(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', '\f', '\v':
		return true
	}
	return false
}

// isSQLIdentChar 判断字节能否出现在未加引号的标识符里（含 PG 允许的 $）。
func isSQLIdentChar(c byte) bool {
	return c == '_' || c == '$' ||
		(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || isASCIIDigit(c)
}

// isEStringPrefix 判断位置 i 的引号是否属于 PG 的 E'...'（或 e'...'）转义字符串。
func isEStringPrefix(s string, i int) bool {
	if i == 0 || (s[i-1] != 'E' && s[i-1] != 'e') {
		return false
	}
	return i == 1 || !isSQLIdentChar(s[i-2])
}

// skipSQLQuoted 从 start（指向起始引号）跳过一段引号包裹的内容，返回结束后的下标。
// backslash=true 时反斜杠转义下一字符（MySQL 字符串 / PG E-string）。
func skipSQLQuoted(s string, start int, quote byte, backslash bool) int {
	i := start + 1
	for i < len(s) {
		if backslash && s[i] == '\\' && i+1 < len(s) {
			i += 2
			continue
		}
		if s[i] == quote {
			if i+1 < len(s) && s[i+1] == quote {
				i += 2 // 双写转义：'' / "" / ``
				continue
			}
			return i + 1
		}
		i++
	}
	return len(s)
}

func skipSQLLineComment(s string, i int) int {
	if j := strings.IndexByte(s[i:], '\n'); j >= 0 {
		return i + j + 1
	}
	return len(s)
}

// skipSQLBlockComment 跳过 /* ... */；nested=true 时按 PG 规则支持嵌套注释。
func skipSQLBlockComment(s string, i int, nested bool) int {
	depth := 1
	for i < len(s) {
		if nested && i+1 < len(s) && s[i] == '/' && s[i+1] == '*' {
			depth++
			i += 2
			continue
		}
		if i+1 < len(s) && s[i] == '*' && s[i+1] == '/' {
			depth--
			i += 2
			if depth == 0 {
				return i
			}
			continue
		}
		i++
	}
	return len(s)
}

// skipPGDollarQuoted 尝试跳过 PG 的 $tag$...$tag$。
// 位置 start 不是合法的 dollar-quote 起始标记时返回 (0,false)。
// 标签规则遵循 PG：$$ 或 $标识符$（不能以数字开头，避免把 $1 当标签）。
func skipPGDollarQuoted(s string, start int) (int, bool) {
	j := start + 1
	if j < len(s) && isASCIIDigit(s[j]) {
		return 0, false
	}
	for j < len(s) && (s[j] == '_' || (s[j] >= 'a' && s[j] <= 'z') || (s[j] >= 'A' && s[j] <= 'Z') || isASCIIDigit(s[j])) {
		j++
	}
	if j >= len(s) || s[j] != '$' {
		return 0, false
	}
	tag := s[start : j+1] // 含首尾 $
	if idx := strings.Index(s[j+1:], tag); idx >= 0 {
		return j + 1 + idx + len(tag), true
	}
	return len(s), true
}
