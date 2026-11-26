"""Tests of hack/knowledge-eval.py (KN-60) against a fake console.

The fake answers as server/internal/auth and server/internal/knowledge do:
the sign-in page with its form token, POST /signin (303 and a session, or
the page again with its error), GET /api/v1/me and POST
/api/v1/knowledge/evaluate. Every secret here is an obvious fake.

  python3 hack/test/test_knowledge_eval.py -v
"""
import http.server
import json
import os
import subprocess
import sys
import tempfile
import threading
import unittest
import urllib.parse

sys.dont_write_bytecode = True
ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
SCRIPT = os.path.join(ROOT, "hack", "knowledge-eval.py")
SESSION = "fake-session-0123456789abcdef"
FORM = "fake-form-token-0123456789"
PASSWORD = "fake password 0123"


class Server:
    """An HTTP server on host:port 0; handler(method, path, headers, body)
    answers (status, headers, body). It keeps every request it got."""

    def __init__(self, handler, host="127.0.0.1", tls=None):
        self.requests = []
        outer = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def answer(self):
                n = int(self.headers.get("Content-Length") or 0)
                body = self.rfile.read(n).decode() if n else ""
                outer.requests.append({"method": self.command, "path": self.path, "headers": self.headers, "body": body})
                status, headers, out = handler(self.command, self.path, self.headers, body)
                data = out.encode() if isinstance(out, str) else out
                self.send_response(status)
                for k, v in headers:
                    self.send_header(k, v)
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            do_GET = do_POST = do_PUT = answer

        class Quiet(http.server.ThreadingHTTPServer):
            def handle_error(self, request, client_address):
                if not isinstance(sys.exc_info()[1], (BrokenPipeError, ConnectionResetError)):
                    super().handle_error(request, client_address)

        self.httpd = Quiet((host, 0), Handler)
        scheme = "http"
        if tls:
            import ssl
            ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
            ctx.load_cert_chain(*tls)
            self.httpd.socket = ctx.wrap_socket(self.httpd.socket, server_side=True)
            scheme = "https"
        self.url = "%s://%s:%d" % (scheme, host, self.httpd.server_address[1])
        threading.Thread(target=self.httpd.serve_forever, daemon=True).start()

    def close(self):
        self.httpd.shutdown()
        self.httpd.server_close()


def cookies(headers):
    out = {}
    for h in headers.get_all("Cookie") or []:
        for part in h.split(";"):
            k, _, v = part.strip().partition("=")
            out[k] = v
    return out


def evaluate(questions):
    """The console's report: a question holding "miss" is not found."""
    answers, hits = [], {"keyword": 0, "fuzzy": 0, "semantic": 0, "hybrid": 0}
    for q in questions:
        found = "miss" not in q["question"]
        ranks = {m: (1 if found else 0) for m in hits}
        for m in hits:
            hits[m] += 1 if found else 0
        answers.append({"question": q["question"], "ranks": ranks, "found": ["Runbooks › other.md"]})
    n = len(questions)
    return {"limit": 6, "questions": n, "answers": answers, "hits": hits,
            "recall": {m: hits[m] / n for m in hits}, "semantic": True}


