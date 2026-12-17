"""Generate docs/img/*.svg (EN) and *.id.svg (ID) in the openhop palette.

Usage: python3 scripts/docs-diagrams.py docs/img
"""
import sys
from xml.sax.saxutils import escape

OUT = sys.argv[1]
BG, CARD, CARD2 = "#151619", "#1d1f23", "#24262b"
AMBER, TEXT, MUTED, DIM = "#f2b318", "#ecebe4", "#a8a59b", "#7a776f"
OK, BAD, INFO = "#3fb97a", "#e5534b", "#6fa8d6"
FONT = "Inter, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif"
MONO = "'JetBrains Mono', 'SFMono-Regular', Menlo, Consolas, monospace"


def t(x, y, s, size=14, fill=TEXT, weight=400, anchor="start", mono=False):
    fam = MONO if mono else FONT
    return (f'<text x="{x}" y="{y}" font-family="{fam}" font-size="{size}" '
            f'font-weight="{weight}" fill="{fill}" text-anchor="{anchor}">{escape(s)}</text>')


def box(x, y, w, h, fill=CARD, stroke="#2c2f35", rx=10, dash=None, sw=1):
    d = f' stroke-dasharray="{dash}"' if dash else ""
    return (f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="{rx}" fill="{fill}" '
            f'stroke="{stroke}" stroke-width="{sw}"{d}/>')


def arrow(x1, y1, x2, y2, color=AMBER, dash=None):
    """Line with an explicit triangle head (markers are not rendered everywhere)."""
    import math
    d = f' stroke-dasharray="{dash}"' if dash else ""
    ang = math.atan2(y2 - y1, x2 - x1)
    L, W = 8, 4.5
    bx, by = x2 - L * math.cos(ang), y2 - L * math.sin(ang)
    px, py = -math.sin(ang) * W, math.cos(ang) * W
    head = (f'<path d="M{x2:.1f} {y2:.1f} L{bx + px:.1f} {by + py:.1f} '
            f'L{bx - px:.1f} {by - py:.1f} Z" fill="{color}"/>')
    return (f'<line x1="{x1}" y1="{y1}" x2="{bx:.1f}" y2="{by:.1f}" stroke="{color}" '
            f'stroke-width="2"{d}/>' + head)


def svg(w, h, title, body):
    defs = "".join(
        f'<marker id="{i}" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" '
        f'markerHeight="7" orient="auto"><path d="M0 0L10 5L0 10z" fill="{c}"/></marker>'
        for i, c in (("ah", AMBER), ("ahd", DIM), ("ahg", OK)))
    return (f'<svg xmlns="http://www.w3.org/2000/svg" width="{w}" height="{h}" viewBox="0 0 {w} {h}" '
            f'role="img" aria-label="{escape(title)}"><title>{escape(title)}</title><defs>{defs}</defs>'
            f'{box(0, 0, w, h, BG, BG, 16)}{body}</svg>\n')


def num(cx, cy, n):
    return (f'<circle cx="{cx}" cy="{cy}" r="15" fill="{AMBER}"/>'
            + t(cx, cy + 5, str(n), 15, "#1f2125", 700, "middle"))


# --------------------------------------------------------------- how it works
HOW = {
    "en": dict(title="How ocproxyhop works", label="HOW IT WORKS", steps=[
        ("Spots the limit", ["A user gets “free usage limit”", "in 9Router, or a test request does."]),
        ("Switches address", ["A new Cloudflare WARP address is", "started and tested before use."]),
        ("Keeps going", ["Running answers finish on the old", "address. Send your message again."]),
    ], foot="Only OpenCode Free goes through WARP. Your other 9Router providers are untouched."),
    "id": dict(title="Cara kerja ocproxyhop", label="CARA KERJA", steps=[
        ("Mendeteksi limit", ["User kena “free usage limit” di", "9Router, atau request uji kena."]),
        ("Pindah alamat", ["Alamat Cloudflare WARP baru", "dinyalakan dan dites dulu."]),
        ("Tetap jalan", ["Jawaban yang sedang jalan selesai", "di alamat lama. Kirim ulang pesan."]),
    ], foot="Hanya OpenCode Free yang lewat WARP. Provider 9Router lain tidak diubah."),
}


def how(lang):
    d = HOW[lang]
    w, h = 900, 250
    b = [t(32, 42, d["label"], 13, AMBER, 700)]
    cw, gap, x0, y0 = 264, 22, 32, 62
    for i, (title, lines) in enumerate(d["steps"]):
        x = x0 + i * (cw + gap)
        b.append(box(x, y0, cw, 132))
        b.append(num(x + 32, y0 + 34, i + 1))
        b.append(t(x + 58, y0 + 40, title, 17, TEXT, 700))
        for j, ln in enumerate(lines):
            b.append(t(x + 22, y0 + 80 + j * 22, ln, 13.5, MUTED))
        if i < 2:
            b.append(arrow(x + cw + 3, y0 + 66, x + cw + gap - 3, y0 + 66))
    b.append(t(32, 226, d["foot"], 13, DIM))
    return svg(w, h, d["title"], "".join(b))


