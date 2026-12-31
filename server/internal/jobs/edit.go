package jobs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/schedule"
)

// Change is a change to a job: each field given is set, the others stay.
type Change struct {
	Name *string `json:"name,omitempty"`
	// Task is the job's own instructions to its agent; "" goes back to
	// its kind's built-in ones (JR-06).
	Task *string `json:"task,omitempty"`
	When *When   `json:"when,omitempty"`
	// Clusters, empty, is every cluster.
	Clusters    *[]string `json:"clusters,omitempty"`
	Budget      *Budget   `json:"budget,omitempty"`
	On          *bool     `json:"on,omitempty"`
	SkipOverlap *bool     `json:"skipOverlap,omitempty"`
	CatchUp     *bool     `json:"catchUp,omitempty"`
	// MinPriority is the lowest priority a finding opens a case at, 0 to
	// 4 (CF-33).
	MinPriority *int `json:"minPriority,omitempty"`
	// Lanes are the lanes it runs, of those its kind offers (Kind.Lanes;
	// Phase 14 M3, decision 15); empty, or every one, is every lane.
	Lanes *[]string `json:"lanes,omitempty"`
	// Mode is pilot or live, for a kind with modes (Kind.Modes); Second the
	// second opinion asked in a pilot, for a kind that takes one, with an
	// empty provider for none (after M3).
	Mode   *string        `json:"mode,omitempty"`
	Second *SecondOpinion `json:"second,omitempty"`
}

// MaxTask bounds a job's own instructions, in characters (JR-06).
const MaxTask = 8000

// maxBudget bounds a job's budget: a typo of an extra zero or two should
// not reach the agents' total limits unnoticed.
const maxBudget = 10000

// check checks a job against its kind.
func (s *Service) check(j Job, k Kind) error {
	w := j.When
	if w.Schedule != nil {
		if !k.Schedulable {
			return fmt.Errorf("%w: %s does not run on a schedule", ErrInvalid, k.Label)
		}
		if err := w.Schedule.Validate(); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
	}
	if w.Event != "" && !slices.Contains(k.Events, w.Event) {
		return fmt.Errorf("%w: %s does not start on %q", ErrInvalid, k.Label, w.Event)
	}
	if w.Event == EventAlert {
		if w.Severity == "" {
			w.Severity = DefaultSeverity
		}
		if w.Severity != SeverityWarning && w.Severity != SeverityError {
			return fmt.Errorf("%w: an alert job takes warning and above, or errors only", ErrInvalid)
		}
	}
	if w.Schedule == nil && w.Event == "" && j.On {
		return fmt.Errorf("%w: say what starts the job: a schedule or an event", ErrInvalid)
	}
	for _, v := range []float64{j.Budget.RunUSD, j.Budget.DayUSD} {
		if v < 0 || v > maxBudget {
			return fmt.Errorf("%w: a budget is from $0 (none of its own) to $%d", ErrInvalid, maxBudget)
		}
	}
	if s.o.Clusters != nil {
		known := map[string]bool{}
		for _, c := range s.o.Clusters() {
			known[c.ID] = true
		}
		for _, c := range j.Clusters {
			if !known[c] {
				return fmt.Errorf("%w: there is no cluster %q", ErrInvalid, c)
			}
		}
	}
	if len(j.Name) > 80 {
		return fmt.Errorf("%w: keep the name under 80 characters", ErrInvalid)
	}
	if p := j.Lowest(); p < 0 || p > 4 {
		return fmt.Errorf("%w: the lowest priority a finding opens a case at is P0 to P4", ErrInvalid)
	}
	if j.Task != "" && k.Task == "" {
		return fmt.Errorf("%w: %s sends its agent no instructions to change", ErrInvalid, k.Label)
	}
	if n := utf8.RuneCountInString(j.Task); n > MaxTask {
		return fmt.Errorf("%w: keep the instructions under %d characters (they are %d)", ErrInvalid, MaxTask, n)
	}
	if j.Mode != "" && !k.Modes {
		return fmt.Errorf("%w: %s has no mode to choose", ErrInvalid, k.Label)
	}
	if j.Mode != "" && j.Mode != ModePilot && j.Mode != ModeLive {
		return fmt.Errorf("%w: a job's mode is pilot or live, not %q", ErrInvalid, j.Mode)
	}
	// A second opinion is checked against the providers when it is set
	// (Update): one whose provider went since is said on the run.
	if j.Second != nil && !k.SecondOpinion {
		return fmt.Errorf("%w: %s asks no second opinion", ErrInvalid, k.Label)
	}
	for _, l := range j.Lanes {
		if !slices.Contains(k.Lanes, l) {
			if len(k.Lanes) == 0 {
				return fmt.Errorf("%w: %s has no lanes to choose", ErrInvalid, k.Label)
			}
			return fmt.Errorf("%w: %s runs the lanes %s; %q is none of them", ErrInvalid, k.Label, strings.Join(k.Lanes, ", "), l)
		}
	}
	return nil
}

