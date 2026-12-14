package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

//go:embed web/index.html
var indexHTML []byte

const version = "21.0.0"

var (
	token      string
	httpServer *http.Server
)

func makeToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func listen(preferred int) (net.Listener, int, error) {
	if preferred > 0 {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", preferred))
		return ln, preferred, err
	}
	for p := 8877; p < 8897; p++ {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err == nil {
			return ln, p, nil
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, 0, err
	}
	return ln, ln.Addr().(*net.TCPAddr).Port, nil
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}

func exeDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	return filepath.Dir(exe)
}

// startServer starts the local HTTP service (page + APIs) and returns
// the listener and bound port. Shared by GUI and agent CLI.
func startServer(preferred int) (net.Listener, int, error) {
	if token == "" {
		token = makeToken()
	}
	ln, port, err := listen(preferred)
	if err != nil {
		return nil, 0, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(indexHTML)
	})
	mux.HandleFunc("/api/project", func(w http.ResponseWriter, r *http.Request) {
		// CLI render/open: serves the project JSON handed to the CLI.
		// Agent harness: falls back to the current agent doc when no CLI project is set.
		data := cliProjectData
		if data == nil {
			if d, err := currentAgentDocJSON(); err == nil {
				data = d
			}
		}
		if data == nil {
			http.Error(w, "no project", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	})
	registerAgentRoutes(mux)
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"ok":true,"app":"canvas-liquid-glass","version":%q}`, version)
	})
	mux.HandleFunc("/api/shutdown", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") != token {
			http.Error(w, "bad token", http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		go func() {
			time.Sleep(150 * time.Millisecond)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = httpServer.Shutdown(ctx)
			os.Exit(0)
		}()
	})

	httpServer = &http.Server{Handler: mux}
	go func() { _ = httpServer.Serve(ln) }()
	// render/health 是短命进程，不写服务发现文件（避免覆盖常驻服务的发现信息）
	if !(len(os.Args) > 1 && (os.Args[1] == "render" || os.Args[1] == "health")) {
		writeDiscovery(port)
	}
	return ln, port, nil
}

// runGUI starts the server and opens the native window (browser fallback).
func runGUI(preferredPort int, forceBrowser bool) int {
	_, port, err := startServer(preferredPort)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot listen: %v\n", err)
		return 1
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/?desktop=1&token=%s", port, token)
	if cliProjectData != nil {
		url += "&cli=1"
	}
	fmt.Println("==============================================")
	fmt.Println(" DayCanvas Desktop v" + version)
	fmt.Println("==============================================")
	fmt.Printf(" URL: %s\n", url)
	if !forceBrowser && runNativeWindow(url) {
		return 0
	}
	fmt.Println(" Native window unavailable, opening browser instead.")
	openBrowser(url)
	select {}
}

func main() {
	if len(os.Args) > 1 && (isCLICommand(os.Args[1]) || os.Args[1] == "--json") {
		os.Exit(runCLI(os.Args[1:]))
	}
	// 未知子命令必须报错退出，绝不能误入 GUI（agent CLI 契约：失败退出码非零）。
	// 旧参数 --port/--browser/--no-open 以 "-" 开头，不受影响。
	if len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-") {
		os.Exit(runCLI(os.Args[1:]))
	}
	portFlag := flag.Int("port", 0, "port to listen on (0 = first free in 8877..8896)")
	browserFlag := flag.Bool("browser", false, "force browser mode instead of native window")
	noOpen := flag.Bool("no-open", false, "do not open window or browser (for testing)")
	flag.Parse()
	if *noOpen {
		if _, _, err := startServer(*portFlag); err != nil {
			fmt.Fprintf(os.Stderr, "cannot listen: %v\n", err)
			os.Exit(1)
		}
		select {}
	}
	os.Exit(runGUI(*portFlag, *browserFlag))
}
