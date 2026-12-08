# -*- coding: utf-8 -*-
"""生成项目全部界面图标与 Windows 应用图标。

这些图形全部由本脚本用几何图元绘制，不引用、不描摹任何第三方 App 的素材：

- 品牌标记：圆角方块 + 心电波形（本项目的自有标识）
- 指标图标：步数 / 热量 / 距离 / 楼层 / 心率 / 血氧 / 睡眠 / 压力
- 运动图标：一枚通用的心电波形标记（运动记录行靠名称与配色区分）
- UI 图标：日历、历史、关闭、主题、默认头像

用法：
    python scripts/gen_icons.py

输出覆盖 frontend/dist/assets/icons/ 下的 png/webp 与 build/ 下的应用图标。
所有图形按 4 倍超采样绘制再降采样，保证 16~17px 显示时边缘干净。
"""

import os

from PIL import Image, ImageDraw

SS = 4  # 超采样倍率

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
ICONS = os.path.join(ROOT, "frontend", "dist", "assets", "icons")
BUILD = os.path.join(ROOT, "build")

# 与前端 app.js 的配色表保持一致
C_STEP = (134, 229, 75, 255)
C_HR = (240, 62, 62, 255)
C_SLEEP = (193, 172, 255, 255)
C_SPO2 = (9, 210, 223, 255)
C_CAL = (255, 201, 54, 255)
C_BRAND = (255, 106, 0, 255)
C_MUTE_DAY = (75, 85, 99, 255)
C_MUTE_NIGHT = (209, 213, 219, 255)


def canvas(size):
    return Image.new("RGBA", (size * SS, size * SS), (0, 0, 0, 0))


def cross(d, pts, w, color, round_caps=True):
    """按超采样比例画折线，端点补圆点当圆角笔帽。"""
    p = [(x * SS, y * SS) for x, y in pts]
    d.line(p, fill=color, width=int(w * SS), joint="curve")
    if round_caps:
        r = w * SS / 2.0
        for x, y in (p[0], p[-1]):
            d.ellipse([x - r, y - r, x + r, y + r], fill=color)


def poly(d, pts, color):
    d.polygon([(x * SS, y * SS) for x, y in pts], fill=color)


def circle(d, cx, cy, r, color):
    d.ellipse(
        [(cx - r) * SS, (cy - r) * SS, (cx + r) * SS, (cy + r) * SS], fill=color
    )


def save(img, size, path, fmt=None):
    out = img.resize((size, size), Image.LANCZOS)
    kw = {}
    if fmt == "WEBP":
        kw = {"lossless": True, "method": 6}
    out.save(path, fmt=fmt, **kw)
    return path


# ---------------------------------------------------------------- 品牌标记

def brand_mark(size=512):
    """圆角方块 + 白心电波形。渐变由上到下，用逐行插值模拟。"""
    img = canvas(size)
    d = ImageDraw.Draw(img)
    n = size * SS
    radius = int(n * 0.22)
    top = (255, 138, 61)
    bottom = (232, 68, 12)
    grad = Image.new("RGBA", (n, n), (0, 0, 0, 0))
    gd = ImageDraw.Draw(grad)
    for y in range(n):
        t = y / float(n - 1)
        gd.line(
            [(0, y), (n, y)],
            fill=(
                int(top[0] + (bottom[0] - top[0]) * t),
                int(top[1] + (bottom[1] - top[1]) * t),
                int(top[2] + (bottom[2] - top[2]) * t),
                255,
            ),
        )
    mask = Image.new("L", (n, n), 0)
    ImageDraw.Draw(mask).rounded_rectangle([0, 0, n - 1, n - 1], radius=radius, fill=255)
    img.paste(grad, (0, 0), mask)

    # 心电波形：平线 → 小下沉 → 主峰 → 回落 → 平线
    w = int(n * 0.072)
    pts = [
        (0.16, 0.54), (0.30, 0.54), (0.36, 0.62), (0.44, 0.30),
        (0.52, 0.72), (0.58, 0.54), (0.84, 0.54),
    ]
    cross(d, [(x * size, y * size) for x, y in pts], w / SS, (255, 255, 255, 255))
    return img


def app_icon_ico():
    """多尺寸 ico：把 512 的位图逐档缩放后打包。"""
    base = brand_mark(512).resize((512, 512), Image.LANCZOS)
    sizes = [16, 24, 32, 48, 64, 128, 256]
    frames = [base.resize((s, s), Image.LANCZOS) for s in sizes]
    path = os.path.join(BUILD, "windows", "icon.ico")
    frames[-1].save(path, format="ICO", sizes=[(s, s) for s in sizes])
    return path


