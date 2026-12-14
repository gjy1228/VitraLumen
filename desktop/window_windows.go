//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/pkg/edge"
)

type winRect struct {
	Left, Top, Right, Bottom int32
}

type winState struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

var (
	user32            = syscall.NewLazyDLL("user32.dll")
	procSetDpiCtx     = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetDpiAware   = user32.NewProc("SetProcessDPIAware")
	procGetRect       = user32.NewProc("GetWindowRect")
	procSetWinPos     = user32.NewProc("SetWindowPos")
	procIsIconic      = user32.NewProc("IsIconic")
	procIsZoomed      = user32.NewProc("IsZoomed")
	procShowWindow    = user32.NewProc("ShowWindow")
	procReleaseCap    = user32.NewProc("ReleaseCapture")
	procSendMessage   = user32.NewProc("SendMessageW")
	procSetWinLongPtr = user32.NewProc("SetWindowLongPtrW")
	procCallWinProc   = user32.NewProc("CallWindowProcW")
	procMonitorFrom   = user32.NewProc("MonitorFromWindow")
	procGetMonitorInf = user32.NewProc("GetMonitorInfoW")

	dwmapi             = syscall.NewLazyDLL("dwmapi.dll")
	procDwmSetAttr     = dwmapi.NewProc("DwmSetWindowAttribute")
	procDwmExtendFrame = dwmapi.NewProc("DwmExtendFrameIntoClientArea")
)

// ---- 无边框云母窗（v19.1）----
// 原生标题栏去掉，窗口控制并入页面的液态玻璃顶栏；窗口底上真 Mica
// （云母）材质：DWM system backdrop + 帧扩展到整个客户区 + WebView2
// 默认背景透明，云母透出壁纸色调，玻璃顶栏叠在上面。

var origWndProc uintptr
var mainWebView webview2.WebView

func setWebViewVisible(visible bool) {
	if mainWebView == nil {
		return
	}
	defer func() { _ = recover() }()
	v := reflect.ValueOf(mainWebView).Elem().FieldByName("browser")
	if !v.IsValid() {
		return
	}
	chromium, isChromium := reflect.NewAt(v.Type(), unsafe.Pointer(v.UnsafeAddr())).Elem().Interface().(*edge.Chromium)
	if !isChromium || chromium == nil {
		return
	}
	cv := reflect.ValueOf(chromium).Elem().FieldByName("controller")
	if !cv.IsValid() {
		return
	}
	ctrl := reflect.NewAt(cv.Type(), unsafe.Pointer(cv.UnsafeAddr())).Elem().Interface().(*edge.ICoreWebView2Controller)
	if ctrl == nil {
		return
	}
	_ = ctrl.PutIsVisible(visible)
}

func notifyBgPaused(paused bool) {
	if mainWebView == nil {
		return
	}
	v := "0"
	if paused {
		v = "1"
	}
	mainWebView.Dispatch(func() {
		mainWebView.Eval("window.__setBgPaused&&window.__setBgPaused(" + v + ")")
	})
}

type point struct{ X, Y int32 }
type minMaxInfo struct {
	Reserved, MaxSize, MaxPosition, MinTrackSize, MaxTrackSize point
}
type monitorInfo struct {
	CbSize  uint32
	Monitor winRect
	Work    winRect
	Flags   uint32
}

func framelessWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case 0x0005: // WM_SIZE: minimized -> stop GPU work entirely
		if wParam == 1 { // SIZE_MINIMIZED
			setWebViewVisible(false)
			notifyBgPaused(true)
		} else {
			setWebViewVisible(true)
			notifyBgPaused(false)
		}
	case 0x001C: // WM_ACTIVATEAPP: switched to background -> pause rendering
		notifyBgPaused(wParam == 0)
	case 0x0083: // WM_NCCALCSIZE: client inset by the resize border so the
		// edges stay non-client and the parent receives WM_NCHITTEST there
		// (a full-client WebView2 child would swallow edge mouse input and
		// the window could not be resized by dragging its borders).
		if wParam != 0 {
			if zoomed, _, _ := procIsZoomed.Call(hwnd); zoomed == 0 {
				type ncCalcSizeParams struct {
					Rgrc [3]winRect
					LpPos uintptr
				}
				p := (*ncCalcSizeParams)(unsafe.Pointer(lParam))
				const b = 8
				p.Rgrc[0].Left += b
				p.Rgrc[0].Top += b
				p.Rgrc[0].Right -= b
				p.Rgrc[0].Bottom -= b
			}
			return 0
		}
	case 0x0024: // WM_GETMINMAXINFO: maximize to the work area, not over the taskbar
		mon, _, _ := procMonitorFrom.Call(hwnd, 2) // MONITOR_DEFAULTTONEAREST
		if mon != 0 {
			mi := monitorInfo{CbSize: uint32(unsafe.Sizeof(monitorInfo{}))}
			if ok, _, _ := procGetMonitorInf.Call(mon, uintptr(unsafe.Pointer(&mi))); ok != 0 {
				mm := (*minMaxInfo)(unsafe.Pointer(lParam))
				mm.MaxPosition.X = mi.Work.Left - mi.Monitor.Left
				mm.MaxPosition.Y = mi.Work.Top - mi.Monitor.Top
				mm.MaxSize.X = mi.Work.Right - mi.Work.Left
				mm.MaxSize.Y = mi.Work.Bottom - mi.Work.Top
				mm.MinTrackSize.X = 900
				mm.MinTrackSize.Y = 600
				return 0
			}
		}
	case 0x0084: // WM_NCHITTEST: resize borders, everything else client
		if zoomed, _, _ := procIsZoomed.Call(hwnd); zoomed == 0 {
			var r winRect
			if ok, _, _ := procGetRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok != 0 {
				x := int32(int16(lParam & 0xffff))
				y := int32(int16((lParam >> 16) & 0xffff))
				const b = 8
				left, right := x < r.Left+b, x >= r.Right-b
				top, bottom := y < r.Top+b, y >= r.Bottom-b
				switch {
				case top && left:
					return 13 // HTTOPLEFT
				case top && right:
					return 14 // HTTOPRIGHT
				case bottom && left:
					return 16 // HTBOTTOMLEFT
				case bottom && right:
					return 17 // HTBOTTOMRIGHT
				case left:
					return 10 // HTLEFT
				case right:
					return 11 // HTRIGHT
				case top:
					return 12 // HTTOP
				case bottom:
					return 15 // HTBOTTOM
				}
			}
		}
		return 1 // HTCLIENT
	}
	r, _, _ := procCallWinProc.Call(origWndProc, hwnd, uintptr(msg), wParam, lParam)
	return r
}

