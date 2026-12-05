package credentials

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/certpin"
	"github.com/ucesys/221b/server/internal/db"
)

// The credentials' list in the database (Phase 13, DB-60): each credential
// a row of credentials, every field a column, read and written one row at
// a time by PGRepo (repo.go, DB-75). The secret part of each stays in the
// Secret under secret-<id>, read and written as before: nothing in this
// file is given a Secret, and no column holds one.
//
// The table also holds rows made with only their id, for a repository, an
// application or a source that names a credential whose own record is not
// here (is_kept false). The list is the kept rows. A row something points
// at is never deleted and inserted again, which would empty the key that
// points at it: a credential that changes is updated in place, one copied
// or restored over a row with only its id fills that row, and one removed
// leaves its row with only its id while anything still points at it.

// migrationScope is the settings row with the note of the upgrade to
// 0.12.1 (CR-12), read whole.
const migrationScope = "credentials-migration"

// pointAtCredentials are the tables with a key to credentials: a row one
// of them points at is kept when its credential is removed.
var pointAtCredentials = []string{"applications", "knowledge_sources", "metric_sources", "repositories"}

// credRow is a row of credentials.
type credRow struct {
	ID          string     `col:"credential_id"`
	Kept        bool       `col:"is_kept"`
	Name        string     `col:"name"`
	Kind        string     `col:"kind"`
	Endpoint    string     `col:"endpoint"`
	Description string     `col:"description"`
	Expires     *time.Time `col:"expires_at"`
	CAPEM       string     `col:"ca_pem"`

	PinSHA256   string     `col:"pinned_cert_sha256"`
	PinSubject  string     `col:"pinned_cert_subject"`
	PinIssuer   string     `col:"pinned_cert_issuer"`
	PinNotAfter *time.Time `col:"pinned_cert_not_after"`
	PinBy       string     `col:"pinned_by"`
	PinAt       *time.Time `col:"pinned_at"`

	SendMethod   string `col:"send_method"`
	SendUsername string `col:"send_username"`
	SendHeader   string `col:"send_header"`
	SendPrefix   string `col:"send_prefix"`
	SendParam    string `col:"send_param"`
	SendCookie   string `col:"send_cookie"`

	Username       string   `col:"username"`
	Region         string   `col:"region"`
	HostKey        string   `col:"host_key"`
	AppID          string   `col:"app_id"`
	InstallationID string   `col:"installation_id"`
	TokenURL       string   `col:"token_url"`
	ClientID       string   `col:"client_id"`
	Scope          string   `col:"scope"`
	CertPEM        string   `col:"cert_pem"`
	Parts          []string `col:"secret_parts"`

	TestedAt    *time.Time `col:"tested_at"`
	TestOK      bool       `col:"is_test_ok"`
	TestTarget  string     `col:"test_target"`
	TestMethod  string     `col:"test_method"`
	TestStatus  int        `col:"test_status"`
	TestText    string     `col:"test_text"`
	TestSuggest string     `col:"test_suggest"`
	TestedBy    string     `col:"tested_by"`

	CertSHA256     string     `col:"test_cert_sha256"`
	CertSubject    string     `col:"test_cert_subject"`
	CertIssuer     string     `col:"test_cert_issuer"`
	CertNotBefore  *time.Time `col:"test_cert_not_before"`
	CertNotAfter   *time.Time `col:"test_cert_not_after"`
	CertNames      []string   `col:"test_cert_names"`
	CertSelfSigned bool       `col:"is_test_cert_self_signed"`
	CertExpired    bool       `col:"is_test_cert_expired"`
	CertTrusted    bool       `col:"is_test_cert_trusted"`
	CertPinned     bool       `col:"is_test_cert_pinned"`
	CertPinnedWas  string     `col:"test_cert_pinned_was"`
	CertTrustable  bool       `col:"is_test_cert_trustable"`
	CertProblem    string     `col:"test_cert_problem"`

	Created   *time.Time `col:"created_at"`
	CreatedBy string     `col:"created_by"`
	Changed   *time.Time `col:"updated_at"`
	ChangedBy string     `col:"updated_by"`
	From      []string   `col:"migrated_from"`
}

// at is a time as a nullable column takes it: none for the zero time.
func at(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}

// timeOf is a nullable column's time, zero when it is null.
func timeOf(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.UTC()
}

