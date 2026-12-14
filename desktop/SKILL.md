# DayCanvas·文鳐 · 流光画布 — agent CLI（CanvasApp.exe）

自研程序自带 agent 命令行（全线规则）。装到 Windows PATH 后（安装器默认勾选），
任何 agent 可直接调用；Muse 操作本程序优先走 CLI，截图点击只作兜底。

## 命令

| 命令 | 说明 |
|---|---|
| `CanvasApp.exe --help` | 全部命令（自发现） |
| `CanvasApp.exe version --json` | 版本 |
| `CanvasApp.exe health --json` | 起本地服务并真请求 /api/health 探活 |
| `CanvasApp.exe serve [--port N] --json` | 只起服务，输出 URL 后常驻 |
| `CanvasApp.exe project info <项目.json> --json` | 解析项目：元素统计/玻璃字数/页数/尺寸/背景（只读探针） |
| `CanvasApp.exe project validate <项目.json> --json` | 校验项目标记与结构 |
| `CanvasApp.exe render <项目.json> <输出.png> [--scale 2] --json` | 用 App 真引擎（WebView2+WebGL 液态玻璃着色器）渲染 PNG |
| `CanvasApp.exe open [项目.json]` | 打开 GUI，可带项目直接载入 |

## 约定

- `--json` 结构化输出；失败退出码非零，JSON 含 `error`。
- `render` 在无 WebView2 的机器上诚实报错（`WebView2 runtime unavailable`），不产出假图。
- 无命令启动 = 桌面 App（无边框云母窗）；旧参数 `--port/--browser/--no-open` 兼容。
- 项目文件标记 `app: "canvas-liquid-glass"`，与 App 内导入同一校验口径。
- 先探后改：改项目前先 `project info/validate`；渲染前先 `health`。

## GUI-only 边界（CLI 未覆盖）

画布内编辑操作（拖拽/画笔/玻璃参数调整）仍走 GUI；CLI 覆盖探活、项目解析、
真引擎渲染出图与带项目启动。后续批次按新功能同步扩命令面。
