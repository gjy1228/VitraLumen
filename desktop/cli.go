package main

// Agent CLI （全线规则「程序自带 agent CLI」落地）：
//   CanvasApp.exe --help | version | health | serve | project info/validate | render | open
// 双输出：默认人类可读，--json 结构化；失败退出码非零且 JSON 含 error。

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

var (
	errNoWebView     = errors.New("WebView2 runtime unavailable on this machine")
	errRenderEmpty   = errors.New("render returned empty image")
	errRenderTimeout = errors.New("render timed out after 60s")
)

var cliProjectData []byte

func isCLICommand(arg string) bool {
	switch arg {
	case "help", "--help", "-h", "version", "health", "serve", "project", "render", "open":
		return true
	}
	return false
}

type cliOut struct {
	jsonMode bool
}

func (o cliOut) ok(fields map[string]interface{}, human string) int {
	if o.jsonMode {
		fields["ok"] = true
		b, _ := json.Marshal(fields)
		fmt.Println(string(b))
	} else {
		fmt.Println(human)
	}
	return 0
}

func (o cliOut) fail(err error) int {
	if o.jsonMode {
		b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
		fmt.Println(string(b))
	} else {
		fmt.Fprintln(os.Stderr, "error:", err)
	}
	return 1
}

func parseJSONFlag(args []string) (bool, []string) {
	jsonMode := false
	rest := []string{}
	for _, a := range args {
		if a == "--json" {
			jsonMode = true
		} else {
			rest = append(rest, a)
		}
	}
	return jsonMode, rest
}

func flagValue(args []string, name, def string) string {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(a, name+"=") {
			return strings.TrimPrefix(a, name+"=")
		}
	}
	return def
}

const cliHelp = `DayCanvas·文鳐 · 流光画布 — agent CLI（CanvasApp.exe）

用法: CanvasApp.exe <命令> [参数] [--json]

命令:
  version                     输出版本
  health                      启动本地服务并探活（真请求 /api/health）
  serve [--port N]            只启动本地服务，输出 URL 后常驻
  project info <文件.json>    解析项目文件：元素统计/页数/背景（只读探针）
  project validate <文件.json> 校验项目文件标记与结构
  render <项目.json> <输出.png> [--scale 2]
                              用 App 真引擎（WebView2+WebGL）渲染项目为 PNG
  open [项目.json]            打开 GUI（可带项目文件直接载入）
  help                        本帮助

无命令时按桌面 App 正常启动（兼容旧参数 --port/--browser/--no-open）。
--json 输出结构化 JSON；失败退出码非零，JSON 含 error 字段。`

