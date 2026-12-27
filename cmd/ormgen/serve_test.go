package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// postJSON 用指定的 Content-Type / Origin 发一个 JSON 请求，返回响应与解析后的体。
func postJSON(t *testing.T, h http.HandlerFunc, method, contentType, origin string, body any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var raw []byte
	switch v := body.(type) {
	case string:
		raw = []byte(v)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("序列化请求体失败：%v", err)
		}
		raw = b
	}
	req := httptest.NewRequest(method, "/api/save", strings.NewReader(string(raw)))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	h(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

// TestSaveHandlerWritesGoFiles 正常路径：合法 .go 文件名写进指定目录。
func TestSaveHandlerWritesGoFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	rec, out := postJSON(t, saveHandler, http.MethodPost, "application/json", "",
		saveRequest{Dir: dir, Files: map[string]string{"user_cols.go": "package model\n"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d；期望 200（体：%s）", rec.Code, rec.Body.String())
	}
	if e, ok := out["error"]; ok && e != "" {
		t.Fatalf("不应报错：%v", e)
	}
	data, err := os.ReadFile(filepath.Join(dir, "user_cols.go"))
	if err != nil {
		t.Fatalf("文件未写入：%v", err)
	}
	if string(data) != "package model\n" {
		t.Fatalf("写入内容 = %q", data)
	}
}

// TestSaveHandlerRejectsTraversal 目录穿越：文件名里带 ../ 一律拒绝，且目录外不得落盘。
// 这是本轮加固的核心 —— filepath.Join 会 Clean，`{"../../evil.go"}` 原本能写到上级目录。
func TestSaveHandlerRejectsTraversal(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "out")
	names := []string{
		"../../evil.go",
		"../evil.go",
		"sub/evil.go",
		`sub\evil.go`,
		"/tmp/evil.go",
		`C:\Windows\evil.go`,
		"..\\..\\evil.go",
		"..go",
		".go",
		"evil.txt",
		"evil.go.txt",
		"evil",
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			rec, out := postJSON(t, saveHandler, http.MethodPost, "application/json", "",
				saveRequest{Dir: dir, Files: map[string]string{name: "package model\n"}})
			if rec.Code != http.StatusOK {
				t.Fatalf("状态码 = %d；期望 200 且 body.error 非空", rec.Code)
			}
			msg, _ := out["error"].(string)
			if msg == "" {
				t.Fatalf("非法文件名 %q 应被拒绝", name)
			}
			// 目录外、目录内都不该出现任何写入结果。
			if _, err := os.Stat(filepath.Join(root, "evil.go")); err == nil {
				t.Fatalf("目录穿越成功写到了 %s", filepath.Join(root, "evil.go"))
			}
			if _, err := os.Stat(filepath.Join(dir, "evil.go")); err == nil {
				t.Fatalf("非法文件名仍被写入 %s", filepath.Join(dir, "evil.go"))
			}
		})
	}
}

// TestSaveHandlerRejectsPartialBatch 整批校验：一批里混入一个非法名，合法那个也不能写。
// 否则调用方会拿到「写了三个、第四个失败」的半截状态。
func TestSaveHandlerRejectsPartialBatch(t *testing.T) {
	dir := t.TempDir()
	_, out := postJSON(t, saveHandler, http.MethodPost, "application/json", "",
		saveRequest{Dir: dir, Files: map[string]string{
			"good.go":    "package model\n",
			"../evil.go": "package model\n",
		}})
	if msg, _ := out["error"].(string); msg == "" {
		t.Fatal("混入非法文件名时应整批拒绝")
	}
	if _, err := os.Stat(filepath.Join(dir, "good.go")); err == nil {
		t.Fatal("整批拒绝时不应写入任何文件")
	}
}

