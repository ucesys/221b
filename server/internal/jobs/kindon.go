package jobs

import "context"

// KindOn says whether a job of a kind is on and covers a cluster (Phase 14
// M2, MX-21): for a kind whose work is a watch of its own, Lestrade, which
// is listed, turned on and off and given its clusters here, and asks this
// before each look at a cluster. False when the jobs cannot be read: a
// watch that cannot tell whether it is wanted looks at nothing.
func (s *Service) KindOn(ctx context.Context, kind, cluster string) bool {
	rec, err := s.loadJobs(ctx)
	if err != nil {
		s.quiet.Failed(s.o.Logger, "the jobs cannot be read", err)
		return false
	}
	for _, j := range s.jobsOf(rec) {
		if j.Kind == kind && j.On && j.Covers(cluster) {
			return true
		}
	}
	return false
}

// LanesOn are the lanes a kind's jobs run on a cluster (Phase 14 M3,
// decision 15): of each job of the kind that is on and covers the
// cluster, the lanes it ticks, every lane its kind offers when it ticks
// none; in the kind's order. None when no such job is on, or when the
// jobs cannot be read: a watch that cannot tell what is wanted runs
// nothing.
func (s *Service) LanesOn(ctx context.Context, kind, cluster string) []string {
	rec, err := s.loadJobs(ctx)
	if err != nil {
		s.quiet.Failed(s.o.Logger, "the jobs cannot be read", err)
		return nil
	}
	k, ok := s.o.Kinds.Kind(kind)
	if !ok {
		return nil
	}
	on := map[string]bool{}
	for _, j := range s.jobsOf(rec) {
		if j.Kind != kind || !j.On || !j.Covers(cluster) {
			continue
		}
		lanes := j.Lanes
		if len(lanes) == 0 {
			lanes = k.Lanes
		}
		for _, l := range lanes {
			on[l] = true
		}
	}
	var out []string
	for _, l := range k.Lanes {
		if on[l] {
			out = append(out, l)
		}
	}
	return out
}