func runCLI(args []string) int {
	attachParentConsole()
	jsonMode, rest := parseJSONFlag(args)
	out := cliOut{jsonMode: jsonMode}
	if len(rest) == 0 {
		fmt.Println(cliHelp)
		return 0
	}
	switch rest[0] {
	case "help", "--help", "-h":
		if jsonMode {
			return out.ok(map[string]interface{}{
				"commands": []string{"version", "health", "serve", "project info", "project validate", "render", "open"},
				"help":     cliHelp,
			}, "")
		}
		fmt.Println(cliHelp)
		return 0
	case "version":
		return out.ok(map[string]interface{}{"app": "canvas-liquid-glass", "version": version},
			"DayCanvas·文鳐 · 流光画布 v"+version)
	case "health":
		port := atoiDefault(flagValue(rest, "--port", "0"), 0)
		_, p, err := startServer(port)
		if err != nil {
			return out.fail(err)
		}
		resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/api/health", p))
		if err != nil {
			return out.fail(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var h map[string]interface{}
		if json.Unmarshal(body, &h) != nil || h["ok"] != true {
			return out.fail(errors.New("health check failed: " + string(body)))
		}
		h["port"] = p
		return out.ok(h, fmt.Sprintf("ok — v%s on port %d", version, p))
	case "serve":
		port := atoiDefault(flagValue(rest, "--port", "0"), 0)
		_, p, err := startServer(port)
		if err != nil {
			return out.fail(err)
		}
		url := fmt.Sprintf("http://127.0.0.1:%d/?desktop=1&token=%s", p, token)
		if jsonMode {
			b, _ := json.Marshal(map[string]interface{}{"ok": true, "url": url, "port": p, "version": version})
			fmt.Println(string(b))
		} else {
			fmt.Println("CanvasApp serving at", url)
		}
		select {}
	case "project":
		if len(rest) < 3 {
			return out.fail(errors.New("usage: project info|validate <file.json>"))
		}
		info, err := parseProjectFile(rest[2])
		if err != nil {
			return out.fail(err)
		}
		if rest[1] == "validate" {
			return out.ok(map[string]interface{}{"file": rest[2], "valid": true, "items": info.Items},
				fmt.Sprintf("valid — %d items", info.Items))
		}
		if rest[1] == "info" {
			return out.ok(info.toMap(rest[2]), info.human())
		}
		return out.fail(errors.New("unknown project subcommand: " + rest[1]))
	case "render":
		if len(rest) < 3 {
			return out.fail(errors.New("usage: render <project.json> <out.png> [--scale 2]"))
		}
		scale := atofDefault(flagValue(rest, "--scale", "2"), 2)
		if err := cliRender(rest[1], rest[2], scale); err != nil {
			return out.fail(err)
		}
		st, _ := os.Stat(rest[2])
		size := int64(0)
		if st != nil {
			size = st.Size()
		}
		return out.ok(map[string]interface{}{"file": rest[2], "bytes": size, "scale": scale},
			fmt.Sprintf("rendered %s (%d bytes)", rest[2], size))
	case "open":
		if len(rest) >= 2 {
			data, err := os.ReadFile(rest[1])
			if err != nil {
				return out.fail(err)
			}
			if _, err := parseProjectBytes(data); err != nil {
				return out.fail(err)
			}
			cliProjectData = data
		}
		return runGUI(0, false)
	}
	return out.fail(errors.New("unknown command: " + rest[0] + " (try --help)"))
}

func atoiDefault(s string, def int) int {
	n := def
	_, err := fmt.Sscanf(s, "%d", &n)
	if err != nil {
		return def
	}
	return n
}

func atofDefault(s string, def float64) float64 {
	n := def
	_, err := fmt.Sscanf(s, "%g", &n)
	if err != nil {
		return def
	}
	return n
}

// ---- 项目文件解析（真后端：与 App 导入同一校验口径）----

type projectInfo struct {
	Items     int
	ByKind    map[string]int
	GlassText int
	Pages     int
	Size      string
	BgType    string
	Ver       int
}

func (p *projectInfo) toMap(file string) map[string]interface{} {
	return map[string]interface{}{
		"file": file, "items": p.Items, "byKind": p.ByKind,
		"glassText": p.GlassText, "pages": p.Pages, "size": p.Size,
		"bgType": p.BgType, "ver": p.Ver,
	}
}

func (p *projectInfo) human() string {
	kinds := []string{}
	for k, n := range p.ByKind {
		kinds = append(kinds, fmt.Sprintf("%s×%d", k, n))
	}
	return fmt.Sprintf("%d items (%s), glassText×%d, %d page(s), size %s, bg %s",
		p.Items, strings.Join(kinds, " "), p.GlassText, p.Pages, p.Size, p.BgType)
}

func parseProjectFile(path string) (*projectInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseProjectBytes(data)
}

func parseProjectBytes(data []byte) (*projectInfo, error) {
	var raw struct {
		App   string `json:"app"`
		Ver   int    `json:"ver"`
		Size  string `json:"size"`
		Bg    struct {
			Type string `json:"type"`
		} `json:"bg"`
		Items []struct {
			Kind      string `json:"kind"`
			GlassText bool   `json:"glassText"`
		} `json:"items"`
		Pages []json.RawMessage `json:"pages"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, errors.New("project parse failed: " + err.Error())
	}
	if raw.App != "canvas-liquid-glass" {
		return nil, errors.New("not a CanvasApp project (app marker mismatch)")
	}
	info := &projectInfo{
		Items: len(raw.Items), ByKind: map[string]int{},
		Pages: 1, Size: raw.Size, BgType: raw.Bg.Type, Ver: raw.Ver,
	}
	for _, it := range raw.Items {
		info.ByKind[it.Kind]++
		if it.GlassText {
			info.GlassText++
		}
	}
	if len(raw.Pages) > 0 {
		info.Pages = len(raw.Pages)
	}
	return info, nil
}

// ---- 真引擎渲染 ----

func cliRender(projectPath, outPath string, scale float64) error {
	data, err := os.ReadFile(projectPath)
	if err != nil {
		return err
	}
	if _, err := parseProjectBytes(data); err != nil {
		return err
	}
	cliProjectData = data
	_, port, err := startServer(0)
	if err != nil {
		return err
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/?desktop=1&cli=1&token=%s", port, token)
	dataURL, err := runCLIRender(url, scale)
	if err != nil {
		return err
	}
	comma := strings.Index(dataURL, ",")
	if comma < 0 || !strings.HasPrefix(dataURL, "data:image/png") {
		return errRenderEmpty
	}
	png, err := base64.StdEncoding.DecodeString(dataURL[comma+1:])
	if err != nil {
		return err
	}
	if dir := filepath.Dir(outPath); dir != "." && dir != "" {
		_ = os.MkdirAll(dir, 0o755)
	}
	return os.WriteFile(outPath, png, 0o644)
}
