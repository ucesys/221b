#!/usr/bin/env python3
"""Measures the knowledge search (KN-60): how often the passage that answers
each of a set of questions is among the 6 hits ask_knowledge gives, for
keyword, fuzzy and semantic search and the three ranked together. The
console asks each question of its own index (POST /api/v1/knowledge/evaluate,
an Admin's or a SuperAdmin's) and keeps nothing; this prints the report.
The questions go 25 a request (--batch), so that no one answer outlives
a proxy's read timeout, and the reports are merged.

  CONSOLE=https://221b.example.com hack/knowledge-eval.py questions.jsonl [--json report.json] [--batch 25]
  make knowledge-eval CONSOLE=https://221b.example.com QUESTIONS=questions.jsonl

Signing in, one of (not both; neither for a console with sign-in off):
  CONSOLE_COOKIE  the value of the 221b_session cookie of a browser signed in
                  to the console (read from the environment, never printed,
                  sent to the console alone);
  CONSOLE_USER    a local account, its password on stdin (asked for when
                  stdin is a terminal; only a line end is taken off):
                  printf %s "$PW" | CONSOLE_USER=ann@example.com hack/knowledge-eval.py q.jsonl
CONSOLE_CA is a CA bundle for a console with a private certificate;
CONSOLE_TIMEOUT how long one answer may take, in seconds (600).

The questions: JSON Lines, one object a line,
  {"question": "How do I restore etcd?", "source": "Runbooks", "path": "etcd/restore.md", "heading": "From a snapshot"}
or tab-separated lines: question, source, path[, heading]. source is the
source's name or id ("wiki" for an approved page, path its page's path);
path is the item's path in its source or its address, or the end of either;
heading, optional, a long document's section (the end of its heading path).
Lines that start with # are left out.
"""
import html
import http.client
import http.cookiejar
import json
import os
import re
import socket
import ssl
import sys
import urllib.error
import urllib.parse
import urllib.request

# How long one answer may take, in seconds.
TIMEOUT = 600
# How many questions go in one request: the console answers once it has
# searched each four ways, and a proxy in front of it gives up on a quiet
# request after its read timeout (ingress-nginx's is 60 s); the console
# takes at most 500 (knowledge.MaxEvalQuestions).
BATCH = 25
MAX_BATCH = 500

MODES = [("keyword", "Keyword"), ("fuzzy", "Fuzzy"), ("semantic", "Semantic"), ("hybrid", "Hybrid")]


def questions(path):
    """The questions of the file, and the line of each."""
    out, lines = [], []
    # utf-8-sig: a BOM (PowerShell 5, older Notepad) is not part of the first line.
    with open(path, encoding="utf-8-sig") as f:
        for n, line in enumerate(f, 1):
            line = line.rstrip("\n")
            if not line.strip() or line.lstrip().startswith("#"):
                continue
            if line.lstrip().startswith("{"):
                try:
                    q = json.loads(line)
                except ValueError as e:
                    sys.exit("%s:%d: not a JSON object: %s" % (path, n, e))
                if not isinstance(q, dict):
                    sys.exit("%s:%d: not a JSON object" % (path, n))
            else:
                cells = line.split("\t")
                if len(cells) < 3:
                    sys.exit("%s:%d: a line is question, source, path[, heading], apart by tabs" % (path, n))
                q = {"question": cells[0], "source": cells[1], "path": cells[2]}
                if len(cells) > 3 and cells[3]:
                    q["heading"] = cells[3]
            # As the console checks them (knowledge.Evaluate), by the
            # file's line rather than the console's count of questions.
            for k in ("question", "source", "path"):
                if not isinstance(q.get(k), str) or not q[k].strip():
                    sys.exit("%s:%d: give the question, the source and the path of the passage that answers it (no %s)" % (path, n, k))
            out.append(q)
            lines.append(n)
    if not out:
        sys.exit("%s holds no question" % path)
    return out, lines


def by_line(text, path, lines, first=0):
    """The console's "question N" (of a request whose first question is
    the file's question first + 1) as the file's path:line."""
    def line(m):
        i = first + int(m.group(1)) - 1
        return "%s:%d" % (path, lines[i]) if 0 <= i < len(lines) else m.group(0)
    return re.sub(r"\bquestion (\d+)", line, text)