func applyFramelessMica(w webview2.WebView, hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	const (
		gwlStyle       = -16
		gwlpWndProc    = -4
		wsPopup        = 0x80000000
		wsVisible      = 0x10000000
		wsClipSiblings = 0x04000000
		wsThickFrame   = 0x00040000
		wsSysMenu      = 0x00080000
		wsMinBox       = 0x00020000
		wsMaxBox       = 0x00010000
		swpFrameChange = 0x0020
		swpNoMove      = 0x0002
		swpNoSize      = 0x0001
		swpNoZOrder    = 0x0004
	)
	gwl := int32(gwlStyle)
	procSetWinLongPtr.Call(hwnd, uintptr(gwl), wsPopup|wsVisible|wsClipSiblings|wsThickFrame|wsSysMenu|wsMinBox|wsMaxBox)
	cb := syscall.NewCallback(framelessWndProc)
	gwp := int32(gwlpWndProc)
	orig, _, _ := procSetWinLongPtr.Call(hwnd, uintptr(gwp), cb)
	origWndProc = orig
	procSetWinPos.Call(hwnd, 0, 0, 0, 0, 0, swpFrameChange|swpNoMove|swpNoSize|swpNoZOrder)

	setAttr := func(attr, val uint32) {
		procDwmSetAttr.Call(hwnd, uintptr(attr), uintptr(unsafe.Pointer(&val)), 4)
	}
	setAttr(20, 1) // immersive dark mode
	setAttr(38, 2) // system backdrop: Mica （云母）
	setAttr(33, 2) // rounded corners
	type margins struct{ L, R, T, B int32 }
	m := margins{-1, -1, -1, -1}
	procDwmExtendFrame.Call(hwnd, uintptr(unsafe.Pointer(&m)))

	go func() {
		for i := 0; i < 60; i++ {
			if setWebViewTransparent(w) {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	}()
}

func setWebViewTransparent(w webview2.WebView) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	v := reflect.ValueOf(w).Elem().FieldByName("browser")
	if !v.IsValid() {
		return false
	}
	chromium, isChromium := reflect.NewAt(v.Type(), unsafe.Pointer(v.UnsafeAddr())).Elem().Interface().(*edge.Chromium)
	if !isChromium || chromium == nil {
		return false
	}
	cv := reflect.ValueOf(chromium).Elem().FieldByName("controller")
	if !cv.IsValid() {
		return false
	}
	ctrl := reflect.NewAt(cv.Type(), unsafe.Pointer(cv.UnsafeAddr())).Elem().Interface().(*edge.ICoreWebView2Controller)
	if ctrl == nil {
		return false
	}
	ctrl2 := ctrl.GetICoreWebView2Controller2()
	if ctrl2 == nil {
		return false
	}
	_ = ctrl2.PutDefaultBackgroundColor(edge.COREWEBVIEW2_COLOR{A: 0})
	return true
}

func bindWindowControls(w webview2.WebView, hwnd uintptr) {
	_ = w.Bind("winMin", func() string {
		procShowWindow.Call(hwnd, 6) // SW_MINIMIZE
		return "ok"
	})
	_ = w.Bind("winIsMax", func() bool {
		z, _, _ := procIsZoomed.Call(hwnd)
		return z != 0
	})
	_ = w.Bind("winMaxToggle", func() bool {
		if z, _, _ := procIsZoomed.Call(hwnd); z != 0 {
			procShowWindow.Call(hwnd, 9) // SW_RESTORE
			return false
		}
		procShowWindow.Call(hwnd, 3) // SW_MAXIMIZE
		return true
	})
	// winMaximize: 画布始终最大（2026-12-12）启动即最大化本窗口，只最大化不切换
	_ = w.Bind("winMaximize", func() bool {
		if z, _, _ := procIsZoomed.Call(hwnd); z == 0 {
			procShowWindow.Call(hwnd, 3) // SW_MAXIMIZE
		}
		return true
	})
	_ = w.Bind("winClose", func() string {
		w.Terminate()
		return "ok"
	})
	_ = w.Bind("winDrag", func() string {
		procReleaseCap.Call()
		procSendMessage.Call(hwnd, 0x00A1, 2, 0) // WM_NCLBUTTONDOWN HTCAPTION
		return "ok"
	})
}

// 声明 Per-Monitor V2 DPI 感知，避免 Windows 在 125%/150% 缩放下把整窗位图拉伸导致全页模糊。
func init() {
	if err := procSetDpiCtx.Find(); err == nil {
		// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = (HANDLE)-4
		procSetDpiCtx.Call(uintptr(^uintptr(3)))
		return
	}
	procSetDpiAware.Call()
}

func loadWinState(path string) winState {
	st := winState{X: -1, Y: -1, Width: 1440, Height: 900}
	b, err := os.ReadFile(path)
	if err != nil {
		return st
	}
	var saved winState
	if json.Unmarshal(b, &saved) != nil {
		return st
	}
	if saved.Width >= 800 && saved.Width <= 7680 {
		st.Width = saved.Width
	}
	if saved.Height >= 560 && saved.Height <= 4320 {
		st.Height = saved.Height
	}
	st.X, st.Y = saved.X, saved.Y
	return st
}

func saveWinState(path string, st winState) {
	b, err := json.Marshal(st)
	if err != nil {
		return
	}
	_ = os.WriteFile(path, b, 0o644)
}

func readWinRect(hwnd uintptr) (winState, bool) {
	// Skip minimized/maximized states so we remember the normal window size.
	if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
		return winState{}, false
	}
	if zoomed, _, _ := procIsZoomed.Call(hwnd); zoomed != 0 {
		return winState{}, false
	}
	var r winRect
	ok, _, _ := procGetRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	if ok == 0 {
		return winState{}, false
	}
	st := winState{
		X:      int(r.Left),
		Y:      int(r.Top),
		Width:  int(r.Right - r.Left),
		Height: int(r.Bottom - r.Top),
	}
	if st.Width < 400 || st.Height < 300 {
		return winState{}, false
	}
	return st, true
}

// runNativeWindow opens the app in a WebView2 native window with GPU
// acceleration enabled, restoring the previous window position/size from
// data/window.json (item 99). Returns false when the WebView2 runtime is
// missing so the caller can fall back to the default browser.
func runNativeWindow(url string) bool {
	// GPU acceleration: rasterization on GPU, zero-copy, D3D11 ANGLE backend,
	// ignore the GPU blocklist so WebGL2 always runs on the discrete/integrated GPU.
	// v13 闪屏修复：去掉 --disable-software-rasterizer（部分显卡上会致闪），
	// 保留 GPU 光栅化/零拷贝/忽略黑名单/D3D11 后端。
	_ = os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS",
		"--enable-gpu-rasterization --enable-zero-copy --ignore-gpu-blocklist "+
			"--use-angle=d3d11 --enable-features=CanvasOopRasterization")

	dataPath := filepath.Join(exeDir(), "data")
	_ = os.MkdirAll(dataPath, 0o755)
	winFile := filepath.Join(dataPath, "window.json")
	st := loadWinState(winFile)
	hasPos := st.X >= -100 && st.Y >= -100

	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     false,
		AutoFocus: true,
		DataPath:  dataPath,
		WindowOptions: webview2.WindowOptions{
			Title:  "DayCanvas·文鳐 · 流光画布",
			Width:  uint(st.Width),
			Height: uint(st.Height),
			IconId: 2,
			Center: !hasPos,
		},
	})
	if w == nil {
		return false
	}
	defer w.Destroy()
	mainWebView = w
	w.SetSize(st.Width, st.Height, webview2.HintNone)
	hwnd := uintptr(w.Window())
	applyFramelessMica(w, hwnd)
	bindWindowControls(w, hwnd)
	if hasPos && hwnd != 0 {
		const swpNoZOrder = 0x0004
		procSetWinPos.Call(hwnd, 0, uintptr(int32(st.X)), uintptr(int32(st.Y)),
			uintptr(int32(st.Width)), uintptr(int32(st.Height)), swpNoZOrder)
	}
	// Poll the native window rect and persist changes (go-webview2 has no
	// move/resize callback, so polling is the reliable route).
	stop := make(chan struct{})
	go func() {
		last := st
		ticker := time.NewTicker(1500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if hwnd == 0 {
					continue
				}
				cur, ok := readWinRect(hwnd)
				if ok && cur != last {
					last = cur
					saveWinState(winFile, cur)
				}
			}
		}
	}()
	w.Navigate(url)
	w.Run()
	close(stop)
	return true
}

