"""把 MiSansVF 精简成 400 / 650 两个字重的静态子集字库。

用法: python build_font_subset.py <dist_dir>
产出: assets/fonts/MiSans-Regular.ttf、MiSans-Semibold.ttf
"""
import io
import os
import sys

from fontTools import subset
from fontTools.ttLib import TTFont
from fontTools.varLib import instancer

DIST = sys.argv[1] if len(sys.argv) > 1 else r"C:/Users/Administrator/WorkBuddy/spaces/2026_12_05_12-47-08/sync_app_go/frontend/dist"
FONTS = os.path.join(DIST, "assets", "fonts")
SRC = os.path.join(FONTS, "MiSansVF.ttf")

# 1) 页面里真实出现过的字符
chars = set()
for name in ("index.html", "app.js", "shell.js", "cselect.js", "app.css", "shell.css"):
    p = os.path.join(DIST, name)
    if os.path.exists(p):
        chars |= set(io.open(p, encoding="utf-8").read())

# 2) 可打印 ASCII（数字、英文、标点）
chars |= {chr(c) for c in range(0x20, 0x7F)}

# 3) GB2312 一级汉字 + 符号区：昵称、运动名、日期等任意中文都落在这里
for cp in range(0x4E00, 0x9FA6):
    ch = chr(cp)
    try:
        ch.encode("gb2312")
    except UnicodeEncodeError:
        continue
    chars.add(ch)
for cp in range(0x3000, 0x303F):      # 中文标点
    chars.add(chr(cp))
for cp in range(0xFF00, 0xFF61):      # 全角符号
    chars.add(chr(cp))
chars |= {"℃", "′", "″", "·", "—", "…", "▲", "▼", "→", "×", "÷", "±", "≥", "≤", "°"}

text = "".join(sorted(chars))
text_path = os.path.join(FONTS, "_charset.txt")
io.open(text_path, "w", encoding="utf-8").write(text)
print(f"[charset] {len(chars)} chars -> {text_path}")

for wght, out in ((400, "MiSans-Regular.ttf"), (650, "MiSans-Semibold.ttf")):
    base = TTFont(SRC)
    inst = instancer.instantiateVariableFont(base, {"wght": wght}, inplace=False, updateFontNames=False)
    inst.save(os.path.join(FONTS, "_tmp.ttf"))

    opts = subset.Options()
    opts.layout_features = ["*"]
    opts.name_IDs = ["*"]
    opts.name_legacy = True
    opts.notdef_outline = True
    opts.recalc_bounds = True
    opts.drop_tables += ["DSIG"]
    font = subset.load_font(os.path.join(FONTS, "_tmp.ttf"), opts)
    subsetter = subset.Subsetter(options=opts)
    subsetter.populate(text=text)
    subsetter.subset(font)
    dst = os.path.join(FONTS, out)
    subset.save_font(font, dst, opts)
    print(f"[wght {wght}] {out} {os.path.getsize(dst) / 1024:.0f} KB")

os.remove(os.path.join(FONTS, "_tmp.ttf"))
print("[done]")
