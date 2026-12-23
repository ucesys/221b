package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/api"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// What changes a cluster, node or host, or runs something on one, has its
// kind of approval (owner-46), as docs/approvals.md says. These tests fail
// when something new does not: an endpoint that changes something and is
// not in testdata/endpoints.txt, or a Kubernetes write, an SSH connection
// or a command started in a place that is not in testdata/calls.txt. Both
// are read from the code itself: the routes a whole console registers, and
// every use, in every package, of the functions that write, connect or
// start something, as the compiler resolves them. Each test prints the
// lines that are missing; whoever adds one says how it is approved, and
// why, and puts what a person may start on the page.

// approvalKinds are how an action may be approved, as docs/approvals.md
// explains each.
var approvalKinds = map[string]string{
	// What is started by a person and changes or runs something.
	"card":     "makes, decides or runs a Watson card",
	"session":  "uses a session its card opened",
	"proposal": "decides an agent's proposed change, which is a card",
	"script":   "Automation: the script version's approval stands for it",
	"job":      "a job's: the SuperAdmin who turned it on stands for it",
	"contact":  "contacts a machine without signing in or running anything, and why is on the page",
	// What changes no cluster, node or host.
	"own":    "changes 221B's own data, or asks one of its own services",
	"signin": "the sign-in",
	"reads":  "changes nothing: it reads, previews, renders or asks",
	// In calls.txt alone.
	"step": "a step of what is started elsewhere: each call of it is in the list, with its own kind",
}

// started are the kinds a person starts something with: the page lists
// each of their endpoints, and each of their attempts is recorded.
var started = []string{"card", "session", "proposal", "script", "job", "contact"}

// listed reads a list of testdata: each line's kind, by what it is for,
// "#" lines left out. A line is the kind, a tab and what it is for.
func listed(t *testing.T, file string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	last := ""
	for n, line := range strings.Split(string(b), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		kind, what, ok := strings.Cut(line, "\t")
		switch {
		case !ok || approvalKinds[kind] == "":
			t.Errorf("%s:%d: %q is not a kind of approval, a tab and what it is for", file, n+1, line)
		case out[what] != "":
			t.Errorf("%s:%d: %s is there twice", file, n+1, what)
		case what < last:
			t.Errorf("%s:%d: %s is out of order", file, n+1, what)
		}
		out[what], last = kind, what
	}
	return out
}

// compare fails the test when what the code has and what a list has
// differ, with the lines to add and to take out.
func compare(t *testing.T, file string, code []string, list map[string]string) {
	t.Helper()
	slices.Sort(code)
	var missing, gone []string
	for _, what := range code {
		if list[what] == "" {
			missing = append(missing, "<kind>\t"+what)
		}
	}
	for what := range maps.Keys(list) {
		if !slices.Contains(code, what) {
			gone = append(gone, what)
		}
	}
	slices.Sort(gone)
	if len(missing) > 0 {
		t.Errorf("new, with no kind of approval. Make it a Watson card, or say in docs/approvals.md why it needs none, then add it to server/cmd/221b/testdata/%s with its kind (%s):\n%s",
			file, strings.Join(slices.Sorted(maps.Keys(approvalKinds)), ", "), strings.Join(missing, "\n"))
	}
	if len(gone) > 0 {
		t.Errorf("no longer in the code: take it out of testdata/%s:\n%s", file, strings.Join(gone, "\n"))
	}
}

// shared is an endpoint of the local cluster for the one of any
// connection, when there are both: they are one.
func shared(pattern string, all map[string]bool) string {
	if one := strings.Replace(pattern, "/clusters/{cluster}/", "/", 1); one != pattern && all[one] {
		return one
	}
	return pattern
}

