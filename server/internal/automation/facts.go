package automation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// FactsKey holds what is known of each node (Auto-1, second step).
const FactsKey = "facts.json"

const (
	maxFactsBytes = 384 << 10
	maxFacts      = 60
	maxFactValue  = 200
	factsTimeout  = 45 * time.Second
)

// FactsScript is the one built-in script: read-only, it needs no approval,
// and always runs as nobody. It prints key=value lines, and whatever a
// node lacks it leaves out.
const FactsScript = `export PATH=/usr/sbin:/sbin:/usr/bin:/bin
one() { [ -n "$2" ] && printf '%s=%s\n' "$1" "$2"; return 0; }
if [ -r /etc/os-release ]; then . /etc/os-release; fi
one os.name "${PRETTY_NAME:-}"
one os.id "${ID:-}"
one os.version "${VERSION_ID:-}"
family=
case " ${ID:-} ${ID_LIKE:-} " in
*" debian "*|*" ubuntu "*) family=debian ;;
*" rhel "*|*" fedora "*|*" centos "*|*" rocky "*|*" almalinux "*) family=redhat ;;
*" suse "*|*" sles "*|*" opensuse "*) family=suse ;;
esac
one os.family "$family"
one os.kernel "$(uname -r)"
one os.arch "$(uname -m)"
for m in dnf yum apt-get zypper apk; do
  if command -v "$m" >/dev/null 2>&1; then one pkg.manager "$m"; break; fi
done
one cpu.cores "$(nproc 2>/dev/null)"
one cpu.model "$(sed -n 's/^model name[[:space:]]*: *//p' /proc/cpuinfo 2>/dev/null | head -1)"
one memory.bytes "$(awk '/^MemTotal:/ { printf "%.0f", $2 * 1024 }' /proc/meminfo 2>/dev/null)"
one uptime.seconds "$(awk '{ printf "%.0f", $1 }' /proc/uptime 2>/dev/null)"
one timezone "$(cat /etc/timezone 2>/dev/null || readlink /etc/localtime 2>/dev/null | sed 's|.*/zoneinfo/||')"
one net.hostname "$(hostname 2>/dev/null)"
one net.ips "$(hostname -I 2>/dev/null | tr ' ' ',' | sed 's/,*$//')"
one disk.root.percent "$(df -P / 2>/dev/null | awk 'NR==2 { gsub("%", "", $5); print $5 }')"
one disk.var.percent "$(df -P /var 2>/dev/null | awk 'NR==2 { gsub("%", "", $5); print $5 }')"
one disk.devices "$(lsblk -dn -o NAME,SIZE 2>/dev/null | awk '{ printf "%s%s %s", s, $1, $2; s="," }')"
if command -v getenforce >/dev/null 2>&1; then one security.selinux "$(getenforce 2>/dev/null)"; fi
if [ -r /sys/module/apparmor/parameters/enabled ]; then one security.apparmor "$(cat /sys/module/apparmor/parameters/enabled)"; fi
gpus=$(lspci 2>/dev/null | grep -Ei 'vga|3d controller' | grep -Ei 'nvidia|amd|advanced micro' | sed 's/^[^:]*: *//')
if [ -n "$gpus" ]; then
  one gpu.count "$(printf '%s\n' "$gpus" | wc -l | tr -d ' ')"
  one gpu.model "$(printf '%s\n' "$gpus" | head -1)"
fi
one nic.model "$(lspci 2>/dev/null | grep -i 'ethernet controller' | head -1 | sed 's/^[^:]*: *[^:]*: *//')"
one raid.controller "$(lspci 2>/dev/null | grep -i 'raid bus controller' | head -1 | sed 's/^[^:]*: *[^:]*: *//')"
for s in rke2-server rke2-agent k3s k3s-agent kubelet containerd docker sshd ssh chronyd; do
  if systemctl is-active --quiet "$s" 2>/dev/null; then up="${up:-}${up:+,}$s"; fi
done
one service.running "${up:-}"
if command -v openssl >/dev/null 2>&1; then one version.openssl "$(openssl version 2>/dev/null | awk '{ print $2 }')"; fi
if command -v java >/dev/null 2>&1; then one version.java "$(java -version 2>&1 | awk -F'"' 'NR==1 { print $2 }')"; fi
`

