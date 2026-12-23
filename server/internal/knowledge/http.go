package knowledge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/confluence"
	"github.com/ucesys/221b/server/internal/db"
)

// Prefix is where the API is served (every route runs on the leader,
// which the console's proxy forwards to).
const Prefix = "/api/v1/knowledge/"

// HookPath says whether a path is the webhook's, which a git host or a
// bucket calls with a token rather than a session.
func HookPath(p string) bool { return strings.HasPrefix(p, Prefix+"hook/") }

// maxBody bounds a request; maxUpload an upload's, base64 included.
const (
	maxBody   = 256 << 10
	maxUpload = MaxDocument/3*4 + 64<<10
)

type handler struct {
	s      *Service
	caller func(*http.Request) (Caller, bool)
	mux    *http.ServeMux
	// patterns are the routes, as the mux has them.
	patterns []string
}

// Patterns are the routes the handler serves, for the test that each one
// has its kind of approval (docs/approvals.md).
func (h *handler) Patterns() []string { return h.patterns }

// Handler serves the API; caller says who a request is from, false when
// nobody is signed in.
func (s *Service) Handler(caller func(*http.Request) (Caller, bool)) http.Handler {
	h := &handler{s: s, caller: caller, mux: http.NewServeMux()}
	route := func(pattern string, fn func(w http.ResponseWriter, r *http.Request, c Caller)) {
		method, path, _ := strings.Cut(pattern, " ")
		h.patterns = append(h.patterns, method+" "+Prefix+path)
		h.mux.HandleFunc(method+" "+Prefix+path, func(w http.ResponseWriter, r *http.Request) {
			c, ok := h.caller(r)
			if !ok {
				writeError(w, http.StatusUnauthorized, "sign in first")
				return
			}
			fn(w, r, c)
		})
	}
	route("GET settings", h.getSettings)
	route("PUT settings", h.putSettings)
	route("PUT embeddings", h.putEmbeddings)
	route("PUT sources/{id}/index", h.putSourceIndex)
	route("POST items/page", h.postItemPage)
	route("GET items/page", h.getItemPage)
	route("POST evaluate", h.postEvaluate)
	route("POST sources", h.postSource)
	route("PUT sources/{id}", h.putSource)
	route("DELETE sources/{id}", h.deleteSource)
	route("POST sources/{id}/on", h.postSourceOn)
	route("POST sources/{id}/test", h.postSourceTest)
	// A source's values as typed in its dialog, not saved (KN-26).
	route("POST sources/test", h.postSourceTestTyped)
	route("POST sources/{id}/documents", h.postDocument)
	route("DELETE sources/{id}/documents/{name}", h.deleteDocument)
	// An uploaded document's own trust (0.13.2, KN-61).
	route("PUT sources/{id}/documents/{name}/trust", h.putDocumentTrust)
	route("PUT store", h.putStore)
	route("POST store/test", h.postStoreTest)
	route("POST store/move", h.postStoreMove)
	// Trust this certificate, and Forget (0.12.1, CR-16, CR-19).
	route("POST sources/trust", h.postSourceTrust)
	route("DELETE sources/{id}/trust", h.deleteSourceTrust)
	route("POST store/trust", h.postStoreTrust)
	route("DELETE store/trust", h.deleteStoreTrust)
	route("PUT hook", h.putHook)
	route("GET status", h.getStatus)
	route("GET pages", h.getPages)
	route("GET page", h.getPage)
	route("GET search", h.getSearch)
	// --- Library tab (Mycroft’s until 0.15.0; Phase 12, wave 5) ---
	route("GET wiki", h.getWiki)
	route("POST add", h.postAdd)
	route("DELETE added/{name}", h.deleteAdded)
	// What Mycroft draws on (0.12.1, KN-45, KN-47, MY-12 to MY-14).
	route("GET uploads", h.getUploads)
	route("DELETE uploads/{source}/{name}", h.deleteUpload)
	// One row a source, with its last sync (phase-13.1-ai, KN-50).
	route("GET sources", h.getSources)
	route("GET items", h.getItems)
	route("GET items/detail", h.getItem)
	// The failed page requests, for the Inbox (owner-38).
	route("GET items/page/failed", h.getFailedPages)
	route("POST items/page/failed/{id}/dismiss", h.postDismissFailedPage)
	route("POST sources/{id}/exclusions", h.postExclusion)
	route("DELETE sources/{id}/exclusions", h.deleteExclusion)
	route("POST rewrite", h.postRewrite)
	// A page's own actions (KN-23, KN-24).
	route("POST outdated", h.postOutdated)
	route("GET requests", h.getRequests)
	route("POST requests", h.postRequest)
	route("POST requests/{id}/approve", h.postRequestApprove)
	route("POST requests/{id}/reject", h.postRequestReject)
	route("GET drafts", h.getDrafts)
	route("GET drafts/count", h.getDraftsCount)
	route("GET drafts/{id}", h.getDraft)
	route("POST drafts/{id}/approve", h.postApprove)
	route("POST drafts/{id}/reject", h.postReject)
	// The webhook: a token, not a session.
	h.patterns = append(h.patterns, "POST "+Prefix+"hook/{target}")
	h.mux.HandleFunc("POST "+Prefix+"hook/{target}", h.postHook)
	return h
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.mux.ServeHTTP(w, r) }

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// fail answers an error with the status it means.
func fail(w http.ResponseWriter, err error) {
	// The database away: a 503 in the console's words, by the error (DB-15).
	if db.Refuse(w, err) {
		return
	}
	var ce *confluence.Error
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrDenied):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrNotLeader):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, ErrNoStore), errors.Is(err, ErrBusy), errors.Is(err, ErrConflictStore), errors.Is(err, ErrConflict):
		writeError(w, http.StatusConflict, err.Error())
	case errors.As(err, &ce):
		writeError(w, http.StatusBadGateway, err.Error())
	default:
		writeError(w, http.StatusBadGateway, err.Error())
	}
}