// checkSecond says whether a second opinion names a provider that can
// answer and one of the models it offers, as the agents say them; with
// agents that say none, any provider and model is taken.
func (s *Service) checkSecond(o SecondOpinion) error {
	if o.Provider == "" || o.Model == "" {
		return fmt.Errorf("%w: a second opinion names a provider and one of its models", ErrInvalid)
	}
	mc, ok := s.agents().(ModelChooser)
	if !ok {
		return nil
	}
	for _, c := range mc.ModelChoices(context.Background()) {
		if c.Provider == o.Provider {
			if slices.Contains(c.Models, o.Model) {
				return nil
			}
			return fmt.Errorf("%w: %s does not offer %s to the agents", ErrInvalid, c.ProviderName, o.Model)
		}
	}
	return fmt.Errorf("%w: there is no provider %q that can answer now", ErrInvalid, o.Provider)
}

// lanesOf are the lanes a change keeps: each once, in the kind's order;
// none when it names every lane its kind offers, which is what none
// means.
func lanesOf(k Kind, given []string) []string {
	var out []string
	for _, l := range k.Lanes {
		if slices.Contains(given, l) {
			out = append(out, l)
		}
	}
	for _, l := range given {
		if l = strings.TrimSpace(l); l != "" && !slices.Contains(out, l) && !slices.Contains(k.Lanes, l) {
			out = append(out, l) // refused by check, with its name
		}
	}
	if len(out) == len(k.Lanes) && slices.Equal(out, k.Lanes) {
		return nil
	}
	return out
}

