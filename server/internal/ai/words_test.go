package ai

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/sherlock"
)

// vcpuRule is what every agent is told; it names the words not to say.
const vcpuRule = "Say vCPU, no plural, not CPU, cores or threads; quote as is."

// capacityWords are the words for processing capacity that 221B's own
// texts do not use: they say vCPU (owner-42). Lower-case cpu is
// Kubernetes' own name for it, and not looked for.
var capacityWords = regexp.MustCompile(`\b(CPUs?|[Tt]hreads?|[Cc]ores)\b`)

// No string the server writes (a message, an error, a log line, a tool's
// description, a flag's help, a rule's words) says CPU, threads or cores
// for processing capacity (owner-42). What is not capacity is listed with
// its reason.
func TestNoTextOfTheServerSaysCPU(t *testing.T) {
	allowed := map[string]string{
		"a JSON field or a Go name": "`json:",
		"a fact's name":             "cpu.cores",
		"the render's time limit":   "CPU time",
		"what agents are told":      vcpuRule,
		// A count of a process's threads, against the container's limit
		// of them, is not processing capacity (Phase 14 M3, decision 16;
		// the lead's ruling): the catalogue's check workload.threads, and
		// the words a person reads of it, threads of the process. The
		// exporter's own names, container_threads and
		// container_threads_max, match no word of the check.
		"the catalogue's check of a process's threads": "workload.threads",
		"what a person reads of that check":            "hreads of the process",
	}
	seen := 0
	for _, root := range []string{"../../internal", "../../cmd"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && (d.Name() == "testdata" || path == "../../internal/psa" || path == "../../internal/sim") {
				return filepath.SkipDir // golden copies, Kubernetes' own checks, and a stand-in cluster that speaks as Kubernetes
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			ast.Inspect(f, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				seen++
				s, err := strconv.Unquote(lit.Value)
				if err != nil {
					return true
				}
				// The unit of a finding on a count of a process's threads,
				// "0.2 threads an hour" (MX-46): these two words whole, in the
				// one file that names units, under the same ruling.
				// The unit of the detection option of least move of them, in
				// the one file that lists those options, the same way.
				if (s == "thread" || s == "threads") && (filepath.ToSlash(path) == "../../internal/stats/words.go" || filepath.ToSlash(path) == "../../internal/lestrade/detect_options.go") {
					return true
				}
				for _, a := range allowed {
					s = strings.ReplaceAll(s, a, "")
				}
				if w := capacityWords.FindString(s); w != "" {
					t.Errorf("%s says %q for processing capacity; say vCPU: %s", fset.Position(lit.Pos()), w, lit.Value)
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if seen < 10000 {
		t.Fatalf("read %d strings: the test no longer reads the server", seen)
	}
}

// Every agent, Sherlock in each of its forms included, is told to say
// vCPU (owner-42).
func TestEveryAgentSaysVCPU(t *testing.T) {
	texts := map[string]string{"Sherlock's compact form": CompactCore(), "Sherlock without agents": sherlock.BuiltIn(true, "Watson runs kubectl get.")}
	for _, a := range Catalog {
		texts[a.ID] = Core(a.ID, true)
	}
	for who, text := range texts {
		if n := strings.Count(text, vcpuRule); n != 1 {
			t.Errorf("%s is told to say vCPU %d times, want once", who, n)
		}
	}
}
