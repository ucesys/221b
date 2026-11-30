package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/options"
	"github.com/ucesys/221b/server/internal/settings"
)

// The options of the shared settings as All options and a restore save
// them (owner-40, owner-41): through the settings' own edits, with the
// audit records of their pages.

// settingsEditor changes the shared settings as they are; *settings.Service
// is one.
type settingsEditor interface {
	Edit(ctx context.Context, edit func(*settings.Settings) error) (settings.State, error)
	EditSherlock(ctx context.Context, edit func(*settings.Sherlock) error) (settings.State, error)
	SetRules(r settings.Rules)
}

// useRules gives the shared settings the checks that depend on this
// console: every save of them is held to the same ones.
func (s *Server) useRules() {
	if set, ok := s.opts.Settings.(settingsEditor); ok {
		r := settings.Rules{ProviderLocked: s.opts.SherlockProviderLocked}
		if s.opts.Clusters != nil {
			r.HasCluster = func(id string) bool { _, ok := s.opts.Clusters.Summary(id); return ok }
		}
		set.SetRules(r)
	}
}

// addSharedOptions adds the shared settings' groups to the options; general
// is the general group, its defaults those the console started with.
func (s *Server) addSharedOptions(general *options.Group) {
	set, ok := s.opts.Settings.(settingsEditor)
	if !ok || s.opts.Options == nil {
		return
	}
	said := func(by options.Author, action, target, detail string) {
		if s.opts.Audit != nil {
			s.opts.Audit.Record(audit.Event{Time: time.Now().UTC(), Action: action, Who: audit.Who{Subject: by.Subject, Email: by.Email, Name: by.Name},
				Target: target, From: by.From, Outcome: audit.OutcomeOK, Detail: detail})
		}
	}
	// A newer 221B's settings are not saved over: a conflict, as on the
	// pages. Anything else the settings say of a value is its refusal.
	refuse := func(err error) error {
		var plain *settings.InvalidError
		if errors.As(err, &plain) || errors.Is(err, settings.ErrProviderLocked) {
			return options.Refuse(err)
		}
		return err
	}
	s.opts.Options.Add(general, func(ctx context.Context, by options.Author, e options.Edit) error {
		var before settings.Settings
		st, err := set.Edit(ctx, func(cur *settings.Settings) error {
			before = *cur
			only := settings.Settings{RefreshSeconds: cur.RefreshSeconds, TimeFormat: cur.TimeFormat, PendingGraceSeconds: cur.PendingGraceSeconds, AlertBanners: cur.AlertBanners,
				FleetsPage: cur.FleetsPage, ImageChecks: cur.ImageChecks, HideCosts: cur.HideCosts}
			next, err := options.Patch(general, only, e)
			if err != nil {
				return err
			}
			cur.RefreshSeconds, cur.TimeFormat, cur.PendingGraceSeconds, cur.AlertBanners = next.RefreshSeconds, next.TimeFormat, next.PendingGraceSeconds, next.AlertBanners
			cur.FleetsPage, cur.ImageChecks, cur.HideCosts = next.FleetsPage, next.ImageChecks, next.HideCosts
			return nil
		})
		if err != nil {
			return refuse(err)
		}
		if e.Set == "general.hide_costs" {
			if before.ShowsCosts() != st.ShowsCosts() {
				said(by, audit.ActionSettingsUI, "settings", costsChange(before, st.Settings))
			}
			return nil
		}
		said(by, audit.ActionSettings, "settings", generalDetail(st))
		return nil
	})
	s.opts.Options.Add(settings.SherlockOptions, func(ctx context.Context, by options.Author, e options.Edit) error {
		var before settings.Sherlock
		st, err := set.EditSherlock(ctx, func(cur *settings.Sherlock) error {
			before = *cur
			only := settings.Sherlock{Clusters: cur.Clusters, DailyUSD: cur.DailyUSD, MonthlyUSD: cur.MonthlyUSD, ViewControl: cur.ViewControl}
			next, err := options.Patch(settings.SherlockOptions, only, e)
			if err != nil {
				return err
			}
			cur.Clusters, cur.DailyUSD, cur.MonthlyUSD, cur.ViewControl = next.Clusters, next.DailyUSD, next.MonthlyUSD, next.ViewControl
			return nil
		})
		if err != nil {
			return refuse(err)
		}
		if s.opts.AI != nil {
			s.opts.AI.Forget()
		}
		said(by, audit.ActionSherlockSettings, "sherlock", sherlockChange(before, st.SherlockOrDefault()))
		return nil
	})
	s.opts.Options.Add(settings.WatsonOptions, func(ctx context.Context, by options.Author, e options.Edit) error {
		var before settings.Watson
		st, err := set.Edit(ctx, func(cur *settings.Settings) error {
			before = cur.WatsonOrDefault()
			next, err := options.Patch(settings.WatsonOptions, before, e)
			if err != nil {
				return err
			}
			cur.Watson = &next
			return nil
		})
		if err != nil {
			return refuse(err)
		}
		said(by, ActionWatsonSettings, "watson", watsonChange(before, st.WatsonOrDefault()))
		return nil
	})
}

// costsChange is a change of Show costs in words.
func costsChange(before, after settings.Settings) string {
	words := map[bool]string{true: "shown", false: "hidden"}
	return "costs " + words[before.ShowsCosts()] + " → " + words[after.ShowsCosts()]
}

// generalDetail is the general settings in words, for the audit record.
func generalDetail(st settings.State) string {
	detail := fmt.Sprintf("refresh %s", st.Refresh())
	if f := st.TimeFormat; f != nil {
		detail += fmt.Sprintf(", time format %s %s", f.Date, f.Clock)
	}
	if b := st.AlertBanners; b != nil && *b {
		detail += ", alert banners shown"
	}
	if !st.ChecksImages() {
		detail += ", newer images not checked"
	}
	return detail
}
