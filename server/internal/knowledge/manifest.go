package knowledge

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"time"
)

// Manifest is what was read of every source item: its version and hash,
// when it was read and last seen, the pages that draw on it and the hosts
// it lists. An item whose version and hash did not change is not read or
// sent to a model again. It is kept beside the pages, as manifest.json.
type Manifest struct {
	Items   map[string]*ItemState `json:"items"`
	Updated time.Time             `json:"updated,omitzero"`
	// Retired are the pages people retired (KN-24), by path: out of every
	// replica's index, never rewritten by Mycroft, their files kept in the
	// store. The manifest holds them because every replica reads it with
	// the pages, and it travels with the wiki to another store and into a
	// backup.
	Retired map[string]Retirement `json:"retired,omitempty"`
}

// Retirement is why a page was retired, who asked, who approved, and
// when.
type Retirement struct {
	Reason     string    `json:"reason"`
	AskedBy    string    `json:"askedBy"`
	AskedAt    time.Time `json:"askedAt,omitzero"`
	ApprovedBy string    `json:"approvedBy"`
	At         time.Time `json:"at"`
	// Request is the request approved.
	Request string `json:"request,omitempty"`
}

// ItemState is one source item.
type ItemState struct {
	Source  string `json:"source"`
	ID      string `json:"id"`
	Title   string `json:"title"`
	Version string `json:"version,omitempty"`
	// Hash is the scrubbed text's.
	Hash string `json:"hash,omitempty"`
	URL  string `json:"url,omitempty"`
	// Modified is the source's own date for the item.
	Modified time.Time `json:"modified,omitzero"`
	LastRead time.Time `json:"lastRead,omitzero"`
	LastSeen time.Time `json:"lastSeen,omitzero"`
	// Gone says a full read did not list it any more.
	Gone bool `json:"gone,omitempty"`
	// Pages are the wiki pages that draw on it.
	Pages []string `json:"pages,omitempty"`
	// Hosts are the hosts it lists, as Mycroft read them, and Fleets the
	// groups of them it names (Phase 12, GS-11).
	Hosts  []HostFact  `json:"hosts,omitempty"`
	Fleets []FleetFact `json:"fleets,omitempty"`
	// Reported is what in it tried to give instructions, when something
	// did.
	Reported string `json:"reported,omitempty"`
	// Corrects is the page a correction was written for (This is
	// outdated…, KN-23), and By who added the item, for what people add
	// in Mycroft.
	Corrects string `json:"corrects,omitempty"`
	By       string `json:"by,omitempty"`
	// --- AIOps › Mycroft › Sources (0.12.1, KN-45, KN-47, MY-12) ---
	// Type is what people added: AddText (a note) or AddDocument; "" for
	// what was added before it was kept, told by its name.
	Type string `json:"type,omitempty"`
	// Parent is a Confluence page's parent, for an exclusion of a page
	// and its children.
	Parent string `json:"parent,omitempty"`
	// Error is why the item's last read failed; it is read again at the
	// next read.
	Error string `json:"error,omitempty"`
	// Skipped is why the source's last read left the item out (a kind
	// Mycroft does not read, too large, robots.txt): a record only, with
	// no excerpt.
	Skipped string `json:"skipped,omitempty"`
	// --- Documents cut by section (phase-13.1-ai, KN-52) ---
	// Of is the document a section is of, by its item id: a long
	// document's items are its sections, each with its heading path in
	// Heading. Sections is how many sections a document was cut into; it
	// has no excerpt of its own then.
	Of       string `json:"of,omitempty"`
	Heading  string `json:"heading,omitempty"`
	Sections int    `json:"sections,omitempty"`
	// --- A trust level per uploaded document (0.13.2, KN-61) ---
	// Trust is an uploaded document's own trust level, TrustHigh,
	// TrustNormal or TrustLow, as a SuperAdmin chose it at its upload or
	// on its row; "" is its source's (Source.levelOf). Its sections take
	// their document's. The manifest holds it, as it holds the
	// retirements, so that it travels with the wiki.
	Trust string `json:"trust,omitempty"`
	// Rechunk says its excerpt was cut at 24 chunks by an earlier release
	// (knowledge#13): it is read again in whole at the next read, given
	// to Mycroft only when its text changed.
	Rechunk bool `json:"rechunk,omitempty"`
}

// record says the entry is a record of an item never read (KN-47): one a
// read left out, or whose first read failed. It holds no excerpt and
// counts as none of the source's items.
func (st *ItemState) record() bool {
	return st.Skipped != "" || (st.Error != "" && st.Hash == "" && st.LastRead.IsZero())
}

// HostFact is a host a document lists, with the labels it gives it.
type HostFact struct {
	Name    string            `json:"name"`
	Address string            `json:"address,omitempty"`
	Labels  map[string]string `json:"labels,omitempty"`
}

// FleetFact is a group of hosts a document names (web servers, backup
// servers), with the labels its hosts share.
type FleetFact struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels"`
}

