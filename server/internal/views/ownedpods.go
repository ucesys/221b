package views

import (
	"regexp"
	"strings"
)

// The ends that controllers give the names of the pods and claims they make.
var (
	endRandom  = regexp.MustCompile(`^[bcdf-hj-np-tv-z2-9]{5}$`)
	endReplica = regexp.MustCompile(`^[bcdf-hj-np-tv-z2-9]{5,10}-[bcdf-hj-np-tv-z2-9]{5}$`)
	endJob     = regexp.MustCompile(`^\d{6,}-[bcdf-hj-np-tv-z2-9]{5}$`)
	endOrdinal = regexp.MustCompile(`^\d+$`)
)

// MadeBy says whether a pod of this name, which may be gone, is one that
// the workload made, by the name the workload's controller gives its pods.
func MadeBy(kind, workload, pod string) bool {
	end, ok := strings.CutPrefix(pod, workload+"-")
	if !ok {
		return false
	}
	switch kind {
	case "Deployment":
		return endReplica.MatchString(end)
	case "StatefulSet":
		return endOrdinal.MatchString(end)
	case "DaemonSet", "ReplicaSet", "Job", "ReplicationController":
		return endRandom.MatchString(end)
	case "CronJob":
		return endJob.MatchString(end)
	}
	return false
}

// ClaimOf says whether a claim of this name is one that a StatefulSet made
// for a pod of its own: "data-<name>-0".
func ClaimOf(set, claim string) bool {
	i := strings.LastIndex(claim, "-"+set+"-")
	return i > 0 && endOrdinal.MatchString(claim[i+len(set)+2:])
}

// ReleaseMakes lists what the running revision of a release creates in its
// namespace, as "Kind/name".
func ReleaseMakes(src Source, namespace, name string) []string {
	revs := releaseRevisions(src, namespace, name)
	if len(revs) == 0 {
		return nil
	}
	var out []string
	for _, r := range revs[0].Resources {
		if r.Namespace == "" || r.Namespace == namespace {
			out = append(out, r.Kind+"/"+r.Name)
		}
	}
	return out
}

// SystemNamespace says whether a namespace is the cluster's own rather
// than somebody's.
func SystemNamespace(name string) bool { return systemNamespace(name) }