class Console:
    """The fake console. Settings: password, signin_status (to refuse a
    sign-in with), evaluate (a handler of its own for the measurement)."""

    def __init__(self, **kw):
        self.password = kw.get("password", PASSWORD)
        self.signin_status = kw.get("signin_status")
        self.evaluate = kw.get("evaluate")
        self.anonymous = kw.get("anonymous", False)
        self.batches = []
        self.server = Server(self.handle, tls=kw.get("tls"))
        self.url = self.server.url

    def page(self, status, error=""):
        err = '<p class="si-error" role="alert" data-testid="signin-error">%s</p>' % error if error else ""
        body = '<html><body>%s<form method="post" action="/signin"><input type="hidden" name="form" value="%s"></form></body></html>' % (err, FORM)
        return status, [("Content-Type", "text/html; charset=utf-8"), ("Set-Cookie", "221b_form=%s; Path=/signin; HttpOnly" % FORM)], body

    def handle(self, method, path, headers, body):
        c = cookies(headers)
        signed = c.get("221b_session") == SESSION or self.anonymous
        if path.startswith("/signin") and method == "GET":
            return self.page(200)
        if path == "/signin" and method == "POST":
            form = urllib.parse.parse_qs(body)
            if self.signin_status == 429:
                return self.page(429, "Too many attempts. Wait a minute and try again.")
            if self.signin_status == 404:
                return 404, [("Content-Type", "text/plain; charset=utf-8")], "local sign-in is off\n"
            if c.get("221b_form") != FORM or form.get("form") != [FORM]:
                return self.page(403, "That sign-in did not come from this console. Try again from this page.")
            if form.get("password") != [self.password]:
                return self.page(401, "You cannot sign in. Check your username and password.")
            return 303, [("Location", "/"), ("Set-Cookie", "221b_session=%s; Path=/; HttpOnly" % SESSION)], ""
        if path == "/api/v1/me":
            return (200, [], '{"username": "ann"}') if signed else (401, [], '{"error": "sign in"}')
        if path == "/api/v1/knowledge/evaluate" and method == "POST":
            if not signed:
                return 401, [], '{"error": "sign in"}'
            qs = json.loads(body)["questions"]
            self.batches.append(len(qs))
            # As knowledge.Evaluate checks them.
            if len(qs) > 500:
                return 400, [], '{"error": "at most 500 questions at a time"}'
            for i, q in enumerate(qs, 1):
                if not all(str(q.get(k) or "").strip() for k in ("question", "source", "path")):
                    return 400, [], json.dumps({"error": "question %d: give the question, the source and the path of the passage that answers it" % i})
            if self.evaluate:
                return self.evaluate(qs)
            return 200, [("Content-Type", "application/json")], json.dumps(evaluate(qs))
        return 404, [], "not found"

    def close(self):
        self.server.close()