// FactKeys are the facts a script can declare.
var FactKeys = []string{
	"os.name", "os.id", "os.version", "os.family", "os.kernel", "os.arch", "pkg.manager", "cpu.cores", "cpu.model", "memory.bytes",
	"uptime.seconds", "timezone", "net.hostname", "net.ips", "disk.root.percent", "disk.var.percent", "disk.devices",
	"security.selinux", "security.apparmor", "gpu.count", "gpu.model", "nic.model", "raid.controller", "service.running",
	"version.openssl", "version.java",
}

// KnownFact says whether a script may declare a fact.
func KnownFact(k string) bool {
	for _, x := range FactKeys {
		if x == k {
			return true
		}
	}
	return false
}

// NodeFacts are what a node said when it was last read, and the read
// after that when it failed (owner-44).
type NodeFacts struct {
	Cluster string `json:"cluster"`
	Node    string `json:"node"`
	// At is when the facts were read; zero with none.
	At    time.Time         `json:"at,omitzero"`
	Facts map[string]string `json:"facts,omitempty"`
	// Error says why the last read failed, and FailedAt when: the facts
	// read before it are kept beside them. Both are empty once a read
	// works.
	Error    string    `json:"error,omitempty"`
	FailedAt time.Time `json:"failedAt,omitzero"`
}

// last is when the node was last asked, whether it answered or not.
func (f NodeFacts) last() time.Time {
	if f.FailedAt.After(f.At) {
		return f.FailedAt
	}
	return f.At
}

// with is what is kept of a node after another read of it, n (owner-44):
// one that worked replaces the facts, and one that failed leaves them,
// with why and when it failed beside them. Reads of one node may overlap
// (Refresh, a script's run, the job), and each is kept when its batch
// ends: one older than what is kept never takes its place.
func (f NodeFacts) with(n NodeFacts) NodeFacts {
	f.Cluster, f.Node = n.Cluster, n.Node
	if n.Error != "" {
		if !n.FailedAt.Before(f.last()) {
			f.Error, f.FailedAt = n.Error, n.FailedAt
		}
		return f
	}
	if n.At.Before(f.At) {
		return f
	}
	f.At, f.Facts = n.At, n.Facts
	if !f.FailedAt.After(n.At) {
		f.Error, f.FailedAt = "", time.Time{}
	}
	return f
}

var factLineRE = regexp.MustCompile(`^([a-z][a-z0-9.]*)=(.*)$`)

// ParseFacts reads the built-in script's output. Only known keys are kept,
// so what a node prints cannot fill the record or add names of its own.
func ParseFacts(out string) map[string]string {
	facts := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		m := factLineRE.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if m == nil || !KnownFact(m[1]) || len(facts) >= maxFacts {
			continue
		}
		v := strings.TrimSpace(m[2])
		if len(v) > maxFactValue {
			v = v[:maxFactValue]
		}
		if v != "" {
			facts[m[1]] = v
		}
	}
	return facts
}

// FactEnv is the environment name of a fact: os.family is FACT_OS_FAMILY.
func FactEnv(k string) string {
	return "FACT_" + strings.ToUpper(strings.ReplaceAll(k, ".", "_"))
}

func factKey(cluster, node string) string { return cluster + "/" + node }

// Facts lists a cluster's nodes' facts, by node name.
func (st *Store) Facts(ctx context.Context, cluster string) ([]NodeFacts, error) {
	rec := map[string]NodeFacts{}
	if _, err := st.load(ctx, FactsKey, &rec); err != nil {
		return nil, err
	}
	out := []NodeFacts{}
	for _, f := range rec {
		if f.Cluster == cluster {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Node < out[j].Node })
	return out, nil
}

