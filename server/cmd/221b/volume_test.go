package main

import (
	"log/slog"
	"testing"
)

// A database volume size that is not a whole number of bytes of a volume
// is not known, and logged (cmd-221b#13): 500m (a slip for megabytes) was
// one byte, so the 80 % warning never went away; 100E overflowed; -10Gi
// gave the view a negative size.
func TestAVolumeSizeIsAVolumesSize(t *testing.T) {
	for size, want := range map[string]int64{"10Gi": 10 << 30, "500G": 500e9, "": 0, "500m": 0, "100E": 0, "-10Gi": 0, "0": 0, "512": 0, "a lot": 0} {
		if got := volumeBytes(size, slog.New(slog.DiscardHandler)); got != want {
			t.Errorf("%q: %d bytes, want %d", size, got, want)
		}
	}
}