// Update changes a job and returns it; the audit record has its old and
// new values (JB-03). Turning a job on, or changing its schedule, counts
// its schedule from now.
func (s *Service) Update(ctx context.Context, id string, c Change, by Person) (View, error) {
	var before, after Job
	var kind Kind
	err := s.updateJobs(ctx, func(rec *jobsRecord) error {
		j, k, ok := s.job(*rec, id)
		if !ok {
			return fmt.Errorf("%w: there is no job %q", ErrNotFound, id)
		}
		kind, before = k, j
		if k.External != nil {
			if c.When != nil && k.External.SetSchedule == nil || c.Clusters != nil || c.Budget != nil || c.Name != nil || c.Task != nil || c.MinPriority != nil || c.Lanes != nil || c.Mode != nil || c.Second != nil {
				what := "run or paused"
				if k.External.SetSchedule != nil {
					what = "run, paused or given its schedule"
				}
				return fmt.Errorf("%w: %s is set in %s; here it can only be %s", ErrInvalid, k.Label, k.External.Where, what)
			}
			if c.When != nil && (c.When.Schedule == nil || c.When.Event != "") {
				return fmt.Errorf("%w: %s runs on a schedule only; pause it to stop it", ErrInvalid, k.Label)
			}
			return errUnchanged
		}
		// Any job takes a name of its own and instructions of its own
		// (JR-06); the kind's label and built-in instructions are what an
		// empty one, or one the same as them, stands for.
		if c.Name != nil {
			if j.Name = strings.TrimSpace(*c.Name); j.Name == k.Label && !j.Added {
				j.Name = ""
			}
		}
		if c.Task != nil {
			if j.Task = strings.TrimSpace(strings.ReplaceAll(*c.Task, "\r\n", "\n")); j.Task == strings.TrimSpace(k.Task) {
				j.Task = ""
			}
		}
		if c.When != nil {
			w := *c.When
			if w.Schedule != nil {
				sp := *w.Schedule
				sp.Kind, sp.Cron = strings.TrimSpace(sp.Kind), strings.TrimSpace(sp.Cron)
				if sp.TimeZone = strings.TrimSpace(sp.TimeZone); sp.TimeZone == "" {
					sp.TimeZone = s.o.TimeZone
				}
				w.Schedule = &sp
			}
			if w.Event == EventAlert && w.Severity == "" {
				w.Severity = DefaultSeverity
			}
			if w.Event != EventAlert {
				w.Severity = ""
			}
			j.When = w
		}
		if c.Clusters != nil {
			var cl []string
			for _, x := range *c.Clusters {
				if x = strings.TrimSpace(x); x != "" && !slices.Contains(cl, x) {
					cl = append(cl, x)
				}
			}
			j.Clusters = cl
		}
		if c.Budget != nil {
			j.Budget = Budget{RunUSD: round(c.Budget.RunUSD), DayUSD: round(c.Budget.DayUSD)}
		}
		if c.SkipOverlap != nil {
			j.SkipOverlap = *c.SkipOverlap
		}
		if c.CatchUp != nil {
			j.CatchUp = *c.CatchUp
		}
		if c.On != nil {
			j.On = *c.On
		}
		if c.MinPriority != nil {
			p := *c.MinPriority
			j.MinPriority = &p
		}
		if c.Lanes != nil {
			if len(*c.Lanes) == 0 && len(k.Lanes) > 0 {
				return fmt.Errorf("%w: tick one lane at least, or turn %s off", ErrInvalid, k.Label)
			}
			j.Lanes = lanesOf(k, *c.Lanes)
		}
		if c.Mode != nil {
			// The first mode is kept as none: a job never set live is a
			// pilot.
			if j.Mode = strings.TrimSpace(*c.Mode); j.Mode == ModePilot && k.Modes {
				j.Mode = ""
			}
		}
		if c.Second != nil {
			if second := *c.Second; strings.TrimSpace(second.Provider) == "" {
				j.Second = nil
			} else {
				second.Provider, second.Model = strings.TrimSpace(second.Provider), strings.TrimSpace(second.Model)
				if !(j.Second != nil && *j.Second == second) {
					if err := s.checkSecond(second); err != nil {
						return err
					}
				}
				j.Second = &second
			}
		}
		// Checked here, on the job as it is kept: a change that leaves it
		// as it was (the page sends every field) is anyone's.
		if err := k.mayChange(before, j, by); err != nil {
			return err
		}
		if err := s.check(j, k); err != nil {
			return err
		}
		now := s.o.Now().UTC()
		if j.On && (!before.On || fmt.Sprint(j.When.Schedule) != fmt.Sprint(before.When.Schedule)) {
			j.Since = now
		}
		j.SetBy, j.SetAt = by.Label(), now
		if rec.Jobs == nil {
			rec.Jobs = map[string]Job{}
		}
		rec.Jobs[j.ID] = j
		after = j
		return nil
	})
	if err != nil {
		return View{}, s.denied(ActionJob, id, kind, by, err)
	}
	if kind.External != nil {
		if c.When != nil {
			if err := s.externalSchedule(ctx, id, kind, *c.When.Schedule, by); err != nil {
				return View{}, err
			}
		}
		if c.On != nil {
			if err := kind.External.SetOn(ctx, *c.On, by); err != nil {
				return View{}, fmt.Errorf("%w: %v", ErrInvalid, err)
			}
			s.record(audit.Event{Action: ActionJob, Who: who(by), Target: id, From: by.From, Outcome: audit.OutcomeOK, Detail: fmt.Sprintf("%s %s (set in %s)", kind.Label, map[bool]string{true: "resumed", false: "paused"}[*c.On], kind.External.Where)})
		}
		return s.Get(ctx, id)
	}
	s.record(audit.Event{Action: ActionJob, Who: who(by), Target: id, From: by.From, Outcome: audit.OutcomeOK, Detail: s.describeChange(kind, before, after)})
	return s.Get(ctx, id)
}

