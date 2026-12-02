package options_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/backup"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/knowledge"
	"github.com/ucesys/221b/server/internal/mail"
	"github.com/ucesys/221b/server/internal/options"
	"github.com/ucesys/221b/server/internal/settings"
)

// moved are the groups whose options were in the documents of settings.
var moved = []*options.Group{settings.GeneralOptions, settings.SherlockOptions, settings.WatsonOptions, mail.OptionGroup, backup.OptionGroup,
	casework.OptionGroup, knowledge.OptionGroup, issues.OptionGroup, jobs.OptionGroup, cards.OptionGroup}

// absent is what a saved document that leaves an option out says, where
// it is not its default (the inventory of owner-40).
var absent = map[string]string{"backup.sse": `""`, "sherlock.daily_usd": "0", "sherlock.monthly_usd": "0", "issues.bump_p2_at": "0", "issues.bump_p1_at": "0"}

func asJSON(v any) string {
	if v == nil {
		return "-"
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// The step that copied the options looks for each where its service kept
// it, and knows every one: an option declared with another place, or not
// in the list, would lose its saved value.
func TestTheStepMovesEveryOption(t *testing.T) {
	var want []string
	for _, g := range moved {
		for _, o := range g.Options() {
			left := "-"
			if v, ok := absent[o.ID]; ok {
				left = v
			}
			want = append(want, strings.Join([]string{o.ID, g.Scope, g.Prefix + o.Path, asJSON(o.Unset), left}, "|"))
		}
	}
	sort.Strings(want)
	d := dbtest.Open(t)
	rows, err := d.Pool().Query(context.Background(), "SELECT option_id, scope, array_to_string(path, '.'), coalesce(unset::text, '-'), coalesce(left_out::text, '-') FROM moved_options()")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var c [5]string
		if err := rows.Scan(&c[0], &c[1], &c[2], &c[3], &c[4]); err != nil {
			t.Fatal(err)
		}
		got = append(got, strings.Join(c[:], "|"))
	}
	sort.Strings(got)
	if a, b := strings.Join(got, "\n"), strings.Join(want, "\n"); a != b {
		t.Errorf("the step moves\n%s\nthe services declare\n%s", a, b)
	}
}

// Every declaration is whole: an id, a name and what it does, a default
// it takes itself, and an id and a place of its own.
func TestEveryDeclarationIsWhole(t *testing.T) {
	ids, sets := map[string]bool{}, map[string]bool{}
	for _, g := range moved {
		paths := map[string]bool{}
		for _, s := range g.Sets {
			if s.ID == "" || sets[s.ID] || s.Title() == "" || len(s.Options) == 0 || s.Page == "" || !strings.HasPrefix(s.Link, "#/") {
				t.Errorf("the set %q of %s is not whole: %+v", s.ID, g.ID, s)
			}
			sets[s.ID] = true
			for _, o := range s.Options {
				if o.ID == "" || ids[o.ID] || o.Name == "" || o.Description == "" || o.Path == "" || paths[o.Path] {
					t.Errorf("the option %q is not whole, or not the only one of its id or place", o.ID)
				}
				ids[o.ID], paths[o.Path] = true, true
				if err := o.Check(o.DefaultValue()); err != nil {
					t.Errorf("%s refuses its own default, %s: %v", o.ID, o.DefaultValue(), err)
				}
				if strings.Contains(strings.ToLower(o.ID), "password") || strings.Contains(o.ID, "secret") || strings.Contains(o.ID, "token") || strings.Contains(o.ID, "webhook") {
					t.Errorf("%s reads like a secret, which no option is", o.ID)
				}
			}
		}
	}
	if s, _ := backup.OptionGroup.Set("backup.schedule"); s.Link != "#/aiops/jobs/"+jobs.KindBackup {
		t.Errorf("the backup schedule's own page is %s, which is not its job's", s.Link)
	}
	if len(ids) < 80 {
		t.Errorf("only %s options are declared", fmt.Sprint(len(ids)))
	}
}
