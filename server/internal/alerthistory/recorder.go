package alerthistory

import (
	"context"
	"io"
	"log/slog"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/views"
)

// Seen is what one look found of a cluster's alerts.
type Seen struct {
	Cluster string
	// Complete says the cluster had listed every kind its alerts are made
	// of when they were read. One that has not (at a start, a failover, a
	// connection that restarted) reads as having no alerts (kube#13), and
	// says nothing of the alerts in the history: none is ended or begun.
	// Nor does one whose connection is lost, of which the console only has
	// what it last saw (HM-19).
	Complete bool
	// Alerts are the alerts active now, as FromRow makes them.
	Alerts []Alert
}

// Options configure the Recorder.
type Options struct {
	Repo Repo
	// Read is every cluster's alerts, as this replica sees them.
	Read func(ctx context.Context) []Seen
	// Leads says whether this replica reads the clusters: only that one
	// looks. Nil is always.
	Leads func() bool
	// Days is how many days the history is kept (DaysOption).
	Days func(ctx context.Context) (int, error)
	// Every is how often the alerts are looked at: 30 s, as the alert jobs
	// do. SweepEvery is how often the history is swept: once a day.
	Every, SweepEvery time.Duration
	Now               func() time.Time
	Logger            *slog.Logger
}

// Recorder keeps the history of alerts. It looks at the clusters' alerts
// on the replica that reads them, whether or not an alert job is on (the
// alert jobs' watcher, jobs.Service.watchAlerts, looks only while one
// is), and it keeps nothing of its own in memory: what is open is in the
// history, so a restart or a failover to another replica goes on with the
// alerts there are, each in its row.
type Recorder struct {
	o           Options
	quiet       db.Quiet
	sweepFailed db.Quiet
}

// NewRecorder makes a Recorder.
func NewRecorder(o Options) *Recorder {
	if o.Every <= 0 {
		o.Every = 30 * time.Second
	}
	if o.SweepEvery <= 0 {
		o.SweepEvery = 24 * time.Hour
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Recorder{o: o}
}

// Run looks at the alerts every Every, and sweeps the history at once and
// every SweepEvery, until ctx ends. Every replica sweeps (behind db.Sweep,
// one at a time); only the one that reads the clusters looks.
func (r *Recorder) Run(ctx context.Context) {
	look := time.NewTicker(r.o.Every)
	defer look.Stop()
	sweep := time.NewTicker(r.o.SweepEvery)
	defer sweep.Stop()
	r.Sweep(ctx)
	for {
		r.Look(ctx)
		select {
		case <-ctx.Done():
			return
		case <-sweep.C:
			r.Sweep(ctx)
		case <-look.C:
		}
	}
}

// Look records what every cluster that is complete has now, on the
// replica that reads the clusters: an alert that appeared begins its row,
// one still there continues its row (more severe, its row says so), and
// one gone ends its row.
func (r *Recorder) Look(ctx context.Context) {
	if r.o.Leads != nil && !r.o.Leads() || r.o.Read == nil {
		return
	}
	failed := false
	for _, s := range r.o.Read(ctx) {
		if ctx.Err() != nil {
			return
		}
		if !s.Complete {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		err := r.o.Repo.Look(cctx, s.Cluster, r.o.Now(), func(open []Alert) Changes { return Compare(open, s.Alerts) })
		cancel()
		if err != nil {
			failed = true
			r.quiet.Failed(r.o.Logger, "the history of alerts cannot be written", err, "cluster", s.Cluster)
		}
	}
	if !failed {
		r.quiet.Worked(r.o.Logger, "the history of alerts is written again")
	}
}

// Compare is what a look changes: what is open in the history against
// what is active now.
func Compare(open, now []Alert) Changes {
	var c Changes
	kept := make([]bool, len(open))
	for _, a := range now {
		found := false
		for i, o := range open {
			if kept[i] || !sameObject(o, a) {
				continue
			}
			found, kept[i] = true, true
			if views.AlertRank(a.Severity) > views.AlertRank(o.Severity) {
				o.Severity, o.Reason, o.Message, o.FromPods = a.Severity, a.Reason, a.Message, a.FromPods
				c.Raise = append(c.Raise, o)
			}
			break
		}
		if !found {
			c.Begin = append(c.Begin, a)
		}
	}
	for i, o := range open {
		if !kept[i] {
			c.End = append(c.End, o.ID)
		}
	}
	return c
}

// Sweep deletes what is older than the option's days. When the option
// cannot be read nothing is deleted: a guess could delete what a
// SuperAdmin chose to keep.
func (r *Recorder) Sweep(ctx context.Context) {
	if r.o.Days == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	days, err := r.o.Days(ctx)
	if err != nil {
		r.sweepFailed.Failed(r.o.Logger, "the days of the history of alerts cannot be read; nothing is swept until they are", err)
		return
	}
	days = min(max(days, MinDays), MaxDays)
	now := r.o.Now()
	n, err := r.o.Repo.Sweep(ctx, now, now.Add(-time.Duration(days)*24*time.Hour))
	if err != nil {
		r.sweepFailed.Failed(r.o.Logger, "sweeping the history of alerts failed", err)
		return
	}
	r.sweepFailed.Worked(r.o.Logger, "the history of alerts is swept again")
	if n > 0 {
		r.o.Logger.Info("swept the history of alerts", "alerts", n, "days", days)
	}
}