# ---------------------------------------------------------------- 指标图标

def glyph_step():
    img = canvas(100)
    d = ImageDraw.Draw(img)
    for x, h in ((26, 30), (46, 48), (66, 66)):
        d.rounded_rectangle(
            [(x - 6) * SS, (82 - h) * SS, (x + 6) * SS, 82 * SS],
            radius=6 * SS,
            fill=C_STEP,
        )
    return img


def glyph_calorie():
    """热量：闪电。

    试过火焰剪影，17px 下三角形加圆只会糊成一滴水，跟血氧的水滴撞形。
    热量本质是能量，用闪电既一眼可辨，也和其它七枚图标不重样。
    """
    img = canvas(100)
    d = ImageDraw.Draw(img)
    poly(d, [(58, 6), (24, 54), (45, 54), (38, 94), (76, 42), (54, 42)], C_CAL)
    return img


def glyph_distance():
    img = canvas(100)
    d = ImageDraw.Draw(img)
    cross(d, [(26, 50), (74, 50)], 9, C_SPO2)
    poly(d, [(16, 50), (32, 40), (32, 60)], C_SPO2)
    poly(d, [(84, 50), (68, 40), (68, 60)], C_SPO2)
    circle(d, 50, 50, 9, C_SPO2)
    return img


def glyph_floors():
    img = canvas(100)
    d = ImageDraw.Draw(img)
    cross(d, [(22, 80), (38, 80), (38, 62), (54, 62), (54, 44), (70, 44), (70, 26)], 10, C_SLEEP)
    return img


def glyph_heart():
    img = canvas(100)
    d = ImageDraw.Draw(img)
    circle(d, 37, 40, 21, C_HR)
    circle(d, 63, 40, 21, C_HR)
    poly(d, [(17, 44), (83, 44), (50, 84)], C_HR)
    return img


def glyph_spo2():
    img = canvas(100)
    d = ImageDraw.Draw(img)
    circle(d, 50, 64, 24, C_SPO2)
    poly(d, [(50, 8), (26, 60), (74, 60)], C_SPO2)
    return img


def glyph_sleep():
    """月牙：实心圆减去一个偏移的圆。"""
    img = canvas(100)
    d = ImageDraw.Draw(img)
    circle(d, 48, 50, 34, C_SLEEP)
    hole = Image.new("L", img.size, 0)
    ImageDraw.Draw(hole).ellipse([34 * SS, 10 * SS, 96 * SS, 72 * SS], fill=255)
    img.putalpha(Image.composite(Image.new("L", img.size, 0), img.getchannel("A"), hole))
    return img


def glyph_stress():
    img = canvas(100)
    d = ImageDraw.Draw(img)
    pts = []
    i = 0
    while i <= 72:
        x = 14 + i
        y = 50 - 18 * _sin(i / 72.0 * 4 * 3.141592653589793)
        pts.append((x, y))
        i += 2
    cross(d, pts, 9, C_CAL)
    return img


def glyph_sport():
    """通用运动标记：与品牌一致的心电波形，说明这一列是「运动强度」数据。"""
    img = canvas(100)
    d = ImageDraw.Draw(img)
    pts = [(14, 50), (32, 50), (40, 62), (50, 24), (60, 76), (68, 50), (86, 50)]
    cross(d, pts, 10, C_BRAND)
    return img


def _sin(x):
    """不引 math：用泰勒级数足够画波形。"""
    import math

    return math.sin(x)


# ---------------------------------------------------------------- UI 图标

def glyph_calendar(color):
    img = canvas(56)
    d = ImageDraw.Draw(img)
    d.rounded_rectangle(
        [12 * SS, 18 * SS, 44 * SS, 46 * SS], radius=5 * SS, outline=color, width=3 * SS
    )
    d.rectangle([12 * SS, 18 * SS, 44 * SS, 24 * SS], fill=color)
    for x in (20, 28):
        d.rounded_rectangle(
            [x * SS, 8 * SS, (x + 3) * SS, 16 * SS], radius=1 * SS, fill=color
        )
    for y in (30, 38):
        for x in (19, 26, 33):
            d.ellipse([x * SS, y * SS, (x + 3) * SS, (y + 3) * SS], fill=color)
    return img