// TestSaveHandlerRejectsEmptyDir 空输出目录明确报错，而不是 MkdirAll("") 的底层错误。
func TestSaveHandlerRejectsEmptyDir(t *testing.T) {
	_, out := postJSON(t, saveHandler, http.MethodPost, "application/json", "",
		saveRequest{Dir: "  ", Files: map[string]string{"a.go": "package a\n"}})
	if msg, _ := out["error"].(string); msg == "" {
		t.Fatal("空目录应报错")
	}
}

// TestSaveHandlerGuard 三道入口校验：方法 / Content-Type / Origin。
func TestSaveHandlerGuard(t *testing.T) {
	dir := t.TempDir()
	body := saveRequest{Dir: dir, Files: map[string]string{"a.go": "package a\n"}}

	cases := []struct {
		name        string
		method      string
		contentType string
		origin      string
		extra       func(*http.Request)
		want        int
	}{
		{name: "GET 拒绝", method: http.MethodGet, contentType: "application/json", want: http.StatusMethodNotAllowed},
		{name: "PUT 拒绝", method: http.MethodPut, contentType: "application/json", want: http.StatusMethodNotAllowed},
		{name: "text/plain 拒绝", method: http.MethodPost, contentType: "text/plain", want: http.StatusUnsupportedMediaType},
		{name: "缺失 Content-Type 拒绝", method: http.MethodPost, contentType: "", want: http.StatusUnsupportedMediaType},
		{name: "跨站 Origin 拒绝", method: http.MethodPost, contentType: "application/json", origin: "https://evil.example", want: http.StatusForbidden},
		{name: "跨站 Origin（本机前缀伪装）拒绝", method: http.MethodPost, contentType: "application/json", origin: "http://127.0.0.1.evil.example", want: http.StatusForbidden},
		{name: "本机 Origin 放行", method: http.MethodPost, contentType: "application/json", origin: "http://127.0.0.1:8080", want: http.StatusOK},
		{name: "localhost Origin 放行", method: http.MethodPost, contentType: "application/json", origin: "http://localhost:9999", want: http.StatusOK},
		{name: "IPv6 本机 Origin 放行", method: http.MethodPost, contentType: "application/json; charset=utf-8", origin: "http://[::1]:8080", want: http.StatusOK},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			raw, _ := json.Marshal(body)
			req := httptest.NewRequest(c.method, "/api/save", strings.NewReader(string(raw)))
			if c.contentType != "" {
				req.Header.Set("Content-Type", c.contentType)
			}
			if c.origin != "" {
				req.Header.Set("Origin", c.origin)
			}
			rec := httptest.NewRecorder()
			saveHandler(rec, req)
			if rec.Code != c.want {
				t.Fatalf("状态码 = %d；期望 %d（体：%s）", rec.Code, c.want, rec.Body.String())
			}
			// 被拒绝的请求一律不得写文件。
			if c.want != http.StatusOK {
				if _, err := os.Stat(filepath.Join(dir, "a.go")); err == nil {
					t.Fatal("被拒绝的请求不应写文件")
				}
			}
		})
	}
}

// TestGenerateHandlerGuard 生成入口同样只收 POST + JSON + 本机来源。
func TestGenerateHandlerGuard(t *testing.T) {
	body := generateRequest{Source: "CREATE TABLE t (id bigint)", Kind: "ddl"}
	raw, _ := json.Marshal(body)

	req := httptest.NewRequest(http.MethodGet, "/api/generate", strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	generateHandler(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/generate 状态码 = %d；期望 405", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/generate", strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "text/plain")
	rec = httptest.NewRecorder()
	generateHandler(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain 状态码 = %d；期望 415", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/generate", strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	generateHandler(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("跨站状态码 = %d；期望 403", rec.Code)
	}

	// 正常请求仍要能生成。
	req = httptest.NewRequest(http.MethodPost, "/api/generate", strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	generateHandler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("正常生成状态码 = %d；期望 200（体：%s）", rec.Code, rec.Body.String())
	}
}
