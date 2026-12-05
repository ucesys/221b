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