// mayChange refuses the changes to a job that Kind.SuperAdmin leaves to
// SuperAdmins: what decides whether, when and on what it runs.
func (k Kind) mayChange(before, after Job, by Person) error {
	switch {
	case after.On && !before.On:
		return k.mayStart(by, "turns %s on")
	case !sameWhen(before.When, after.When),
		before.SkipOverlap != after.SkipOverlap, before.CatchUp != after.CatchUp:
		return k.mayStart(by, "sets when %s runs")
	case !slices.Equal(before.Clusters, after.Clusters):
		return k.mayStart(by, "sets the clusters %s covers")
	}
	return nil
}

// sameWhen says whether two triggers are one, as they are kept: an empty
// list of days and none are the same, and no text of one field reads as
// another's.
func sameWhen(a, b When) bool {
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(x, y)
}

// denied audits a change or a run refused for who asked (Kind.SuperAdmin),
// and returns err.
func (s *Service) denied(action, id string, k Kind, by Person, err error) error {
	if errors.Is(err, ErrDenied) {
		s.record(audit.Event{Action: action, Who: who(by), Target: id, From: by.From, Outcome: audit.OutcomeDenied, Detail: k.Label + ": " + err.Error()})
	}
	return err
}

// externalSchedule sets an external job's schedule where the job keeps
// it (owner-2: the backups' settings), checked first, and audits the
// change with its old and new words.
func (s *Service) externalSchedule(ctx context.Context, id string, k Kind, sp schedule.Spec, by Person) error {
	sp.Kind, sp.Cron, sp.TimeZone = strings.TrimSpace(sp.Kind), strings.TrimSpace(sp.Cron), strings.TrimSpace(sp.TimeZone)
	sc, err := schedule.Parse(sp)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	before := ""
	if st, err := k.External.State(ctx); err == nil {
		before = st.When
	}
	if err := k.External.SetSchedule(ctx, sp, by); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	s.record(audit.Event{Action: ActionJob, Who: who(by), Target: id, From: by.From, Outcome: audit.OutcomeOK,
		Detail: fmt.Sprintf("%s when %s → %s (kept in %s's settings)", k.Label, firstNonEmpty(before, "none"), sc.Describe(), k.External.Where)})
	return nil
}

func who(p Person) audit.Who { return audit.Who{Subject: p.Subject, Email: p.Email, Name: p.Name} }

// describeChange is a job's change in words, old → new (JB-03).
func (s *Service) describeChange(k Kind, a, b Job) string {
	var parts []string
	add := func(what, x, y string) {
		if x != y {
			parts = append(parts, fmt.Sprintf("%s %s → %s", what, x, y))
		}
	}
	state := func(on bool) string { return map[bool]string{true: "on", false: "paused"}[on] }
	add("state", state(a.On), state(b.On))
	add("when", describeWhen(a.When), describeWhen(b.When))
	clusters := func(l []string) string {
		if len(l) == 0 {
			return "all clusters"
		}
		return strings.Join(l, ", ")
	}
	add("clusters", clusters(a.Clusters), clusters(b.Clusters))
	money := func(v float64) string {
		if v == 0 {
			return "none"
		}
		return fmt.Sprintf("$%.2f", v)
	}
	add("budget per run", money(a.Budget.RunUSD), money(b.Budget.RunUSD))
	add("budget per day", money(a.Budget.DayUSD), money(b.Budget.DayUSD))
	add("skip while running", fmt.Sprint(a.SkipOverlap), fmt.Sprint(b.SkipOverlap))
	add("catch up after a restart", fmt.Sprint(a.CatchUp), fmt.Sprint(b.CatchUp))
	add("name", a.Name, b.Name)
	add("lowest priority", fmt.Sprintf("P%d", a.Lowest()), fmt.Sprintf("P%d", b.Lowest()))
	if len(k.Lanes) > 0 {
		lanes := func(l []string) string {
			if len(l) == 0 {
				return "every lane"
			}
			return strings.Join(l, ", ")
		}
		add("lanes", lanes(a.Lanes), lanes(b.Lanes))
	}
	if k.Modes {
		add("mode", a.ModeOf(k), b.ModeOf(k))
	}
	if k.SecondOpinion {
		second := func(o *SecondOpinion) string {
			if o == nil {
				return "none"
			}
			return o.Provider + "/" + o.Model
		}
		add("second opinion", second(a.Second), second(b.Second))
	}
	if a.Task != b.Task {
		parts = append(parts, fmt.Sprintf("instructions %s → %s", taskWords(a.Task), taskWords(b.Task)))
	}
	agent := k.AgentName
	if agent == "" {
		agent = "no agent"
	}
	head := fmt.Sprintf("%s (%s)", k.Label, agent)
	if len(parts) == 0 {
		return head + ": no change"
	}
	return head + ": " + strings.Join(parts, "; ")
}

