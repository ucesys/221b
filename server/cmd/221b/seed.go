package main

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/kv"
)

// --- The sample cases (-seed-sample-cases), for development and the browser tests ---
//
// Until 0.14.0 the simulator started the console's ConfigMaps of before
// with sample cases, and the console's one-time copy brought them into the
// database. There is no copy now (DB-100), so a console given
// -seed-sample-cases writes them itself, through the same backends the
// services read, into a database that holds none of them: the documents
// the database holds nothing of, and the cases when it holds no case. The
// chart never sets the flag.

// sample is the sample, made once; nil without -seed-sample-cases.
func (w *wiring) sample() *casework.Seed {
	if !w.cfg.SeedSampleCases {
		return nil
	}
	w.seedOnce.Do(func() {
		seed, err := casework.MakeSeed(time.Now())
		if err != nil {
			w.dbLog().Warn("the sample cases could not be made", "err", err)
			return
		}
		w.seed = &seed
	})
	return w.seed
}

// seedDocs writes each document of docs where b holds nothing of it.
func (w *wiring) seedDocs(ctx context.Context, b kv.Backend, docs map[string]string) {
	keys := make([]string, 0, len(docs))
	for key := range docs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	kept, _ := b.(*kv.Keyed)
	for _, key := range keys {
		if kept != nil && kept.Keys[key] == nil {
			// A key of before that the database keeps nowhere.
			continue
		}
		_, version, err := b.LoadKey(ctx, key)
		if !errors.Is(err, kv.ErrNotFound) {
			continue
		}
		if _, err := b.SaveKey(ctx, key, []byte(docs[key]), version); err != nil {
			w.dbLog().Warn("a document of the sample cases is not written", "key", key, "err", err)
		}
	}
}

// seedIssues writes the sample's documents of the issue service, then its
// cases, each case's record first.
func (w *wiring) seedIssues(ctx context.Context, b kv.Backend, cases kv.Objects) {
	seed := w.sample()
	if seed == nil {
		return
	}
	w.seedDocs(ctx, b, seed.Issues)
	if names, err := cases.List(ctx); err != nil || len(names) > 0 {
		return
	}
	numbers := make([]string, 0, len(seed.Cases))
	for n := range seed.Cases {
		numbers = append(numbers, n)
	}
	sort.Strings(numbers)
	for _, n := range numbers {
		keys := seed.Cases[n]
		order := []string{issues.CaseKey}
		for key := range keys {
			if key != issues.CaseKey {
				order = append(order, key)
			}
		}
		sort.Strings(order[1:])
		version := ""
		for _, key := range order {
			v, ok := keys[key]
			if !ok {
				continue
			}
			next, err := cases.Save(ctx, n, key, []byte(v), version)
			if err != nil {
				w.dbLog().Warn("a sample case is not written", "case", n, "key", key, "err", err)
				break
			}
			version = next
		}
	}
	w.dbLog().Info("wrote the sample cases into the database (-seed-sample-cases)", "cases", len(numbers))
}

// seedCasework writes the sample's documents of the case work.
func (w *wiring) seedCasework(ctx context.Context, b kv.Backend) {
	if seed := w.sample(); seed != nil {
		w.seedDocs(ctx, b, seed.Casework)
	}
}

// seedRuns writes the sample's runs of the jobs.
func (w *wiring) seedRuns(ctx context.Context, b kv.Backend) {
	if seed := w.sample(); seed != nil {
		w.seedDocs(ctx, b, seed.Runs)
	}
}