func decode(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "the request is not the JSON expected: "+err.Error())
		return false
	}
	return true
}

func (h *handler) getSettings(w http.ResponseWriter, r *http.Request, c Caller) {
	v, err := h.s.GetView(r.Context(), c)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h *handler) putSettings(w http.ResponseWriter, r *http.Request, c Caller) {
	var in struct {
		StaleDays int `json:"staleDays"`
	}
	if !decode(w, r, maxBody, &in) {
		return
	}
	if err := h.s.SetStaleDays(r.Context(), c, in.StaleDays); err != nil {
		fail(w, err)
		return
	}
	h.getSettings(w, r, c)
}

// putEmbeddings chooses the embedding model of the search (KN-55).
func (h *handler) putEmbeddings(w http.ResponseWriter, r *http.Request, c Caller) {
	var in EmbeddingSettings
	if !decode(w, r, maxBody, &in) {
		return
	}
	if err := h.s.SetEmbeddings(r.Context(), c, in); err != nil {
		fail(w, err)
		return
	}
	h.getSettings(w, r, c)
}

// putSourceIndex sets a source's trust and what it is about (KN-56, KN-57).
func (h *handler) putSourceIndex(w http.ResponseWriter, r *http.Request, c Caller) {
	var in SourceIndex
	if !decode(w, r, maxBody, &in) {
		return
	}
	x, err := h.s.SetSourceIndex(r.Context(), c, r.PathValue("id"), in)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, x)
}