class KnowledgeEval(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.questions = self.write("q.jsonl", '{"question": "How do I restore etcd?", "source": "Runbooks", "path": "etcd/restore.md"}\n')

    def write(self, name, text, encoding="utf-8"):
        path = os.path.join(self.tmp.name, name)
        with open(path, "w", encoding=encoding, newline="") as f:
            f.write(text)
        return path

    def console(self, **kw):
        c = Console(**kw)
        self.addCleanup(c.close)
        return c

    def run_script(self, console_url, *args, env=None, stdin=""):
        e = {k: v for k, v in os.environ.items() if not k.startswith("CONSOLE")}
        e["CONSOLE"] = console_url
        e.update(env or {})
        return subprocess.run([sys.executable, SCRIPT, *(args or [self.questions])], env=e, input=stdin,
                              capture_output=True, text=True, timeout=60)

    def assertNoSecret(self, p, *secrets):
        for s in secrets or (SESSION,):
            self.assertNotIn(s, p.stdout + p.stderr)

    # hack#2: the cookie never goes to another host.
    def test_cookie_is_not_sent_on_a_redirect(self):
        other = Server(lambda *a: (200, [("Content-Type", "application/json")], json.dumps(evaluate([{"question": "x"}]))), host="127.0.0.2")
        self.addCleanup(other.close)
        proxy = Server(lambda m, p, h, b: (302, [("Location", other.url + "/oauth2/start?rd=" + p)], ""))
        self.addCleanup(proxy.close)
        p = self.run_script(proxy.url, env={"CONSOLE_COOKIE": SESSION})
        sent = [r for r in other.requests if SESSION in str(r["headers"])]
        self.assertEqual(sent, [], "the session went to %s" % other.url)
        self.assertNotEqual(p.returncode, 0, p.stdout)
        self.assertIn("redirect", p.stderr)
        self.assertNoSecret(p)

    # hack#3: a cookie read with its line end works, and one a header
    # cannot carry is refused without being printed.
    def test_a_cookie_with_a_line_end_measures(self):
        c = self.console()
        p = self.run_script(c.url, env={"CONSOLE_COOKIE": SESSION + "\r\n"})
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertNoSecret(p)

    def test_a_cookie_with_a_control_character_is_refused_unprinted(self):
        c = self.console()
        for bad in (SESSION[:8] + "\n" + SESSION[8:], SESSION + "\x7f", SESSION[:8] + " " + SESSION[8:], SESSION + ";x=y"):
            p = self.run_script(c.url, env={"CONSOLE_COOKIE": bad})
            self.assertNotEqual(p.returncode, 0, repr(bad))
            self.assertIn("CONSOLE_COOKIE", p.stderr)
            self.assertNotIn("Traceback", p.stderr)
            self.assertNoSecret(p, SESSION[:8], SESSION[8:])
        self.assertEqual(c.batches, [])

    def module(self):
        import importlib.util
        spec = importlib.util.spec_from_file_location("knowledge_eval", SCRIPT)
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        return mod

    def test_a_traceback_hides_the_cookie(self):
        import contextlib
        import io
        mod = self.module()
        os.environ["CONSOLE_COOKIE"] = SESSION + "\n"
        self.addCleanup(os.environ.pop, "CONSOLE_COOKIE")
        mod.session_cookie()
        err = io.StringIO()
        with contextlib.redirect_stderr(err):
            try:
                raise ValueError("Invalid header value %r" % ("221b_session=" + SESSION + "\n").encode())
            except ValueError:
                mod.excepthook(*sys.exc_info())
        self.assertIn("ValueError", err.getvalue())
        self.assertNotIn(SESSION, err.getvalue())

    # hack#9: a cookie and an account are not both taken.
    def test_a_cookie_and_an_account_together_are_refused(self):
        c = self.console()
        p = self.run_script(c.url, env={"CONSOLE_COOKIE": SESSION, "CONSOLE_USER": "ann@example.com"}, stdin="wrong password")
        self.assertNotEqual(p.returncode, 0, p.stdout)
        self.assertIn("CONSOLE_COOKIE", p.stderr)
        self.assertIn("CONSOLE_USER", p.stderr)
        self.assertEqual(c.batches, [], "it measured as the cookie's person")
        self.assertNoSecret(p)

    def test_a_password_signs_in(self):
        c = self.console()
        p = self.run_script(c.url, env={"CONSOLE_USER": "ann@example.com"}, stdin=PASSWORD + "\n")
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn("| Hybrid | 1 of 1 | 100 % |", p.stdout)

    # hack#11: a refused sign-in says what the console said.
    def test_a_refused_sign_in_says_why(self):
        for kw, stdin, want in (
                ({"signin_status": 429}, PASSWORD, ["429", "Too many attempts. Wait a minute and try again."]),
                ({}, "a wrong password", ["401", "You cannot sign in."]),
                ({"signin_status": 404}, PASSWORD, ["404", "local sign-in is off"])):
            c = self.console(**kw)
            p = self.run_script(c.url, env={"CONSOLE_USER": "ann@example.com"}, stdin=stdin)
            self.assertNotEqual(p.returncode, 0, p.stdout)
            for w in want:
                self.assertIn(w, p.stderr, kw)
            self.assertNotIn("Traceback", p.stderr)
            self.assertNotIn(PASSWORD, p.stdout + p.stderr)

    # hack#15: the password as the console keeps it, spaces and all.
    def test_a_password_keeps_its_spaces(self):
        c = self.console(password=" " + PASSWORD + " ")
        for stdin in (" " + PASSWORD + " ", " " + PASSWORD + " \n", " " + PASSWORD + " \r\n"):
            p = self.run_script(c.url, env={"CONSOLE_USER": "ann@example.com"}, stdin=stdin)
            self.assertEqual(p.returncode, 0, p.stderr)

    # hack#12: common mistakes and network failures end in one line.
    def assertOneLine(self, p, *want):
        self.assertNotEqual(p.returncode, 0, p.stdout)
        self.assertNotIn("Traceback", p.stderr)
        self.assertEqual(len(p.stderr.strip().splitlines()), 1, p.stderr)
        for w in want:
            self.assertIn(w, p.stderr)

    def test_a_console_that_does_not_answer(self):
        import socket
        sock = socket.socket()
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
        sock.close()
        p = self.run_script("http://127.0.0.1:%d" % port, env={"CONSOLE_COOKIE": SESSION})
        self.assertOneLine(p, "127.0.0.1:%d" % port)

    def test_a_console_that_answers_too_late(self):
        import time

        def slow(qs):
            time.sleep(3)
            return 200, [], json.dumps(evaluate(qs))
        c = self.console(evaluate=slow)
        p = self.run_script(c.url, env={"CONSOLE_COOKIE": SESSION, "CONSOLE_TIMEOUT": "1"})
        self.assertOneLine(p, "1 s")

    def test_an_answer_that_is_not_json(self):
        c = self.console(evaluate=lambda qs: (200, [("Content-Type", "text/html")], "<html>a proxy's page</html>"))
        p = self.run_script(c.url, env={"CONSOLE_COOKIE": SESSION})
        self.assertOneLine(p, "JSON", "<html>a proxy's page</html>")

    def test_json_without_its_file(self):
        p = self.run_script("http://127.0.0.1:9", self.questions, "--json", env={"CONSOLE_COOKIE": SESSION})
        self.assertOneLine(p, "--json")

    def test_a_line_that_is_not_json(self):
        q = self.write("bad.jsonl", '# a comment\n{"question": "q", "source": "s", "path": "p"}\n{"question": "q", "source": "s",}\n')
        p = self.run_script("http://127.0.0.1:9", q, env={"CONSOLE_COOKIE": SESSION})
        self.assertOneLine(p, "bad.jsonl:3:")

    # hack#10: a private CA without keyUsage, as openssl req -x509 makes
    # one, is taken on Python 3.13 too (VERIFY_X509_STRICT).
    def test_a_private_ca_without_key_usage(self):
        import shutil
        if not shutil.which("openssl"):
            self.skipTest("no openssl to make the certificates with")
        d = self.tmp.name
        conf = self.write("ca.cnf", "[req]\ndistinguished_name = dn\nx509_extensions = v3\nprompt = no\n[dn]\nCN = Fake CA\n"
                          "[v3]\nbasicConstraints = critical, CA:TRUE\nsubjectKeyIdentifier = hash\n")
        leaf = self.write("leaf.ext", "subjectAltName = IP:127.0.0.1\nauthorityKeyIdentifier = keyid\nsubjectKeyIdentifier = hash\n")
        run = lambda *a: subprocess.run(["openssl", *a], cwd=d, check=True, capture_output=True)
        run("req", "-x509", "-newkey", "rsa:2048", "-nodes", "-config", conf, "-keyout", "ca.key", "-out", "ca.crt", "-days", "2")
        run("req", "-newkey", "rsa:2048", "-nodes", "-subj", "/CN=127.0.0.1", "-keyout", "leaf.key", "-out", "leaf.csr")
        run("x509", "-req", "-in", "leaf.csr", "-CA", "ca.crt", "-CAkey", "ca.key", "-CAcreateserial", "-days", "2", "-extfile", leaf, "-out", "leaf.crt")
        self.assertNotIn(b"Key Usage", run("x509", "-in", "ca.crt", "-noout", "-text").stdout)
        c = self.console(tls=(os.path.join(d, "leaf.crt"), os.path.join(d, "leaf.key")))
        p = self.run_script(c.url, env={"CONSOLE_COOKIE": SESSION, "CONSOLE_CA": os.path.join(d, "ca.crt")})
        self.assertEqual(p.returncode, 0, p.stderr)
        # Without the CA the certificate is still refused.
        p = self.run_script(c.url, env={"CONSOLE_COOKIE": SESSION})
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("CERTIFICATE_VERIFY_FAILED", p.stderr)

    # hack#13: a file saved as UTF-8 with a BOM.
    def test_a_file_with_a_bom(self):
        c = self.console()
        for name, text in (("bom.jsonl", '{"question": "How do I restore etcd?", "source": "Runbooks", "path": "etcd/restore.md"}\n'),
                           ("bom.tsv", "# question\tsource\tpath\theading\nHow do I restore etcd?\tRunbooks\tetcd/restore.md\n")):
            q = self.write(name, text, encoding="utf-8-sig")
            p = self.run_script(c.url, q, env={"CONSOLE_COOKIE": SESSION})
            self.assertEqual(p.returncode, 0, p.stderr)
            self.assertIn("1 questions;", p.stdout, name)
        self.assertEqual(c.batches, [1, 1])

    # hack#14: the numbers of the questions not found survive Markdown,
    # which renumbers an ordered list from its first item.
    def test_the_questions_not_found_keep_their_numbers(self):
        import re
        qs = [{"question": ("miss %d" if i in (3, 7, 12) else "found %d") % i} for i in range(1, 13)]
        text = self.module().report(evaluate(qs))
        part = text.split("## Not found by the hybrid search", 1)[1]
        self.assertFalse(re.search(r"(?m)^\s*\d+[.)] ", part), part)
        for n in (3, 7, 12):
            self.assertIn("#%d " % n, part)

    # hack-cut-4: a question over several lines stays one row.
    def test_a_question_over_lines_stays_one_row(self):
        qs = [{"question": "How do I\nrestore etcd?\r\nFrom a | snapshot"}, {"question": "miss\nthis one"}]
        text = self.module().report(evaluate(qs))
        rows = [l for l in text.splitlines() if l.startswith("| ") and l[2:3].isdigit()]
        self.assertEqual(len(rows), 2, text)
        self.assertIn("How do I restore etcd? From a \\| snapshot", rows[0])
        missed = text.split("## Not found by the hybrid search", 1)[1].strip().splitlines()
        self.assertEqual(missed, ["- #2 miss this one; it found: Runbooks › other.md"])

    # hack-cut-3: the Origin a browser would send, without a default port,
    # so a proxy that passes the Host without one does not refuse it.
    def test_the_origin_is_a_browsers(self):
        mod = self.module()
        for given, base, origin in (("https://221B.example.com:443/", "https://221b.example.com", "https://221b.example.com"),
                                    ("http://221b.example.com:80", "http://221b.example.com", "http://221b.example.com"),
                                    ("http://127.0.0.1:8080/console/", "http://127.0.0.1:8080/console", "http://127.0.0.1:8080"),
                                    ("https://[::1]:443", "https://[::1]", "https://[::1]")):
            c = mod.Console(given)
            self.assertEqual((c.base, c.headers["Origin"]), (base, origin), given)

    # hack-cut-5: a console with sign-in off whose anonymous person may
    # measure needs no cookie; one that wants a session says so.
    def test_a_console_without_sign_in(self):
        c = self.console(anonymous=True)
        p = self.run_script(c.url)
        self.assertEqual(p.returncode, 0, p.stderr)
        c = self.console()
        p = self.run_script(c.url)
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("CONSOLE_COOKIE", p.stderr)
        self.assertIn("CONSOLE_USER", p.stderr)

    # hack-cut-2: a question the console would refuse is named by its line.
    def test_a_refused_question_is_named_by_its_line(self):
        c = self.console()
        q = self.write("lines.jsonl", '# the questions\n\n{"question": "q1", "source": "s", "path": "p"}\n'
                       '# another\n{"question": "q2", "source": "s", "path": " "}\n')
        p = self.run_script(c.url, q, env={"CONSOLE_COOKIE": SESSION})
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("lines.jsonl:5:", p.stderr)
        self.assertNotIn("question 2", p.stderr)
        # What the console says of a question is put by its line too.
        self.assertEqual(self.module().by_line("question 2: why", "q.jsonl", [3, 5, 9], first=1), "q.jsonl:9: why")

    # hack#5: questions go in batches, so that no one answer outlives a
    # proxy's read timeout, and the reports are merged.
    def test_questions_go_in_batches(self):
        c = self.console()
        rows = ['{"question": "%s %d", "source": "s", "path": "p"}' % ("miss" if i in (30, 58) else "q", i) for i in range(1, 61)]
        q = self.write("many.jsonl", "\n".join(rows) + "\n")
        out = os.path.join(self.tmp.name, "report.json")
        p = self.run_script(c.url, q, "--json", out, env={"CONSOLE_COOKIE": SESSION})
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(c.batches, [25, 25, 10])
        self.assertIn("60 questions;", p.stdout)
        self.assertIn("| Hybrid | 58 of 60 | 97 % |", p.stdout)
        self.assertIn("| 60 | q 60 |", p.stdout)
        self.assertIn("- #30 miss 30;", p.stdout)
        self.assertIn("- #58 miss 58;", p.stdout)
        with open(out, encoding="utf-8") as f:
            rep = json.load(f)
        self.assertEqual((rep["questions"], len(rep["answers"]), rep["hits"]["hybrid"]), (60, 60, 58))
        self.assertAlmostEqual(rep["recall"]["hybrid"], 58 / 60)
        # Smaller batches when asked.
        c = self.console()
        p = self.run_script(c.url, q, "--batch", "40", env={"CONSOLE_COOKIE": SESSION})
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(c.batches, [40, 20])

    def test_a_proxy_that_gave_up_asks_for_smaller_batches(self):
        c = self.console(evaluate=lambda qs: (504, [("Content-Type", "text/html")], "<html><h1>504 Gateway Time-out</h1></html>"))
        p = self.run_script(c.url, env={"CONSOLE_COOKIE": SESSION})
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("504", p.stderr)
        self.assertIn("--batch", p.stderr)

    def test_a_batch_without_semantic_search_says_so(self):
        def some(qs):
            rep = evaluate(qs)
            if qs[0]["question"] == "q 26":
                rep["semantic"], rep["note"] = False, "semantic search did not run: no embedding model is chosen"
            return 200, [], json.dumps(rep)
        c = self.console(evaluate=some)
        q = self.write("many.jsonl", "\n".join('{"question": "q %d", "source": "s", "path": "p"}' % i for i in range(1, 31)) + "\n")
        p = self.run_script(c.url, q, env={"CONSOLE_COOKIE": SESSION})
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn("Note: semantic search did not run", p.stdout)

    def test_a_cookie_measures(self):
        c = self.console()
        p = self.run_script(c.url, env={"CONSOLE_COOKIE": SESSION})
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn("| Hybrid | 1 of 1 | 100 % |", p.stdout)


if __name__ == "__main__":
    unittest.main()
