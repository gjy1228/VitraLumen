# VitraLumen · 流光文鳐

液态玻璃无限画布。单文件 WebGL 应用，PC / Mac / 安卓全平台可用。

![预览](docs/preview.png)

## 是什么

一块无限大的画布，上面是真液态玻璃：SDF 边缘透镜、中间清透不模糊、边缘色散与高光，玻璃块拖到哪、折射跟到哪。不是贴图，不是磨砂糊弄——着色器逐像素算的。

- 无限画布：平移、缩放、框选、多选
- 液态玻璃材质：斜面、厚度、折射率、色散可调，预设一键换
- 文字、图片、形状、便签、画笔，图层与对齐吸附
- 项目保存/打开、导出 PNG
- 移动端触控适配：单指拖、双指缩放
- 全局禁止选中，拖拽不蓝选文字

## 怎么用

**网页/安卓**：打开 `web/index.html` 一个文件就行，零依赖、零联网。安卓浏览器直接开，或存到手机当单文件 App 用。

**PC（Windows）**：`desktop/` 是 Go 桌面壳，WebView2 真引擎 + 云母材质，独立窗口、自己的图标。构建：

```sh
cd desktop && ./build.sh
```

**Mac**：同一套 Go 壳跨平台构建，`window_other.go` 走系统 WebView。

桌面版带 agent CLI（`--help` 可发现全部命令、`--json` 结构化输出），见 `desktop/SKILL.md`。

## 源码结构

- `web/index.html` — 成品单文件（v21），画布本体全在这里
- `template.html` + `build.py` — 源码模板与构建脚本，注入着色器与玻璃预设生成成品
- `desktop/` — Go 桌面壳（Windows/macOS/Linux）

## 许可

MIT。桌面壳依赖 go-webview2（MIT），见 NOTICE。

## 致谢

感谢张延盛、王研参与测试与反馈。
