package firetest

import "time"

// SettleTime is settle, for the test that holds it to planned.Settle.
func SettleTime() time.Duration { return settle }
