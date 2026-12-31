package api

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/watson"
)

// An application's values as the page sees them, and a release adopted
// as an application (asked November 17, 2026, after an upgrade with an
// adopted application's few values reset the rest of the release to the
// chart's defaults): the record's values start from the release's own,
// credentials go to the page masked as the Values tab shows them, and a
// masked value sent back keeps what it hid.

// viewOf is a record as the request sees it: its values, its parameters
// and its commands' with credentials masked, and whether it is the
// console's own release.
func (s *Server) viewOf(ctx context.Context, rec apps.Record) appView {
	v := appView{Record: rec, Self: s.opts.SelfRelease.Is(rec.Cluster, rec.Namespace, rec.Name)}
	v.Values, v.ValuesMasked = maskRecordValues(rec.Values, s.maskHelm(ctx))
	v.Params, _, v.ParamsMaskedAt = apps.MaskParamsAt(rec.Values, rec.Params, nil, s.showsHelm(ctx))
	v.Commands = slices.Clone(rec.Commands)
	for i, c := range rec.Commands {
		var at []string
		// A command with no parameters is one still, not the application's.
		_, v.Commands[i].Params, at = apps.MaskParamsAt(rec.Values, rec.Params, ofCommand(c), s.showsHelm(ctx))
		if len(at) > 0 && !forAI(ctx) {
			if v.CommandsMaskedAt == nil {
				v.CommandsMaskedAt = map[string][]string{}
			}
			v.CommandsMaskedAt[c.Name] = at
		}
	}
	if forAI(ctx) {
		v.ParamsMaskedAt = nil
	}
	if len(v.ValuesMasked) > 0 && !forAI(ctx) {
		if masked, err := apps.Values(v.Values, nil); err == nil {
			v.MaskedAt = kube.MaskedPlaces(masked)
		}
	}
	return v
}

// ofCommand are a saved command's parameters, never nil, which stands for
// the application's own.
func ofCommand(c apps.Command) []string {
	if c.Params == nil {
		return []string{}
	}
	return c.Params
}

// maskRecordValues masks the credentials in a values file as the
// release's Values tab does (P2-07), with mask, and names the keys it
// masked. A file in which kube.MaskValues masks nothing is sent as it was
// typed, comments and all. Any other goes without its comments, also when
// mask shows all of it: one may say a password (owner-52).
func maskRecordValues(text string, mask func(v any, path string, masked *[]string) any) (string, []string) {
	if strings.TrimSpace(text) == "" {
		return text, nil
	}
	vals, err := apps.Values(text, nil)
	if err != nil {
		return text, nil
	}
	var before, masked []string
	if kube.MaskValues(vals, "", &before); len(before) == 0 {
		return text, nil
	}
	out, _ := mask(vals, "", &masked).(map[string]any)
	return apps.ValuesYAML(out), masked
}

// settingsCheckFor is how long a save's checks may go on before the next
// saved command's begins. Tests change it.
var settingsCheckFor = 20 * time.Second

// changeSettings puts what was sent in the place of an application's
// values and parameters, nil for what was not, with what each masked
// placeholder hid put back. It is an error when something kept without
// being shown would no longer be masked as it was: in them, or with the
// parameters of one of its commands (check-27).
//
// Each command is a check of its own, which takes seconds for values of
// about 1 MB with thousands of credentials: past settingsCheckFor the save
// is refused, so that one cannot keep a vCPU busy for minutes (check-31).
func changeSettings(rec *apps.Record, values *string, params []string) error {
	began := time.Now()
	next, err := apps.Saved(rec.Values, rec.Params, nil).Change(values, params, nil)
	if err != nil {
		return err
	}
	for i, c := range rec.Commands {
		if time.Since(began) > settingsCheckFor {
			return fmt.Errorf("the values take too long to check for hidden credentials with each of the application's %d saved commands (%d were checked in %s): keep fewer commands, or move part of the values to a values file in the source", len(rec.Commands), i, settingsCheckFor)
		}
		if _, err := apps.Saved(rec.Values, rec.Params, c.Params).Change(values, params, nil); err != nil {
			return fmt.Errorf("with the command %s, %w", c.Name, err)
		}
	}
	if values != nil {
		with := next.Params()
		if params == nil {
			with = nil
		}
		if _, err := apps.Values(next.Values(), with); err != nil {
			return err
		}
	}
	rec.Values = next.Values()
	if params != nil {
		rec.Params = next.Params()
	}
	return nil
}

// releaseValues reads, as the person, the user-supplied values of a
// release's newest revision (helm get values) and that revision; 0 when
// there is no release.
func (s *Server) releaseValues(ctx context.Context, c watson.Cluster, who watson.Who, ns, name string) (map[string]any, int, error) {
	if c.Config == nil {
		return nil, 0, nil
	}
	pc, err := clientsAs(c.Config, who.Person)
	if err != nil {
		return nil, 0, err
	}
	rels, err := pc.releases(ns, name)
	if err != nil || len(rels) == 0 {
		return nil, 0, err
	}
	return rels[0].Config, rels[0].Version, nil
}

// adoptedValues is the values file of an application made for a release
// that runs already, as if all of it was sent: the release's values,
// masked as agents see them, with whatever the person typed laid over
// them, theirs winning. The values that are not typed are kept as those
// of any other save are (changeSettings).
func adoptedValues(release map[string]any, typed string) (string, error) {
	over, err := apps.Values(typed, nil)
	if err != nil {
		return "", err
	}
	var paths []string
	masked, _ := kube.MaskValues(release, "", &paths).(map[string]any)
	return apps.ValuesYAML(apps.MergeValues(masked, over)), nil
}
