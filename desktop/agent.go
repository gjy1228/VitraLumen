package main

// Agent 接口层（全线规则「程序自带 agent CLI」）：
// 给桌面版 Go 服务加 /api/agent/* 路由，供 Python harness（canvasapp 命令）
// 做文档/页/元素 CRUD、撤销与放映控制。只做加法，不改既有路由语义；
// /api/project 在 CLI 未注入项目时回退到当前 agent 文档（render 路径不变）。
//
// 状态全部落盘（exe 同目录 agent-docs/），多进程实例共享同一份文档：
//   <name>.json       文档（与 App 导出项目同一 JSON 形状）
//   <name>.hist.json  撤销/重做栈
//   session.json      当前文档 + 修订号
//   present.json      放映状态（GUI 轮询）
// 服务发现：data/agent.json（port/token/pid），供 harness 定位服务。

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

var agentMu sync.Mutex

var agentSizes = map[string][2]int{
	"16:9": {1280, 720},
	"4:3":  {1152, 864},
	"1:1":  {960, 960},
	"9:16": {720, 1280},
}

var shapeNames = map[string]int{
	"roundrect": 0, "rect": 0, "ellipse": 1, "circle": 1, "triangle": 2,
	"star": 3, "arrow": 4, "diamond": 5, "pentagon": 6, "hexagon": 7, "heart": 8,
}

