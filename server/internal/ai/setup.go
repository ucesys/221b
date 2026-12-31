package ai

import (
	"context"

	"github.com/ucesys/221b/server/internal/sherlock"
)

// Sherlock's setup skill (Phase 12, GS-07 to GS-10, ADR-104): while
// Getting started has a step open, a SuperAdmin's Sherlock gets one more
// tool, setup_status, which reads the checklist as the console works it
// out; how to help with it is a guide it reads (console_guide, topic
// setup; prompts/setup.md). It is not an agent of its own: the tool ends
// by itself once every step is done or dismissed.

// SetupGuide is Getting started, as the API works it out.
type SetupGuide interface {
	// Open says whether a step is neither done nor dismissed.
	Open(ctx context.Context) bool
	// Status is the steps in words, for setup_status.
	Status(ctx context.Context) string
}

// SetSetup gives the service Getting started; the API makes it, so it
// comes after the service.
func (s *Service) SetSetup(g SetupGuide) {
	s.mu.Lock()
	s.setup = g
	s.mu.Unlock()
}

func (s *Service) setupGuide() SetupGuide {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setup
}

// SetupSkill is the setup guide, which console_guide gives.
func SetupSkill() string { return promptFile("setup") }

// recordedSetup is a test case's recorded setup_status, which turns the
// setup skill on for the case: nil when it recorded none.
func recordedSetup(rec []sherlock.Recorded) func(context.Context) string {
	for _, r := range rec {
		if r.Tool == sherlock.ToolSetupStatus {
			text := r.Result
			return func(context.Context) string { return text }
		}
	}
	return nil
}

// --- Inbox and Sherlock in AIOps (Phase 12) ---

// AIOpsSkill is the guide to AIOps (IB-10, ADR-112): every page of the
// area and what can be done there, which console_guide gives.
func AIOpsSkill() string { return promptFile("aiops") }

// guideOf is what console_guide gives by topic (PT-24). open says the
// person has setup_status: a SuperAdmin, with a step open.
func guideOf(open bool) func(topic string) string {
	return func(topic string) string {
		switch topic {
		case sherlock.GuideAIOps:
			return AIOpsSkill()
		case sherlock.GuideSetup:
			if !open {
				return "You have no setup_status now: either every step of Getting started is done or dismissed, or the person is not a SuperAdmin, whose work it is. Say nothing about which steps are done.\n\n" + SetupSkill()
			}
			return SetupSkill()
		}
		return ""
	}
}
