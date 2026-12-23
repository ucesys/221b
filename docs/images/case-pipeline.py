#!/usr/bin/env python3
"""Draws docs/images/case-pipeline.svg from the owner's board "221B: from signal to
closed case" (December 2026): python3 docs/images/case-pipeline.py. The board's
elements are below as the board placed them; change them here, not in the SVG.

case-pipeline.png, which the README shows, is the SVG drawn by a browser at 1.5
times its size, so its words are in a real sans-serif font: open the SVG in
Chromium (or Playwright's) and take a screenshot of the drawing."""

# The owner's board "221B: from signal to closed case", as its elements were read
# on December 21, 2026 (element id: fields). Only geometry, words and colours.
E = {
 "e1": dict(type="text", x=0, y=-150, size="title", text="221B: from signal to closed case"),
 "e2": dict(type="text", x=0, y=-76, wrap=1000, text="Five sources feed one case record. Metrics are judged by arithmetic first, then a light agent says which anomalies are worth a case. A case ends with a fix a person approved, or closes without one, and what it leaves behind is read when the next one comes."),
 "e3": dict(type="head", x=0, y=0, w=172, h=48, text="Sources"),
 "e4": dict(type="head", x=178, y=0, w=234, h=48, text="Filtering"),
 "e5": dict(type="head", x=418, y=0, w=239, h=48, text="Statistical Analysis"),
 "e6": dict(type="head", x=663, y=0, w=234, h=48, text="AI Analysis"),
 "e7": dict(type="head", x=903, y=0, w=254, h=48, text="Case Intake"),
 "e8": dict(type="head", x=1163, y=0, w=251, h=48, text="Investigation"),
 "e71": dict(type="head", x=1420, y=0, w=247, h=48, text="Solution"),
 "e9": dict(type="head", x=1673, y=0, w=262, h=48, text="Resolution"),
 "e81": dict(type="band", x=426, y=80, w=218, h=222, color="#EFEFEF"),
 "e45": dict(type="band", x=676, y=80, w=198, h=587, color="#EFEFEF"),
 "e46": dict(type="band", x=1186, y=80, w=198, h=497, color="#EFEFEF"),
 "e47": dict(type="band", x=915, y=725, w=1020, h=170, color="#DCEBF2"),
 "e83": dict(type="band", x=426, y=725, w=218, h=192, color="#DCEBF2"),
 "e11": dict(type="text", x=8, y=191, text="Monitoring Metrics"),
 "e10": dict(type="text", x=8, y=334, text="Kubernetes alert"),
 "e12": dict(type="text", x=8, y=429, text="Nightly audit"),
 "e14": dict(type="text", x=8, y=514, text="Manual case report"),
 "e13": dict(type="text", x=8, y=604, text="Daily digest"),
 "e16": dict(type="box", x=190, y=166, w=200, h=72, g=1, text="filter\n(metrics, namespaces)"),
 "e15": dict(type="box", x=190, y=309, w=200, h=72, g=1, text="filter\n(namespace, severity)"),
 "e17": dict(type="box", x=190, y=404, w=200, h=72, g=1, text="filter\n(cluster)"),
 "e18": dict(type="box", x=190, y=579, w=200, h=72, g=1, text="filter\n(last 24 hours)"),
 "e19": dict(type="box", x=440, y=119, w=190, h=72, g=1, text="Anomalies detection\n(against usual range)"),
 "e85": dict(type="box", x=440, y=214, w=190, h=72, g=1, text="Early warnings\n(signatures, trends)"),
 "e93": dict(type="text", x=482, y=92, size="small", text="Lestrade (no AI)"),
 "e86": dict(type="box", x=690, y=119, w=170, h=72, g=1, text="Anomaly triage\n(Wiggins)"),
 "e20": dict(type="box", x=690, y=309, w=170, h=72, g=1, text="Alert diagnosis\n(Troubleshooter)"),
 "e21": dict(type="box", x=690, y=404, w=170, h=72, g=1, text="Audit analysis\n(Auditor)"),
 "e22": dict(type="box", x=690, y=579, w=170, h=72, g=1, text="Daily summary\n(Summarizer)"),
 "e82": dict(type="box", x=940, y=119, w=180, h=72, g=1, text="Anomalies list\n(for a person to decide)"),
 "e23": dict(type="box", x=940, y=285, w=180, h=200, g=1, text="New Case\n(or joins an open one)"),
 "e77": dict(type="box", x=940, y=579, w=140, h=72, g=1, text="Daily report\n(for operators)"),
 "e24": dict(type="box", x=1200, y=254, w=170, h=72, g=1, text="Case triage\n(people's reports)"),
 "e25": dict(type="box", x=1200, y=444, w=170, h=72, g=1, text="Case analysis\n(cause and fix)"),
 "e26": dict(type="box", x=1450, y=254, w=190, h=72, g=1, text="Proposed solution\n(fix and commands)"),
 "e72": dict(type="box", x=1450, y=370, w=190, h=72, g=1, text="Approval\n(by a person)"),
 "e27": dict(type="box", x=1700, y=254, w=190, h=72, g=1, text="Fix applied\n(by Watson)"),
 "e28": dict(type="box", x=1700, y=370, w=190, h=72, g=1, text="Closed as fixed\n(fix validated)"),
 "e73": dict(type="box", x=1700, y=505, w=190, h=92, g=1, text="Closed without a fix\n(no action, known issue, exception, duplicate)"),
 "e48": dict(type="text", x=935, y=739, bold=True, text="What 221B knows"),
 "e84": dict(type="box", x=440, y=741, w=190, h=72, g=0, text="Usual ranges\n(learned nightly)"),
 "e49": dict(type="box", x=440, y=829, w=190, h=72, g=0, text="Signatures\n(early-warning rules)"),
 "e50": dict(type="box", x=690, y=775, w=170, h=72, g=0, text="Validation rules\n(what to check for)"),
 "e51": dict(type="box", x=935, y=789, w=169, h=72, g=0, text="Exceptions\n(accepted risks)"),
 "e52": dict(type="box", x=1128, y=789, w=169, h=72, g=0, text="Known issues\n(workarounds)"),
 "e53": dict(type="box", x=1321, y=789, w=169, h=72, g=0, text="Knowledge\n(wiki, runbooks)"),
 "e54": dict(type="box", x=1550, y=789, w=169, h=72, g=0, text="Fixes\n(that worked)"),
 "e55": dict(type="box", x=1743, y=789, w=169, h=72, g=0, text="Past cases\n(with RCAs)"),
 "e56": dict(type="box", x=1305.5, y=955, w=200, h=72, g=0, text="Documents\n(Confluence, Git, S3)"),
 "e88": dict(type="text", x=785, y=284, size="small", text="if an error"),
 "e94": dict(type="text", x=812, y=208, size="small", text="worth a case (in Live mode)"),
 "e79": dict(type="text", x=928, y=536, size="small", text="only if untracked"),
 "e80": dict(type="text", x=950, y=668, size="small", wrap=140, align="right", text="already known: no new case"),
 "e63": dict(type="text", x=1635, y=642, size="small", wrap=150, align="right", text="saves a known issue or exception"),
 "e76": dict(type="text", x=1804, y=642, size="small", wrap=100, align="right", text="saves the fix and its RCA"),
 "e68": dict(type="text", x=86, y=954, text="what happens, in order"),
 "e70": dict(type="text", x=86, y=986, text="what a step reads"),
}
# Arrows: (from, fromSide, to, toSide, bends, dash, label). A from or to is an id or a point.
A = [
 ("e15", "right", "e20", "left", None, False, None),
 ((390, 186), None, "e19", None, ["h", 25], False, None),
 ("e17", "right", "e21", "left", None, False, None),
 ("e18", "right", "e22", "left", None, False, None),
 ((630, 278), None, "e20", "top", None, False, None),
 ((630, 258), None, (940, 315), None, ["h", 268], False, None),
 ("e20", "right", (940, 345), None, None, False, None),
 ((860, 420), None, (940, 420), None, None, False, None),
 ((860, 597), None, (940, 468), None, ["h", 58], False, None),
 ((190, 525), None, (940, 445), None, ["h", 708], False, None),
 ((1120, 350), None, "e24", None, ["h", 40], False, None),
 ((1120, 420), None, "e25", None, ["h", 40], False, None),
 ("e24", "right", "e26", "left", None, False, None),
 ("e25", None, (1450, 312), None, ["h", 125], False, None),
 ("e26", "bottom", "e72", "top", None, False, None),
 ("e27", "bottom", "e28", "top", None, False, None),
 ("e83", "top", "e81", "bottom", None, True, None),
 ("e50", "top", "e45", "bottom", None, True, None),
 ((930, 725), None, (830, 667), None, ["v", -29], True, None),
 ((1100, 725), None, (1100, 485), None, None, True, None),
 ((1285, 725), None, "e46", "bottom", None, True, None),
 ("e28", "right", (1912, 725), "top", None, False, None),
 ((1384, 551), None, "e73", "left", None, False, "no fix to apply (a person decides)"),
 ("e54", "left", "e53", "right", None, False, None),
 ("e56", "top", "e53", "bottom", None, False, None),
 ((8, 965), None, (72, 965), None, None, False, None),
 ((8, 997), None, (72, 997), None, None, True, None),
 ("e72", "right", "e27", "left", None, False, None),
 ("e73", "bottom", (1795, 725), None, None, False, None),
 ("e22", "right", "e77", "left", None, False, None),
 ((390, 218), None, "e85", None, ["h", 25], False, None),
 ("e19", "right", "e86", "left", None, False, None),
 ("e86", "right", "e82", "left", None, False, None),
 ((800, 191), None, (960, 285), None, ["v", 45], False, None),
 ((1080, 191), None, (1080, 285), None, None, False, "by hand"),
]
# Back to front, as the board orders them.
ORDER = ["e81", "e45", "e46", "e83", "e47", "e1", "e2", "e3", "e4", "e5", "e6", "e7", "e8", "e71", "e9", "e10", "e11", "e12", "e13", "e14",
         "e15", "e16", "e17", "e18", "e19", "e85", "e86", "e20", "e21", "e22", "e82", "e23", "e77", "e24", "e25", "e26", "e72", "e27", "e28",
         "e73", "e48", "e84", "e49", "e50", "e51", "e52", "e53", "e54", "e55", "e56", "e63", "e76", "e79", "e80", "e88", "e93", "e94",
         "e68", "e70"]