// postItemPage has Mycroft write pages from an item (KN-59).
func (h *handler) postItemPage(w http.ResponseWriter, r *http.Request, c Caller) {
	var in struct {
		Source string `json:"source"`
		ID     string `json:"id"`
	}
	if !decode(w, r, maxBody, &in) {
		return
	}
	// Mycroft drafts in the background: the answer comes at once, the
	// draft being written (web-api-out-3).
	res, err := h.s.WritePage(r.Context(), c, in.Source, in.ID)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

// getItemPage says how the page asked of Mycroft from an item goes
// (web-api-out-3).
func (h *handler) getItemPage(w http.ResponseWriter, r *http.Request, c Caller) {
	q := r.URL.Query()
	res, err := h.s.PageRequest(c, q.Get("source"), q.Get("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// getFailedPages lists the failed page requests (owner-38).
func (h *handler) getFailedPages(w http.ResponseWriter, r *http.Request, c Caller) {
	list, err := h.s.FailedPages(r.Context(), c)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"failed": list})
}

// postDismissFailedPage takes one off the Inbox (owner-38).
func (h *handler) postDismissFailedPage(w http.ResponseWriter, r *http.Request, c Caller) {
	if err := h.s.DismissFailedPage(r.Context(), c, r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"dismissed": true})
}

// postEvaluate measures the search with questions (KN-60).
func (h *handler) postEvaluate(w http.ResponseWriter, r *http.Request, c Caller) {
	var in struct {
		Questions []EvalQuestion `json:"questions"`
	}
	if !decode(w, r, 1<<20, &in) {
		return
	}
	rep, err := h.s.Evaluate(r.Context(), c, in.Questions)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

// sourceInput is a source as its dialog sends it: it names its
// credential of Administration › Credentials (0.12.1, CR-11), and sends none.
type sourceInput struct {
	Source Source `json:"source"`
}

// creds is the input's change to the credential kept in the knowledge
// Secret: none since 0.12.1.
func (in sourceInput) creds() CredsChange { return CredsChange{} }

func (h *handler) postSource(w http.ResponseWriter, r *http.Request, c Caller) {
	var in sourceInput
	if !decode(w, r, maxBody, &in) {
		return
	}
	x, err := h.s.SaveSourceWith(r.Context(), c, in.Source, in.creds(), true)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, x)
}

func (h *handler) putSource(w http.ResponseWriter, r *http.Request, c Caller) {
	var in sourceInput
	if !decode(w, r, maxBody, &in) {
		return
	}
	in.Source.ID = r.PathValue("id")
	x, err := h.s.SaveSourceWith(r.Context(), c, in.Source, in.creds(), false)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, x)
}

func (h *handler) deleteSource(w http.ResponseWriter, r *http.Request, c Caller) {
	if err := h.s.RemoveSource(r.Context(), c, r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"removed": true})
}

func (h *handler) postSourceOn(w http.ResponseWriter, r *http.Request, c Caller) {
	var in struct {
		On bool `json:"on"`
	}
	if !decode(w, r, maxBody, &in) {
		return
	}
	if err := h.s.SetSourceOn(r.Context(), c, r.PathValue("id"), in.On); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"on": in.On})
}

func (h *handler) postSourceTest(w http.ResponseWriter, r *http.Request, c Caller) {
	t, err := h.s.TestSource(r.Context(), c, r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusOK, failedTest(t, err))
		return
	}
	writeJSON(w, http.StatusOK, testAnswer(t))
}

// failedTest is a Test's answer when it failed: the error, and the
// certificate the address presented when it is not trusted (CR-15).
func failedTest(t SourceTest, err error) map[string]any {
	out := map[string]any{"ok": false, "error": err.Error()}
	if t.Certificate != nil {
		out["certificate"] = t.Certificate
	}
	return out
}

// testAnswer is a Test's answer: a live source is OK when every address
// was read.
func testAnswer(t SourceTest) map[string]any {
	ok := true
	for _, c := range t.Live {
		ok = ok && c.OK
	}
	out := map[string]any{"ok": ok, "items": t.Items, "sample": t.Sample, "skipped": t.Skipped, "skippedWhy": t.SkippedWhy}
	if t.Live != nil {
		out["live"] = t.Live
	}
	if t.Certificate != nil {
		out["certificate"] = t.Certificate
	}
	if !ok {
		out["error"] = "not every address could be read"
	}
	return out
}

// sourceTestInput is a source's dialog as typed (KN-26): saved is the id
// of the source being edited, whose saved credential a blank field keeps.
type sourceTestInput struct {
	sourceInput
	Saved string `json:"saved,omitempty"`
}

func (h *handler) postSourceTestTyped(w http.ResponseWriter, r *http.Request, c Caller) {
	var in sourceTestInput
	if !decode(w, r, maxBody, &in) {
		return
	}
	t, err := h.s.TestSourceAsTyped(r.Context(), c, in.Source, in.creds(), in.Saved)
	if errors.Is(err, ErrDenied) {
		fail(w, err)
		return
	}
	if err != nil {
		writeJSON(w, http.StatusOK, failedTest(t, err))
		return
	}
	writeJSON(w, http.StatusOK, testAnswer(t))
}

func (h *handler) postDocument(w http.ResponseWriter, r *http.Request, c Caller) {
	var in struct {
		Name  string  `json:"name"`
		Data  string  `json:"data"`
		Trust *string `json:"trust"`
	}
	if !decode(w, r, maxUpload, &in) {
		return
	}
	body, err := base64.StdEncoding.DecodeString(in.Data)
	if err != nil {
		writeError(w, http.StatusBadRequest, "the document is not base64")
		return
	}
	v, err := h.s.UploadWith(r.Context(), c, r.PathValue("id"), in.Name, body, in.Trust)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"version": v})
}

