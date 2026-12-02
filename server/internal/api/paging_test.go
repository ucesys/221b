package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/awsv4"
	"github.com/ucesys/221b/server/internal/backup"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/s3/s3test"
)

func TestPageArgs(t *testing.T) {
	for _, c := range []struct {
		q             string
		def, max      int
		limit, offset int
	}{
		{"", 200, 5000, 200, 0},
		{"limit=3&offset=6", 200, 5000, 3, 6},
		{"limit=9000", 200, 5000, 5000, 0},
		{"limit=x&offset=-2", 0, 0, 0, 0},
		{"limit=0&offset=4", 0, 0, 0, 4},
	} {
		q, _ := url.ParseQuery(c.q)
		if l, o := pageArgs(q, c.def, c.max); l != c.limit || o != c.offset {
			t.Fatalf("%q: limit %d offset %d", c.q, l, o)
		}
	}
	rows := []int{1, 2, 3, 4, 5}
	if got := fmt.Sprint(pageSlice(rows, 2, 3), pageSlice(rows, 0, 1), pageSlice(rows, 2, 9)); got != "[4 5] [2 3 4 5] []" {
		t.Fatalf("pages: %s", got)
	}
}

// owner-4: Approvals' decisions are paged on the server. The list gave the
// newest 200 decisions and no more; ?limit=&offset= now page through all
// of them, newest first in one order, with total counting them. What
// waits is listed whole on every page. A client that asks for no page gets
// what it got before.
func TestApprovalsDecisionsArePaged(t *testing.T) {
	e := autoSetup(t, "ops@corp.example", clusters.EnvOther)
	ctx := context.Background()
	who := automation.Who{Name: "Kim", User: "kim"}
	decider := automation.Who{Name: "Lee", User: "lee"}
	at := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	for i := range 5 {
		when := at.Add(time.Duration(i) * time.Hour)
		if _, err := e.store.NewChange(ctx, automation.VariableChange{Cluster: clusters.LocalID, Fleet: "_all", By: who, State: automation.ChangeApproved, Changed: []string{fmt.Sprintf("V%d", i)}, DecidedBy: &decider, DecidedAt: &when}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.store.NewChange(ctx, automation.VariableChange{Cluster: clusters.LocalID, Fleet: "_all", By: who, State: automation.ChangeWaiting, Changed: []string{"W"}}); err != nil {
		t.Fatal(err)
	}
	read := func(query string) (pending, decided string, total int) {
		t.Helper()
		r, b := send(t, e.c, http.MethodGet, e.srv.URL+"/api/v1/admin/approvals"+query, "")
		var got struct {
			Items []approvalRow `json:"items"`
			Total int           `json:"total"`
		}
		if err := json.Unmarshal([]byte(b), &got); r.StatusCode != http.StatusOK || err != nil {
			t.Fatalf("approvals: %s %v %s", r.Status, err, b)
		}
		var p, d []string
		for _, it := range got.Items {
			name := it.What[strings.LastIndex(it.What, " ")+1:]
			if it.State == approvalPending {
				p = append(p, name)
			} else {
				d = append(d, name)
			}
		}
		return strings.Join(p, ","), strings.Join(d, ","), got.Total
	}
	var pages []string
	for _, off := range []int{0, 2, 4} {
		p, d, total := read(fmt.Sprintf("?limit=2&offset=%d", off))
		if p != "W" || total != 5 {
			t.Fatalf("offset %d: pending %q, total %d", off, p, total)
		}
		pages = append(pages, d)
	}
	if got := strings.Join(pages, "|"); got != "V4,V3|V2,V1|V0" {
		t.Fatalf("the pages: %s", got)
	}
	if p, d, total := read(""); p != "W" || d != "V4,V3,V2,V1,V0" || total != 5 {
		t.Fatalf("an old client: %q %q %d", p, d, total)
	}
	if _, d, total := read("?offset=30"); d != "" || total != 5 {
		t.Fatalf("past the end: %q %d", d, total)
	}
}

// owner-4: Automation's Run history is paged on the server: ?limit=&offset=
// give a page of what ?state= keeps, newest first in one order, and total
// counts it. Without a limit, every entry, as before.
func TestRunHistoryIsPaged(t *testing.T) {
	e := valuesSetup(t)
	for range 5 {
		if code, body := e.do(t, "POST", "/api/v1/automation/runs", runBody(`{}`)); code != http.StatusOK {
			t.Fatalf("a run: %d %s", code, body)
		}
	}
	read := func(query string) (string, int) {
		t.Helper()
		code, body := e.do(t, "GET", "/api/v1/automation/history"+query, "")
		var ans struct {
			Entries []struct {
				Run *struct {
					ID int `json:"id"`
				} `json:"run"`
			} `json:"entries"`
			Total int `json:"total"`
		}
		if err := json.Unmarshal([]byte(body), &ans); code != http.StatusOK || err != nil {
			t.Fatalf("history%s: %d %v %s", query, code, err, body)
		}
		var ids []string
		for _, x := range ans.Entries {
			ids = append(ids, fmt.Sprint(x.Run.ID))
		}
		return strings.Join(ids, ","), ans.Total
	}
	var pages []string
	for _, off := range []int{0, 2, 4} {
		ids, total := read(fmt.Sprintf("?limit=2&offset=%d", off))
		if total != 5 {
			t.Fatalf("offset %d: total %d", off, total)
		}
		pages = append(pages, ids)
	}
	if got := strings.Join(pages, "|"); got != "5,4|3,2|1" {
		t.Fatalf("the pages: %s", got)
	}
	if ids, total := read(""); ids != "5,4,3,2,1" || total != 5 {
		t.Fatalf("an old client: %s of %d", ids, total)
	}
	if ids, total := read("?state=waiting&limit=2"); ids != "" || total != 0 {
		t.Fatalf("a state with none: %q of %d", ids, total)
	}
}

// owner-4: the backups in the bucket are paged on the server, newest first
// by the time in their names: ?limit=&offset= give a page and total counts
// them all. Without a limit, every backup, as before.
func TestTheBucketsBackupsArePaged(t *testing.T) {
	key := awsv4.Credentials{AccessKeyID: "AKIAPAGING", SecretAccessKey: "paging-secret-value"}
	fake := s3test.New("backups", "eu-central-1", key)
	defer fake.Close()
	kvb := &kv.Memory{}
	srv, c, _, _, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) {
		sched := backup.NewScheduler(backup.Options{Registry: backup.NewRegistry(), Store: kvb, Secrets: &backup.MemorySecret{}, Audit: o.Audit, HTTP: fake.Client(), Version: "0.14.0 (test)"})
		o.KV, o.Backup, o.BackupS3 = kvb, backup.NewRegistry(), sched
	})
	var v backupS3View
	if _, body := send(t, c, http.MethodGet, srv.URL+"/api/v1/admin/backup/s3", ""); json.Unmarshal([]byte(body), &v) != nil {
		t.Fatalf("the settings: %s", body)
	}
	set := backup.S3Settings{Enabled: true, Bucket: "backups", Prefix: "prod/", Region: "eu-central-1", Endpoint: fake.URL, PathStyle: true, Credentials: backup.CredentialsKeys,
		Schedule: v.Settings.Schedule, Retention: backup.Retention{Mode: backup.KeepCount, Count: 14}}
	in, _ := json.Marshal(map[string]any{"settings": set, "keys": map[string]string{"accessKeyId": key.AccessKeyID, "secretAccessKey": key.SecretAccessKey}})
	if resp, body := send(t, c, http.MethodPut, srv.URL+"/api/v1/admin/backup/s3", string(in)); resp.StatusCode != http.StatusOK {
		t.Fatalf("the save: %s %s", resp.Status, body)
	}
	at := time.Date(2026, 11, 20, 3, 0, 0, 0, time.UTC)
	for i := range 5 {
		taken := at.AddDate(0, 0, i)
		fake.Set("prod/221b-backup-"+taken.Format("2006-01-02-150405")+".json.gz", []byte("x"), taken)
	}
	read := func(query string) (string, int) {
		t.Helper()
		resp, body := send(t, c, http.MethodGet, srv.URL+"/api/v1/admin/backup/s3/objects"+query, "")
		var list struct {
			Backups []backup.Listed `json:"backups"`
			Total   int             `json:"total"`
		}
		if err := json.Unmarshal([]byte(body), &list); resp.StatusCode != http.StatusOK || err != nil {
			t.Fatalf("the list%s: %s %v %s", query, resp.Status, err, body)
		}
		var days []string
		for _, b := range list.Backups {
			days = append(days, b.Taken.Format("02"))
		}
		return strings.Join(days, ","), list.Total
	}
	var pages []string
	for _, off := range []int{0, 2, 4} {
		days, total := read(fmt.Sprintf("?limit=2&offset=%d", off))
		if total != 5 {
			t.Fatalf("offset %d: total %d", off, total)
		}
		pages = append(pages, days)
	}
	if got := strings.Join(pages, "|"); got != "24,23|22,21|20" {
		t.Fatalf("the pages: %s", got)
	}
	if days, total := read(""); days != "24,23,22,21,20" || total != 5 {
		t.Fatalf("an old client: %s of %d", days, total)
	}
}
