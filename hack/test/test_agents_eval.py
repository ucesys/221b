"""Tests of hack/agents-eval.py against a fake console and its provider.

  python3 hack/test/test_agents_eval.py -v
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
SCRIPT = os.path.join(ROOT, "hack", "agents-eval.py")


def read(path):
    if not os.path.exists(path):
        return ""
    with open(path, encoding="utf-8") as f:
        return f.read()


def case(name, ok=True, ends=True, why=()):
    return {"id": name, "name": "Case " + name, "passed": ok and ends, "why": list(why), "costUSD": 0.01, "answer": "Because.",
            "checks": [{"what": "finishes its answer", "ok": ends}, {"what": "makes the point: x", "ok": ok}]}


class Fake:
    """The console: sign-in through its own /form, two agents, and each
    agent's run, which is running at the first look and ended at the second."""

    def __init__(self, runs, admin=True):
        self.calls, self.looks, outer = [], {}, self

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def send(self, status, body=None, **headers):
                data = json.dumps(body or {}).encode()
                self.send_response(status)
                for k, v in headers.items():
                    self.send_header(k.replace("_", "-"), v)
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def answer(self):
                n = int(self.headers.get("Content-Length") or 0)
                body = self.rfile.read(n).decode()
                path = urllib.parse.urlsplit(self.path).path
                signed = "s=1" in (self.headers.get("Cookie") or "")
                outer.calls.append((self.command, path, body))
                if path == "/signin/start":
                    return self.send(302, Location="/form?state=abc")
                if path == "/form" and self.command == "GET":
                    return self.send(200)
                if path == "/form":
                    ok = urllib.parse.parse_qs(body) == {"state": ["abc"], "email": ["admin@corp.example"], "password": ["password"]}
                    return self.send(302, Location="/api/v1/me", Set_Cookie="s=1; Path=/") if ok else self.send(400)
                if not signed:
                    return self.send(401)
                if path == "/api/v1/me":
                    return self.send(200, {"admin": admin})
                if path == "/api/v1/ai":
                    return self.send(200, {"agents": [{"id": a, "enabled": a != "summarizer", "settings": {"model": "m2"}} for a in runs]})
                if path == "/api/v1/sherlock/config":
                    return self.send(200)
                agent = path.split("/")[5]
                if self.command != "GET":
                    return self.send(200)
                outer.looks[agent] = outer.looks.get(agent, 0) + 1
                return self.send(200, {"state": "running"} if outer.looks[agent] == 1 else runs[agent])

            do_GET = do_POST = do_PUT = answer

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.url = "http://127.0.0.1:%d" % self.server.server_port

    def close(self):
        self.server.shutdown()
        self.server.server_close()


def run_of(*cases, state="done", error=""):
    return {"state": state, "error": error, "cases": len(cases), "passed": sum(c["passed"] for c in cases), "costUSD": 0.01 * len(cases), "results": list(cases)}


class AgentsEval(unittest.TestCase):
    def ask(self, runs, *args, admin=True):
        fake = Fake(runs, admin)
        self.addCleanup(fake.close)
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        d = tmp.name
        out = os.path.join(d, "agents.md")
        p = subprocess.run([sys.executable, "-I", SCRIPT, fake.url, "--model", "m", "--wait", "0.01", "--report", out, *args], capture_output=True, text=True, timeout=60)
        return fake, p, read(out), os.path.join(d, "agents.json")

    def test_each_agent_is_tested_and_reported(self):
        fake, p, text, js = self.ask({"sherlock": run_of(case("s-1")), "wiggins": run_of(case("w-1"), case("w-2", ok=False, why=["it missed: a | b"]))})
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn("2 of 3 passed, on m, for $0.0300.", text)
        self.assertIn("| w-2 | Case w-2 | no: it missed: a \\| b | 1 of 2 | $0.0100 |", text)
        self.assertEqual(sorted(json.loads(read(js))["agents"]), ["sherlock", "wiggins"])
        tested = [(path, body) for m, path, body in fake.calls if m == "POST" and path.endswith("/test")]
        self.assertEqual(sorted(tested), [("/api/v1/ai/agents/%s/test" % a, '{"live": true}') for a in ("sherlock", "wiggins")])
        config = [json.loads(b) for m, path, b in fake.calls if path == "/api/v1/sherlock/config"]
        self.assertEqual(config, [{"clusters": {"local": True}, "model": "m", "dailyUSD": 10, "monthlyUSD": 100}])

    def test_an_agent_that_is_off_is_turned_on_for_its_cases(self):
        fake, p, _, _ = self.ask({"summarizer": run_of(case("u-1")), "wiggins": run_of(case("w-1"))})
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual([(path, json.loads(b)) for m, path, b in fake.calls if m == "PUT" and "/agents/" in path],
                         [("/api/v1/ai/agents/summarizer", {"model": "m2", "on": True})])

    def test_a_case_that_does_not_end_fails(self):
        _, p, text, _ = self.ask({"wiggins": run_of(case("w-1", ends=False, why=["it did not finish: 500"]))})
        self.assertEqual(p.returncode, 1)
        self.assertIn("wiggins: w-1: it did not finish: 500", text)

    def test_a_run_that_stops_early_fails(self):
        _, p, text, _ = self.ask({"wiggins": run_of(case("w-1"), state="failed", error="the daily limit is reached")})
        self.assertEqual(p.returncode, 1)
        self.assertIn("wiggins: its run ended failed: the daily limit is reached", text)

    def test_only_the_agents_named_are_asked(self):
        fake, p, _, _ = self.ask({"sherlock": run_of(case("s-1")), "wiggins": run_of(case("w-1"))}, "--agents", "wiggins")
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(list(fake.looks), ["wiggins"])
        fake, p, _, _ = self.ask({"sherlock": run_of(case("s-1"))}, "--agents", "none")
        self.assertEqual((p.returncode, fake.looks), (0, {}))
        _, p, _, _ = self.ask({"sherlock": run_of(case("s-1"))}, "--agents", "moriarty")
        self.assertIn("no such agent: moriarty", p.stderr)

    def test_someone_who_is_no_administrator_stops_it(self):
        _, p, _, _ = self.ask({"sherlock": run_of()}, admin=False)
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("is not one in the console", p.stderr)

    def test_a_floor_fails_an_agent_below_it(self):
        import importlib.util
        spec = importlib.util.spec_from_file_location("agents_eval", SCRIPT)
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        r = run_of(case("w-1"), case("w-2", ok=False))
        self.assertEqual(mod.problems("wiggins", r, {"wiggins": 1}), [])
        self.assertEqual(mod.problems("wiggins", r, {"wiggins": 2}), ["wiggins: 1 of 2 cases passed, fewer than 2"])
        self.assertEqual(mod.problems("wiggins", r, None), [])


if __name__ == "__main__":
    unittest.main()
