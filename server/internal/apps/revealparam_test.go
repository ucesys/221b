package apps

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/kube"
)

// Every masked parameter has a place, by which its value is found again,
// as the chart gets it; what is not masked has none, and neither has a
// place of other parameters.
func TestAMaskedParameterIsFoundByItsPlace(t *testing.T) {
	const values = "db:\n  password: from-the-file\n"
	params := []string{"replicaCount=3", "smtp.apiToken=PLANTED-1", `image.tag=v1,db.password=PLANTED\,2`, "db.password=PLANTED-3", "tokens={PLANTED-4,PLANTED-5}", "auth.password=12345", `extra.pass\/word~x.password=PLANTED-6`}
	command := []string{"replicaCount=5,smtp.apiToken=PLANTED-7"}
	shown, _, places := MaskParamsAt(values, params, nil, true)
	want := map[string]string{"/1/smtp.apiToken": "PLANTED-1", "/3/db.password": "PLANTED,2", "/4/db.password": "PLANTED-3", "/5/tokens": "{PLANTED-4,PLANTED-5}", "/6/auth.password": "12345", `/7/extra.pass\~1word~0x.password`: "PLANTED-6"}
	if len(places) != len(want) || strings.Contains(strings.Join(shown, " "), "PLANTED") {
		t.Fatalf("%q are at %q", shown, places)
	}
	for _, at := range places {
		if got, err := RevealParam(values, params, nil, at); err != nil || got != want[at] {
			t.Errorf("%s shows %q (%v), want %q", at, got, err, want[at])
		}
	}
	for _, at := range []string{"/0/replicaCount", "/2/image.tag", "/1/db.password", "/0/smtp.apiToken", "/9/x", "", "/1"} {
		if got, err := RevealParam(values, params, nil, at); !errors.Is(err, kube.ErrNotMasked) || got != "" {
			t.Errorf("%q shows %q (%v)", at, got, err)
		}
	}
	// A command's are counted apart, and it has them alone.
	_, shownCommand, places := MaskParamsAt(values, params, command, true)
	if !slices.Equal(places, []string{"/1/smtp.apiToken"}) || strings.Contains(strings.Join(shownCommand, " "), "PLANTED") {
		t.Fatalf("the command's %q are at %q", shownCommand, places)
	}
	if got, err := RevealParam(values, params, command, places[0]); err != nil || got != "PLANTED-7" {
		t.Errorf("the command's shows %q (%v)", got, err)
	}
	if _, _, places = MaskParamsAt(values, params, []string{}, true); places != nil {
		t.Errorf("a command with no parameters has %q", places)
	}
	if got, err := RevealParam("", []string{"password=" + strings.Repeat("x", kube.MaxRevealed+1)}, nil, "/0/password"); !errors.Is(err, kube.ErrTooLong) || got != "" {
		t.Errorf("%d bytes are shown (%v)", len(got), err)
	}
	// A placeholder kept as a value hides nothing.
	if _, err := RevealParam("", []string{"password=" + kube.MaskedValue}, nil, "/0/password"); !errors.Is(err, kube.ErrNotMasked) {
		t.Errorf("a placeholder: %v", err)
	}
}