# --------------------------------------------------------------- architecture
ARCH = {
    "en": dict(title="ocproxyhop architecture", label="ARCHITECTURE",
               client=("OpenCode", "or your app"), router=("9Router", ":20128", "OpenCode Free"),
               pool="proxy pool", other=("other providers", "go direct"),
               container="ocproxyhop container · one Go binary",
               front=("front proxy :1080", "SOCKS5 · HTTP CONNECT · login"),
               egress="egress", slota=("slot a", "serving"), slotb=("slot b", "next hop"),
               spare="+ 2 spare WARP identities ready",
               guard=("guard", "watches 429 · test requests · pool watchdog"),
               setup="autosetup + model sync use the 9Router dashboard API",
               warp=("Cloudflare WARP", "MASQUE · new /64"), oc="opencode.ai",
               fail="Fail-closed: if WARP is down, OpenCode Free gets 502. Your server's own IP is never used."),
    "id": dict(title="Arsitektur ocproxyhop", label="ARSITEKTUR",
               client=("OpenCode", "atau aplikasimu"), router=("9Router", ":20128", "OpenCode Free"),
               pool="proxy pool", other=("provider lain", "langsung"),
               container="container ocproxyhop · satu binary Go",
               front=("front proxy :1080", "SOCKS5 · HTTP CONNECT · login"),
               egress="egress", slota=("slot a", "melayani"), slotb=("slot b", "hop berikutnya"),
               spare="+ 2 identitas WARP cadangan siap",
               guard=("guard", "pantau 429 · request uji · watchdog pool"),
               setup="autosetup + sinkron model lewat API dashboard 9Router",
               warp=("Cloudflare WARP", "MASQUE · /64 baru"), oc="opencode.ai",
               fail="Gagal aman: kalau WARP mati, OpenCode Free dapat 502. IP asli server tidak pernah dipakai."),
}


def arch(lang):
    d = ARCH[lang]
    w, h = 900, 450
    b = [t(32, 42, d["label"], 13, AMBER, 700)]
    # client
    b += [box(28, 168, 128, 64), t(92, 196, d["client"][0], 15, TEXT, 700, "middle"),
          t(92, 216, d["client"][1], 12.5, MUTED, 400, "middle")]
    b.append(arrow(158, 200, 186, 200))
    # 9router
    b += [box(188, 150, 136, 100), t(256, 180, d["router"][0], 16, TEXT, 700, "middle"),
          t(256, 200, d["router"][1], 12.5, MUTED, 400, "middle", True),
          t(256, 228, d["router"][2], 12.5, AMBER, 600, "middle")]
    # other providers (dashed)
    b.append(arrow(256, 252, 256, 318, DIM, "5 4"))
    b += [box(196, 322, 120, 50, CARD, "#2c2f35", 10, "5 4"),
          t(256, 343, d["other"][0], 12.5, MUTED, 400, "middle"),
          t(256, 362, d["other"][1], 12.5, MUTED, 400, "middle")]
    # to container
    b.append(arrow(326, 200, 360, 200))
    # container
    b.append(box(362, 64, 330, 334, "#1a1c20", AMBER, 14, "6 5", 1.5))
    b.append(t(527, 88, d["container"], 12.5, AMBER, 600, "middle"))
    b += [box(380, 102, 294, 50), t(396, 124, d["front"][0], 14, TEXT, 700),
          t(396, 142, d["front"][1], 12, MUTED)]
    b.append(arrow(527, 153, 527, 168))
    b += [box(380, 170, 294, 112), t(396, 192, d["egress"], 14, TEXT, 700)]
    b += [box(394, 204, 128, 44, CARD2, OK, 8), t(458, 223, d["slota"][0], 13, TEXT, 700, "middle"),
          t(458, 240, d["slota"][1], 11.5, OK, 600, "middle")]
    b += [box(532, 204, 128, 44, CARD2, AMBER, 8, "4 3"), t(596, 223, d["slotb"][0], 13, TEXT, 700, "middle"),
          t(596, 240, d["slotb"][1], 11.5, AMBER, 600, "middle")]
    b.append(t(396, 270, d["spare"], 12, MUTED))
    b += [box(380, 292, 294, 50), t(396, 314, d["guard"][0], 14, TEXT, 700),
          t(396, 332, d["guard"][1], 12, MUTED)]
    b.append(t(527, 374, d["setup"], 11.5, DIM, 400, "middle"))
    # warp + opencode
    b.append(arrow(694, 226, 724, 226))
    b += [box(726, 192, 148, 68), t(800, 220, d["warp"][0], 14, TEXT, 700, "middle"),
          t(800, 240, d["warp"][1], 12, MUTED, 400, "middle")]
    b.append(arrow(800, 262, 800, 300, OK))
    b += [box(738, 302, 124, 44, CARD, OK), t(800, 329, d["oc"], 14, TEXT, 700, "middle")]
    b.append(t(32, 428, d["fail"], 13, BAD, 600))
    return svg(w, h, d["title"], "".join(b))