// Every endpoint that may change something has its kind of approval, in
// testdata/endpoints.txt; docs/approvals.md names each that a person
// starts something with, and every attempt at one is recorded.
func TestEveryEndpointThatChangesSomethingHasItsApproval(t *testing.T) {
	cfg := dbtest.Config(t)
	toolbox := filepath.Join(t.TempDir(), "toolbox.json")
	if err := os.WriteFile(toolbox, []byte(`{"enabled":true,"ssh":{"enabled":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	con := newSimCluster(t).start(t, consoleOptions{database: &cfg, args: []string{"-toolbox-config", toolbox}})
	if con.url == "" {
		t.Fatalf("the console did not start:\n%s", con.logs.String())
	}
	endpoints := con.w.handler.Endpoints()
	patterns, names := map[string]bool{}, map[string]bool{}
	for _, e := range endpoints {
		patterns[e.Pattern], names[e.Name] = true, true
	}
	list := listed(t, "endpoints.txt")
	var code []string
	routes := map[string][]string{}
	for _, e := range endpoints {
		method, path, ok := strings.Cut(e.Pattern, " ")
		if !ok || !strings.HasPrefix(path, "/") {
			t.Errorf("%q is for every method: register one for each, so its kind is known", e.Pattern)
			continue
		}
		if strings.HasSuffix(path, "/") && e.Name != "ui" && e.Name != "api-unknown" {
			// A service's own prefix: its routes are beside it.
			n := 0
			for p := range patterns {
				if strings.HasPrefix(p, e.Pattern) && p != e.Pattern {
					n++
				}
			}
			if n == 0 && method == http.MethodPost {
				t.Errorf("%s serves routes of its own that are not known: give its handler a Patterns method and add it with served", e.Pattern)
			}
			continue
		}
		what := shared(e.Pattern, patterns)
		routes[what] = append(routes[what], e.Name)
		// A GET changes nothing, but for those the list has: a WebSocket's.
		if (method != http.MethodGet || list[what] != "") && !slices.Contains(code, what) {
			code = append(code, what)
		}
	}
	if len(code) < 200 {
		t.Fatalf("only %d endpoints that change something", len(code))
	}
	compare(t, "endpoints.txt", code, list)

	// A route the code registers only in some consoles, and not in this
	// one, would be missed.
	for name, at := range routeNames(t) {
		if !names[name] {
			t.Errorf("the route %q (%s) is not registered in this test's console: turn on what it is part of", name, at)
		}
	}

	page, err := os.ReadFile("../../../docs/approvals.md")
	if err != nil {
		t.Fatal(err)
	}
	for kind := range approvalKinds {
		if !strings.Contains(string(page), "`"+kind+"`") {
			t.Errorf("docs/approvals.md does not explain the kind %q", kind)
		}
	}
	tried := api.Attempts()
	for what, kind := range list {
		if !slices.Contains(started, kind) {
			continue
		}
		method, path, _ := strings.Cut(what, " ")
		if !strings.Contains(string(page), "`"+method+" "+strings.TrimPrefix(path, "/api/v1/")+"`") {
			t.Errorf("docs/approvals.md does not have `%s %s` (%s)", method, strings.TrimPrefix(path, "/api/v1/"), kind)
		}
		for _, name := range routes[what] {
			if tried[name] == "" && method != http.MethodGet {
				t.Errorf("an attempt at %s is not recorded: add its route, %q, to attempts (internal/api/attempts.go)", what, name)
			}
		}
	}
	for name := range tried {
		if !names[name] {
			t.Errorf("attempts has the route %q, which is not registered", name)
		}
	}
}

// Every Kubernetes write, SSH connection and command started, and every
// call of what does one of them, is in testdata/calls.txt with its kind.
func TestEveryWriteAndConnectionHasItsApproval(t *testing.T) {
	var code []string
	counts := map[string]int{}
	for _, u := range usesOf(t, watchedCall) {
		counts[u.in+" -> "+u.of]++
	}
	for what, n := range counts {
		// One more use in a place that has some is new too.
		code = append(code, fmt.Sprintf("%s x%d", what, n))
	}
	if len(code) < 100 {
		t.Fatalf("only %d places", len(code))
	}
	list := listed(t, "calls.txt")
	compare(t, "calls.txt", code, list)
	for what, kind := range list {
		in, _, _ := strings.Cut(what, " -> ")
		at := strings.Replace(in, " ", ".", 1)
		if kind == "step" && !slices.Contains(doers, at) && !strings.HasPrefix(at, "internal/sessions.KubeBackend.") {
			t.Errorf("calls.txt has %s as a step, but its own calls are not followed: add %s to doers", in, at)
		}
	}
}

// The server's routes are registered in the known places alone, so none
// is missed by the test of the endpoints.
func TestRoutesAreRegisteredWhereTheTestSeesThem(t *testing.T) {
	var got []string
	for _, u := range usesOf(t, func(fn *types.Func, full string) string {
		switch full {
		// Nothing of these is in the list but what the test sees, and the
		// console that only says why it does not start.
		case "net/http.Handle", "net/http.HandleFunc", "net/http.ServeMux.Handle", "net/http.ServeMux.HandleFunc":
			return full
		}
		return ""
	}) {
		got = append(got, u.in)
	}
	slices.Sort(got)
	want := []string{"cmd/221b wiring.serveRefusal", "cmd/221b wiring.serveRefusal", "internal/api Server.handle", "internal/issues Service.Handler", "internal/issues Service.Handler", "internal/knowledge Service.Handler", "internal/knowledge Service.Handler"}
	if !slices.Equal(got, want) {
		t.Errorf("routes are registered in %v; the test of the endpoints sees those of %v", got, want)
	}
}

// ---------- reading the code ----------

const module = "github.com/ucesys/221b/server/"

// goPackage is a package as go list has it.
type goPackage struct {
	ImportPath, Dir, Export string
	GoFiles, CgoFiles       []string
	Error                   *struct{ Err string }
}

// source is a package of this module, read and type-checked.
type source struct {
	path  string
	pkg   *types.Package
	files []*ast.File
	info  *types.Info
	fset  *token.FileSet
}

var sources []source

// readCode reads every package of the module, without its tests, with the
// types the compiler gives them. The packages they import come from the
// build's own export files.
func readCode(t *testing.T) []source {
	t.Helper()
	if sources != nil {
		return sources
	}
	args := []string{"list", "-export", "-deps", "-json=ImportPath,Dir,Export,GoFiles,CgoFiles,Error"}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "-race" && s.Value == "true" {
				// As this test is built, so its build is used again.
				args = append(args, "-race")
			}
		}
	}
	cmd := exec.Command("go", append(args, "./...")...)
	cmd.Dir = "../.."
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			t.Fatalf("go list: %v\n%s", err, exit.Stderr)
		}
		t.Fatalf("go list: %v (this test needs the go command)", err)
	}
	all := map[string]goPackage{}
	var mine []goPackage
	for dec := json.NewDecoder(strings.NewReader(string(out))); ; {
		var p goPackage
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if p.Error != nil {
			t.Fatalf("%s: %s", p.ImportPath, p.Error.Err)
		}
		all[p.ImportPath] = p
		if strings.HasPrefix(p.ImportPath, module) {
			if len(p.CgoFiles) > 0 {
				t.Fatalf("%s uses cgo, which this test does not read", p.ImportPath)
			}
			mine = append(mine, p)
		}
	}
	fset := token.NewFileSet()
	imp := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		if all[path].Export == "" {
			return nil, fmt.Errorf("no export file of %s", path)
		}
		return os.Open(all[path].Export)
	})
	for _, p := range mine {
		src := source{path: strings.TrimPrefix(p.ImportPath, module), fset: fset,
			info: &types.Info{Uses: map[*ast.Ident]types.Object{}, Types: map[ast.Expr]types.TypeAndValue{}}}
		for _, name := range p.GoFiles {
			f, err := parser.ParseFile(fset, filepath.Join(p.Dir, name), nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			src.files = append(src.files, f)
		}
		conf := types.Config{Importer: imp}
		if src.pkg, err = conf.Check(p.ImportPath, fset, src.files, src.info); err != nil {
			t.Fatalf("%s: %v", p.ImportPath, err)
		}
		sources = append(sources, src)
	}
	readShapes(t)
	if len(sources) < 40 {
		t.Fatalf("only %d packages", len(sources))
	}
	return sources
}

// use is a function used in a place: called, or taken as a value.
type use struct{ in, of string }

// usesOf finds every use of a function that watched names, but in the
// simulator, which is no part of a console.
func usesOf(t *testing.T, watched func(fn *types.Func, full string) string) []use {
	t.Helper()
	var out []use
	for _, src := range readCode(t) {
		// The simulator and its packages (internal/sim/promsim) serve no
		// console route.
		if src.path == "internal/sim" || strings.HasPrefix(src.path, "internal/sim/") || src.path == "cmd/221b-sim" {
			continue
		}
		for _, f := range src.files {
			for _, d := range f.Decls {
				in := src.path + " " + declName(d)
				ast.Inspect(d, func(n ast.Node) bool {
					id, ok := n.(*ast.Ident)
					if !ok {
						return true
					}
					switch used := src.info.Uses[id].(type) {
					case *types.Func:
						if used.Pkg() != nil {
							// A generic one's is its origin.
							used = used.Origin()
							if of := watched(used, fullName(used)); of != "" {
								out = append(out, use{in, of})
							}
						}
					case *types.Var:
						if used.IsField() && used.Pkg() != nil && slices.Contains(fields, strings.TrimPrefix(used.Pkg().Path(), module)+"."+used.Name()) {
							if _, call := used.Type().Underlying().(*types.Signature); call {
								if of := watched(nil, "field "+strings.TrimPrefix(used.Pkg().Path(), module)+"."+used.Name()); of != "" {
									out = append(out, use{in, of})
								}
							}
						}
					}
					return true
				})
			}
		}
	}
	return out
}

func declName(d ast.Decl) string {
	fd, ok := d.(*ast.FuncDecl)
	if !ok {
		return "(package)"
	}
	if fd.Recv == nil {
		return fd.Name.Name
	}
	t := fd.Recv.List[0].Type
	if s, ok := t.(*ast.StarExpr); ok {
		t = s.X
	}
	if x, ok := t.(*ast.IndexExpr); ok {
		t = x.X
	}
	if id, ok := t.(*ast.Ident); ok {
		return id.Name + "." + fd.Name.Name
	}
	return fd.Name.Name
}

// fullName is a function's package, receiver and name.
func fullName(fn *types.Func) string {
	if recv := fn.Signature().Recv(); recv != nil {
		t := recv.Type()
		if p, ok := t.(*types.Pointer); ok {
			t = p.Elem()
		}
		name := "?"
		if n, ok := types.Unalias(t).(*types.Named); ok {
			name = n.Obj().Name()
		}
		return fn.Pkg().Path() + "." + name + "." + fn.Name()
	}
	return fn.Pkg().Path() + "." + fn.Name()
}

// doers are the functions of this module that write, connect, run
// something or make a card: a new call of one is a new way to start it.
var doers = []string{
	"internal/kube.Cluster.CreateNamespace", "internal/kube.Cluster.CreateSecret", "internal/kube.Cluster.UpdateSecret", "internal/kube.Cluster.ApplyMetricsRole",
	"internal/nodessh.Service.Dial", "internal/nodessh.Service.Exec", "internal/nodessh.Service.exec", "internal/nodessh.Service.connect", "internal/nodessh.Service.dial",
	"internal/nodessh.Service.ScanHost", "internal/nodessh.Service.readKey", "internal/nodessh.Service.shownKey", "internal/nodessh.Service.CheckKey",
	"internal/nodessh.Service.TrustHost", "internal/nodessh.Service.PairHost", "internal/nodessh.Service.CheckHost", "internal/nodessh.Service.RemoveHost",
	"internal/sessions.Manager.Start", "internal/sessions.NewKubeBackend",
	"internal/api.automationKube.RunLine",
	"internal/apps.Install", "internal/apps.Upgrade",
	"internal/automation.Engine.Start", "internal/automation.Engine.CollectFacts", "internal/automation.Engine.askFacts",
	"internal/watson.Exec", "internal/watson.runKubectl", "internal/watson.runHelm", "internal/watson.Service.Submit", "internal/watson.Service.SubmitSession",
	"internal/watson.Service.SubmitCard", "internal/watson.Service.RunLine", "internal/watson.Service.RunApproved", "internal/watson.Service.SetActionHooks", "internal/watson.Service.SetSessionHooks",
}

// fields are the functions kept in a struct's field that run what they are
// given, by their package and name: Watson's, for a command and a session.
var fields = []string{"internal/watson.Run", "internal/watson.StartSession"}

// shapes are the names and parameters of the methods among the doers: an
// interface with such a method is a way to call it.
var shapes = map[string]bool{}

// readShapes reads them, and that each doer is there: one renamed would
// be watched no more.
func readShapes(t *testing.T) {
	t.Helper()
	for _, name := range doers {
		pkg, rest, _ := strings.Cut(name[strings.LastIndex(name, "/")+1:], ".")
		i := slices.IndexFunc(sources, func(s source) bool { return s.path == "internal/"+pkg })
		if i < 0 {
			t.Fatalf("%s: no such package", name)
		}
		recv, method, ok := strings.Cut(rest, ".")
		obj := sources[i].pkg.Scope().Lookup(recv)
		if ok && obj != nil {
			found, _, _ := types.LookupFieldOrMethod(types.NewPointer(obj.Type()), true, sources[i].pkg, method)
			if fn, isFunc := found.(*types.Func); isFunc {
				if fn.Exported() {
					shapes[shape(fn)] = true
				}
				continue
			}
			obj = nil
		}
		if obj == nil {
			t.Fatalf("%s is not there any more: name what took its place in doers", name)
		}
	}
}

func shape(fn *types.Func) string {
	var b strings.Builder
	b.WriteString(fn.Name() + "(")
	for v := range fn.Signature().Params().Variables() {
		b.WriteString(types.TypeString(v.Type(), nil) + ",")
	}
	return b.String()
}

// watchedCall is what a use is of, when it writes to Kubernetes, opens an
// SSH connection, runs something in a pod, on a machine or here, or is of
// one of the doers; "" when it is none of them.
func watchedCall(fn *types.Func, full string) string {
	if fn == nil {
		return full
	}
	path, name := fn.Pkg().Path(), fn.Name()
	params := fn.Signature().Params()
	takesContext := params.Len() > 0 && params.At(0).Type().String() == "context.Context"
	starts := func(with ...string) bool {
		return slices.ContainsFunc(with, func(p string) bool { return strings.HasPrefix(name, p) })
	}
	from := func(prefixes ...string) bool {
		return slices.ContainsFunc(prefixes, func(p string) bool {
			return path == strings.TrimSuffix(p, "/") || strings.HasPrefix(path, p) && strings.HasSuffix(p, "/")
		})
	}
	watched := false
	switch {
	case from("k8s.io/client-go/kubernetes/typed/", "k8s.io/client-go/gentype", "k8s.io/client-go/dynamic", "k8s.io/client-go/metadata", "k8s.io/client-go/scale"):
		// All but the reads, whatever a release of client-go adds.
		watched = takesContext && !slices.Contains([]string{"Get", "List", "Watch", "GetScale"}, name) || name == "ProxyGet"
	case from("k8s.io/client-go/rest"):
		watched = slices.Contains([]string{"Post", "Put", "Patch", "Delete", "Verb", "NewRequest", "NewRESTClient"}, name) || starts("HTTPClientFor", "TransportFor", "TLSConfigFor", "RESTClientFor", "UnversionedRESTClientFor")
	case from("k8s.io/client-go/tools/remotecommand", "k8s.io/client-go/tools/portforward", "k8s.io/client-go/transport/", "k8s.io/client-go/tools/leaderelection/"):
		watched = starts("New", "Run", "Dial")
	case from("k8s.io/kubectl/"):
		watched = starts("New", "Run") || takesContext || strings.Contains(name, "Evict") || strings.Contains(name, "Delete") || slices.Contains([]string{"Patch", "Replace", "Create", "PatchOrReplace"}, name)
	case from("k8s.io/cli-runtime/pkg/resource"):
		watched = slices.Contains([]string{"NewHelper", "Create", "CreateWithOptions", "Delete", "DeleteWithOptions", "Patch", "Replace", "EvictPod"}, name)
	case from("helm.sh/helm/v4/pkg/action"):
		watched = starts("New", "Run")
	case from("helm.sh/helm/v4/pkg/kube", "helm.sh/helm/v4/pkg/storage/"):
		watched = slices.Contains([]string{"New", "Create", "Update", "Delete", "DeleteLabeled"}, name)
	case from("golang.org/x/crypto/ssh/"):
		watched = slices.Contains([]string{"Dial", "DialContext", "NewClientConn", "NewClient", "NewSession", "OpenChannel", "SendRequest", "Start", "Run", "Output", "CombinedOutput", "Shell", "RequestSubsystem"}, name)
	case path == "os/exec":
		watched = starts("Command")
	case path == "os":
		watched = name == "StartProcess"
	case path == "syscall", strings.HasPrefix(path, "golang.org/x/sys/"):
		watched = slices.Contains([]string{"Exec", "ForkExec", "StartProcess"}, name)
	case path == "plugin":
		watched = name == "Open"
	case path == "github.com/gorilla/websocket":
		watched = starts("Dial", "NewClient")
	case strings.HasPrefix(path, module):
		short := strings.TrimPrefix(full, module)
		if slices.Contains(doers, short) {
			return short
		}
		if recv := fn.Signature().Recv(); recv != nil && types.IsInterface(recv.Type()) {
			if shapes[shape(fn)] || slices.Contains([]string{"internal/sessions.Backend", "internal/sessions.Forwarder"}, strings.TrimSuffix(short, "."+name)) && !slices.Contains([]string{"Namespace", "Node", "Pod", "JobPod", "Can", "Logs", "Ports", "Close"}, name) {
				return short
			}
		}
		return ""
	}
	if !watched {
		return ""
	}
	return full
}

// routeNames are the names the code registers routes under, and where:
// the constant second argument of handle and data, and the Name of each
// Route in a service's table.
func routeNames(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, src := range readCode(t) {
		add := func(e ast.Expr) {
			if v := src.info.Types[e].Value; v != nil && v.Kind() == constant.String {
				p := src.fset.Position(e.Pos())
				out[constant.StringVal(v)] = fmt.Sprintf("%s:%d", filepath.Base(p.Filename), p.Line)
			}
		}
		for _, f := range src.files {
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CallExpr:
					if sel, ok := n.Fun.(*ast.SelectorExpr); ok && len(n.Args) >= 2 {
						if fn, ok := src.info.Uses[sel.Sel].(*types.Func); ok {
							if full := fullName(fn); full == module+"internal/api.Server.handle" || full == module+"internal/api.Server.data" {
								add(n.Args[1])
							}
						}
					}
				case *ast.CompositeLit:
					if named, ok := types.Unalias(src.info.Types[n].Type).(*types.Named); ok && named.Obj().Name() == "Route" && len(n.Elts) >= 2 {
						if st, ok := named.Underlying().(*types.Struct); ok && st.NumFields() == 3 && st.Field(0).Name() == "Pattern" {
							if kv, ok := n.Elts[1].(*ast.KeyValueExpr); ok {
								add(kv.Value)
							} else {
								add(n.Elts[1])
							}
						}
					}
				}
				return true
			})
		}
	}
	if len(out) < 200 {
		t.Fatalf("only %d route names", len(out))
	}
	return out
}
