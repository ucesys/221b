package cards

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// Early warnings on the notification channels (Phase 14 M2, MX-22,
// decision 6 of docs/observability.md): a channel switched on for early
// warnings is told of one the moment it is raised, with the sentence that
// matters, the objects and a link; never a sample, a query or a value of
// the store beyond what the sentence says.
//
// The types are those the parts of M2 agreed on (the contract commit):
// lestrade.Notifier names them. Sending is *Store's method EarlyWarning,
// of the shape lestrade.Notifier gives. A channel has a switch of its own
// for early warnings (Channel.EarlyWarnings, is_early_warning_enabled);
// On keeps meaning the proposed changes. A signature that names channels
// tells those of them switched on for early warnings; one that names none
// tells every channel switched on for them; with none, the warning is told
// to nobody, and nothing falls back to email (the M2 contract, decisions
// 2 and 3).

// EarlyWarningMessage is what a channel is told of an early warning.
type EarlyWarningMessage struct {
	// Cluster is the cluster's id, ClusterName its name.
	Cluster     string
	ClusterName string
	// Number is what people call it by, A-123; "" for none.
	Number string
	// Check is the signature's check name (engine.fabric-drop), Title its
	// title.
	Check string
	Title string
	// Severity is the signature's: error or warning.
	Severity string
	// Sentence is what happened ("engine-executor-3: fabric drops went
	// from 0 to 3 at 14:02."), Basis what it has meant before ("Followed
	// by loss of the executor within 20 minutes in 4 of 5 past
	// occurrences."), and Checks what to look at first.
	Sentence string
	Basis    string
	Checks   []string
	// Objects are what it fired on, all of them for a grouped warning.
	Objects []EarlyWarningObject
	// Change names the planned change under way, in words, for a warning
	// of a signature that warns during one; "" for none.
	Change string
	// Began is the warning's first firing.
	Began time.Time
	// Path is the early warning's page in the console, after the console's
	// address (#/observability/…): the link is the address of Settings ›
	// Notifications followed by it, as a card's is.
	Path string
}

// EarlyWarningObject is an object a warning fired on, as a message names
// it.
type EarlyWarningObject struct {
	// Kind is the Kubernetes kind (Pod, Node…).
	Kind string
	// Namespace is "" for a node.
	Namespace string
	Name      string
	// Node is the node a pod runs on; "" when not known.
	Node string
}

// Delivery is how telling one channel went.
type Delivery struct {
	// ChannelID is the channel's notification_channel_id.
	ChannelID string
	// At is when it was sent.
	At time.Time
	// Error says why it was not told, never the channel's address; "" when
	// it was.
	Error string
}

// anomaliesPath is where early warnings are listed in the console.
const anomaliesPath = "#/observability/anomalies"

// What a message may hold of each text, after scrubbing.
const (
	maxWarningText   = 400
	maxWarningChecks = 10
	maxWarningObject = 20
)

// SetChannelUses sets how the store learns which signatures in pilot or
// live name each of some channels (ChannelsNamedPG from the database):
// SaveNotifications refuses to remove one they name. The console sets it
// once at start; nil refuses nothing.
func (s *Store) SetChannelUses(f func(ctx context.Context, ids []string) (map[string][]string, error)) {
	s.emu.Lock()
	defer s.emu.Unlock()
	s.channelsNamed = f
}

// ChannelsNamed says which signatures in pilot or live name each of the
// channels ids, by channel; empty when the console was given no way to
// know (SetChannelUses).
func (s *Store) ChannelsNamed(ctx context.Context, ids []string) (map[string][]string, error) {
	s.emu.RLock()
	f := s.channelsNamed
	s.emu.RUnlock()
	if f == nil || len(ids) == 0 {
		return map[string][]string{}, nil
	}
	return f(ctx, ids)
}

// refuseNamed is ErrChannelNamed when next leaves out a channel kept now
// that a signature in pilot or live names.
func (s *Store) refuseNamed(ctx context.Context, next []Channel) error {
	set, err := s.notifySettings(ctx)
	if err != nil {
		return err
	}
	var gone []Channel
	var ids []string
	for _, ch := range set.Channels {
		if !slices.ContainsFunc(next, func(n Channel) bool { return n.ID == ch.ID }) {
			gone, ids = append(gone, ch), append(ids, ch.ID)
		}
	}
	if len(gone) == 0 {
		return nil
	}
	named, err := s.ChannelsNamed(ctx, ids)
	if err != nil {
		return fmt.Errorf("whether a signature names the channels removed could not be read, so none was removed: %w", err)
	}
	return namedError(gone, named)
}

