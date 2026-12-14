import pathlib, sys
n = sys.argv[1]
# SimplePPT_v112.html 已被云端清理删除；FS 与 FX_PRESETS 从现行成品 web/index.html 回收（文本形态一致）
_src_path = pathlib.Path("/home/hatch/workspace/lm/SimplePPT_v112.html")
if not _src_path.exists():
    _src_path = pathlib.Path("/home/hatch/workspace/lm/canvasapp-desktop/web/index.html")
src = _src_path.read_text(encoding="utf-8")
tpl = pathlib.Path("/home/hatch/workspace/lm/canvasapp_build/template.html").read_text(encoding="utf-8")
i = src.find("const FS = `"); j = src.find("`;", i)
assert i > 0 and j > i, "FS not found"
fs = src[i + len("const FS = `"):j]
k = src.find("const FX_PRESETS = {"); e = src.find("\n};", k)
assert k > 0 and e > k, "FX_PRESETS not found"
presets = src[k + len("const FX_PRESETS = "):e + 2]
out = tpl.replace("/*__FS__*/", fs).replace("/*__PRESETS__*/{}", presets)
assert "/*__FS__*/" not in out and "/*__PRESETS__*/" not in out
assert "sdRoundBox" in out and "Apple" in out
dest = pathlib.Path("/home/hatch/workspace/lm/CanvasApp_v%s.html" % n)
dest.write_text(out, encoding="utf-8")
pathlib.Path("/home/hatch/workspace/lm/canvasapp-desktop/web/index.html").write_text(out, encoding="utf-8")
print("built", dest, len(out))