def glyph_history(color):
    img = canvas(62)
    d = ImageDraw.Draw(img)
    d.arc([14 * SS, 12 * SS, 48 * SS, 46 * SS], start=52, end=330, fill=color, width=4 * SS)
    poly(d, [(30, 6), (30, 20), (44, 13)], color)
    cross(d, [(31, 29), (31, 20)], 3, color)
    cross(d, [(31, 29), (39, 34)], 3, color)
    return img


def glyph_avatar():
    img = canvas(120)
    d = ImageDraw.Draw(img)
    circle(d, 60, 60, 60, (226, 232, 240, 255))
    circle(d, 60, 46, 20, (148, 163, 184, 255))
    mask = Image.new("L", img.size, 0)
    ImageDraw.Draw(mask).ellipse([24 * SS, 74 * SS, 96 * SS, 140 * SS], fill=255)
    body = Image.new("RGBA", img.size, (148, 163, 184, 255))
    keep = Image.new("L", img.size, 0)
    ImageDraw.Draw(keep).ellipse([0, 0, 120 * SS - 1, 120 * SS - 1], fill=255)
    mask = Image.composite(mask, Image.new("L", img.size, 0), keep)
    img.paste(body, (0, 0), mask)
    return img


# ---------------------------------------------------------------- 输出

def main():
    os.makedirs(ICONS, exist_ok=True)

    # 品牌与应用图标
    save(brand_mark(512), 512, os.path.join(ICONS, "mi_app_icon.png"), "PNG")
    save(brand_mark(512), 480, os.path.join(ICONS, "app_logo.png"), "PNG")
    save(brand_mark(512), 480, os.path.join(ICONS, "app_logo.webp"), "WEBP")
    save(brand_mark(512), 512, os.path.join(BUILD, "appicon.png"), "PNG")
    app_icon_ico()

    # 指标图标（前端按 <key>.webp 引用，文件名保持不变）
    metrics = {
        "metric_step": glyph_step(),
        "metric_calorie": glyph_calorie(),
        "metric_distance": glyph_distance(),
        "metric_floors": glyph_floors(),
        "metric_heart": glyph_heart(),
        "metric_spo2": glyph_spo2(),
        "metric_sleep": glyph_sleep(),
        "metric_stress": glyph_stress(),
    }
    for name, img in metrics.items():
        save(img, 96, os.path.join(ICONS, name + ".webp"), "WEBP")

    # 运动图标只保留一枚通用标记
    save(glyph_sport(), 96, os.path.join(ICONS, "sport_all.webp"), "WEBP")

    # UI 图标
    save(glyph_calendar(C_MUTE_DAY), 56, os.path.join(ICONS, "ui_calendar_day.png"), "PNG")
    save(glyph_calendar(C_MUTE_NIGHT), 56, os.path.join(ICONS, "ui_calendar_night.png"), "PNG")
    save(glyph_history(C_MUTE_DAY), 62, os.path.join(ICONS, "ui_history_day.png"), "PNG")
    save(glyph_history(C_MUTE_NIGHT), 62, os.path.join(ICONS, "ui_history_night.png"), "PNG")
    save(glyph_avatar(), 120, os.path.join(ICONS, "avatar_default.png"), "PNG")

    # 手写矢量：关闭、主题（原文件来自第三方素材包，这里重写为自有路径）
    with open(os.path.join(ICONS, "ui_close.svg"), "w", encoding="utf-8", newline="\n") as f:
        f.write(
            '<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16" '
            'fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round">\n'
            '  <path d="M4 4l8 8M12 4l-8 8"/>\n'
            "</svg>\n"
        )
    with open(os.path.join(ICONS, "ui_theme.svg"), "w", encoding="utf-8", newline="\n") as f:
        f.write(
            '<svg xmlns="http://www.w3.org/2000/svg" width="18" height="18" viewBox="0 0 18 18" '
            'fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" '
            'stroke-linejoin="round">\n'
            '  <path d="M15.2 11.3A6.6 6.6 0 0 1 6.7 2.8a6.6 6.6 0 1 0 8.5 8.5z"/>\n'
            "</svg>\n"
        )

    print("图标已生成：")
    for root, _, files in os.walk(ICONS):
        for n in sorted(files):
            if n.startswith(("mi_", "app_", "metric_", "sport_", "ui_", "avatar_")):
                print("  ", os.path.relpath(os.path.join(root, n), ROOT))


if __name__ == "__main__":
    main()