var docNameRe = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}._-]{0,63}$`)

func agentDocsDir() string {
	if d := os.Getenv("CANVASAPP_AGENT_DIR"); d != "" {
		return d
	}
	return filepath.Join(exeDir(), "agent-docs")
}

func writeDiscovery(port int) {
	dir := filepath.Join(exeDir(), "data")
	_ = os.MkdirAll(dir, 0o755)
	exe, _ := os.Executable()
	b, _ := json.Marshal(map[string]interface{}{
		"app": "canvas-liquid-glass", "version": version, "port": port,
		"token": token, "pid": os.Getpid(), "exe": exe,
		"startedAt": time.Now().Format(time.RFC3339),
	})
	_ = os.WriteFile(filepath.Join(dir, "agent.json"), b, 0o644)
}

func agentAuth(r *http.Request) bool {
	if token == "" {
		return true
	}
	if r.Header.Get("X-Canvas-Token") == token {
		return true
	}
	return r.URL.Query().Get("token") == token
}

func writeJSON(w http.ResponseWriter, status int, obj interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	b, _ := json.Marshal(obj)
	_, _ = w.Write(b)
}

func errJSON(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]interface{}{"ok": false, "error": err.Error()})
}

func readBody(r *http.Request) (map[string]interface{}, error) {
	b, err := io.ReadAll(io.LimitReader(r.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return map[string]interface{}{}, nil
	}
	var m map[string]interface{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, errors.New("bad JSON body: " + err.Error())
	}
	return m, nil
}

func cloneJSON(v interface{}) interface{} {
	b, _ := json.Marshal(v)
	var out interface{}
	_ = json.Unmarshal(b, &out)
	return out
}

func cloneDoc(doc map[string]interface{}) map[string]interface{} {
	c, _ := cloneJSON(doc).(map[string]interface{})
	return c
}

func num(v interface{}, def float64) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	return def
}

func intOf(v interface{}, def int) int {
	if f, ok := v.(float64); ok {
		return int(f)
	}
	return def
}

func strOf(v interface{}, def string) string {
	if s, ok := v.(string); ok {
		return s
	}
	return def
}

func boolOf(v interface{}) bool {
	b, _ := v.(bool)
	return b
}

// ---- 文档模型（与 JS state 同形：顶层镜像当前页）----

func defaultBG() map[string]interface{} {
	return map[string]interface{}{
		"type": "gradient", "c1": "#4facfe", "c2": "#7367f0", "angle": 30.0,
		"c3": "", "blur": 0.0, "vignette": 0.0, "fit": "cover",
	}
}

func newDoc(size string, custom map[string]interface{}, bg map[string]interface{}) map[string]interface{} {
	if _, ok := agentSizes[size]; !ok {
		size = "16:9"
	}
	if bg == nil {
		bg = defaultBG()
	}
	page := map[string]interface{}{"size": size, "customSize": custom, "bg": cloneJSON(bg), "items": []interface{}{}}
	doc := map[string]interface{}{
		"app": "canvas-liquid-glass", "ver": 1.0, "size": size, "customSize": custom,
		"bg": cloneJSON(bg), "items": []interface{}{},
		"pages": []interface{}{page}, "pageIdx": 0.0,
		"folders": []interface{}{}, "guides": map[string]interface{}{"v": []interface{}{}, "h": []interface{}{}},
	}
	normalizeDoc(doc)
	return doc
}

func pagesOf(doc map[string]interface{}) []interface{} {
	p, _ := doc["pages"].([]interface{})
	return p
}

func pageAt(doc map[string]interface{}, i int) map[string]interface{} {
	pages := pagesOf(doc)
	if i < 0 || i >= len(pages) {
		return nil
	}
	pg, _ := pages[i].(map[string]interface{})
	return pg
}

func itemsOf(pg map[string]interface{}) []interface{} {
	items, _ := pg["items"].([]interface{})
	return items
}

func normalizeDoc(doc map[string]interface{}) {
	doc["app"] = "canvas-liquid-glass"
	if _, ok := doc["ver"]; !ok {
		doc["ver"] = 1.0
	}
	size := strOf(doc["size"], "16:9")
	if _, ok := agentSizes[size]; !ok {
		size = "16:9"
	}
	doc["size"] = size
	if _, ok := doc["bg"].(map[string]interface{}); !ok {
		doc["bg"] = defaultBG()
	}
	if _, ok := doc["items"].([]interface{}); !ok {
		doc["items"] = []interface{}{}
	}
	pages := pagesOf(doc)
	if len(pages) == 0 {
		pages = []interface{}{map[string]interface{}{
			"size": size, "customSize": doc["customSize"],
			"bg": cloneJSON(doc["bg"]), "items": cloneJSON(doc["items"]),
		}}
	}
	for _, pv := range pages {
		pg, _ := pv.(map[string]interface{})
		if pg == nil {
			continue
		}
		if _, ok := agentSizes[strOf(pg["size"], "")]; !ok {
			pg["size"] = size
		}
		if _, ok := pg["bg"].(map[string]interface{}); !ok {
			pg["bg"] = defaultBG()
		}
		if _, ok := pg["items"].([]interface{}); !ok {
			pg["items"] = []interface{}{}
		}
	}
	doc["pages"] = pages
	idx := intOf(doc["pageIdx"], 0)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(pages) {
		idx = len(pages) - 1
	}
	doc["pageIdx"] = float64(idx)
	if _, ok := doc["folders"].([]interface{}); !ok {
		doc["folders"] = []interface{}{}
	}
	if _, ok := doc["guides"].(map[string]interface{}); !ok {
		doc["guides"] = map[string]interface{}{"v": []interface{}{}, "h": []interface{}{}}
	}
	syncMirror(doc)
}

// syncMirror 把当前页同步到顶层镜像（JS state.items/size/bg 即当前页）。
func syncMirror(doc map[string]interface{}) {
	pg := pageAt(doc, intOf(doc["pageIdx"], 0))
	if pg == nil {
		return
	}
	doc["size"] = pg["size"]
	doc["customSize"] = pg["customSize"]
	doc["bg"] = cloneJSON(pg["bg"])
	doc["items"] = cloneJSON(pg["items"])
}

func pageDims(pg map[string]interface{}) (int, int) {
	if cs, ok := pg["customSize"].(map[string]interface{}); ok {
		w, h := intOf(cs["w"], 0), intOf(cs["h"], 0)
		if w > 0 && h > 0 {
			return w, h
		}
	}
	d := agentSizes[strOf(pg["size"], "16:9")]
	return d[0], d[1]
}

func nextID(doc map[string]interface{}) int {
	max := 0
	for _, pv := range pagesOf(doc) {
		pg, _ := pv.(map[string]interface{})
		for _, iv := range itemsOf(pg) {
			it, _ := iv.(map[string]interface{})
			if id := intOf(it["id"], 0); id > max {
				max = id
			}
		}
	}
	return max + 1
}

func docSummary(name string, doc map[string]interface{}) map[string]interface{} {
	pages := []interface{}{}
	total := 0
	for i, pv := range pagesOf(doc) {
		pg, _ := pv.(map[string]interface{})
		n := len(itemsOf(pg))
		total += n
		w, h := pageDims(pg)
		pages = append(pages, map[string]interface{}{
			"index": i, "size": pg["size"], "width": w, "height": h, "elements": n,
		})
	}
	return map[string]interface{}{
		"name": name, "pages": pages, "pageCount": len(pages),
		"pageIdx": intOf(doc["pageIdx"], 0), "elements": total,
	}
}

// ---- 落盘 ----

func docPath(name string) string { return filepath.Join(agentDocsDir(), name+".json") }
func histPath(name string) string { return filepath.Join(agentDocsDir(), name+".hist.json") }

func validDocName(name string) bool {
	return docNameRe.MatchString(name) && !strings.Contains(name, "..")
}

func loadDoc(name string) (map[string]interface{}, error) {
	b, err := os.ReadFile(docPath(name))
	if err != nil {
		return nil, err
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, errors.New("doc file corrupt: " + err.Error())
	}
	if strOf(doc["app"], "") != "canvas-liquid-glass" {
		return nil, errors.New("not a CanvasApp doc (app marker mismatch)")
	}
	normalizeDoc(doc)
	return doc, nil
}

func saveDoc(name string, doc map[string]interface{}) error {
	if err := os.MkdirAll(agentDocsDir(), 0o755); err != nil {
		return err
	}
	b, _ := json.Marshal(doc)
	tmp := docPath(name) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, docPath(name))
}

type session struct {
	CurrentDoc string `json:"currentDoc"`
	Rev        int64  `json:"rev"`
}

func loadSession() session {
	var s session
	b, err := os.ReadFile(filepath.Join(agentDocsDir(), "session.json"))
	if err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func saveSession(s session) {
	_ = os.MkdirAll(agentDocsDir(), 0o755)
	b, _ := json.Marshal(s)
	_ = os.WriteFile(filepath.Join(agentDocsDir(), "session.json"), b, 0o644)
}

type histFile struct {
	Undo []string `json:"undo"`
	Redo []string `json:"redo"`
}

func loadHist(name string) histFile {
	var h histFile
	b, err := os.ReadFile(histPath(name))
	if err == nil {
		_ = json.Unmarshal(b, &h)
	}
	return h
}

func saveHist(name string, h histFile) {
	if len(h.Undo) > 60 {
		h.Undo = h.Undo[len(h.Undo)-60:]
	}
	if len(h.Redo) > 60 {
		h.Redo = h.Redo[len(h.Redo)-60:]
	}
	b, _ := json.Marshal(h)
	_ = os.WriteFile(histPath(name), b, 0o644)
}

func currentDocName() (string, error) {
	s := loadSession()
	if s.CurrentDoc == "" {
		return "", errors.New("no current doc (run: doc new <name> or doc open <name>)")
	}
	return s.CurrentDoc, nil
}

func currentAgentDocJSON() ([]byte, error) {
	name, err := currentDocName()
	if err != nil {
		return nil, err
	}
	doc, err := loadDoc(name)
	if err != nil {
		return nil, err
	}
	return json.Marshal(doc)
}

// mutateCurrent 对当前文档做一次修改：改前快照入撤销栈，改后落盘并 bump rev。
func mutateCurrent(fn func(doc map[string]interface{}) (interface{}, error)) (interface{}, string, error) {
	name, err := currentDocName()
	if err != nil {
		return nil, "", err
	}
	doc, err := loadDoc(name)
	if err != nil {
		return nil, name, err
	}
	before, _ := json.Marshal(doc)
	result, err := fn(doc)
	if err != nil {
		return nil, name, err
	}
	normalizeDoc(doc)
	after, _ := json.Marshal(doc)
	if string(before) != string(after) {
		h := loadHist(name)
		h.Undo = append(h.Undo, string(before))
		h.Redo = nil
		saveHist(name, h)
		if err := saveDoc(name, doc); err != nil {
			return nil, name, err
		}
		s := loadSession()
		s.Rev++
		saveSession(s)
	}
	return result, name, nil
}

// ---- 元素构造 ----

func shapeCode(v interface{}) (int, error) {
	if f, ok := v.(float64); ok {
		c := int(f)
		if c < 0 || c > 8 {
			return 0, fmt.Errorf("shape code out of range 0-8: %d", c)
		}
		return c, nil
	}
	if s, ok := v.(string); ok {
		if c, ok := shapeNames[strings.ToLower(s)]; ok {
			return c, nil
		}
		return 0, fmt.Errorf("unknown shape %q (use roundrect/ellipse/triangle/star/arrow/diamond/pentagon/hexagon/heart or 0-8)", s)
	}
	return 0, nil
}

func buildElement(doc map[string]interface{}, body map[string]interface{}) (map[string]interface{}, error) {
	kind := strOf(body["kind"], "")
	id := nextID(doc)
	it := map[string]interface{}{"id": float64(id), "kind": kind, "rot": num(body["rot"], 0)}
	geom := func(dx, dy, dw, dh float64) error {
		it["x"] = num(body["x"], dx)
		it["y"] = num(body["y"], dy)
		it["w"] = num(body["w"], dw)
		it["h"] = num(body["h"], dh)
		if it["w"].(float64) <= 0 || it["h"].(float64) <= 0 {
			return errors.New("element w/h must be > 0")
		}
		return nil
	}
	switch kind {
	case "text":
		text := strOf(body["text"], "")
		if text == "" {
			return nil, errors.New("text element requires non-empty text")
		}
		if err := geom(240, 300, 800, 90); err != nil {
			return nil, err
		}
		it["text"] = text
		it["fontSize"] = num(body["fontSize"], 48)
		it["color"] = strOf(body["color"], "#ffffff")
		it["bold"] = boolOf(body["bold"])
		if v, ok := body["align"]; ok {
			it["align"] = v
		}
		if v, ok := body["font"]; ok {
			it["font"] = v
		}
		if boolOf(body["glassText"]) {
			it["glassText"] = true
			it["glass"] = map[string]interface{}{}
		}
	case "shape":
		code, err := shapeCode(body["shape"])
		if err != nil {
			return nil, err
		}
		if err := geom(200, 200, 200, 200); err != nil {
			return nil, err
		}
		it["shape"] = float64(code)
		it["fill"] = strOf(body["fill"], "#3d8bff")
	case "image":
		img := strOf(body["img"], "")
		if !strings.HasPrefix(img, "data:image/") {
			return nil, errors.New("image element requires img as data:image/... URL (harness converts files)")
		}
		if err := geom(200, 150, 400, 300); err != nil {
			return nil, err
		}
		it["img"] = img
	case "glass":
		code, err := shapeCode(body["shape"])
		if err != nil {
			return nil, err
		}
		if err := geom(200, 200, 320, 220); err != nil {
			return nil, err
		}
		it["shape"] = float64(code)
		g := map[string]interface{}{}
		if gv, ok := body["glass"].(map[string]interface{}); ok {
			g = gv
		}
		if label := strOf(body["label"], ""); label != "" {
			g["label"] = label
		}
		it["glass"] = g
	case "stroke":
		pts, _ := body["pts"].([]interface{})
		if len(pts) < 2 {
			return nil, errors.New("stroke element requires pts with at least 2 points")
		}
		it["pts"] = pts
		it["color"] = strOf(body["color"], "#ffffff")
		it["width"] = num(body["width"], 6)
	default:
		return nil, fmt.Errorf("unknown element kind %q (text/shape/image/glass/stroke)", kind)
	}
	if name := strOf(body["name"], ""); name != "" {
		it["name"] = name
	}
	return it, nil
}

func resolvePage(doc map[string]interface{}, body map[string]interface{}) (int, map[string]interface{}, error) {
	idx := intOf(doc["pageIdx"], 0)
	if _, ok := body["page"]; ok {
		idx = intOf(body["page"], idx)
	}
	pg := pageAt(doc, idx)
	if pg == nil {
		return 0, nil, fmt.Errorf("page index out of range: %d (doc has %d pages)", idx, len(pagesOf(doc)))
	}
	return idx, pg, nil
}

func findElement(pg map[string]interface{}, id int) (int, map[string]interface{}) {
	for i, iv := range itemsOf(pg) {
		it, _ := iv.(map[string]interface{})
		if intOf(it["id"], -1) == id {
			return i, it
		}
	}
	return -1, nil
}

func elementSummary(it map[string]interface{}) map[string]interface{} {
	out := map[string]interface{}{
		"id": intOf(it["id"], 0), "kind": strOf(it["kind"], ""),
		"x": num(it["x"], 0), "y": num(it["y"], 0), "w": num(it["w"], 0), "h": num(it["h"], 0),
		"rot": num(it["rot"], 0),
	}
	if s := strOf(it["text"], ""); s != "" {
		out["text"] = s
	}
	if s := strOf(it["name"], ""); s != "" {
		out["name"] = s
	}
	if _, ok := it["shape"]; ok {
		out["shape"] = intOf(it["shape"], 0)
	}
	if s := strOf(it["fill"], ""); s != "" {
		out["fill"] = s
	}
	if s := strOf(it["color"], ""); s != "" {
		out["color"] = s
	}
	if boolOf(it["hidden"]) {
		out["hidden"] = true
	}
	return out
}

// ---- 路由 ----

func registerAgentRoutes(mux *http.ServeMux) {
	h := func(fn func(w http.ResponseWriter, r *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !agentAuth(r) {
				errJSON(w, http.StatusForbidden, errors.New("bad or missing X-Canvas-Token (read data/agent.json or run: canvasapp serve start)"))
				return
			}
			agentMu.Lock()
			defer agentMu.Unlock()
			fn(w, r)
		}
	}

	mux.HandleFunc("/api/agent/status", h(func(w http.ResponseWriter, r *http.Request) {
		s := loadSession()
		out := map[string]interface{}{
			"ok": true, "app": "canvas-liquid-glass", "version": version,
			"pid": os.Getpid(), "rev": s.Rev, "currentDoc": nil,
			"docsDir": agentDocsDir(), "present": loadPresent(),
		}
		if s.CurrentDoc != "" {
			if doc, err := loadDoc(s.CurrentDoc); err == nil {
				out["currentDoc"] = docSummary(s.CurrentDoc, doc)
				hf := loadHist(s.CurrentDoc)
				out["undoDepth"] = len(hf.Undo)
				out["redoDepth"] = len(hf.Redo)
			}
		}
		writeJSON(w, 200, out)
	}))

	mux.HandleFunc("/api/agent/docs", h(func(w http.ResponseWriter, r *http.Request) {
		entries, _ := os.ReadDir(agentDocsDir())
		docs := []interface{}{}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".hist.json") ||
				name == "session.json" || name == "present.json" {
				continue
			}
			docName := strings.TrimSuffix(name, ".json")
			info, _ := e.Info()
			entry := map[string]interface{}{"name": docName}
			if info != nil {
				entry["bytes"] = info.Size()
				entry["modified"] = info.ModTime().Format(time.RFC3339)
			}
			if doc, err := loadDoc(docName); err == nil {
				sum := docSummary(docName, doc)
				entry["pageCount"] = sum["pageCount"]
				entry["elements"] = sum["elements"]
			}
			docs = append(docs, entry)
		}
		sort.Slice(docs, func(i, j int) bool {
			return docs[i].(map[string]interface{})["name"].(string) < docs[j].(map[string]interface{})["name"].(string)
		})
		writeJSON(w, 200, map[string]interface{}{"ok": true, "docs": docs})
	}))

	mux.HandleFunc("/api/agent/docs/new", h(func(w http.ResponseWriter, r *http.Request) {
		body, err := readBody(r)
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		name := strOf(body["name"], "")
		if !validDocName(name) {
			errJSON(w, 400, fmt.Errorf("invalid doc name %q (letters/digits/._- only, no path separators)", name))
			return
		}
		if _, err := os.Stat(docPath(name)); err == nil && !boolOf(body["force"]) {
			errJSON(w, 409, fmt.Errorf("doc %q already exists (pass force to overwrite)", name))
			return
		}
		var custom map[string]interface{}
		if cs, ok := body["customSize"].(map[string]interface{}); ok {
			custom = cs
		}
		var bg map[string]interface{}
		if b, ok := body["bg"].(map[string]interface{}); ok {
			bg = b
		}
		doc := newDoc(strOf(body["size"], "16:9"), custom, bg)
		if err := saveDoc(name, doc); err != nil {
			errJSON(w, 500, err)
			return
		}
		saveHist(name, histFile{})
		s := loadSession()
		s.CurrentDoc = name
		s.Rev++
		saveSession(s)
		writeJSON(w, 200, map[string]interface{}{"ok": true, "doc": docSummary(name, doc)})
	}))

	mux.HandleFunc("/api/agent/docs/open", h(func(w http.ResponseWriter, r *http.Request) {
		body, err := readBody(r)
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		name := strOf(body["name"], "")
		doc, err := loadDoc(name)
		if err != nil {
			errJSON(w, 404, fmt.Errorf("cannot open doc %q: %v", name, err))
			return
		}
		s := loadSession()
		s.CurrentDoc = name
		s.Rev++
		saveSession(s)
		writeJSON(w, 200, map[string]interface{}{"ok": true, "doc": docSummary(name, doc)})
	}))

	mux.HandleFunc("/api/agent/doc", h(func(w http.ResponseWriter, r *http.Request) {
		name, err := currentDocName()
		if err != nil {
			errJSON(w, 404, err)
			return
		}
		doc, err := loadDoc(name)
		if err != nil {
			errJSON(w, 404, err)
			return
		}
		out := map[string]interface{}{"ok": true, "doc": docSummary(name, doc)}
		if r.URL.Query().Get("full") == "1" {
			out["project"] = doc
		}
		writeJSON(w, 200, out)
	}))

	mux.HandleFunc("/api/agent/doc/save", h(func(w http.ResponseWriter, r *http.Request) {
		body, err := readBody(r)
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		name, err := currentDocName()
		if err != nil {
			errJSON(w, 404, err)
			return
		}
		doc, err := loadDoc(name)
		if err != nil {
			errJSON(w, 404, err)
			return
		}
		target := strOf(body["as"], name)
		if !validDocName(target) {
			errJSON(w, 400, fmt.Errorf("invalid doc name %q", target))
			return
		}
		if target != name {
			if _, err := os.Stat(docPath(target)); err == nil && !boolOf(body["force"]) {
				errJSON(w, 409, fmt.Errorf("doc %q already exists (pass force to overwrite)", target))
				return
			}
		}
		if err := saveDoc(target, doc); err != nil {
			errJSON(w, 500, err)
			return
		}
		s := loadSession()
		s.CurrentDoc = target
		s.Rev++
		saveSession(s)
		writeJSON(w, 200, map[string]interface{}{"ok": true, "saved": target, "doc": docSummary(target, doc)})
	}))

	mux.HandleFunc("/api/agent/doc/delete", h(func(w http.ResponseWriter, r *http.Request) {
		body, err := readBody(r)
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		name := strOf(body["name"], "")
		if !validDocName(name) {
			errJSON(w, 400, fmt.Errorf("invalid doc name %q", name))
			return
		}
		if !boolOf(body["force"]) {
			errJSON(w, 400, errors.New("doc delete requires force=true"))
			return
		}
		if err := os.Remove(docPath(name)); err != nil {
			errJSON(w, 404, err)
			return
		}
		_ = os.Remove(histPath(name))
		s := loadSession()
		if s.CurrentDoc == name {
			s.CurrentDoc = ""
		}
		s.Rev++
		saveSession(s)
		writeJSON(w, 200, map[string]interface{}{"ok": true, "deleted": name})
	}))

	mux.HandleFunc("/api/agent/pages", h(func(w http.ResponseWriter, r *http.Request) {
		name, err := currentDocName()
		if err != nil {
			errJSON(w, 404, err)
			return
		}
		doc, err := loadDoc(name)
		if err != nil {
			errJSON(w, 404, err)
			return
		}
		sum := docSummary(name, doc)
		writeJSON(w, 200, map[string]interface{}{"ok": true, "pages": sum["pages"], "pageIdx": sum["pageIdx"]})
	}))

	mux.HandleFunc("/api/agent/page/add", h(func(w http.ResponseWriter, r *http.Request) {
		body, err := readBody(r)
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		result, _, err := mutateCurrent(func(doc map[string]interface{}) (interface{}, error) {
			cur := pageAt(doc, intOf(doc["pageIdx"], 0))
			size := strOf(body["size"], strOf(cur["size"], "16:9"))
			if _, ok := agentSizes[size]; !ok {
				return nil, fmt.Errorf("unknown size %q (16:9/4:3/1:1/9:16 or customSize)", size)
			}
			var custom interface{}
			if cs, ok := body["customSize"].(map[string]interface{}); ok {
				custom = cs
			} else {
				custom = cur["customSize"]
			}
			bg := cloneJSON(cur["bg"])
			if b, ok := body["bg"].(map[string]interface{}); ok {
				bg = b
			}
			page := map[string]interface{}{"size": size, "customSize": custom, "bg": bg, "items": []interface{}{}}
			pages := pagesOf(doc)
			at := len(pages)
			if _, ok := body["at"]; ok {
				at = intOf(body["at"], at)
				if at < 0 || at > len(pages) {
					return nil, fmt.Errorf("page insert index out of range: %d", at)
				}
			}
			pages = append(pages, nil)
			copy(pages[at+1:], pages[at:])
			pages[at] = page
			doc["pages"] = pages
			doc["pageIdx"] = float64(at)
			return map[string]interface{}{"index": at, "pageCount": len(pages)}, nil
		})
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		writeJSON(w, 200, map[string]interface{}{"ok": true, "page": result})
	}))

	mux.HandleFunc("/api/agent/page/delete", h(func(w http.ResponseWriter, r *http.Request) {
		body, err := readBody(r)
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		if !boolOf(body["force"]) {
			errJSON(w, 400, errors.New("page delete requires force=true"))
			return
		}
		result, _, err := mutateCurrent(func(doc map[string]interface{}) (interface{}, error) {
			pages := pagesOf(doc)
			if len(pages) <= 1 {
				return nil, errors.New("cannot delete the only page")
			}
			idx := intOf(body["index"], intOf(doc["pageIdx"], 0))
			if idx < 0 || idx >= len(pages) {
				return nil, fmt.Errorf("page index out of range: %d", idx)
			}
			removed := len(itemsOf(pageAt(doc, idx)))
			doc["pages"] = append(pages[:idx], pages[idx+1:]...)
			cur := intOf(doc["pageIdx"], 0)
			if cur > idx {
				cur--
			}
			if cur >= len(pages)-1 {
				cur = len(pages) - 2
			}
			doc["pageIdx"] = float64(cur)
			return map[string]interface{}{"deletedIndex": idx, "removedElements": removed, "pageCount": len(pages) - 1}, nil
		})
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		writeJSON(w, 200, map[string]interface{}{"ok": true, "page": result})
	}))

	mux.HandleFunc("/api/agent/page/reorder", h(func(w http.ResponseWriter, r *http.Request) {
		body, err := readBody(r)
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		result, _, err := mutateCurrent(func(doc map[string]interface{}) (interface{}, error) {
			pages := pagesOf(doc)
			from, to := intOf(body["from"], -1), intOf(body["to"], -1)
			if from < 0 || from >= len(pages) || to < 0 || to >= len(pages) {
				return nil, fmt.Errorf("page reorder index out of range: from=%d to=%d (pages=%d)", from, to, len(pages))
			}
			pg := pages[from]
			pages = append(pages[:from], pages[from+1:]...)
			pages = append(pages, nil)
			copy(pages[to+1:], pages[to:])
			pages[to] = pg
			doc["pages"] = pages
			doc["pageIdx"] = float64(to)
			return map[string]interface{}{"from": from, "to": to}, nil
		})
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		writeJSON(w, 200, map[string]interface{}{"ok": true, "page": result})
	}))

	mux.HandleFunc("/api/agent/page/select", h(func(w http.ResponseWriter, r *http.Request) {
		body, err := readBody(r)
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		result, _, err := mutateCurrent(func(doc map[string]interface{}) (interface{}, error) {
			idx := intOf(body["index"], -1)
			if pageAt(doc, idx) == nil {
				return nil, fmt.Errorf("page index out of range: %d", idx)
			}
			doc["pageIdx"] = float64(idx)
			return map[string]interface{}{"pageIdx": idx}, nil
		})
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		writeJSON(w, 200, map[string]interface{}{"ok": true, "page": result})
	}))

	mux.HandleFunc("/api/agent/page/duplicate", h(func(w http.ResponseWriter, r *http.Request) {
		body, err := readBody(r)
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		result, _, err := mutateCurrent(func(doc map[string]interface{}) (interface{}, error) {
			idx := intOf(body["index"], intOf(doc["pageIdx"], 0))
			src := pageAt(doc, idx)
			if src == nil {
				return nil, fmt.Errorf("page index out of range: %d", idx)
			}
			cp := cloneDoc(src)
			// 复制页元素换新 id，避免跨页 id 冲突
			base := nextID(doc)
			for i, iv := range itemsOf(cp) {
				it, _ := iv.(map[string]interface{})
				it["id"] = float64(base + i)
			}
			pages := pagesOf(doc)
			pages = append(pages, nil)
			copy(pages[idx+2:], pages[idx+1:])
			pages[idx+1] = cp
			doc["pages"] = pages
			doc["pageIdx"] = float64(idx + 1)
			return map[string]interface{}{"index": idx + 1, "pageCount": len(pages)}, nil
		})
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		writeJSON(w, 200, map[string]interface{}{"ok": true, "page": result})
	}))

	mux.HandleFunc("/api/agent/elements", h(func(w http.ResponseWriter, r *http.Request) {
		name, err := currentDocName()
		if err != nil {
			errJSON(w, 404, err)
			return
		}
		doc, err := loadDoc(name)
		if err != nil {
			errJSON(w, 404, err)
			return
		}
		body := map[string]interface{}{}
		if p := r.URL.Query().Get("page"); p != "" {
			var n int
			_, _ = fmt.Sscanf(p, "%d", &n)
			body["page"] = float64(n)
		}
		idx, pg, err := resolvePage(doc, body)
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		full := r.URL.Query().Get("full") == "1"
		els := []interface{}{}
		for _, iv := range itemsOf(pg) {
			it, _ := iv.(map[string]interface{})
			if full {
				els = append(els, it)
			} else {
				els = append(els, elementSummary(it))
			}
		}
		writeJSON(w, 200, map[string]interface{}{"ok": true, "page": idx, "elements": els})
	}))

	mux.HandleFunc("/api/agent/element/add", h(func(w http.ResponseWriter, r *http.Request) {
		body, err := readBody(r)
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		result, _, err := mutateCurrent(func(doc map[string]interface{}) (interface{}, error) {
			idx, pg, err := resolvePage(doc, body)
			if err != nil {
				return nil, err
			}
			it, err := buildElement(doc, body)
			if err != nil {
				return nil, err
			}
			pg["items"] = append(itemsOf(pg), it)
			return map[string]interface{}{"page": idx, "element": elementSummary(it)}, nil
		})
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		writeJSON(w, 200, map[string]interface{}{"ok": true, "result": result})
	}))

	mux.HandleFunc("/api/agent/element/set", h(func(w http.ResponseWriter, r *http.Request) {
		body, err := readBody(r)
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		result, _, err := mutateCurrent(func(doc map[string]interface{}) (interface{}, error) {
			idx, pg, err := resolvePage(doc, body)
			if err != nil {
				return nil, err
			}
			id := intOf(body["id"], -1)
			_, it := findElement(pg, id)
			if it == nil {
				return nil, fmt.Errorf("element id %d not found on page %d", id, idx)
			}
			patch, _ := body["patch"].(map[string]interface{})
			if len(patch) == 0 {
				return nil, errors.New("element set requires a non-empty patch object")
			}
			changed := []string{}
			for k, v := range patch {
				if k == "id" || k == "kind" {
					return nil, fmt.Errorf("patch may not change %q", k)
				}
				if k == "shape" {
					code, err := shapeCode(v)
					if err != nil {
						return nil, err
					}
					it[k] = float64(code)
				} else {
					it[k] = v
				}
				changed = append(changed, k)
			}
			sort.Strings(changed)
			return map[string]interface{}{"page": idx, "element": elementSummary(it), "changed": changed}, nil
		})
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		writeJSON(w, 200, map[string]interface{}{"ok": true, "result": result})
	}))

	mux.HandleFunc("/api/agent/element/delete", h(func(w http.ResponseWriter, r *http.Request) {
		body, err := readBody(r)
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		if !boolOf(body["force"]) {
			errJSON(w, 400, errors.New("element delete requires force=true"))
			return
		}
		result, _, err := mutateCurrent(func(doc map[string]interface{}) (interface{}, error) {
			idx, pg, err := resolvePage(doc, body)
			if err != nil {
				return nil, err
			}
			id := intOf(body["id"], -1)
			pos, it := findElement(pg, id)
			if it == nil {
				return nil, fmt.Errorf("element id %d not found on page %d", id, idx)
			}
			summary := elementSummary(it)
			items := itemsOf(pg)
			pg["items"] = append(items[:pos], items[pos+1:]...)
			return map[string]interface{}{"page": idx, "deleted": summary}, nil
		})
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		writeJSON(w, 200, map[string]interface{}{"ok": true, "result": result})
	}))

	undoRedo := func(undo bool) http.HandlerFunc {
		return h(func(w http.ResponseWriter, r *http.Request) {
			name, err := currentDocName()
			if err != nil {
				errJSON(w, 404, err)
				return
			}
			doc, err := loadDoc(name)
			if err != nil {
				errJSON(w, 404, err)
				return
			}
			hf := loadHist(name)
			cur, _ := json.Marshal(doc)
			var target string
			if undo {
				if len(hf.Undo) == 0 {
					errJSON(w, 400, errors.New("nothing to undo"))
					return
				}
				target = hf.Undo[len(hf.Undo)-1]
				hf.Undo = hf.Undo[:len(hf.Undo)-1]
				hf.Redo = append(hf.Redo, string(cur))
			} else {
				if len(hf.Redo) == 0 {
					errJSON(w, 400, errors.New("nothing to redo"))
					return
				}
				target = hf.Redo[len(hf.Redo)-1]
				hf.Redo = hf.Redo[:len(hf.Redo)-1]
				hf.Undo = append(hf.Undo, string(cur))
			}
			var restored map[string]interface{}
			if err := json.Unmarshal([]byte(target), &restored); err != nil {
				errJSON(w, 500, err)
				return
			}
			normalizeDoc(restored)
			if err := saveDoc(name, restored); err != nil {
				errJSON(w, 500, err)
				return
			}
			saveHist(name, hf)
			s := loadSession()
			s.Rev++
			saveSession(s)
			writeJSON(w, 200, map[string]interface{}{
				"ok": true, "doc": docSummary(name, restored),
				"undoDepth": len(hf.Undo), "redoDepth": len(hf.Redo),
			})
		})
	}
	mux.HandleFunc("/api/agent/undo", undoRedo(true))
	mux.HandleFunc("/api/agent/redo", undoRedo(false))

	mux.HandleFunc("/api/agent/present", h(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			writeJSON(w, 200, map[string]interface{}{"ok": true, "present": loadPresent()})
			return
		}
		body, err := readBody(r)
		if err != nil {
			errJSON(w, 400, err)
			return
		}
		p := loadPresent()
		active := boolOf(body["active"])
		p["active"] = active
		if active {
			name, err := currentDocName()
			if err != nil {
				errJSON(w, 404, err)
				return
			}
			p["doc"] = name
			p["intervalSec"] = num(body["intervalSec"], 5)
			if p["intervalSec"].(float64) < 1 {
				p["intervalSec"] = 1.0
			}
			p["pageIdx"] = float64(intOf(body["pageIdx"], 0))
			p["startedAt"] = time.Now().Format(time.RFC3339)
		}
		p["seq"] = float64(intOf(p["seq"], 0) + 1)
		savePresent(p)
		writeJSON(w, 200, map[string]interface{}{"ok": true, "present": p})
	}))
}

func loadPresent() map[string]interface{} {
	p := map[string]interface{}{"active": false, "seq": 0.0}
	b, err := os.ReadFile(filepath.Join(agentDocsDir(), "present.json"))
	if err == nil {
		_ = json.Unmarshal(b, &p)
	}
	return p
}

func savePresent(p map[string]interface{}) {
	_ = os.MkdirAll(agentDocsDir(), 0o755)
	b, _ := json.Marshal(p)
	_ = os.WriteFile(filepath.Join(agentDocsDir(), "present.json"), b, 0o644)
}