# The secrets of this run, hidden from whatever is printed (a traceback too).
SECRETS = []


def session_cookie():
    """CONSOLE_COOKIE as a cookie's value: its line end and spaces taken
    off, refused (unprinted) when a header could not carry it."""
    raw = os.environ.get("CONSOLE_COOKIE", "")
    v = raw.strip().removeprefix("221b_session=")
    SECRETS.extend(x for x in (raw, raw.strip(), v) if len(x) >= 6)
    # A cookie's value (RFC 6265): visible ASCII but space, '"', ',', ';' and '\\'.
    if any(not ("!" <= ch <= "~") or ch in '",;\\' for ch in v):
        sys.exit("CONSOLE_COOKIE holds a character a cookie cannot carry (a line end inside it, a space, a control "
                 "character, or one of \" , ; \\): give the value of the 221b_session cookie alone")
    return v


def hide(text):
    for x in sorted(SECRETS, key=len, reverse=True):
        text = text.replace(x, "<hidden>").replace(repr(x)[1:-1], "<hidden>")
    return text


def excepthook(kind, value, tb):
    """A traceback, as Python prints it, without this run's secrets."""
    import traceback
    sys.stderr.write(hide("".join(traceback.format_exception(kind, value, tb))))


class NoRedirect(urllib.request.HTTPRedirectHandler):
    """Follows no redirect: a 3xx is the answer (the sign-in's 303), and
    nothing, the session least of all, goes on to the host it names."""

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def address(given):
    """CONSOLE as a browser writes it, and its origin: the scheme and host
    in lower case, a default port left out (a proxy that drops the port
    from the Host header would refuse an Origin that has it)."""
    u = urllib.parse.urlsplit(given.strip())
    scheme = u.scheme.lower()
    if scheme not in ("http", "https") or not u.hostname:
        sys.exit("CONSOLE is the console's address, http:// or https://, e.g. https://221b.example.com")
    host = u.hostname.lower()
    if ":" in host:
        host = "[%s]" % host
    try:
        port = u.port
    except ValueError:
        sys.exit("CONSOLE has a port that is not a number")
    if port and port != {"http": 80, "https": 443}[scheme]:
        host += ":%d" % port
    origin = "%s://%s" % (scheme, host)
    return origin + u.path.rstrip("/"), origin