// keepNamed is a restore's channels with each channel kept now that a
// signature in pilot or live names and the backup has not, its address
// kept in next, and a note for each.
func (s *Store) keepNamed(ctx context.Context, restored []Channel, urls, next map[string]string) ([]Channel, []string, error) {
	set, err := s.notifySettings(ctx)
	if err != nil {
		return nil, nil, err
	}
	var gone []Channel
	var ids []string
	for _, ch := range set.Channels {
		if !slices.ContainsFunc(restored, func(r Channel) bool { return r.ID == ch.ID }) {
			gone, ids = append(gone, ch), append(ids, ch.ID)
		}
	}
	if len(gone) == 0 {
		return restored, nil, nil
	}
	named, err := s.ChannelsNamed(ctx, ids)
	if err != nil {
		return nil, nil, fmt.Errorf("whether a signature names the channels the backup has not could not be read: %w", err)
	}
	var notes []string
	for _, ch := range gone {
		if checks := named[ch.ID]; len(checks) > 0 {
			restored = append(restored, ch)
			if urls[ch.ID] != "" {
				next[ch.ID] = urls[ch.ID]
			}
			notes = append(notes, fmt.Sprintf("notifications: the channel %q is kept, though the backup has it not: %s, in pilot or live, name it", ch.Name, strings.Join(checks, ", ")))
		}
	}
	return restored, notes, nil
}

// namedError says which of the channels removed the signatures in named
// name, as ErrChannelNamed; nil for none.
func namedError(channels []Channel, named map[string][]string) error {
	var parts []string
	for _, ch := range channels {
		checks := named[ch.ID]
		if len(checks) == 0 {
			continue
		}
		which := "the signature " + checks[0] + " names it"
		if len(checks) > 1 {
			which = "the signatures " + strings.Join(checks, ", ") + " name it"
		}
		parts = append(parts, fmt.Sprintf("%s cannot be removed: %s, in pilot or live", ch.Name, which))
	}
	if len(parts) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s. Name another channel in a new version of each, or retire it, first", ErrChannelNamed, strings.Join(parts, "; "))
}

// toldHere says, in a channel's test message, what it is told.
func toldHere(ch Channel) string {
	switch {
	case ch.On && ch.EarlyWarnings:
		return "proposed changes that wait for approval, and early warnings, are announced here."
	case ch.EarlyWarnings:
		return "early warnings are told here the moment they fire, with what happened, the objects and a link."
	case ch.On:
		return "proposed changes that wait for approval are announced here."
	}
	return "nothing is announced here until the channel is turned on, for proposed changes or for early warnings."
}