// taskWords says which instructions a job has, for the audit log: its
// text is the job's settings, not the record's.
func taskWords(task string) string {
	if task == "" {
		return "built-in"
	}
	sum := sha256.Sum256([]byte(task))
	return fmt.Sprintf("its own (%d characters, %x)", utf8.RuneCountInString(task), sum[:4])
}

// Add adds a job of a kind beside its own, off, and returns it.
func (s *Service) Add(ctx context.Context, kindID string, by Person) (View, error) {
	k, ok := s.o.Kinds.Kind(kindID)
	if !ok {
		return View{}, fmt.Errorf("%w: there is no kind of job %q", ErrNotFound, kindID)
	}
	if k.External != nil {
		return View{}, fmt.Errorf("%w: %s is set in %s", ErrInvalid, k.Label, k.External.Where)
	}
	// One job on a schedule alone (Node facts): there is no event to name.
	if !k.AddMore() && len(k.Events) == 0 {
		return View{}, fmt.Errorf("%w: there is one %s job; set its schedule and clusters, or pause it", ErrInvalid, k.Label)
	}
	if !k.AddMore() {
		return View{}, fmt.Errorf("%w: %s runs once for each %s, by its own job; another would never run", ErrInvalid, k.Label, k.Events[0])
	}
	var j Job
	err := s.updateJobs(ctx, func(rec *jobsRecord) error {
		added := 0
		for _, x := range rec.Jobs {
			if x.Added {
				added++
			}
		}
		if added >= 40 {
			return fmt.Errorf("%w: at most 40 jobs may be added; remove one first", ErrInvalid)
		}
		rec.Next++
		j = s.defaultJob(k)
		j.ID, j.Added, j.Name = fmt.Sprintf("%s-%d", k.ID, rec.Next), true, fmt.Sprintf("%s %d", k.Label, rec.Next+1)
		j.SetBy, j.SetAt = by.Label(), s.o.Now().UTC()
		if rec.Jobs == nil {
			rec.Jobs = map[string]Job{}
		}
		rec.Jobs[j.ID] = j
		return nil
	})
	if err != nil {
		return View{}, err
	}
	s.record(audit.Event{Action: ActionJob, Who: who(by), Target: j.ID, From: by.From, Outcome: audit.OutcomeOK, Detail: fmt.Sprintf("job %s added (%s, %s), paused", j.ID, k.Label, describeWhen(j.When))})
	return s.Get(ctx, j.ID)
}

// Remove removes a job a person added; a kind's own stays.
func (s *Service) Remove(ctx context.Context, id string, by Person) error {
	var gone Job
	err := s.updateJobs(ctx, func(rec *jobsRecord) error {
		j, ok := rec.Jobs[id]
		if !ok || !j.Added {
			if _, _, own := s.job(*rec, id); own {
				return fmt.Errorf("%w: a kind's own job cannot be removed; pause it", ErrInvalid)
			}
			return fmt.Errorf("%w: there is no job %q", ErrNotFound, id)
		}
		gone = j
		delete(rec.Jobs, id)
		delete(rec.Handled, id)
		delete(rec.Spend, id)
		return nil
	})
	if err != nil {
		return err
	}
	s.record(audit.Event{Action: ActionJob, Who: who(by), Target: id, From: by.From, Outcome: audit.OutcomeOK, Detail: fmt.Sprintf("job %s removed (%s, %s)", id, gone.Kind, describeWhen(gone.When))})
	return nil
}