# --------------------------------------------------------------- hop sequence
HOP = {
    "en": dict(title="A hop, step by step", label="A HOP, STEP BY STEP",
               a="slot a", bb="slot b", serving="serving", start="start + verify",
               draining="draining", stopped="stopped", servingb="serving",
               s1="start new identity", s2="switch traffic", s3="old slot stops",
               verify="verify = warp=on · new /64 · not burnt · opencode.ai answers",
               drain="draining: idle keep-alives close at once, running answers finish (HOP_DRAIN_S, 60 s)",
               fail="If verification fails: slot b is stopped, slot a keeps serving. Users notice nothing.",
               time="time"),
    "id": dict(title="Satu hop, langkah demi langkah", label="SATU HOP, LANGKAH DEMI LANGKAH",
               a="slot a", bb="slot b", serving="melayani", start="nyala + verifikasi",
               draining="drain", stopped="berhenti", servingb="melayani",
               s1="identitas baru", s2="trafik pindah", s3="slot lama berhenti",
               verify="verifikasi = warp=on · /64 baru · belum terpakai · opencode.ai menjawab",
               drain="drain: koneksi idle langsung ditutup, jawaban yang berjalan diselesaikan (HOP_DRAIN_S, 60 dtk)",
               fail="Kalau verifikasi gagal: slot b dihentikan, slot a tetap melayani. User tidak merasakan apa-apa.",
               time="waktu"),
}


def bar(x1, x2, y, color, label, dash=False, text_fill="#1f2125"):
    d = ' stroke-dasharray="5 4"' if dash else ""
    fill = color if not dash else CARD2
    r = (f'<rect x="{x1}" y="{y}" width="{x2 - x1}" height="34" rx="8" fill="{fill}" '
         f'stroke="{color}" stroke-width="1.5"{d}/>')
    tf = text_fill if not dash else color
    return r + t((x1 + x2) / 2, y + 22, label, 12.5, tf, 700, "middle")


def hop(lang):
    d = HOP[lang]
    w, h = 900, 380
    b = [t(32, 42, d["label"], 13, AMBER, 700)]
    ya, yb = 132, 196
    b += [t(36, ya + 22, d["a"], 14, TEXT, 700), t(36, yb + 22, d["bb"], 14, TEXT, 700)]
    # axis
    b.append(arrow(120, 262, 872, 262, DIM))
    b.append(t(868, 282, d["time"], 11.5, DIM, 400, "end"))
    xs, xv, xd, xe = 120, 300, 470, 640
    # slot a
    b.append(bar(xs, xd, ya, OK, d["serving"]))
    b.append(bar(xd + 4, xe, ya, AMBER, d["draining"], dash=True))
    b.append(t(xe + 14, ya + 22, d["stopped"], 12.5, DIM, 600))
    # slot b
    b.append(bar(xv, xd, yb, INFO, d["start"], dash=True))
    b.append(bar(xd + 4, 872, yb, OK, d["servingb"]))
    # markers
    for x, n, lbl in ((xv, 1, d["s1"]), (xd, 2, d["s2"]), (xe, 3, d["s3"])):
        b.append(f'<line x1="{x}" y1="96" x2="{x}" y2="256" stroke="{AMBER}" stroke-width="1" stroke-dasharray="3 4"/>')
        b.append(num(x, 82, n))
        b.append(t(x + 22, 87, lbl, 12.5, TEXT, 600))
    b.append(t(32, 306, d["verify"], 12.5, INFO))
    b.append(t(32, 328, d["drain"], 12.5, MUTED))
    b.append(t(32, 356, d["fail"], 12.5, OK, 600))
    return svg(w, h, d["title"], "".join(b))


for name, fn in (("how-it-works", how), ("architecture", arch), ("hop-sequence", hop)):
    for lang in ("en", "id"):
        suffix = ".svg" if lang == "en" else ".id.svg"
        with open(f"{OUT}/{name}{suffix}", "w", encoding="utf-8") as f:
            f.write(fn(lang))
print("ok")