// list is a list as a column that is never null takes it, and listOf a
// column's list as the document has it: none, not an empty one. It is a
// copy: the rows are read into the same variables one after another.
func list(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func listOf(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return slices.Clone(s)
}

// rowOf is a credential as its row. A pinned certificate is told by its
// fingerprint, a last test by its time and the certificate it saw by its
// fingerprint, which each of them always has.
func rowOf(c Credential) credRow {
	r := credRow{ID: c.ID, Kept: true, Name: c.Name, Kind: c.Kind, Endpoint: c.Endpoint, Description: c.Description, Expires: at(c.Expires), CAPEM: c.CAPEM,
		SendMethod: c.SendAs.Method, SendUsername: c.SendAs.Username, SendHeader: c.SendAs.Header, SendPrefix: c.SendAs.Prefix, SendParam: c.SendAs.Param, SendCookie: c.SendAs.Cookie,
		Username: c.Username, Region: c.Region, HostKey: c.HostKey, AppID: c.AppID, InstallationID: c.InstallationID, TokenURL: c.TokenURL, ClientID: c.ClientID, Scope: c.Scope,
		CertPEM: c.CertPEM, Parts: list(c.Set), CertNames: []string{},
		Created: at(c.Created), CreatedBy: c.CreatedBy, Changed: at(c.Changed), ChangedBy: c.ChangedBy, From: list(c.From)}
	if p := c.PinnedCert; p != nil {
		r.PinSHA256, r.PinSubject, r.PinIssuer, r.PinNotAfter, r.PinBy, r.PinAt = p.SHA256, p.Subject, p.Issuer, at(p.NotAfter), p.By, at(p.At)
	}
	if t := c.LastTest; t != nil {
		// A test always has its time; one without would read back as none,
		// so it is kept at the time's zero, which is not null.
		when := t.At.UTC()
		r.TestedAt, r.TestOK, r.TestTarget, r.TestMethod, r.TestStatus, r.TestText, r.TestSuggest, r.TestedBy = &when, t.OK, t.Target, t.Method, t.Status, t.Text, t.Suggest, t.By
		if x := t.Certificate; x != nil {
			r.CertSHA256, r.CertSubject, r.CertIssuer, r.CertNotBefore, r.CertNotAfter, r.CertNames = x.SHA256, x.Subject, x.Issuer, at(x.NotBefore), at(x.NotAfter), list(x.Names)
			r.CertSelfSigned, r.CertExpired, r.CertTrusted, r.CertPinned, r.CertPinnedWas, r.CertTrustable, r.CertProblem = x.SelfSigned, x.Expired, x.Trusted, x.Pinned, x.PinnedWas, x.Trustable, x.Problem
		}
	}
	noNUL(&r)
	return r
}

// noNUL replaces the NUL characters of a row's text, which Postgres's
// text refuses, by U+FFFD (credentials#5): a tested server's status line
// may hold one, and a list of before 0.13 kept them. The id is left as it
// is: a row is never kept under another id.
func noNUL(r *credRow) {
	v := reflect.ValueOf(r).Elem()
	for i := 1; i < v.NumField(); i++ {
		switch f := v.Field(i); f.Kind() {
		case reflect.String:
			f.SetString(strings.ReplaceAll(f.String(), "\x00", "\uFFFD"))
		case reflect.Slice:
			if s, ok := f.Interface().([]string); ok {
				out := make([]string, len(s))
				for j, x := range s {
					out[j] = strings.ReplaceAll(x, "\x00", "\uFFFD")
				}
				f.Set(reflect.ValueOf(out))
			}
		}
	}
}

// credentialOf is a kept row as its credential.
func credentialOf(r credRow) Credential {
	c := Credential{ID: r.ID, Name: r.Name, Kind: r.Kind, Endpoint: r.Endpoint, Description: r.Description, Expires: timeOf(r.Expires), CAPEM: r.CAPEM,
		SendAs:   SendAs{Method: r.SendMethod, Username: r.SendUsername, Header: r.SendHeader, Prefix: r.SendPrefix, Param: r.SendParam, Cookie: r.SendCookie},
		Username: r.Username, Region: r.Region, HostKey: r.HostKey, AppID: r.AppID, InstallationID: r.InstallationID, TokenURL: r.TokenURL, ClientID: r.ClientID, Scope: r.Scope,
		CertPEM: r.CertPEM, Set: listOf(r.Parts),
		Created: timeOf(r.Created), CreatedBy: r.CreatedBy, Changed: timeOf(r.Changed), ChangedBy: r.ChangedBy, From: listOf(r.From)}
	if r.PinSHA256 != "" {
		c.PinnedCert = &certpin.Pin{SHA256: r.PinSHA256, Subject: r.PinSubject, Issuer: r.PinIssuer, NotAfter: timeOf(r.PinNotAfter), By: r.PinBy, At: timeOf(r.PinAt)}
	}
	if r.TestedAt != nil {
		t := Test{At: r.TestedAt.UTC(), OK: r.TestOK, Target: r.TestTarget, Method: r.TestMethod, Status: r.TestStatus, Text: r.TestText, Suggest: r.TestSuggest, By: r.TestedBy}
		if r.CertSHA256 != "" {
			t.Certificate = &certpin.Cert{SHA256: r.CertSHA256, Subject: r.CertSubject, Issuer: r.CertIssuer, NotBefore: timeOf(r.CertNotBefore), NotAfter: timeOf(r.CertNotAfter),
				Names: listOf(r.CertNames), SelfSigned: r.CertSelfSigned, Expired: r.CertExpired, Trusted: r.CertTrusted, Pinned: r.CertPinned, PinnedWas: r.CertPinnedWas,
				Trustable: r.CertTrustable, Problem: r.CertProblem}
		}
		c.LastTest = &t
	}
	return c
}

// The statements, made once from the row's columns so they cannot fall
// out of step with it: upsertSQL writes a credential over whatever row
// has its id, and idOnlySQL sets a row back to one with only its id.
var upsertSQL, idOnlySQL = func() (string, string) {
	cols := db.Columns(&credRow{})[1:]
	set, back := make([]string, len(cols)), make([]string, len(cols))
	for i, c := range cols {
		set[i], back[i] = c+" = excluded."+c, c+" = DEFAULT"
	}
	return db.InsertSQL("credentials", &credRow{}) + " ON CONFLICT (credential_id) DO UPDATE SET " + strings.Join(set, ", "),
		"UPDATE credentials SET " + strings.Join(back, ", ") + " WHERE credential_id = $1"
}()

// removeRow takes a credential out of the list: its row is deleted when
// nothing points at it, and set back to one with only its id otherwise,
// so what names it still does (it then reads as a credential that is not
// there, as it did when the list was in the Secret).
func removeRow(ctx context.Context, tx pgx.Tx, id string) error {
	free := make([]string, len(pointAtCredentials))
	for i, table := range pointAtCredentials {
		free[i] = "NOT EXISTS (SELECT 1 FROM " + table + " p WHERE p.credential_id = c.credential_id)"
	}
	tag, err := tx.Exec(ctx, "DELETE FROM credentials c WHERE c.credential_id = $1 AND "+strings.Join(free, " AND "), id)
	if err != nil || tag.RowsAffected() > 0 {
		return err
	}
	_, err = tx.Exec(ctx, idOnlySQL, id)
	return err
}

// Unmatched compares the two halves at a start: the ids of the secrets in
// the Secret that no credential of the list has, and of the credentials
// whose list says a secret part is set and whose secret is not there.
// Neither is changed: a secret without its credential is never used, and
// a credential without its secret says so where it is used. A store that
// cannot list its keys is not compared.
//
// No secret is said to have no credential while the Secret holds a list
// of before 0.13 under its index (credentials#4): every secret-<id> may
// then be a credential of that list. A row
// with only its id (what an application, a repository or a source names)
// names its secret too.
func Unmatched(ctx context.Context, list Repo, secrets SecretStore) (noCredential, noSecret []string, err error) {
	all, ok := secrets.(interface {
		Keys(ctx context.Context) ([]string, error)
	})
	if !ok {
		return nil, nil, nil
	}
	creds, err := list.List(ctx)
	if err != nil {
		return nil, nil, err
	}
	keys, err := all.Keys(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, c := range creds {
		if len(c.Set) > 0 && !slices.Contains(keys, secretKey(c.ID)) {
			noSecret = append(noSecret, c.ID)
		}
	}
	named, settled, err := namedSecrets(ctx, list, secrets, creds)
	if err != nil || !settled {
		return nil, noSecret, err
	}
	for _, key := range keys {
		if id, isSecret := strings.CutPrefix(key, "secret-"); isSecret && !named[id] {
			noCredential = append(noCredential, id)
		}
	}
	slices.Sort(noCredential)
	return noCredential, noSecret, nil
}

// rowKeeper is a list with rows of its own beside the credentials it
// keeps: the database's, whose rows with only their id something points
// at.
type rowKeeper interface {
	rowIDs(ctx context.Context) (map[string]bool, error)
}

func (r *PGRepo) rowIDs(ctx context.Context) (map[string]bool, error) {
	out := map[string]bool{}
	err := r.d.Do(ctx, func(q db.Querier) error {
		clear(out)
		rows, err := q.Query(ctx, "SELECT credential_id FROM credentials")
		if err != nil {
			return err
		}
		var id string
		_, err = pgx.ForEachRow(rows, []any{&id}, func() error { out[id] = true; return nil })
		return err
	})
	return out, err
}

// namedSecrets are the ids whose secret a credential names (creds, the
// list's credentials, and the rows with only their id), and whether the
// list is settled: the Secret holds no list of before 0.13 under its
// index, which a start refuses beside unless 0.13 copied it (DB-100). A
// list that is not settled may name any secret.
func namedSecrets(ctx context.Context, list Repo, secrets SecretStore, creds []Credential) (map[string]bool, bool, error) {
	named := map[string]bool{}
	for _, c := range creds {
		named[c.ID] = true
	}
	if rk, ok := list.(rowKeeper); ok {
		ids, err := rk.rowIDs(ctx)
		if err != nil {
			return nil, false, err
		}
		for id := range ids {
			named[id] = true
		}
	}
	b, _, found, err := secrets.LoadKey(ctx, indexKey)
	if err != nil || found && len(b) > 0 {
		return nil, false, err
	}
	return named, true, nil
}