// RunNow starts a run of a job at once, as by, and returns it; the run
// goes on in the background.
func (s *Service) RunNow(ctx context.Context, id string, by Person) (RunBrief, error) {
	rec, err := s.loadJobs(ctx)
	if err != nil {
		return RunBrief{}, err
	}
	j, k, ok := s.job(rec, id)
	if !ok {
		return RunBrief{}, fmt.Errorf("%w: there is no job %q", ErrNotFound, id)
	}
	if k.External != nil {
		if err := k.External.RunNow(ctx, by); err != nil {
			return RunBrief{}, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		s.record(audit.Event{Action: ActionRun, Who: who(by), Target: id, From: by.From, Outcome: audit.OutcomeOK, Detail: fmt.Sprintf("%s started by hand (set in %s)", k.Label, k.External.Where)})
		return RunBrief{Job: id, Label: k.Label, Status: StatusRunning, Started: s.o.Now().UTC(), Trigger: Trigger{Kind: TriggerManual, What: "Run now", By: by.Label()}}, nil
	}
	if k.Run == nil || !k.Schedulable && !slices.Contains(k.Events, EventAlert) && !slices.Contains(k.Events, EventCompleted) {
		w := describeWhen(j.When)
		return RunBrief{}, fmt.Errorf("%w: %s cannot be run by hand; it runs %s", ErrInvalid, k.Label, strings.ToLower(w[:1])+w[1:])
	}
	if err := k.mayStart(by, "runs %s"); err != nil {
		return RunBrief{}, s.denied(ActionRun, id, k, by, err)
	}
	if err := s.agentReady(ctx, j, k); err != nil {
		return RunBrief{}, err
	}
	return s.start(ctx, j, k, Trigger{Kind: TriggerManual, What: "Run now by " + by.Label(), SetBy: j.SetBy, By: by.Label(), BySubject: by.Subject})
}

// RebuildNow starts a run that redoes everything, by hand (KN-29): a
// Wiki sync that gives Mycroft every item again, unchanged ones too.
// Only a kind that offers it; a paused job runs too, as with Run now.
func (s *Service) RebuildNow(ctx context.Context, id string, by Person) (RunBrief, error) {
	rec, err := s.loadJobs(ctx)
	if err != nil {
		return RunBrief{}, err
	}
	j, k, ok := s.job(rec, id)
	if !ok {
		return RunBrief{}, fmt.Errorf("%w: there is no job %q", ErrNotFound, id)
	}
	if !k.Rebuild || k.Run == nil {
		return RunBrief{}, fmt.Errorf("%w: %s has nothing to rebuild; use Run now", ErrInvalid, k.Label)
	}
	if err := k.mayStart(by, "runs %s"); err != nil {
		return RunBrief{}, s.denied(ActionRun, id, k, by, err)
	}
	// Rebuilding is giving the agent every item again: it must answer,
	// whatever the kind's runs do without it.
	if err := s.agentAnswers(ctx, j, k); err != nil {
		return RunBrief{}, err
	}
	return s.start(ctx, j, k, Trigger{Kind: TriggerManual, What: "Rebuild now by " + by.Label(), SetBy: j.SetBy, By: by.Label(), BySubject: by.Subject, Rebuild: true})
}

// Start starts a run of a job at once, by hand as by, saying what
// started it ("Source added by ann"), and returns it; the run goes on in
// the background. It runs a paused job too, as Run now does: a person
// asked for it (a knowledge source added or changed is read once at once,
// KN-28).
func (s *Service) Start(ctx context.Context, id, what string, by Person) (RunBrief, error) {
	rec, err := s.loadJobs(ctx)
	if err != nil {
		return RunBrief{}, err
	}
	j, k, ok := s.job(rec, id)
	if !ok {
		return RunBrief{}, fmt.Errorf("%w: there is no job %q", ErrNotFound, id)
	}
	if k.Run == nil || k.External != nil {
		return RunBrief{}, fmt.Errorf("%w: %s cannot be started here", ErrInvalid, k.Label)
	}
	if err := k.mayStart(by, "runs %s"); err != nil {
		return RunBrief{}, s.denied(ActionRun, id, k, by, err)
	}
	if err := s.agentReady(ctx, j, k); err != nil {
		return RunBrief{}, err
	}
	return s.start(ctx, j, k, Trigger{Kind: TriggerManual, What: what, SetBy: j.SetBy, By: by.Label(), BySubject: by.Subject})
}

// start runs a job by hand in the background, and returns the run once
// it is under way, or how it ended when it never started.
func (s *Service) start(ctx context.Context, j Job, k Kind, trig Trigger) (RunBrief, error) {
	started := make(chan Run, 1)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		_, _, _ = s.execute(s.base, j, k, trig, nil, false, started)
	}()
	select {
	case r := <-started:
		if r.Status == StatusRunning {
			return brief(r), nil
		}
		b := brief(r)
		switch r.Status {
		case StatusBudget:
			return b, fmt.Errorf("%w: %s", ErrBudget, r.Note)
		case StatusSkipped:
			return b, ErrRunning
		}
		return b, errors.New(r.Note)
	case <-ctx.Done():
		return RunBrief{}, ctx.Err()
	}
}