// SetEarlyWarnings switches channels on or off for early warnings, as
// Administration › Observability › Early warnings saves them: that switch
// alone changes, and a channel needs its address to be switched on. It
// returns what changed, each as "<name>: on" or "<name>: off", for the
// caller's audit record; ErrInvalid for a channel not kept or with no
// address, and nothing is saved then.
func (s *Store) SetEarlyWarnings(ctx context.Context, on map[string]bool) ([]string, error) {
	if len(on) == 0 {
		return nil, nil
	}
	urls, _, err := s.urls(ctx)
	if err != nil {
		return nil, err
	}
	var changed []string
	s.mu.Lock()
	defer s.mu.Unlock()
	err = changeJSON(ctx, s.opts.Backend, NotifyKey, func(x *NotifySettings) error {
		changed = nil
		seen := 0
		for i, ch := range x.Channels {
			want, ok := on[ch.ID]
			if !ok {
				continue
			}
			seen++
			if want && urls[ch.ID] == "" {
				return fmt.Errorf("%w: give %s's address in Settings › Watson before telling it of early warnings", ErrInvalid, ch.Name)
			}
			if want != ch.EarlyWarnings {
				x.Channels[i].EarlyWarnings = want
				state := "off"
				if want {
					state = "on"
				}
				changed = append(changed, ch.Name+": "+state)
			}
		}
		if seen != len(on) {
			return fmt.Errorf("%w: a channel to switch is no longer kept; open the page again", ErrInvalid)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return changed, nil
}

// EarlyWarning tells the channels of an early warning the moment it is
// raised (MX-22), and says how each went. channelIDs are the channels the
// signature names: those of them switched on for early warnings are told,
// and each other gets a Delivery that says why it was not. With none
// named, every channel switched on for early warnings is told; with none
// switched on, nobody is, and the answer is empty. A message carries the
// sentence, what it has meant before, what to check first, the objects
// and a link, each text scrubbed: never a sample, a query, a secret or the
// Troubleshooter's reasoning. Firings grouped into one warning are one
// call. The channels are told at once, side by side.
func (s *Store) EarlyWarning(ctx context.Context, msg EarlyWarningMessage, channelIDs []string) []Delivery {
	now := s.now()
	set, err := s.notifySettings(ctx)
	if err != nil {
		s.opts.Logger.Warn("an early warning was not told: the channels could not be read", "check", msg.Check, "err", err)
		out := []Delivery{}
		for _, id := range uniq(channelIDs) {
			out = append(out, Delivery{ChannelID: id, At: now, Error: "the channels could not be read"})
		}
		return out
	}
	var targets []Channel
	out := []Delivery{}
	if len(channelIDs) == 0 {
		for _, ch := range set.Channels {
			if ch.EarlyWarnings {
				targets = append(targets, ch)
			}
		}
	} else {
		for _, id := range uniq(channelIDs) {
			i := slices.IndexFunc(set.Channels, func(ch Channel) bool { return ch.ID == id })
			switch {
			case i < 0:
				out = append(out, Delivery{ChannelID: id, At: now, Error: "the channel was removed"})
			case !set.Channels[i].EarlyWarnings:
				out = append(out, Delivery{ChannelID: id, At: now, Error: "it is not switched on for early warnings"})
			default:
				targets = append(targets, set.Channels[i])
			}
		}
	}
	if len(targets) == 0 {
		return out
	}
	urls, _, err := s.urls(ctx)
	if err != nil {
		s.opts.Logger.Warn("the notification channels' addresses could not be read", "err", err)
	}
	m := s.warningFor(msg, set.Link)
	told := make([]Delivery, len(targets))
	var wg sync.WaitGroup
	for i, ch := range targets {
		told[i] = Delivery{ChannelID: ch.ID, At: now}
		addr := urls[ch.ID]
		switch {
		case err != nil:
			told[i].Error = "its address could not be read"
			continue
		case addr == "":
			told[i].Error = "it has no address"
			continue
		}
		wg.Go(func() {
			if err := s.deliver(ctx, ch, addr, warningPayload(ch.Kind, m), "an early warning of "+m.Warning.Check); err != nil {
				told[i].Error = err.Error()
			}
		})
	}
	wg.Wait()
	return append(out, told...)
}

func uniq(ids []string) []string {
	var out []string
	for _, id := range ids {
		if id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// warning is an early warning as a channel is told it.
type warning struct {
	Text    string
	Link    string
	Warning warningSummary
}

// warningSummary is the warning as a webhook carries it: every field a
// text a person reads, or a time; no number of the store but what the
// sentence says.
type warningSummary struct {
	Number      string          `json:"number,omitempty"`
	Cluster     string          `json:"cluster"`
	ClusterName string          `json:"clusterName"`
	Check       string          `json:"check"`
	Title       string          `json:"title,omitempty"`
	Severity    string          `json:"severity"`
	Sentence    string          `json:"sentence"`
	Basis       string          `json:"basis,omitempty"`
	Checks      []string        `json:"checks,omitempty"`
	Objects     []warningObject `json:"objects"`
	More        int             `json:"moreObjects,omitempty"`
	Change      string          `json:"change,omitempty"`
	Began       time.Time       `json:"began"`
}

type warningObject struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	Node      string `json:"node,omitempty"`
}

// severityWord is a severity as a message says it.
func severityWord(sev string) string {
	if sev == "error" {
		return "Error"
	}
	return "Warning"
}

// objectWords is an object as a message names it: "Pod analytics/executor-3
// on node w-07", "Node w-07".
func objectWords(o warningObject) string {
	name := o.Name
	if o.Namespace != "" {
		name = o.Namespace + "/" + o.Name
	}
	out := strings.TrimSpace(o.Kind + " " + name)
	if o.Node != "" && o.Kind != "Node" {
		out += " on node " + o.Node
	}
	return out
}

// warningFor is the message of an early warning: each text scrubbed and
// cut, the objects up to maxWarningObject, and the link to its page after
// the console's address.
func (s *Store) warningFor(msg EarlyWarningMessage, link string) warning {
	cluster := clean(msg.ClusterName, MaxTitle)
	if cluster == "" {
		if info, ok := s.opts.Cluster(msg.Cluster); ok && info.Name != "" {
			cluster = clean(info.Name, MaxTitle)
		} else {
			cluster = clean(msg.Cluster, MaxTitle)
		}
	}
	sum := warningSummary{Number: clean(msg.Number, 32), Cluster: clean(msg.Cluster, MaxTitle), ClusterName: cluster, Check: clean(msg.Check, MaxTitle), Title: clean(msg.Title, MaxTitle),
		Severity: "warning", Sentence: clean(msg.Sentence, maxWarningText), Basis: clean(msg.Basis, maxWarningText), Change: clean(msg.Change, maxWarningText),
		Began: msg.Began.UTC(), Objects: []warningObject{}}
	if msg.Severity == "error" {
		sum.Severity = "error"
	}
	for _, c := range msg.Checks {
		if c = clean(c, maxWarningText); c != "" && len(sum.Checks) < maxWarningChecks {
			sum.Checks = append(sum.Checks, c)
		}
	}
	for i, o := range msg.Objects {
		if i >= maxWarningObject {
			sum.More = len(msg.Objects) - maxWarningObject
			break
		}
		sum.Objects = append(sum.Objects, warningObject{Kind: clean(o.Kind, 64), Namespace: clean(o.Namespace, 253), Name: clean(o.Name, 253), Node: clean(o.Node, 253)})
	}
	what := "Early warning"
	if sum.Number != "" {
		what += " " + sum.Number
	}
	lines := []string{fmt.Sprintf("%s on %s (%s): %s", what, sum.ClusterName, severityWord(sum.Severity), sum.Sentence)}
	if sum.Basis != "" {
		lines = append(lines, sum.Basis)
	}
	if len(sum.Checks) > 0 {
		lines = append(lines, "Check first: "+strings.Join(sum.Checks, "; ")+".")
	}
	if len(sum.Objects) > 0 {
		names := make([]string, len(sum.Objects))
		for i, o := range sum.Objects {
			names[i] = objectWords(o)
		}
		on := strings.Join(names, ", ")
		if sum.More > 0 {
			on += fmt.Sprintf(" and %d more", sum.More)
		}
		lines = append(lines, "On "+on+".")
	}
	if sum.Change != "" {
		lines = append(lines, "During a planned change: "+sum.Change)
	}
	w := warning{Warning: sum}
	path := anomaliesPath
	if strings.HasPrefix(msg.Path, "#/observability/") && !strings.ContainsAny(msg.Path, " \t\r\n<>|") {
		path = msg.Path
	}
	if link != "" {
		w.Link = link + "/" + path
	} else {
		lines = append(lines, "Open Observability › Anomalies in 221B.")
	}
	w.Text = strings.Join(lines, "\n")
	return w
}

// warningPayload is the request body of an early warning for a kind of
// channel.
func warningPayload(kind string, w warning) []byte {
	var v any
	switch kind {
	case ChannelSlack:
		text := slackEscape(w.Text)
		if w.Link != "" {
			text += "\n<" + w.Link + "|Open in 221B>"
		}
		v = map[string]any{"text": text}
	case ChannelTeams:
		body := []any{}
		for i, line := range strings.Split(w.Text, "\n") {
			b := map[string]any{"type": "TextBlock", "text": line, "wrap": true}
			if i == 0 {
				b["weight"] = "Bolder"
			}
			body = append(body, b)
		}
		card := map[string]any{"type": "AdaptiveCard", "$schema": "http://adaptivecards.io/schemas/adaptive-card.json", "version": "1.4", "body": body}
		if w.Link != "" {
			card["actions"] = []any{map[string]any{"type": "Action.OpenUrl", "title": "Open in 221B", "url": w.Link}}
		}
		v = map[string]any{"type": "message", "attachments": []any{map[string]any{"contentType": "application/vnd.microsoft.card.adaptive", "content": card}}}
	default:
		hook := map[string]any{"event": "early-warning", "text": w.Text, "earlyWarning": w.Warning}
		if w.Link != "" {
			hook["link"] = w.Link
		}
		v = hook
	}
	b, _ := json.Marshal(v)
	return b
}
