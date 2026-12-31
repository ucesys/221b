#!/usr/bin/env python3
"""Runs the agents' own test cases (PT, step 2) on a console, and turns
Sherlock on for the rest of hack/sherlock-eval.sh.

The console is the evaluation's, signed in to through the simulator's
provider as its administrator: only a SuperAdmin saves Sherlock's settings
and tests an agent. Each agent's cases are asked of the instructions in
force (POST /api/v1/ai/agents/{id}/test with live), with the tools' answers
recorded in the case, and graded by the console. The report has each case,
its points and what it cost.

  hack/agents-eval.py CONSOLE --model claude-opus-5-5 --report bin/agents-eval.md

It fails when a case does not end with an answer, when an agent's run stops
early (the spending limit is one reason), and, with --floors, when an agent
passes fewer cases than FLOORS says. Without --floors (the stand-in API,
which grades nothing) every case must only end.
"""
import argparse
import concurrent.futures
import http.cookiejar
import json
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

# The fewest cases an agent may pass on the real API, of those that ship:
# the lowest of three runs on Claude Opus 5.5 (December 31, 2026). An agent
# that is not here needs none.
FLOORS = {
    "sherlock": 6,  # of 7
    "troubleshooter": 9,  # of 10
    "changePlanner": 5,  # of 5
    "auditor": 4,  # of 5
    "hostDoctor": 2,  # of 3
    "automationAuthor": 2,  # of 2
    "scriptReviewer": 2,  # of 2
    "mycroft": 1,  # of 1
    "summarizer": 1,  # of 1
    "wiggins": 4,  # of 4
}
# The first check of a case, which every case must meet: see check in
# server/internal/ai/tests.go.
ENDS = "finishes its answer"


class Console:
    def __init__(self, base):
        self.base = base.rstrip("/")
        self.web = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))

    def sign_in(self, email, password):
        """Signs in through the simulator's provider: the console sends the
        browser to its form, whose fields are the request it was sent with;
        signed in, it goes on to next (no page: the evaluation's console is
        built without the web UI)."""
        form = urllib.parse.urlsplit(self.web.open(self.base + "/signin/start?next=/api/v1/me", timeout=30).geturl())
        fields = dict(urllib.parse.parse_qsl(form.query))
        fields.update(email=email, password=password)
        me = json.load(self.web.open(urllib.parse.urlunsplit(form._replace(query="")), urllib.parse.urlencode(fields).encode(), timeout=30))
        if not me.get("admin"):
            sys.exit(f"the simulator's administrator is not one in the console: {me}")

    def call(self, method, path, body=None):
        r = urllib.request.Request(self.base + path, None if body is None else json.dumps(body).encode(), method=method,
                                   headers={"Content-Type": "application/json", "Sec-Fetch-Site": "same-origin"})
        try:
            with self.web.open(r, timeout=60) as a:
                text = a.read()
        except urllib.error.HTTPError as e:
            raise RuntimeError(f"{method} {path}: {e.code} {e.read().decode(errors='replace')[:300]}") from None
        return json.loads(text) if text.strip() else {}


def test_agent(console, agent, timeout, wait):
    """An agent's cases, run to their end: the run as the console keeps it."""
    path = "/api/v1/ai/agents/" + urllib.parse.quote(agent)
    console.call("POST", path + "/test", {"live": True})
    end = time.monotonic() + timeout
    while True:
        run = console.call("GET", path + "/tests/run")
        if run.get("state") != "running":
            return run
        if time.monotonic() > end:
            console.call("POST", path + "/tests/stop", {})
            run["state"], run["error"] = "stopped", f"it did not end within {timeout} s"
            return run
        time.sleep(wait)


def ended(case):
    return any(c["what"] == ENDS and c["ok"] for c in case.get("checks") or [])


def problems(agent, run, floors):
    """Why an agent's run fails the evaluation, none when it does not."""
    out = []
    if run.get("state") != "done":
        out.append(f"{agent}: its run ended {run.get('state') or 'unknown'}: {run.get('error') or 'no reason given'}")
    for c in run.get("results") or []:
        if not ended(c):
            out.append(f"{agent}: {c['id']}: " + ("; ".join(c.get("why") or []) or "it did not finish"))
    floor = (floors or {}).get(agent, 0)
    if run.get("passed", 0) < floor:
        out.append(f"{agent}: {run.get('passed', 0)} of {run.get('cases', 0)} cases passed, fewer than {floor}")
    return out


