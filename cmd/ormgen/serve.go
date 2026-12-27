package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/wusenshan/gobreath-orm/gen"
)

//go:embed assets
var assetsFS embed.FS

type generateRequest struct {
	Source     string `json:"source"`
	Kind       string `json:"kind"` // "ddl" | "struct" | "json" | ""(自动)
	Dialect    string `json:"dialect"`
	Pkg        string `json:"pkg"`
	Mode       string `json:"mode"`
	StructName string `json:"structName"`
	Example    bool   `json:"example"` // 附示例代码
	Repo       bool   `json:"repo"`    // 附 Repo 脚手架
}

type generateResponse struct {
	Detected string            `json:"detected"`
	Files    map[string]string `json:"files"`
	Error    string            `json:"error,omitempty"`
}

// maxServeBodyBytes 限制 API 请求体大小。生成输入是 DDL / JSON 样例 / 单个 Go 文件，
// 正常远小于此；不设上限时一个超大请求就能把进程内存打满。
const maxServeBodyBytes = 16 << 20

type saveRequest struct {
	Dir          string            `json:"dir"`
	Files        map[string]string `json:"files"`
	SkipExisting bool              `json:"skipExisting"`
}

type saveResponse struct {
	Written []string `json:"written"`
	Skipped []string `json:"skipped"`
	Error   string   `json:"error,omitempty"`
}

func runServer(addr string) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		data, err := assetsFS.ReadFile("assets/index.html")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Write(data)
	})
	mux.HandleFunc("/api/generate", generateHandler)
	mux.HandleFunc("/api/save", saveHandler)
	log.Printf("ormgen serve 已启动: http://%s", addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatal(err)
	}
}

// apiGuard 统一做 API 入口的三道校验，任何一道不过就直接写出响应并返回 false。
//
// 这几项对「本机开发工具」不是可省的成本：
//   - 只收 POST：GET 也能触发写文件时，一个 <img src>、一个预取或一次误点就能改磁盘；
//   - 只收 application/json：浏览器对 application/json 会先发 CORS 预检，恶意页面
//     无法用 <form enctype="text/plain"> 这类「简单请求」绕过预检直接打过来；
//   - Origin 非空时必须指向本机：浏览器跨站请求一定带 Origin，非本机来源一律拒。
func apiGuard(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSONStatus(w, http.StatusMethodNotAllowed, map[string]string{"error": "只接受 POST"})
		return false
	}
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		writeJSONStatus(w, http.StatusUnsupportedMediaType,
			map[string]string{"error": "Content-Type 必须是 application/json"})
		return false
	}
	if o := r.Header.Get("Origin"); o != "" && !isLocalOrigin(o) {
		writeJSONStatus(w, http.StatusForbidden, map[string]string{"error": "拒绝跨站请求"})
		return false
	}
	return true
}

// isLocalOrigin 判断 Origin 是否指向本机。端口不限：实际监听端口可由 -addr 改动，
// handler 拿不到，也没有必要在这里绑定。
func isLocalOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	switch u.Hostname() {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	return false
}

func generateHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if !apiGuard(w, r) {
		return
	}
	var req generateRequest
	r.Body = http.MaxBytesReader(w, r.Body, maxServeBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, generateResponse{Error: err.Error()})
		return
	}
	resp := generateResponse{Files: map[string]string{}}
	kind := req.Kind
	if kind == "" || kind == "auto" {
		kind = detectKindORM(req.Source)
	}
	om := gen.PerType
	switch strings.ToLower(req.Mode) {
	case "twofiles", "two":
		om = gen.TwoFiles
	case "singlefile", "single":
		om = gen.SingleFile
	}
	pkg := req.Pkg
	if pkg == "" {
		pkg = "model"
	}
	switch kind {
	case "ddl":
		dt := gen.TypeAuto
		switch strings.ToLower(req.Dialect) {
		case "postgres":
			dt = gen.TypePostgres
		case "mysql":
			dt = gen.TypeMySQL
		case "sqlite":
			dt = gen.TypeSQLite
		}
		if dt == gen.TypeAuto {
			resp.Detected = "DDL / " + dialectName(gen.DetectDialect(req.Source))
		} else {
			resp.Detected = "DDL / " + dialectName(dt)
		}
		files, err := gen.FromDDL(req.Source, gen.Options{Package: pkg, Dialect: dt, Mode: om, StructName: req.StructName, Example: req.Example, Repo: req.Repo})
		if err != nil {
			resp.Error = err.Error()
		} else {
			resp.Files = files
		}
	case "json":
		resp.Detected = "JSON 样例 / 推断 model"
		files, err := gen.FromJSON(req.Source, gen.Options{Package: pkg, Mode: om, StructName: req.StructName, Example: req.Example, Repo: req.Repo})
		if err != nil {
			resp.Error = err.Error()
		} else {
			resp.Files = files
		}
	case "struct":
		names, err := gen.StructNames(req.Source)
		if err != nil {
			resp.Error = err.Error()
			writeJSON(w, resp)
			return
		}
		resp.Detected = fmt.Sprintf("Go struct / %d 个类型: %s", len(names), strings.Join(names, ", "))
		if len(names) == 0 {
			resp.Error = "未在输入中找到导出的结构体"
			writeJSON(w, resp)
			return
		}
		tmp, err := os.MkdirTemp("", "ormgen-*")
		if err != nil {
			resp.Error = err.Error()
			writeJSON(w, resp)
			return
		}
		defer os.RemoveAll(tmp)
		modelFile := filepath.Join(tmp, "model.go")
		if err := os.WriteFile(modelFile, []byte(req.Source), 0644); err != nil {
			resp.Error = err.Error()
			writeJSON(w, resp)
			return
		}
		outFile := "columns.go"
		if err := gen.Generate(tmp, names, outFile); err != nil {
			resp.Error = err.Error()
			writeJSON(w, resp)
			return
		}
		data, err := os.ReadFile(filepath.Join(tmp, outFile))
		if err != nil {
			resp.Error = err.Error()
			writeJSON(w, resp)
			return
		}
		resp.Files = map[string]string{outFile: string(data)}
	default:
		resp.Error = "无法识别输入类型（请粘贴 CREATE TABLE / JSON 样例 / Go struct）"
	}
	writeJSON(w, resp)
}