// SetOn pauses or resumes a job for the console, not a person: a
// knowledge source switched off pauses its Wiki sync job, and switched on
// resumes it (KN-28). why says it for the audit log ("source turned off
// by ann"). A job already so is left as it is.
func (s *Service) SetOn(ctx context.Context, id string, on bool, by Person, why string) error {
	var before, after Job
	var kind Kind
	changed := false
	err := s.updateJobs(ctx, func(rec *jobsRecord) error {
		j, k, ok := s.job(*rec, id)
		if !ok {
			return fmt.Errorf("%w: there is no job %q", ErrNotFound, id)
		}
		if k.External != nil {
			return fmt.Errorf("%w: %s is set in %s", ErrInvalid, k.Label, k.External.Where)
		}
		if changed = j.On != on; !changed {
			return errUnchanged
		}
		kind, before = k, j
		if on {
			if err := k.mayStart(by, "turns %s on"); err != nil {
				return err
			}
		}
		now := s.o.Now().UTC()
		if on && !j.On {
			j.Since = now
		}
		j.On = on
		j.SetBy, j.SetAt = by.Label(), now
		if rec.Jobs == nil {
			rec.Jobs = map[string]Job{}
		}
		rec.Jobs[id] = j
		after = j
		return nil
	})
	if err != nil || !changed {
		return s.denied(ActionJob, id, kind, by, err)
	}
	if before.On != after.On {
		s.record(audit.Event{Action: ActionJob, Who: who(by), Target: id, From: by.From, Outcome: audit.OutcomeOK, Detail: s.describeChange(kind, before, after) + " (" + why + ")"})
	}
	return nil
}

// Drop lets go of a job whose kind is gone: its settings, schedule state
// and day's spend; its runs are kept. A knowledge source removed drops
// its Wiki sync job, and the jobs of the kinds a release retired are
// dropped at start (KN-28). It says whether there was one to drop.
func (s *Service) Drop(ctx context.Context, id string, by Person, why string) (bool, error) {
	var gone Job
	found := false
	err := s.updateJobs(ctx, func(rec *jobsRecord) error {
		j, ok := rec.Jobs[id]
		_, handled := rec.Handled[id]
		_, spent := rec.Spend[id]
		if found = ok || handled || spent; !found {
			return errUnchanged
		}
		gone = j
		delete(rec.Jobs, id)
		delete(rec.Handled, id)
		delete(rec.Spend, id)
		return nil
	})
	if err != nil || !found {
		return false, err
	}
	kind := gone.Kind
	if kind == "" {
		kind = id
	}
	s.record(audit.Event{Action: ActionJob, Who: who(by), Target: id, From: by.From, Outcome: audit.OutcomeOK, Detail: fmt.Sprintf("job %s (%s) let go, its runs kept: %s", id, kind, why)})
	return true, nil
}

// Preview reads a schedule back as it is edited: in words, and its next
// three times, or what is wrong with it. With no time zone it is read in
// the zone it will run in: the jobs', or UTC for a job that keeps its
// schedule elsewhere (id; the backups: check-9).
func (s *Service) Preview(sp schedule.Spec, id string) (string, []string, error) {
	if strings.TrimSpace(sp.TimeZone) == "" {
		sp.TimeZone = s.o.TimeZone
		if k, ok := s.o.Kinds.Kind(id); ok && k.External != nil {
			sp.TimeZone = "UTC"
		}
	}
	sc, err := schedule.Parse(sp)
	if err != nil {
		return "", nil, err
	}
	var next []string
	at := s.o.Now()
	for i := 0; i < 3; i++ {
		if at = sc.Next(at); at.IsZero() {
			break
		}
		next = append(next, at.UTC().Format("2006-01-02T15:04:05Z"))
	}
	return sc.Describe(), next, nil
}