class Console:
    def __init__(self, base):
        self.base, origin = address(base)
        self.jar = http.cookiejar.CookieJar()
        ctx = ssl.create_default_context(cafile=os.environ.get("CONSOLE_CA") or None)
        if os.environ.get("CONSOLE_CA"):
            # Python 3.13 made the default context strict, which refuses a
            # private CA without keyUsage (openssl req -x509 with the stock
            # openssl.cnf makes one), where curl and browsers take it.
            ctx.verify_flags &= ~ssl.VERIFY_X509_STRICT
        self.op = urllib.request.build_opener(NoRedirect, urllib.request.HTTPCookieProcessor(self.jar), urllib.request.HTTPSHandler(context=ctx))
        # What a browser sends on the console's own requests.
        self.headers = {"Origin": origin, "Sec-Fetch-Site": "same-origin", "Referer": self.base + "/"}
        # The session goes on each request to the console as an unredirected
        # header, which urllib never copies to a redirect's request.
        self.cookie = None
        cookie = session_cookie()
        if cookie:
            self.cookie = "221b_session=" + cookie

    def req(self, method, path, body=None, form=False, timeout=None):
        timeout = timeout or TIMEOUT
        data, h = None, dict(self.headers)
        if body is not None:
            if form:
                data = urllib.parse.urlencode(body).encode()
                h["Content-Type"] = "application/x-www-form-urlencoded"
            else:
                data = json.dumps(body).encode()
                h["Content-Type"] = "application/json"
        r = urllib.request.Request(self.base + path, data=data, headers=h, method=method)
        if self.cookie:
            r.add_unredirected_header("Cookie", self.cookie)
        try:
            with self.op.open(r, timeout=timeout) as resp:
                return resp.status, resp.read().decode()
        except urllib.error.HTTPError as e:
            if 300 <= e.code < 400:
                return e.code, redirected(e.headers.get("Location", ""))
            return e.code, e.read().decode(errors="replace")
        except (TimeoutError, socket.timeout):
            sys.exit("%s %s: the console did not answer within %d s (CONSOLE_TIMEOUT)" % (method, self.base + path, timeout))
        except urllib.error.URLError as e:
            reason = e.reason
            if isinstance(reason, (TimeoutError, socket.timeout)):
                sys.exit("%s %s: the console did not answer within %d s (CONSOLE_TIMEOUT)" % (method, self.base + path, timeout))
            sys.exit("%s %s: the console could not be reached: %s" % (method, self.base + path, reason))
        except (OSError, http.client.HTTPException) as e:
            sys.exit("%s %s: the connection failed: %s" % (method, self.base + path, e or type(e).__name__))

    def signin(self, user, password):
        _, page = self.req("GET", "/signin")
        form = next((c.value for c in self.jar if c.name == "221b_form"), None)
        if not form:
            m = re.search(r'name="form" value="([^"]+)"', page)
            form = m.group(1) if m else ""
        st, page = self.req("POST", "/signin", {"email": user, "password": password, "form": form}, form=True)
        if st != 303:
            # The console's page again, with why (auth.go, renderSignIn),
            # or a line of text (sign-in off).
            m = re.search(r'class="si-error"[^>]*>(.*?)</p>', page, re.S)
            why = html.unescape(m.group(1)) if m else page.strip().splitlines()[0][:200] if page.strip() else ""
            sys.exit("signing in as %s failed: the console answered %s%s" % (user, st, ": " + why.strip() if why.strip() else ""))
        st, _ = self.req("GET", "/api/v1/me")
        if st != 200:
            sys.exit("signing in as %s failed: the console took the password, then answered %s for the session" % (user, st))


def password(user):
    """The password as the console keeps it: only the line end is taken
    off, as 221b hash-password does, so spaces at either end stay. Asked
    for without echo when stdin is a terminal."""
    if sys.stdin.isatty():
        import getpass
        pw = getpass.getpass("The password of %s: " % user)
    else:
        pw = sys.stdin.read().rstrip("\r\n")
    if len(pw) >= 6:
        SECRETS.append(pw)
    return pw


def redirected(location):
    """What a redirect is told as: where it went, and that nothing followed."""
    u = urllib.parse.urlsplit(location)
    where = "%s://%s" % (u.scheme, u.netloc) if u.netloc else "the console itself"
    return "a redirect to %s, not followed: the session is sent to the console alone. Is a sign-in proxy in front of it? Point CONSOLE at the console, e.g. a kubectl port-forward" % where


def merge(reps):
    """One report of the batches' reports, as the console would have made
    it of all the questions at once."""
    rep = {"limit": reps[0]["limit"], "questions": 0, "answers": [], "hits": {}, "recall": {},
           "semantic": all(r.get("semantic") for r in reps)}
    for r in reps:
        rep["questions"] += r["questions"]
        rep["answers"] += r["answers"]
        for mode, n in r["hits"].items():
            rep["hits"][mode] = rep["hits"].get(mode, 0) + n
    for mode, _ in MODES:
        rep["recall"][mode] = rep["hits"].get(mode, 0) / rep["questions"]
    note = next((r["note"] for r in reps if r.get("note")), "")
    if note:
        rep["note"] = note
    return rep


def oneline(text):
    """Text on one line, for a table's cell or a list's item."""
    return " ".join(text.split())


