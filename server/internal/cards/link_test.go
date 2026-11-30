package cards

import (
	"context"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/kv"
)

// A restore holds the console's address to what the page takes: one it
// would refuse is named and left out, and the address here stays.
func TestARestoredAddressIsCheckedAsThePages(t *testing.T) {
	ctx := context.Background()
	s := &Store{opts: Options{Backend: &kv.Memory{}}}
	if _, err := s.SaveNotifications(ctx, NotifyInput{Link: "https://221b.example.com"}, Person{Name: "Sam"}); err != nil {
		t.Fatal(err)
	}
	open := func(string, string, string) (string, error) { return "", nil }
	_, notes, err := s.Import(ctx, Backup{Notify: &NotifyBackup{Link: "not an address"}}, open)
	if v, verr := s.Notifications(ctx); err != nil || verr != nil || v.Link != "https://221b.example.com" || !strings.Contains(strings.Join(notes, " "), "was not restored") {
		t.Fatalf("after a bad address: %v %v, noted %q", v.Link, err, notes)
	}
	if _, _, err := s.Import(ctx, Backup{Notify: &NotifyBackup{Link: "https://other.example.com/"}}, open); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.Notifications(ctx); v.Link != "https://other.example.com" {
		t.Errorf("after a good one: %q", v.Link)
	}
}