def cell(s):
    return str(s).replace("|", "\\|").replace("\n", " ")


def report(model, runs, failed):
    """The report, in Markdown."""
    passed, cases = (sum(r.get(k, 0) for r in runs.values()) for k in ("passed", "cases"))
    out = ["# The agents' own test cases", "", f"{passed} of {cases} passed, on {model}, for ${sum(r.get('costUSD', 0) for r in runs.values()):.4f}.", ""]
    if failed:
        out += ["What failed the run:", ""] + ["- " + cell(f) for f in failed] + [""]
    out += ["| Agent | Passed | Cost |", "| --- | --- | --- |"]
    out += [f"| {a} | {r.get('passed', 0)} of {r.get('cases', 0)} | ${r.get('costUSD', 0):.4f} |" for a, r in runs.items()]
    out += ["", "| Case | What it asks for | Passed | Points | Cost |", "| --- | --- | --- | --- | --- |"]
    for r in runs.values():
        for c in r.get("results") or []:
            checks = c.get("checks") or []
            why = "" if c["passed"] else ": " + "; ".join(c.get("why") or [])
            out.append(f"| {cell(c['id'])} | {cell(c['name'])} | {'yes' if c['passed'] else 'no'}{cell(why)} | {sum(x['ok'] for x in checks)} of {len(checks)} | ${c.get('costUSD', 0):.4f} |")
    out += ["", "## Answers"]
    for r in runs.values():
        for c in r.get("results") or []:
            out += ["", f"### {c['id']}", "", c.get("answer") or "(none)"]
    return "\n".join(out) + "\n"


def main(argv=None):
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("console")
    p.add_argument("--model", required=True, help="the model of Sherlock and of every agent left to its provider's default")
    p.add_argument("--daily", type=float, default=10, help="the spending limit of a day, all agents together, in USD")
    p.add_argument("--monthly", type=float, default=100)
    p.add_argument("--email", default="admin@corp.example")
    p.add_argument("--password", default="password")
    p.add_argument("--agents", default="", help="only these, comma-separated; none for no agent at all")
    p.add_argument("--report", default="", help="write the report here, and as JSON next to it")
    p.add_argument("--floors", action="store_true", help="fail an agent below its floor")
    p.add_argument("--timeout", type=float, default=1200, help="how long one agent's run may take, in seconds")
    p.add_argument("--wait", type=float, default=1, help="between two looks at a run, in seconds")
    p.add_argument("--at-once", type=int, default=3, help="how many agents are tested at the same time, four cases of each; 1 for an account with a low limit on concurrent requests")
    o = p.parse_args(argv)
    console = Console(o.console)
    console.sign_in(o.email, o.password)
    console.call("PUT", "/api/v1/sherlock/config", {"clusters": {"local": True}, "model": o.model, "dailyUSD": o.daily, "monthlyUSD": o.monthly})
    if o.agents == "none":
        return 0
    views = {a["id"]: a for a in console.call("GET", "/api/v1/ai")["agents"]}
    known = list(views)
    agents = [a for a in o.agents.split(",") if a] or known
    unknown = [a for a in agents if a not in known]
    if unknown:
        sys.exit(f"no such agent: {', '.join(unknown)}; there are {', '.join(known)}")

    def one(agent):
        try:
            # One that ships off (the Summarizer) is turned on for its cases.
            if not views[agent].get("enabled"):
                console.call("PUT", "/api/v1/ai/agents/" + urllib.parse.quote(agent), {**(views[agent].get("settings") or {}), "on": True})
            return test_agent(console, agent, o.timeout, o.wait)
        except (RuntimeError, OSError) as e:
            return {"state": "failed", "error": str(e)}

    # A few agents at a time: the console runs four cases of each at once.
    with concurrent.futures.ThreadPoolExecutor(max(1, o.at_once)) as pool:
        runs = dict(zip(agents, pool.map(one, agents)))
    failed = [f for a, r in runs.items() for f in problems(a, r, FLOORS if o.floors else None)]
    text = report(o.model, runs, failed)
    if o.report:
        with open(o.report, "w", encoding="utf-8") as f:
            f.write(text)
        with open((o.report[:-3] if o.report.endswith(".md") else o.report) + ".json", "w", encoding="utf-8") as f:
            json.dump({"model": o.model, "agents": runs, "failed": failed}, f, indent=2)
    print(text.split("\n## Answers")[0])
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
