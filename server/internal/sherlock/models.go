package sherlock

import (
	"math"
	"strings"
)

// Model is a Claude model an administrator may pick, with its list prices
// in US dollars per million tokens.
type Model struct {
	ID    string  `json:"id"`
	Label string  `json:"label"`
	In    float64 `json:"in"`
	Out   float64 `json:"out"`
	// LongIn and LongOut, when set, apply to a whole request whose prompt
	// is over LongAbove tokens.
	LongIn    float64 `json:"longIn,omitempty"`
	LongOut   float64 `json:"longOut,omitempty"`
	LongAbove int     `json:"longAbove,omitempty"`
	// CacheShare is what reading from the prompt cache costs, as a share
	// of plain input; 0 is a tenth, as on most models.
	CacheShare float64 `json:"-"`
	Note       string  `json:"note,omitempty"`
}

// Models are the models offered in the settings, with the prices
// published for them (platform.claude.com/docs/en/about-claude/pricing,
// December 30, 2026). An administrator may name another model; its spend is
// counted at the highest price here, so a cap is never passed unnoticed.
var Models = []Model{
	{ID: "claude-opus-5-5", Label: "Claude Opus 5.5", In: 4, Out: 20, CacheShare: 0.05, Note: "Recommended: the most thorough at finding a cause."},
	{ID: "claude-opus-5-6", Label: "Claude Opus 5.6", In: 4, Out: 20, CacheShare: 0.05, Note: "The newest Opus. Anthropic keeps its requests for 30 days: not for an account with zero data retention."},
	{ID: "claude-sonnet-5-6", Label: "Claude Sonnet 5.6", In: 2, Out: 10, CacheShare: 0.05, Note: "The newest Sonnet, at half the price of Opus."},
	{ID: "claude-sonnet-5-5", Label: "Claude Sonnet 5.5", In: 2, Out: 10, CacheShare: 0.05, Note: "Fast, at half the price."},
	{ID: "claude-haiku-5-5", Label: "Claude Haiku 5.5", In: 0.10, Out: 0.50, LongIn: 0.50, LongOut: 2.50, LongAbove: 100_000, Note: "The cheapest; best for simple questions."},
	{ID: "claude-fable-5-2", Label: "Claude Fable 5.2", In: 8, Out: 40, CacheShare: 0.025, Note: "The most capable. Anthropic keeps its requests for 30 days: not for an account with zero data retention."},
	{ID: "claude-fable-5-1", Label: "Claude Fable 5.1", In: 10, Out: 50, CacheShare: 0.025, Note: "The Fable before 5.2, at the highest price."},
}

// ClaudeContext is the context window of the listed Claude models, in
// tokens (Phase 12, wave 5).
const ClaudeContext = 200_000

// DefaultModel is what a new installation uses.
const DefaultModel = "claude-opus-5-5"

// ModelOf finds a model by id; an unknown one is priced as the dearest.
func ModelOf(id string) (Model, bool) {
	for _, m := range Models {
		if m.ID == id {
			return m, true
		}
	}
	dear := dearest()
	dear.ID, dear.Label, dear.Note = id, id, "Not one of the listed models: its spend is counted at the highest listed price."
	return dear, false
}

// ListedModel finds a listed model by an id as a cloud or a gateway
// writes it ("us.anthropic.claude-opus-5-5-v1:0", "claude-opus-5-5@2026…",
// "anthropic/claude-opus-5-5"); false, with the dearest's price, for one
// not listed.
func ListedModel(id string) (Model, bool) {
	if m, ok := ModelOf(id); ok {
		return m, true
	}
	c := claudeModel(id)
	if i := strings.IndexAny(c, "@:"); i >= 0 {
		c = c[:i]
	}
	if i := strings.LastIndex(c, "-v"); i >= 0 && strings.Trim(c[i+2:], "0123456789") == "" && i+2 < len(c) {
		c = c[:i]
	}
	if m, ok := ModelOf(c); ok {
		m.ID = id
		return m, true
	}
	return ModelOf(id)
}

// dearest is the listed model with the highest price, and with the
// highest price of a cache read too, a tenth of the input's: what an
// unlisted model costs is not known, and is not to be counted too low.
func dearest() Model {
	dear := Models[0]
	for _, m := range Models {
		if m.Out > dear.Out {
			dear = m
		}
	}
	dear.CacheShare = 0
	return dear
}

// Cost is what a request cost in US dollars. Writing to the prompt cache
// costs a quarter more than plain input and reading from it a tenth, or
// the model's CacheShare.
func (m Model) Cost(u Usage) float64 {
	in, out := m.In, m.Out
	if m.LongAbove > 0 && u.Prompt() > m.LongAbove {
		in, out = m.LongIn, m.LongOut
	}
	read := m.CacheShare
	if read == 0 {
		read = 0.1
	}
	c := (float64(u.InputTokens)*in + float64(u.CacheCreationInputTokens)*in*1.25 + float64(u.CacheReadInputTokens)*in*read + float64(u.OutputTokens)*out) / 1e6
	return math.Round(c*1e6) / 1e6
}
