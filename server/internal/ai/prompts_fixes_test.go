package ai

import (
	"regexp"
	"slices"
	"testing"
)

// The compact form names no tool it does not have: it told a small model
// to start from two that were not in its list, and the call was refused
// (PT-11; AS-07).
func TestTheCompactFormNamesOnlyItsToolsPT11(t *testing.T) {
	named := 0
	for _, word := range regexp.MustCompile(`\b[a-z]+(?:_[a-z]+)+\b`).FindAllString(CompactCore(), -1) {
		if !slices.Contains(readTools, word) {
			continue
		}
		named++
		if !slices.Contains(CompactTools, word) {
			t.Errorf("the compact form is told to use %s, which it does not have", word)
		}
	}
	if named == 0 {
		t.Error("the compact form names no tool: the test proves nothing")
	}
}