func newManifest() *Manifest { return &Manifest{Items: map[string]*ItemState{}} }

func itemKey(source, id string) string { return source + ":" + id }

func parseManifest(b []byte) *Manifest {
	m := newManifest()
	if len(b) > 0 {
		_ = json.Unmarshal(b, m)
	}
	if m.Items == nil {
		m.Items = map[string]*ItemState{}
	}
	return m
}

func (m *Manifest) clone() *Manifest {
	b, _ := json.Marshal(m)
	return parseManifest(b)
}

func (m *Manifest) encode() []byte {
	b, _ := json.MarshalIndent(m, "", " ")
	return b
}

// ref is how a page names an item.
func (st *ItemState) ref() SourceRef {
	date := st.Modified
	if date.IsZero() {
		date = st.LastRead
	}
	return SourceRef{Key: itemKey(st.Source, st.ID), Title: st.Title, Version: st.Version, Date: date.UTC(), URL: st.URL}
}

// bySource are a source's items, by key.
func (m *Manifest) bySource(source string) []*ItemState {
	var out []*ItemState
	for _, st := range m.Items {
		if st.Source == source {
			out = append(out, st)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// lastSeen is when any of a page's sources was last seen.
func (m *Manifest) lastSeen(refs []SourceRef) (time.Time, bool) {
	var last time.Time
	found := false
	for _, r := range refs {
		if st := m.Items[r.Key]; st != nil {
			found = true
			if st.LastSeen.After(last) {
				last = st.LastSeen
			}
		}
	}
	return last, found
}

// Excerpt is the scrubbed text of one source item, cut into chunks, kept
// for the index: what an agent quotes when no page covers a question.
type Excerpt struct {
	Key     string    `json:"key"`
	Source  string    `json:"source"`
	Kind    string    `json:"kind"`
	Title   string    `json:"title"`
	Version string    `json:"version,omitempty"`
	Date    time.Time `json:"date,omitzero"`
	URL     string    `json:"url,omitempty"`
	// Heading is a section's heading path (KN-52).
	Heading string `json:"heading,omitempty"`
	// Product and ProductVersion are what its document's front matter
	// says it is about (KN-56).
	Product        string   `json:"product,omitempty"`
	ProductVersion string   `json:"productVersion,omitempty"`
	Chunks         []string `json:"chunks"`
}

// chunkSize is about a paragraph or a few. An excerpt holds every chunk
// of its item (KN-53): before, a file's excerpt stopped at 24.
const chunkSize = 1200

func excerptPath(key string) string {
	source, _, _ := strings.Cut(key, ":")
	return ExcerptsDir + source + "/" + hashOf([]byte(key))[:20] + ".json"
}

// chunks cuts text at paragraph ends into pieces of about chunkSize.
func chunks(text string) []string {
	var out []string
	var cur strings.Builder
	for _, para := range strings.Split(text, "\n\n") {
		para = strings.TrimSpace(para)
		if para == "" {
			continue
		}
		for len(para) > chunkSize {
			// After a sentence or a word where there is one; on a
			// character's boundary where there is none.
			cut := strings.LastIndexAny(para[:chunkSize], ".\n ") + 1
			if cut < chunkSize/2 {
				cut = chunkSize
				for cut > 0 && (para[cut]&0xC0) == 0x80 {
					cut--
				}
				// No letter's start in it (not UTF-8): at the size
				// (knowledge-cut-19).
				if cut == 0 {
					cut = chunkSize
				}
			}
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
			out = append(out, strings.TrimSpace(para[:cut]))
			para = strings.TrimSpace(para[cut:])
		}
		if cur.Len()+len(para) > chunkSize && cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
		if cur.Len() > 0 {
			cur.WriteString("\n\n")
		}
		cur.WriteString(para)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// documents are a source's items without the sections of its long
// documents (KN-52): what is listed, read and counted as its items.
func (m *Manifest) documents(source string) []*ItemState {
	out := m.bySource(source)
	n := 0
	for _, st := range out {
		if st.Of == "" {
			out[n] = st
			n++
		}
	}
	return out[:n]
}

// pagesByDocument are the pages that draw on each document of a source,
// by its id: its own entry's and its sections' (a long document's pages
// are recorded on the sections Mycroft cited, knowledge#10), each once.
func pagesByDocument(m *Manifest, source string) map[string][]string {
	out := map[string][]string{}
	for _, st := range m.bySource(source) {
		id := st.docID()
		for _, p := range st.Pages {
			if !slices.Contains(out[id], p) {
				out[id] = append(out[id], p)
			}
		}
	}
	return out
}

// docPages are the pages that draw on one document (pagesByDocument).
func docPages(m *Manifest, source, id string) []string {
	var out []string
	if st := m.Items[itemKey(source, id)]; st != nil {
		out = slices.Clone(st.Pages)
	}
	for _, sec := range sectionsOf(m, source, id) {
		for _, p := range sec.Pages {
			if !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}