# ---- Drawing -------------------------------------------------------------
import os
from xml.sax.saxutils import escape

FONT = "Inter, 'Helvetica Neue', Helvetica, Arial, sans-serif"
INK, MUTED, LINE = "#1F2328", "#57606A", "#3D444D"
SIZE = {"title": 30, "small": 12.5, None: 15}
PAD = 28
WIDTH = 0.53  # a character's width, as a share of its font's size, to wrap by


def wrap(text, size, width):
    lines = []
    for para in text.split("\n"):
        line = ""
        for word in para.split(" "):
            test = (line + " " + word).strip()
            if line and len(test) * size * WIDTH > width:
                lines.append(line)
                line = word
            else:
                line = test
        lines.append(line)
    return lines


def text_svg(x, y, lines, size, anchor="start", weight="400", fill=INK, gap=1.3):
    out = [f'<text x="{x:g}" y="{y:g}" font-size="{size:g}" font-weight="{weight}" fill="{fill}" text-anchor="{anchor}">']
    for i, l in enumerate(lines):
        out.append(f'<tspan x="{x:g}" dy="{0 if i == 0 else size * gap:g}">{escape(l)}</tspan>')
    out.append("</text>")
    return "".join(out)


def side(e, s):
    x, y, w, h = e["x"], e["y"], e["w"], e["h"]
    return {"left": (x, y + h / 2), "right": (x + w, y + h / 2), "top": (x + w / 2, y), "bottom": (x + w / 2, y + h),
            None: (x + w / 2, y + h / 2)}[s]


