package stats

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

// The words of a finding: values in the unit its metric's name says,
// spans of time as a person says them, moments as the design writes them.

// unit is what a metric's values are: the catalogue's, or from its name.
type unit int

const (
	unitNumber unit = iota
	unitBytes
	unitSeconds
	unitRatio
	unitVCPU
	unitBytesPerSec
	unitPerSec
)

// unitFor is the unit a catalogue gives (a metrics.Unit constant), or the
// one the metric's name says when it gives none.
func unitFor(declared, metric string) unit {
	switch declared {
	case metrics.UnitVCPU:
		return unitVCPU
	case metrics.UnitBytes:
		return unitBytes
	case metrics.UnitRatio:
		return unitRatio
	case metrics.UnitSeconds:
		return unitSeconds
	case metrics.UnitBytesPerSec:
		return unitBytesPerSec
	case metrics.UnitPerSec:
		return unitPerSec
	case metrics.UnitCount:
		return unitNumber
	}
	return unitOf(metric)
}

// unitOf reads a metric's unit from its name's suffix, as the drawers'
// charts do: _bytes, _seconds, _ratio; a plain number otherwise. A
// counter's _total is looked through.
func unitOf(metric string) unit {
	name := metric
	if i := strings.IndexAny(name, "{[( "); i >= 0 {
		name = name[:i]
	}
	name = strings.TrimSuffix(name, "_total")
	switch {
	case strings.HasSuffix(name, "_bytes"):
		return unitBytes
	case strings.HasSuffix(name, "_seconds"):
		return unitSeconds
	case strings.HasSuffix(name, "_ratio"):
		return unitRatio
	}
	return unitNumber
}

// value says v in u: 8 GiB, 150 ms, 91%, 200.
func value(v float64, u unit) string {
	switch u {
	case unitBytes:
		a := math.Abs(v)
		for _, s := range []struct {
			size float64
			name string
		}{{1 << 40, "TiB"}, {1 << 30, "GiB"}, {1 << 20, "MiB"}, {1 << 10, "KiB"}} {
			// The largest unit the value is a tenth of: 0.6 GiB, 50 MiB.
			if a >= s.size/10 {
				return number(v/s.size) + " " + s.name
			}
		}
		return number(v) + " bytes"
	case unitSeconds:
		a := math.Abs(v)
		switch {
		case a == 0:
			return "0 s"
		case a < 1e-3:
			return number(v*1e6) + " µs"
		case a < 1:
			return number(v*1e3) + " ms"
		}
		return number(v) + " s"
	case unitRatio:
		return number(v*100) + "%"
	case unitVCPU:
		return number(v) + " vCPU"
	case unitBytesPerSec:
		return value(v, unitBytes) + "/s"
	case unitPerSec:
		return number(v) + "/s"
	}
	return number(v)
}

// number is v to three significant figures, without a trailing zero.
func number(v float64) string {
	if v == 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return "0"
	}
	a := math.Abs(v)
	digits := 3 - int(math.Floor(math.Log10(a))) - 1
	if digits < 0 {
		r := math.Round(v)
		return strconv.FormatFloat(r, 'f', 0, 64)
	}
	if digits > 6 {
		digits = 6
	}
	s := strconv.FormatFloat(v, 'f', digits, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}

// perHour says a slope: 0.6 GiB an hour.
func perHour(v float64, u unit) string { return value(v, u) + " an hour" }

// duration says a span of time to the unit that suits it: 25 minutes,
// 2 hours, 3 days.
func duration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return plural(int(math.Round(d.Seconds())), "second")
	case d%time.Hour == 0 && d < 48*time.Hour:
		return plural(int(d/time.Hour), "hour")
	case d < 2*time.Hour:
		return plural(int(math.Round(d.Minutes())), "minute")
	case math.Round(d.Hours()) < 48:
		return plural(int(math.Round(d.Hours())), "hour")
	}
	return plural(int(math.Round(d.Hours()/24)), "day")
}

// between says a range of time in one unit, the earliest rounded down and
// the latest up: 5 to 7 hours, 40 to 55 minutes.
func between(from, to time.Duration) string {
	if to < from {
		from, to = to, from
	}
	var size time.Duration
	var name string
	switch {
	case to < 2*time.Hour:
		size, name = time.Minute, "minute"
	case to < 48*time.Hour:
		size, name = time.Hour, "hour"
	default:
		size, name = 24*time.Hour, "day"
	}
	lo := int(math.Floor(float64(from) / float64(size)))
	hi := int(math.Ceil(float64(to) / float64(size)))
	if size == time.Minute {
		lo, hi = max(lo, 0), max(hi, 1)
	}
	if lo == hi {
		return plural(lo, name)
	}
	return fmt.Sprintf("%d to %d %ss", lo, hi, name)
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// moment writes a moment as the design does: 2026-12-04T09:12Z.
func moment(t time.Time) string { return t.UTC().Format("2006-01-02T15:04Z") }

// clock writes a moment's time of day: 09:12Z.
func clock(t time.Time) string { return t.UTC().Format("15:04Z") }

// pWords says a test's p as a person can check it: p 0.003, p < 0.001.
func pWords(p float64) string {
	if p < 0.001 {
		return "p < 0.001"
	}
	s := strconv.FormatFloat(p, 'g', 1, 64)
	// Rounded up to the level it passed, it would seem not to pass.
	if r, _ := strconv.ParseFloat(s, 64); r >= TrendAlpha && p < TrendAlpha {
		s = strconv.FormatFloat(p, 'g', 2, 64)
	}
	return "p " + s
}
