package options

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ucesys/221b/server/internal/db"
)

// View is Administration › Settings › All options (owner-41): every option
// of the console, in the sets they are saved in. No secret is an option,
// so none is in it.
type View struct {
	Sets []SetView `json:"sets"`
}

// SetView is a set of options, saved and reset together.
type SetView struct {
	ID    string `json:"id"`
	Group string `json:"group"`
	Name  string `json:"name"`
	// Page and Link are the options' own page; none for one that only All
	// options has.
	Page string `json:"page,omitempty"`
	Link string `json:"link,omitempty"`
	// Needs says what else is entered on that page, and Warn what a save
	// sets off: the page asks first.
	Needs   string       `json:"needs,omitempty"`
	Warn    string       `json:"warn,omitempty"`
	Options []OptionView `json:"options"`
}

// OptionView is an option as it stands.
type OptionView struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Kind        Kind            `json:"kind"`
	Value       json.RawMessage `json:"value"`
	Default     json.RawMessage `json:"default"`
	// Changed says the value is another than the default.
	Changed bool       `json:"changed"`
	Min     *float64   `json:"min,omitempty"`
	Max     *float64   `json:"max,omitempty"`
	Unit    string     `json:"unit,omitempty"`
	Choices []ChoiceOf `json:"choices,omitempty"`
	// Version is what a save is made over; 0 is no row.
	Version   int        `json:"version"`
	UpdatedBy string     `json:"updatedBy,omitempty"`
	UpdatedAt *time.Time `json:"updatedAt,omitempty"`
	// Problem says why the saved value is not used; the default is.
	Problem string `json:"problem,omitempty"`
}

// groupOrder is the order All options lists the groups in; another comes
// after them.
var groupOrder = []string{"general", "email", "watson", "notifications", "sherlock", "knowledge", "issues", "cases", "jobs", "backup", "ldap"}

// View is every option as it stands.
func (r *Registry) View(ctx context.Context) (View, error) {
	all := r.all()
	var ids []string
	for _, b := range all {
		ids = append(ids, b.g.ids()...)
	}
	var rows map[string]Row
	if err := r.d.Do(ctx, func(q db.Querier) (err error) {
		rows, err = loadRows(ctx, q, ids, false)
		return err
	}); err != nil {
		return View{}, err
	}
	out := View{Sets: []SetView{}}
	add := func(g *Group) {
		for _, s := range g.Sets {
			v := SetView{ID: s.ID, Group: g.Name, Name: s.Title(), Page: s.Page, Link: s.Link, Needs: s.Needs, Warn: s.Warn}
			for _, o := range s.Options {
				v.Options = append(v.Options, r.view(ctx, o, rows[o.ID]))
			}
			out.Sets = append(out.Sets, v)
		}
	}
	listed := map[string]bool{}
	for _, id := range groupOrder {
		for _, b := range all {
			if b.g.ID == id {
				listed[id] = true
				add(b.g)
			}
		}
	}
	for _, b := range all {
		if !listed[b.g.ID] {
			add(b.g)
		}
	}
	return out, nil
}

func (r *Registry) view(ctx context.Context, o Option, row Row) OptionView {
	value, _ := o.value(row)
	v := OptionView{ID: o.ID, Name: o.Name, Description: o.Description, Kind: o.Kind, Value: value, Default: o.DefaultValue(), Changed: !same(value, o.DefaultValue()),
		Unit: o.Unit, Choices: o.Choices, Version: row.Version, UpdatedBy: row.By}
	if o.Bounded {
		lo, hi := o.Min, o.Max
		v.Min, v.Max = &lo, &hi
	}
	if row.Version > 0 {
		at := row.At
		v.UpdatedAt = &at
	}
	if row.Value != nil {
		if err := o.Check(o.clean(row.Value)); err != nil {
			v.Problem = err.Error()
		}
	}
	if o.From != "" {
		r.mu.Lock()
		list := r.items[o.From]
		r.mu.Unlock()
		v.Choices = []ChoiceOf{}
		if list != nil {
			v.Choices = append(v.Choices, list(ctx)...)
		}
	}
	return v
}