// attachParentConsole lets the windowsgui binary print CLI output to the
// terminal it was launched from (no-op when stdout is a pipe).
func attachParentConsole() {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	attach := kernel32.NewProc("AttachConsole")
	attach.Call(^uintptr(0)) // ATTACH_PARENT_PROCESS = -1
}

// runCLIRender renders the loaded project with the app's real engine in a
// hidden WebView2 window and returns a PNG data URL. Used by the agent
// CLI `render` command; returns an error when WebView2 is unavailable.
func runCLIRender(url string, scale float64) (string, error) {
	// 离屏窗口会被 Chromium 当作遮挡而节流定时器/rAF，关掉后台节流保证 cliReady 能触发
	_ = os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS",
		"--enable-gpu-rasterization --enable-zero-copy --ignore-gpu-blocklist --use-angle=d3d11 "+
			"--disable-background-timer-throttling --disable-backgrounding-occluded-windows "+
			"--disable-renderer-backgrounding --disable-features=CalculateNativeWinOcclusion")
	dataPath := filepath.Join(exeDir(), "data")
	_ = os.MkdirAll(dataPath, 0o755)
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     false,
		AutoFocus: false,
		DataPath:  dataPath,
		WindowOptions: webview2.WindowOptions{
			Title:  "CanvasApp CLI Render",
			Width:  1280,
			Height: 800,
			IconId: 2,
			Center: false,
		},
	})
	if w == nil {
		return "", errNoWebView
	}
	defer w.Destroy()
	hwnd := uintptr(w.Window())
	if hwnd != 0 {
		// Park the window off-screen; rendering still runs on the GPU.
		neg := int32(-32000)
		procSetWinPos.Call(hwnd, 0, uintptr(neg), uintptr(neg), 1280, 800, 0x0004)
	}
	result := make(chan string, 1)
	done := make(chan struct{})
	var doneOnce sync.Once
	// 离屏窗口的页面定时器/rAF 可能被节流，cliReady 回调链不可靠；
	// Go 侧轮询 __cliLoaded 后经 Dispatch 在 UI 线程 Eval 同步渲染（compositeCanvas 同步出图）。
	// 注意：结果通道只能由主线程接收；轮询协程若也 select result 会抢走结果致误报超时。
	renderScript := "try{cliRendered(window.__cliRender(" + formatScale(scale) + "))}catch(e){cliRendered('ERR:'+e.message)}"
	_ = w.Bind("cliReady", func() string {
		w.Dispatch(func() { w.Eval(renderScript) })
		return "ok"
	})
	_ = w.Bind("cliRendered", func(dataURL string) string {
		select {
		case result <- dataURL:
		default:
		}
		doneOnce.Do(func() { close(done) })
		w.Dispatch(func() { w.Terminate() })
		return "ok"
	})
	go func() {
		deadline := time.After(60 * time.Second)
		ticker := time.NewTicker(400 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-deadline:
				w.Dispatch(func() { w.Terminate() })
				return
			case <-done:
				return
			case <-ticker.C:
				w.Dispatch(func() {
					w.Eval("if(window.__cliLoaded && typeof window.__cliRender==='function'){window.__cliLoaded=false;" + renderScript + "}")
				})
			}
		}
	}()
	w.Navigate(url)
	w.Run()
	select {
	case dataURL := <-result:
		if dataURL == "" {
			return "", errRenderEmpty
		}
		if strings.HasPrefix(dataURL, "ERR:") {
			return "", fmt.Errorf("render script error: %s", strings.TrimPrefix(dataURL, "ERR:"))
		}
		return dataURL, nil
	default:
		return "", errRenderTimeout
	}
}

func formatScale(s float64) string {
	if s <= 0 {
		s = 2
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", s), "0"), ".")
}