def route(a):
    src, ss, dst, ds, bend, dash, label = a
    p = side(E[src], ss) if isinstance(src, str) else src
    q = side(E[dst], ds if isinstance(dst, str) else None) if isinstance(dst, str) else dst
    if bend:
        k, d = bend
        if k == "h":
            mx = p[0] + d
            if isinstance(src, str) and ss is None:  # leave the box at its edge, not its middle
                e = E[src]
                p = (e["x"] + e["w"] if d > 0 else e["x"], p[1])
            if isinstance(dst, str) and ds is None:
                e = E[dst]
                q = (e["x"] if q[0] > mx else e["x"] + e["w"], e["y"] + e["h"] / 2)
            pts = [p, (mx, p[1]), (mx, q[1]), q]
        else:
            my = p[1] + d
            pts = [p, (p[0], my), (q[0], my), q]
    elif isinstance(dst, str) and ds is None and isinstance(src, tuple):
        e = E[dst]
        q = (e["x"], e["y"] + e["h"] / 2) if p[0] < e["x"] else (e["x"] + e["w"], e["y"] + e["h"] / 2)
        pts = [p, (q[0], p[1])] if abs(p[1] - q[1]) < 1 else [p, ((p[0] + q[0]) / 2, p[1]), ((p[0] + q[0]) / 2, q[1]), q]
    elif abs(p[0] - q[0]) < 1 or abs(p[1] - q[1]) < 1:
        pts = [p, q]
    elif ss in ("left", "right") and ds in ("left", "right"):
        mx = (p[0] + q[0]) / 2
        pts = [p, (mx, p[1]), (mx, q[1]), q]
    elif ss in ("left", "right"):
        pts = [p, (q[0], p[1]), q]
    else:
        my = (p[1] + q[1]) / 2
        pts = [p, (p[0], my), (q[0], my), q]
    return pts, dash, label


