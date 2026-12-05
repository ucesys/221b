package signatures

import "math"

// StatedWeight is how many occurrences the stated likelihood counts as
// (decision 4): one miss in two does not overturn a figure from years of
// experience.
const StatedWeight = 10

// RatioAfter is how many results a signature with no stated figure needs
// before its estimate is the plain ratio (decision 4).
const RatioAfter = 5

// Estimate is how likely a signature's outcome is to follow a firing, in
// percent (MX-20): it starts from the likelihood its author stated,
// weighed as StatedWeight occurrences, and moves towards what was seen.
// Prevented firings and those during a change count neither way: 80%
// stated, with 4 followed and 1 not, is 80%. With no stated figure it is
// the plain ratio of followed to followed and not, once there are
// RatioAfter of them; before that there is none (false).
func Estimate(stated *int, c Counts) (int, bool) {
	seen := c.Followed + c.NotFollowed
	if stated == nil {
		if seen < RatioAfter {
			return 0, false
		}
		return round(100 * float64(c.Followed) / float64(seen)), true
	}
	p := float64(*stated) / 100
	return round(100 * (p*StatedWeight + float64(c.Followed)) / float64(StatedWeight+seen)), true
}

func round(f float64) int { return int(math.Round(f)) }
