package cards

import "time"

// Early warnings on the notification channels (Phase 14 M2, MX-22,
// decision 6 of docs/observability.md): a channel switched on for early
// warnings is told of one the moment it is raised, with the sentence that
// matters, the objects and a link; never a sample, a query or a value of
// the store beyond what the sentence says.
//
// This file holds the types the parts of M2 agreed on (the contract
// commit): lestrade.Notifier names them. Sending is this package's own
// work, as *Store's method EarlyWarning, of the shape lestrade.Notifier
// gives.

// EarlyWarningMessage is what a channel is told of an early warning.
type EarlyWarningMessage struct {
	// Cluster is the cluster's id, ClusterName its name.
	Cluster     string
	ClusterName string
	// Check is the signature's check name (engine.fabric-drop), Title its
	// title.
	Check string
	Title string
	// Severity is the signature's: error or warning.
	Severity string
	// Sentence is what happened ("engine-executor-3: fabric drops went
	// from 0 to 3 at 14:02."), Basis what it has meant before ("Followed
	// by loss of the executor within 20 minutes in 4 of 5 past
	// occurrences."), and Checks what to look at first.
	Sentence string
	Basis    string
	Checks   []string
	// Objects are what it fired on, all of them for a grouped warning.
	Objects []EarlyWarningObject
	// Change names the planned change under way, in words, for a warning
	// of a signature that warns during one; "" for none.
	Change string
	// Began is the warning's first firing.
	Began time.Time
	// Path is the early warning's page in the console, after the console's
	// address (#/observability/…): the link is the address of Settings ›
	// Notifications followed by it, as a card's is.
	Path string
}

// EarlyWarningObject is an object a warning fired on, as a message names
// it.
type EarlyWarningObject struct {
	// Kind is the Kubernetes kind (Pod, Node…).
	Kind string
	// Namespace is "" for a node.
	Namespace string
	Name      string
	// Node is the node a pod runs on; "" when not known.
	Node string
}

// Delivery is how telling one channel went.
type Delivery struct {
	// ChannelID is the channel's notification_channel_id.
	ChannelID string
	// At is when it was sent.
	At time.Time
	// Error says why it was not told, never the channel's address; "" when
	// it was.
	Error string
}