def report(rep):
    n = rep["questions"]
    lines = ["# The knowledge search, measured", "",
             "%d questions; the passage that answers each among the first %d hits:" % (n, rep["limit"]), "",
             "| Search | Found | Share |", "| --- | --- | --- |"]
    for mode, label in MODES:
        lines.append("| %s | %d of %d | %.0f %% |" % (label, rep["hits"].get(mode, 0), n, 100 * rep["recall"].get(mode, 0)))
    if rep.get("note"):
        lines += ["", "Note: " + rep["note"] + "."]
    lines += ["", "| # | Question | " + " | ".join(label for _, label in MODES) + " |", "| --- | --- |" + " --- |" * len(MODES)]
    for i, a in enumerate(rep["answers"], 1):
        ranks = [str(a["ranks"].get(mode, 0) or "—") for mode, _ in MODES]
        lines.append("| %d | %s | %s |" % (i, oneline(a["question"]).replace("|", "\\|"), " | ".join(ranks)))
    missed = [(i, a) for i, a in enumerate(rep["answers"], 1) if not a["ranks"].get("hybrid")]
    if missed:
        lines += ["", "## Not found by the hybrid search", ""]
        # A bullet list: Markdown renumbers an ordered one from its first
        # item, and the numbers are those of the table above.
        for i, a in missed:
            lines.append("- #%d %s; it found: %s" % (i, oneline(a["question"]), "; ".join(oneline(f) for f in a.get("found") or ["nothing"])))
    return "\n".join(lines) + "\n"


def main():
    sys.excepthook = excepthook
    args = sys.argv[1:]
    out = None
    batch = BATCH
    if "--batch" in args:
        i = args.index("--batch")
        try:
            batch = int(args[i + 1])
        except (IndexError, ValueError):
            batch = 0
        if not 1 <= batch <= MAX_BATCH:
            sys.exit("--batch takes how many questions go in one request, 1 to %d" % MAX_BATCH)
        del args[i:i + 2]
    if "--json" in args:
        i = args.index("--json")
        if i + 1 >= len(args) or args[i + 1].startswith("-"):
            sys.exit("--json takes the file to write the report to: --json report.json")
        out = args[i + 1]
        del args[i:i + 2]
    if len(args) != 1 or not os.environ.get("CONSOLE"):
        sys.exit(__doc__)
    global TIMEOUT
    try:
        TIMEOUT = int(os.environ.get("CONSOLE_TIMEOUT") or TIMEOUT)
    except ValueError:
        sys.exit("CONSOLE_TIMEOUT is a number of seconds")
    if os.environ.get("CONSOLE_COOKIE") and os.environ.get("CONSOLE_USER"):
        # The cookie would be sent with the sign-in too, which the console
        # then refuses, or the measurement would run as the cookie's person.
        sys.exit("sign in one way: CONSOLE_COOKIE or CONSOLE_USER, not both (unset the other)")
    qs, lines = questions(args[0])
    c = Console(os.environ["CONSOLE"])
    if os.environ.get("CONSOLE_USER"):
        c.signin(os.environ["CONSOLE_USER"], password(os.environ["CONSOLE_USER"]))
    reps = []
    for first in range(0, len(qs), batch):
        part = qs[first:first + batch]
        which = "questions %d to %d of %d" % (first + 1, first + len(part), len(qs)) if len(qs) > batch else "the questions"
        st, body = c.req("POST", "/api/v1/knowledge/evaluate", {"questions": part})
        if st in (401, 403) and not os.environ.get("CONSOLE_COOKIE") and not os.environ.get("CONSOLE_USER"):
            # Without either the request goes as nobody, which a console with
            # sign-in off and an anonymous Admin takes (auth.mode none).
            sys.exit("the console answered %s: sign in with CONSOLE_COOKIE, or CONSOLE_USER with the password on stdin" % st)
        if st in (502, 503, 504):
            sys.exit("the console answered %s for %s: %s; a proxy may have given up waiting, try a smaller --batch (%d now)" % (st, which, " ".join(body[:300].split()), batch))
        if st != 200:
            sys.exit("the console answered %s for %s: %s" % (st, which, by_line(body[:500], args[0], lines, first)))
        try:
            reps.append(json.loads(body))
        except ValueError:
            sys.exit("the console answered 200 for %s, but not with JSON: %s" % (which, " ".join(body[:300].split())))
        if len(qs) > batch:
            sys.stderr.write("%s measured\n" % which)
    rep = merge(reps)
    if out:
        with open(out, "w", encoding="utf-8") as f:
            json.dump(rep, f, indent=1)
    sys.stdout.write(report(rep))


if __name__ == "__main__":
    main()