// putDocumentTrust sets an uploaded document's own trust (KN-61): trust
// "" is its source's.
func (h *handler) putDocumentTrust(w http.ResponseWriter, r *http.Request, c Caller) {
	var in struct {
		Trust string `json:"trust"`
	}
	if !decode(w, r, maxBody, &in) {
		return
	}
	v, err := h.s.SetDocumentTrust(r.Context(), c, r.PathValue("id"), r.PathValue("name"), in.Trust)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h *handler) deleteDocument(w http.ResponseWriter, r *http.Request, c Caller) {
	if err := h.s.RemoveDocument(r.Context(), c, r.PathValue("id"), r.PathValue("name")); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"removed": true})
}

func (h *handler) putStore(w http.ResponseWriter, r *http.Request, c Caller) {
	var in StoreInput
	if !decode(w, r, maxBody, &in) {
		return
	}
	if _, err := h.s.SaveStore(r.Context(), c, in); err != nil {
		fail(w, err)
		return
	}
	h.getSettings(w, r, c)
}

func (h *handler) postStoreTest(w http.ResponseWriter, r *http.Request, c Caller) {
	var in StoreInput
	if !decode(w, r, maxBody, &in) {
		return
	}
	check, err := h.s.TestStore(r.Context(), c, in)
	if errors.Is(err, ErrDenied) {
		fail(w, err)
		return
	}
	out := map[string]any{"ok": true, "check": check}
	if err != nil {
		out = map[string]any{"ok": false, "error": err.Error()}
	}
	if cert := h.s.StoreCertificate(r.Context(), c, in, err == nil); cert != nil {
		out["certificate"] = cert
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) postSourceTrust(w http.ResponseWriter, r *http.Request, c Caller) {
	var in TrustInput
	if !decode(w, r, maxBody, &in) {
		return
	}
	p, err := h.s.TrustSource(r.Context(), c, in)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (h *handler) deleteSourceTrust(w http.ResponseWriter, r *http.Request, c Caller) {
	if err := h.s.ForgetSource(r.Context(), c, r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"forgotten": true})
}

func (h *handler) postStoreTrust(w http.ResponseWriter, r *http.Request, c Caller) {
	var in struct {
		SHA256 string `json:"sha256"`
	}
	if !decode(w, r, maxBody, &in) {
		return
	}
	p, err := h.s.TrustStore(r.Context(), c, in.SHA256)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (h *handler) deleteStoreTrust(w http.ResponseWriter, r *http.Request, c Caller) {
	if err := h.s.ForgetStore(r.Context(), c); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"forgotten": true})
}

func (h *handler) postStoreMove(w http.ResponseWriter, r *http.Request, c Caller) {
	var in StoreInput
	if !decode(w, r, maxBody, &in) {
		return
	}
	n, err := h.s.MoveStore(r.Context(), c, in)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"files": n})
}

func (h *handler) putHook(w http.ResponseWriter, r *http.Request, c Caller) {
	var in struct {
		Token string `json:"token"`
	}
	if !decode(w, r, maxBody, &in) {
		return
	}
	if err := h.s.SaveHookToken(r.Context(), c, strings.TrimSpace(in.Token)); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"hook": in.Token != ""})
}

func (h *handler) postHook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "the request is too large")
		return
	}
	if !h.s.HookAuth(r.Context(), r.Header.Get, body) {
		h.s.audit(audit.Event{Action: ActionHook, Who: audit.Who{Name: "webhook"}, Target: r.PathValue("target"), Outcome: audit.OutcomeDenied, Detail: "a webhook without the knowledge webhook's token was refused", From: r.RemoteAddr})
		writeError(w, http.StatusUnauthorized, "the webhook's token is missing or wrong")
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Minute)
	defer cancel()
	if err := h.s.Hook(ctx, r.PathValue("target")); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"accepted": true})
}