// saveFacts keeps what nodes said, or that they did not answer, and
// returns what is kept of each: after a read that failed, the facts read
// before. When the record is full, the oldest go.
func (st *Store) saveFacts(ctx context.Context, list []NodeFacts) ([]NodeFacts, error) {
	rows := st.inRows(FactsKey)
	kept := make([]NodeFacts, len(list))
	err := change(ctx, st, FactsKey, maxFactsBytes, func(rec *map[string]NodeFacts) error {
		if *rec == nil {
			*rec = map[string]NodeFacts{}
		}
		for i, f := range list {
			k := factKey(f.Cluster, f.Node)
			kept[i] = (*rec)[k].with(f)
			(*rec)[k] = kept[i]
		}
		// A ConfigMap's limit: rows of host_facts are kept, one a node.
		for size := approximate(*rec); !rows && size > maxFactsBytes*9/10 && len(*rec) > 1; size = approximate(*rec) {
			oldest := ""
			for k, f := range *rec {
				if oldest == "" || f.last().Before((*rec)[oldest].last()) {
					oldest = k
				}
			}
			delete(*rec, oldest)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return kept, nil
}

func approximate(m map[string]NodeFacts) int {
	n := 0
	for _, f := range m {
		n += len(f.Node) + len(f.Cluster) + len(f.Error) + 120
		for k, v := range f.Facts {
			n += len(k) + len(v) + 6
		}
	}
	return n
}

// asked is one node's answer to the built-in script.
func (e *Engine) askFacts(ctx context.Context, cluster, node, keyID string) NodeFacts {
	ctx, cancel := context.WithTimeout(ctx, factsTimeout)
	defer cancel()
	var out strings.Builder
	exit, err := e.opts.Exec.Exec(ctx, cluster, node, keyID, "sh -s", true, strings.NewReader(FactsScript), limited{&out, 16 << 10})
	f, now := NodeFacts{Cluster: cluster, Node: node}, e.opts.Now().UTC()
	switch {
	case err != nil:
		f.Error = err.Error()
	case exit != 0:
		f.Error = fmt.Sprintf("the facts script exited with %d", exit)
	default:
		f.Facts = ParseFacts(out.String())
		if len(f.Facts) == 0 {
			f.Facts, f.Error = nil, "the node said nothing"
		}
	}
	if f.Error != "" {
		f.FailedAt = now
	} else {
		f.At = now
	}
	return f
}

// limited drops what passes n bytes.
type limited struct {
	w io.Writer
	n int
}

func (l limited) Write(p []byte) (int, error) {
	if b, ok := l.w.(*strings.Builder); ok && b.Len() >= l.n {
		return len(p), nil
	}
	return l.w.Write(p)
}

// CollectFacts asks each node and keeps the answers. A node that did not
// answer keeps the facts it gave before, with why and when it failed
// beside them (owner-44). It returns what is kept of each node: Error is
// set on those that did not answer now. However many nodes there are, so
// many are asked at once, with those of other callers (owner-51).
func (e *Engine) CollectFacts(ctx context.Context, cluster string, nodes []string, who Who) ([]NodeFacts, error) {
	if len(nodes) == 0 {
		return nil, fmt.Errorf("%w: no paired node to ask", ErrInvalid)
	}
	keyID := fmt.Sprintf("%s via 221B automation facts", whoName(who))
	out := make([]NodeFacts, len(nodes))
	limit := e.factsParallel()
	var wg sync.WaitGroup
	for i, node := range nodes {
		if err := e.reads.enter(ctx, limit); err != nil {
			// Cancelled: it was not asked.
			out[i] = NodeFacts{Cluster: cluster, Node: node, Error: err.Error(), FailedAt: e.opts.Now().UTC()}
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer e.reads.leave()
			out[i] = e.askFacts(ctx, cluster, node, keyID)
		}()
	}
	wg.Wait()
	// A request cancelled (the page closed, the console stopping) says
	// nothing of the nodes: what was kept of them stays.
	keep := out
	if ctx.Err() != nil {
		keep = nil
		for _, f := range out {
			if f.Error == "" {
				keep = append(keep, f)
			}
		}
	}
	if len(keep) == 0 {
		return out, ctx.Err()
	}
	kept, err := e.opts.Store.saveFacts(context.WithoutCancel(ctx), keep)
	if err != nil {
		return out, errors.Join(errors.New("the facts could not be kept"), err)
	}
	// A cancelled request's answers are not all kept: those are as read.
	by := make(map[string]NodeFacts, len(kept))
	for _, f := range kept {
		by[f.Node] = f
	}
	for i, f := range out {
		if k, ok := by[f.Node]; ok {
			// How this read went, whatever a read beside it kept since.
			k.Error, k.FailedAt = f.Error, f.FailedAt
			out[i] = k
		}
	}
	return out, nil
}

func whoName(w Who) string {
	switch {
	case w.User != "":
		return w.User
	case w.Name != "":
		return w.Name
	}
	return "console"
}