// detectKindORM 按内容嗅探 ormgen 输入类型：DDL / JSON 样例 / Go struct。
func detectKindORM(src string) string {
	s := strings.TrimSpace(src)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	if strings.Contains(low, "create table") {
		return "ddl"
	}
	if strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[") {
		var probe any
		if json.Unmarshal([]byte(s), &probe) == nil {
			return "json"
		}
	}
	if strings.Contains(s, "struct") && (strings.Contains(low, "type ") || strings.HasPrefix(low, "package")) {
		return "struct"
	}
	return ""
}

// saveFileNameRe 限定可写文件名：只允许「标识符式文件名 + .go」。
//
// 生成器本来就只产 .go，把范围收到这么窄是成本最低的目录穿越防线：
// 正斜杠、反斜杠、`..` 全部进不来，filepath.Join 也就无从 Clean 到目录外。
var saveFileNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*\.go$`)

func saveHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if !apiGuard(w, r) {
		return
	}
	var req saveRequest
	r.Body = http.MaxBytesReader(w, r.Body, maxServeBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, saveResponse{Error: err.Error()})
		return
	}
	resp := saveResponse{}
	if strings.TrimSpace(req.Dir) == "" {
		resp.Error = "输出目录不能为空"
		writeJSON(w, resp)
		return
	}
	// Abs + Clean 之后作为围栏基准；每个落盘路径都必须落在它下面。
	// 这一步也顺带把 req.Dir 里的 `..` 归一，避免「基准目录自己就是穿出去的」。
	dir, err := filepath.Abs(filepath.Clean(req.Dir))
	if err != nil {
		resp.Error = err.Error()
		writeJSON(w, resp)
		return
	}
	// 先整体校验文件名再动手：任何一个非法就整批拒绝，
	// 避免「写了前几个合法的、到非法项才报错」留下半截文件。
	for name := range req.Files {
		if !saveFileNameRe.MatchString(name) {
			resp.Error = "非法文件名（只允许输出目录下的 .go 文件）: " + name
			writeJSON(w, resp)
			return
		}
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		resp.Error = err.Error()
		writeJSON(w, resp)
		return
	}
	for name, content := range req.Files {
		outPath := filepath.Join(dir, name)
		// 双保险：文件名校验已排除分隔符与 `..`，这里再确认落点没跳出目录 ——
		// 防的是将来放宽文件名规则时忘了同步这里。
		if filepath.Dir(outPath) != dir {
			resp.Error = "拒绝写入输出目录之外的路径: " + name
			writeJSON(w, resp)
			return
		}
		if req.SkipExisting {
			if _, err := os.Stat(outPath); err == nil {
				resp.Skipped = append(resp.Skipped, name)
				continue
			}
		}
		if err := os.WriteFile(outPath, []byte(content), 0644); err != nil {
			resp.Error = err.Error()
			writeJSON(w, resp)
			return
		}
		resp.Written = append(resp.Written, name)
	}
	writeJSON(w, resp)
}

func dialectName(dt gen.DDLType) string {
	switch dt {
	case gen.TypePostgres:
		return "PostgreSQL"
	case gen.TypeMySQL:
		return "MySQL"
	case gen.TypeSQLite:
		return "SQLite"
	default:
		return "自动"
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	_ = json.NewEncoder(w).Encode(v)
}

// writeJSONStatus 与 writeJSON 相同，但带上状态码。
// 被拒绝的请求也返回 JSON：前端统一按 r.json() 解析，纯文本会让它落到 catch 里，
// 用户只能看到「请求失败」而看不到具体原因。
func writeJSONStatus(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
