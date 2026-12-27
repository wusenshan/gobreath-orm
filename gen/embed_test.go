package gen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// columnSetBlock 截出某个类型的 ColumnSet 结构体块，避免跨类型的字段名串味
// （几乎所有类型都有 Id，全局 Contains 判断没有意义）。
func columnSetBlock(t *testing.T, out, typ string) string {
	t.Helper()
	start := strings.Index(out, "type "+typ+"ColumnSet struct {")
	if start < 0 {
		t.Fatalf("输出里没有 %sColumnSet：\n%s", typ, out)
	}
	rest := out[start:]
	end := strings.Index(rest, "\n}\n")
	if end < 0 {
		t.Fatalf("%sColumnSet 结构体没有闭合", typ)
	}
	return rest[:end]
}

// TestGenerateExpandsEmbeddedStructs 匿名嵌入的结构体必须与运行时的列语义对齐：
// orm 把值嵌入扁平化成列，生成器也应当把这些列给出来，否则 UserCols 缺字段。
func TestGenerateExpandsEmbeddedStructs(t *testing.T) {
	dir := t.TempDir()
	// 故意把嵌入类型的定义放在另一个文件里：解析必须覆盖整个包，而不是只看声明处。
	base := `package example

import "time"

type Timestamps struct {
	CreatedAt time.Time ` + "`db:\"created_at\"`" + `
	UpdatedAt time.Time ` + "`db:\"updated_at\"`" + `
}

type Base struct {
	Timestamps
	TenantId int64 ` + "`db:\"tenant_id\"`" + `
}

type unexportedBase struct {
	Secret string
}

type MyID int64
`
	model := `package example

type User struct {
	Base
	Id     int64
	Name   string
	hidden string
}

// Named 嵌入命名基本类型：运行时按普通列处理（列名就是类型名）。
type Named struct {
	MyID
	Id int64
}

// PtrEmbed 指针嵌入：运行时直接 panic（模型不可用），生成器应跳过。
type PtrEmbed struct {
	*Base
	Id int64
}

// UnexportedEmbed 非导出嵌入类型：运行时因 PkgPath 非空整段跳过。
type UnexportedEmbed struct {
	unexportedBase
	Id int64
}

// External 跨包嵌入：本目录看不到定义，无法展开。
type External struct {
	q.Other
	Id int64
}

// IgnoredEmbed db:"-" 的匿名字段：运行时不展开。
type IgnoredEmbed struct {
	Base ` + "`db:\"-\"`" + `
	Id int64
}
`
	if err := os.WriteFile(filepath.Join(dir, "base.go"), []byte(base), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "model.go"), []byte(model), 0644); err != nil {
		t.Fatal(err)
	}

	if err := Generate(dir, []string{"User", "Named", "PtrEmbed", "UnexportedEmbed", "External", "IgnoredEmbed"}, "cols.go"); err != nil {
		t.Fatalf("Generate 失败: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "cols.go"))
	if err != nil {
		t.Fatal(err)
	}
	out := string(got)

	user := columnSetBlock(t, out, "User")
	for _, want := range []string{"CreatedAt ", "UpdatedAt ", "TenantId ", "Id ", "Name "} {
		if !strings.Contains(user, want) {
			t.Errorf("User 应包含展开后的字段 %q；实际：\n%s", want, user)
		}
	}
	for _, unwanted := range []string{"Base ", "Timestamps ", "hidden "} {
		if strings.Contains(user, unwanted) {
			t.Errorf("User 不应包含 %q（嵌入类型本身/非导出字段）；实际：\n%s", unwanted, user)
		}
	}

	// 命名基本类型嵌入 → 普通列
	if named := columnSetBlock(t, out, "Named"); !strings.Contains(named, "MyID ") {
		t.Errorf("Named 应把 MyID 当普通列；实际：\n%s", named)
	}

	// 指针嵌入 / 非导出嵌入 / 跨包嵌入 / db:"-" 均不展开。
	// 断言内层字段（CreatedAt / Secret）而不只是类型名：展开后不会留下 "Base " 字样，
	// 只断言类型名的话，「误展开了指针嵌入」这条会漏检。
	for _, c := range []struct{ typ, unwanted string }{
		{"PtrEmbed", "CreatedAt "},
		{"UnexportedEmbed", "Secret "},
		{"External", "Other "},
		{"IgnoredEmbed", "CreatedAt "},
	} {
		block := columnSetBlock(t, out, c.typ)
		if strings.Contains(block, c.unwanted) {
			t.Errorf("%s 不应包含 %q；实际：\n%s", c.typ, c.unwanted, block)
		}
		if !strings.Contains(block, "Id ") {
			t.Errorf("%s 的外层字段 Id 丢了；实际：\n%s", c.typ, block)
		}
	}
}

// TestGenerateMissingTypeStillErrors 找不到结构体的报错不能因为重构而消失。
func TestGenerateMissingTypeStillErrors(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n\ntype Real struct{ Id int64 }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	err := Generate(dir, []string{"Nope"}, "cols.go")
	if err == nil {
		t.Fatal("应报未找到结构体")
	}
	if !strings.Contains(err.Error(), "Nope") {
		t.Fatalf("错误文案 = %v", err)
	}
}