func (h *handler) getStatus(w http.ResponseWriter, r *http.Request, c Caller) {
	if !c.SuperAdmin {
		fail(w, wrapf(ErrDenied, "only a SuperAdmin sees the syncs"))
		return
	}
	st, err := h.s.Status(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *handler) reader(w http.ResponseWriter, c Caller) bool {
	if !c.Reader {
		fail(w, wrapf(ErrDenied, "sign in to the console to read the wiki"))
		return false
	}
	return true
}

func (h *handler) getPages(w http.ResponseWriter, r *http.Request, c Caller) {
	if !h.reader(w, c) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"pages": h.s.Pages(), "retired": h.s.RetiredPages(), "connected": h.s.Connected()})
}

// --- Library tab (Mycroft’s until 0.15.0; Phase 12, wave 5) ---

func (h *handler) getWiki(w http.ResponseWriter, r *http.Request, c Caller) {
	st, err := h.s.Wiki(r.Context(), c)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *handler) postAdd(w http.ResponseWriter, r *http.Request, c Caller) {
	var in AddInput
	if !decode(w, r, maxUpload, &in) {
		return
	}
	res, err := h.s.Add(r.Context(), c, in)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

func (h *handler) deleteAdded(w http.ResponseWriter, r *http.Request, c Caller) {
	if err := h.s.RemoveAdded(r.Context(), c, r.PathValue("name")); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"removed": true})
}

// --- What Mycroft draws on (0.12.1) ---