def draw():
    xs = [e["x"] for e in E.values()] + [e["x"] + e.get("w", e.get("wrap", 0)) for e in E.values()]
    ys = [e["y"] for e in E.values()] + [e["y"] + e.get("h", 40) for e in E.values()]
    x0, y0 = min(xs) - PAD, min(ys) - PAD
    w, h = max(xs) - x0 + PAD, max(ys) - y0 + PAD
    o = [f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="{x0:g} {y0:g} {w:g} {h:g}" width="{w:g}" height="{h:g}" font-family="{FONT}" role="img" aria-labelledby="t">',
         '<title id="t">221B: from signal to closed case</title>',
         f'<defs><marker id="arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">'
         f'<path d="M0 0L10 5L0 10z" fill="{LINE}"/></marker></defs>',
         f'<rect x="{x0:g}" y="{y0:g}" width="{w:g}" height="{h:g}" fill="#FFFFFF"/>']
    arrows, bands = [], len(o)
    for a in A:
        pts, dash, label = route(a)
        d = " ".join(f"{x:g},{y:g}" for x, y in pts)
        dashes = ' stroke-dasharray="6 5"' if dash else ""
        arrows.append(f'<polyline points="{d}" fill="none" stroke="{LINE}" stroke-width="1.5"{dashes} marker-end="url(#arrow)"/>')
        if label:
            (ax, ay), (bx, by) = pts[0], pts[-1]
            if abs(ay - by) < 1:
                arrows.append(text_svg((ax + bx) / 2, ay - 8, [label], 12.5, "middle", fill=MUTED))
            else:
                arrows.append(text_svg(ax + 8, (ay + by) / 2 + 4, [label], 12.5, fill=MUTED))
    for k in ORDER:
        e = E[k]
        t = e["type"]
        if t == "band":
            o.append(f'<rect x="{e["x"]:g}" y="{e["y"]:g}" width="{e["w"]:g}" height="{e["h"]:g}" rx="10" fill="{e["color"]}"/>')
        elif t == "head":
            o.append(f'<rect x="{e["x"]:g}" y="{e["y"]:g}" width="{e["w"]:g}" height="{e["h"]:g}" rx="6" fill="#24424F"/>')
            o.append(text_svg(e["x"] + e["w"] / 2, e["y"] + e["h"] / 2 + 5.5, [e["text"]], 16, "middle", "600", "#FFFFFF"))
        elif t == "box":
            fill, stroke = ("#FFFFFF", LINE) if e["g"] else ("#FFFFFF", "#4F7F96")
            o.append(f'<rect x="{e["x"]:g}" y="{e["y"]:g}" width="{e["w"]:g}" height="{e["h"]:g}" rx="8" fill="{fill}" stroke="{stroke}" stroke-width="1.5"/>')
            first, _, rest = e["text"].partition("\n")
            a = wrap(first, 15, e["w"] - 16)
            b = wrap(rest, 12.5, e["w"] - 16) if rest else []
            tall = len(a) * 15 * 1.3 + len(b) * 12.5 * 1.3
            top = e["y"] + (e["h"] - tall) / 2 + 12
            cx = e["x"] + e["w"] / 2
            o.append(text_svg(cx, top, a, 15, "middle", "600"))
            if b:
                o.append(text_svg(cx, top + len(a) * 15 * 1.3, b, 12.5, "middle", fill=MUTED))
        elif t == "text":
            size = SIZE[e.get("size")]
            lines = wrap(e["text"], size, e["wrap"]) if e.get("wrap") else [e["text"]]
            weight = "700" if e.get("size") == "title" or e.get("bold") else "400"
            fill = MUTED if e.get("size") == "small" else INK
            if e.get("align") == "right":
                o.append(text_svg(e["x"] + e["wrap"], e["y"] + size, lines, size, "end", weight, fill))
            else:
                o.append(text_svg(e["x"], e["y"] + size, lines, size, "start", weight, fill))
        if t == "band":
            bands = len(o)
    # The arrows go over the bands and under the boxes and words.
    o[bands:bands] = arrows
    o.append("</svg>")
    return "\n".join(o) + "\n"


if __name__ == "__main__":
    here = os.path.dirname(os.path.abspath(__file__))
    svg = os.path.join(here, "case-pipeline.svg")
    with open(svg, "w") as f:
        f.write(draw())