func (h *handler) getUploads(w http.ResponseWriter, r *http.Request, c Caller) {
	v, err := h.s.Uploads(r.Context(), c)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h *handler) deleteUpload(w http.ResponseWriter, r *http.Request, c Caller) {
	res, err := h.s.RemoveUpload(r.Context(), c, r.PathValue("source"), r.PathValue("name"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *handler) getItems(w http.ResponseWriter, r *http.Request, c Caller) {
	q := r.URL.Query()
	offset, _ := strconv.Atoi(q.Get("offset"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	page, err := h.s.Items(r.Context(), c, ItemsQuery{Source: q.Get("source"), Type: q.Get("type"), State: q.Get("state"), Q: q.Get("q"), Offset: offset, Limit: limit})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (h *handler) getSources(w http.ResponseWriter, r *http.Request, c Caller) {
	v, err := h.s.SourceSummaries(r.Context(), c)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h *handler) getItem(w http.ResponseWriter, r *http.Request, c Caller) {
	q := r.URL.Query()
	d, err := h.s.Item(r.Context(), c, q.Get("source"), q.Get("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (h *handler) postExclusion(w http.ResponseWriter, r *http.Request, c Caller) {
	var in ExcludeInput
	if !decode(w, r, maxBody, &in) {
		return
	}
	res, err := h.s.Exclude(r.Context(), c, r.PathValue("id"), in)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *handler) deleteExclusion(w http.ResponseWriter, r *http.Request, c Caller) {
	q := r.URL.Query()
	if err := h.s.Include(r.Context(), c, r.PathValue("id"), q.Get("pattern"), q.Get("under") == "1"); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"included": true, "text": "Included again: it is read at the next sync, its Wiki sync job's next run or Run now."})
}

func (h *handler) postRewrite(w http.ResponseWriter, r *http.Request, c Caller) {
	var in struct {
		Pages []string `json:"pages"`
		Title string   `json:"title"`
		Why   string   `json:"why"`
	}
	if !decode(w, r, maxBody, &in) {
		return
	}
	res, err := h.s.Rewrite(r.Context(), c, in.Pages, in.Title, in.Why)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

// --- A page's own actions (KN-23, KN-24) ---

func (h *handler) postOutdated(w http.ResponseWriter, r *http.Request, c Caller) {
	var in struct {
		Path string `json:"path"`
		Text string `json:"text"`
	}
	if !decode(w, r, MaxNote+64<<10, &in) {
		return
	}
	res, err := h.s.Outdated(r.Context(), c, in.Path, in.Text)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

func (h *handler) getRequests(w http.ResponseWriter, r *http.Request, c Caller) {
	if !c.Reviewer {
		fail(w, wrapf(ErrDenied, "only an Admin or a SuperAdmin decides a request to retire a page"))
		return
	}
	list, err := h.s.PageRequests(r.Context(), r.URL.Query().Get("all") == "1")
	if err != nil {
		fail(w, err)
		return
	}
	type row struct {
		PageRequest
		CanApprove bool `json:"canApprove"`
		Mine       bool `json:"mine"`
	}
	out := make([]row, 0, len(list))
	for _, x := range list {
		out = append(out, row{PageRequest: x, CanApprove: x.CanApprove(c.ID), Mine: x.By == c.ID})
	}
	writeJSON(w, http.StatusOK, map[string]any{"requests": out})
}

func (h *handler) postRequest(w http.ResponseWriter, r *http.Request, c Caller) {
	var in struct {
		Action string `json:"action"`
		Path   string `json:"path"`
		Reason string `json:"reason"`
	}
	if !decode(w, r, maxBody, &in) {
		return
	}
	req, err := h.s.AskPage(r.Context(), c, in.Action, in.Path, in.Reason)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, req)
}

func (h *handler) postRequestApprove(w http.ResponseWriter, r *http.Request, c Caller) {
	req, err := h.s.DecidePage(r.Context(), c, r.PathValue("id"), true, "")
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, req)
}

func (h *handler) postRequestReject(w http.ResponseWriter, r *http.Request, c Caller) {
	var in struct {
		Comment string `json:"comment"`
	}
	if !decode(w, r, maxBody, &in) {
		return
	}
	req, err := h.s.DecidePage(r.Context(), c, r.PathValue("id"), false, in.Comment)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, req)
}

// --- end of the Library tab.

// pageView is a page as its view shows it: the page, the correction that
// waits for it and the request to retire it or make it active again that
// waits, if any (KN-23, KN-24).
type pageView struct {
	Page
	Correction *Correction  `json:"correction,omitempty"`
	Request    *PageRequest `json:"request,omitempty"`
}

func (h *handler) getPage(w http.ResponseWriter, r *http.Request, c Caller) {
	if !h.reader(w, c) {
		return
	}
	p, ok := h.s.PageAt(r.URL.Query().Get("path"))
	if !ok {
		fail(w, wrapf(ErrNotFound, "no approved page %q", r.URL.Query().Get("path")))
		return
	}
	v := pageView{Page: p}
	// What waits for the page is said to those who may act on the wiki;
	// a failure to read it leaves it out rather than the page.
	if c.MayAdd() {
		v.Correction, _ = h.s.PendingCorrection(r.Context(), p.Path)
		v.Request, _ = h.s.PageRequestFor(r.Context(), p.Path)
	}
	writeJSON(w, http.StatusOK, v)
}

func (h *handler) getSearch(w http.ResponseWriter, r *http.Request, c Caller) {
	if !h.reader(w, c) {
		return
	}
	q := r.URL.Query()
	writeJSON(w, http.StatusOK, map[string]any{"hits": h.s.SearchContext(r.Context(), q.Get("q"), q.Get("kind"), 20)})
}

func (h *handler) getDrafts(w http.ResponseWriter, r *http.Request, c Caller) {
	if !c.Reviewer {
		fail(w, wrapf(ErrDenied, "only an Admin or a SuperAdmin reviews the wiki's changes"))
		return
	}
	runs, err := h.s.Runs(r.Context(), r.URL.Query().Get("all") == "1")
	if err != nil {
		fail(w, err)
		return
	}
	type row struct {
		Run
		CanApprove bool `json:"canApprove"`
		Mine       bool `json:"mine"`
	}
	out := make([]row, 0, len(runs))
	for _, x := range runs {
		out = append(out, row{Run: x, CanApprove: x.CanApprove(c.ID), Mine: x.StartedBy != "" && x.StartedBy == c.ID})
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": out})
}

func (h *handler) getDraftsCount(w http.ResponseWriter, r *http.Request, c Caller) {
	n, err := h.s.Waiting(r.Context(), c)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"count": n})
}

func (h *handler) getDraft(w http.ResponseWriter, r *http.Request, c Caller) {
	if !c.Reviewer {
		fail(w, wrapf(ErrDenied, "only an Admin or a SuperAdmin reviews the wiki's changes"))
		return
	}
	run, err := h.s.RunByID(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (h *handler) postApprove(w http.ResponseWriter, r *http.Request, c Caller) {
	run, err := h.s.Approve(r.Context(), c, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (h *handler) postReject(w http.ResponseWriter, r *http.Request, c Caller) {
	var in struct {
		Comment string `json:"comment"`
	}
	if !decode(w, r, maxBody, &in) {
		return
	}
	run, err := h.s.Reject(r.Context(), c, r.PathValue("id"), in.Comment)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, run)
}
