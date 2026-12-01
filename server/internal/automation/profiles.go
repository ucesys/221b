package automation

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// ProfilesKey holds the execution configurations (Auto-1, second step).
const ProfilesKey = "configs.json"

// Kinds of configuration: an SSH one reaches nodes, a Kubernetes one names
// the identity of commands on a cluster.
const (
	ProfileSSH        = "ssh"
	ProfileKubernetes = "kubernetes"
	maxProfiles       = 50
	maxProfilesBytes  = 32 << 10
	// The built-in configurations, which cannot be changed.
	ProfileNobody    = "read-only"
	ProfileSSHPaired = "login-user"
	ProfileLoginUser = "as-the-person"
)

var (
	profileIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	dnsNameRE   = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)
)

// FleetRef names one cluster's fleet (owner-56): a fleet's id is made from
// its name and is unique only within its cluster. With no cluster it is a
// name that could not be given one, and no fleet's.
type FleetRef struct {
	Cluster string `json:"cluster"`
	Fleet   string `json:"fleet"`
}

// UnmarshalJSON reads a fleet, and the bare fleet id a profile's limit was
// before owner-56 (a backup of then): a fleet of no cluster, so it reaches
// nothing until it is given the clusters it meant.
func (f *FleetRef) UnmarshalJSON(b []byte) error {
	var id string
	if json.Unmarshal(b, &id) == nil {
		*f = FleetRef{Fleet: id}
		return nil
	}
	type plain FleetRef
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	return dec.Decode((*plain)(f))
}

func (f FleetRef) String() string {
	if f.Cluster == "" {
		return f.Fleet + " (of no cluster)"
	}
	return f.Fleet + " of " + f.Cluster
}

func compareRefs(a, b FleetRef) int {
	return cmp.Or(cmp.Compare(a.Cluster, b.Cluster), cmp.Compare(a.Fleet, b.Fleet))
}

// RunProfile supplies a script's privilege (the Run profiles page): over
// SSH for nodes, or as a service account on a cluster.
type RunProfile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	Desc string `json:"desc,omitempty"`
	// Privilege is what an SSH configuration gives: none or full.
	Privilege string `json:"privilege,omitempty"`
	// Namespace and ServiceAccount are a Kubernetes configuration's
	// identity; empty is the person who starts the run.
	Namespace      string `json:"namespace,omitempty"`
	ServiceAccount string `json:"serviceAccount,omitempty"`
	// Limited says it reaches Fleets and no other fleet, so that a limit
	// with no fleet left reaches nothing. A profile with Fleets is limited
	// whatever this says (EveryFleet): what a backup of before owner-56
	// holds has only the fleets.
	Limited bool       `json:"limited,omitempty"`
	Fleets  []FleetRef `json:"fleets,omitempty"`
	// Builtin says it comes with the console.
	Builtin bool `json:"builtin,omitempty"`
}

// Builtin are the run profiles every console has. Their ids stay as they
// were, so runs that name one still find it; only their names changed. SSH
// reaches a node only as the account it was paired with.
func builtinProfiles() []RunProfile {
	return []RunProfile{
		{ID: ProfileNobody, Name: "nobody", Kind: ProfileSSH, Privilege: PrivilegeNobody, Builtin: true, Desc: "Read-only: runs as nobody on the node, so it can change nothing. Every dry run uses it."},
		{ID: ProfileSSHPaired, Name: "ssh-paired account", Kind: ProfileSSH, Privilege: PrivilegeElevated, Builtin: true, Desc: "Fully inherited: runs with all the rights of the account each node was paired with, including sudo, up to the fleet's ceiling."},
		{ID: ProfileLoginUser, Name: "login-user", Kind: ProfileKubernetes, Builtin: true, Desc: "Kubernetes commands run as the signed-in person who starts the run, so their own access decides."},
	}
}

// Validate checks a configuration before it is kept.
func (c *RunProfile) Validate() error {
	c.Name = strings.TrimSpace(c.Name)
	switch {
	case !profileIDRE.MatchString(c.ID):
		return fmt.Errorf("%w: a run profile's id is lower-case letters, digits and dashes", ErrInvalid)
	case c.ID == ProfileNobody || c.ID == ProfileSSHPaired || c.ID == ProfileLoginUser:
		return fmt.Errorf("%w: %s comes with the console", ErrInvalid, c.ID)
	case c.Name == "" || len(c.Name) > 80:
		return fmt.Errorf("%w: a run profile's name is 1 to 80 characters", ErrInvalid)
	case len(c.Desc) > 400:
		return fmt.Errorf("%w: a description is at most 400 characters", ErrInvalid)
	}
	switch c.Kind {
	case ProfileSSH:
		if c.Privilege != PrivilegeNobody && c.Privilege != PrivilegeElevated {
			return fmt.Errorf("%w: an SSH run profile's privilege is nobody or elevated", ErrInvalid)
		}
		c.Namespace, c.ServiceAccount = "", ""
	case ProfileKubernetes:
		c.Privilege = ""
		if !dnsNameRE.MatchString(c.Namespace) || !dnsNameRE.MatchString(c.ServiceAccount) {
			return fmt.Errorf("%w: a Kubernetes run profile names a namespace and a service account", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: a run profile is ssh or kubernetes", ErrInvalid)
	}
	for _, f := range c.Fleets {
		if f.Fleet == "" || len(f.Fleet) > 253 || len(f.Cluster) > 253 {
			return fmt.Errorf("%w: a run profile's fleet is named by its cluster and its id", ErrInvalid)
		}
	}
	c.settle()
	return nil
}

// settle puts the fleets in order, each once, and says limited of a
// profile that has any.
func (c *RunProfile) settle() {
	c.Limited = !c.EveryFleet()
	slices.SortFunc(c.Fleets, compareRefs)
	c.Fleets = slices.Compact(c.Fleets)
	if len(c.Fleets) == 0 {
		c.Fleets = nil
	}
}

// Identity is the Kubernetes identity it names, namespace/name, or "".
func (c RunProfile) Identity() string {
	if c.ServiceAccount == "" {
		return ""
	}
	return c.Namespace + "/" + c.ServiceAccount
}

// Every node of a cluster, and the cluster itself, as the API names them:
// no fleet list reaches them, only a profile that reaches every fleet.
const (
	fleetAllNodes = "_all"
	fleetCluster  = "_cluster"
)

// EveryFleet says it has no limit: it reaches every fleet of every
// cluster. Nothing else may take an empty list of fleets for that.
func (c RunProfile) EveryFleet() bool { return !c.Limited && len(c.Fleets) == 0 }

// Reaches says whether it may be used on a cluster's fleet.
func (c RunProfile) Reaches(cluster, fleet string) bool {
	if c.EveryFleet() {
		return true
	}
	if cluster == "" || fleet == fleetAllNodes || fleet == fleetCluster {
		return false
	}
	return slices.Contains(c.Fleets, FleetRef{Cluster: cluster, Fleet: fleet})
}

// Limit is what it reaches, in words.
func (c RunProfile) Limit() string {
	if c.EveryFleet() {
		return "every fleet"
	}
	if len(c.Fleets) == 0 {
		return "no fleet"
	}
	out := make([]string, len(c.Fleets))
	for i, f := range c.Fleets {
		out[i] = f.String()
	}
	return strings.Join(out, ", ")
}

// Carry gives each fleet of no cluster the clusters that have it, as a
// limit of before owner-56 (a fleet's id alone, whatever the cluster)
// reached them, and returns the ids none has: those stay as they are, and
// reach nothing. It never takes the last fleet out.
func (c *RunProfile) Carry(clustersWith func(fleet string) []string) (left []string) {
	was := !c.EveryFleet()
	var out []FleetRef
	for _, f := range c.Fleets {
		if f.Cluster != "" {
			out = append(out, f)
			continue
		}
		in := clustersWith(f.Fleet)
		if len(in) == 0 {
			out, left = append(out, f), append(left, f.Fleet)
		}
		for _, cluster := range in {
			out = append(out, FleetRef{Cluster: cluster, Fleet: f.Fleet})
		}
	}
	c.Limited, c.Fleets = was, out
	c.settle()
	return left
}

// Configs lists the configurations, the built-in ones first.
func (st *Store) Profiles(ctx context.Context) ([]RunProfile, error) {
	var rec []RunProfile
	if _, err := st.load(ctx, ProfilesKey, &rec); err != nil {
		return nil, err
	}
	for i := range rec {
		rec[i].settle()
	}
	sort.Slice(rec, func(i, j int) bool { return rec[i].ID < rec[j].ID })
	return append(builtinProfiles(), rec...), nil
}

// Config finds one.
func (st *Store) Profile(ctx context.Context, id string) (RunProfile, bool, error) {
	list, err := st.Profiles(ctx)
	if err != nil {
		return RunProfile{}, false, err
	}
	for _, c := range list {
		if c.ID == id {
			return c, true, nil
		}
	}
	return RunProfile{}, false, nil
}

// SetProfile adds or replaces a run profile. A profile limited to fleets
// is refused (ErrLimited) as one that reaches every fleet, unless lift
// says to lift its limit: a page opened before the profile was limited
// lifts nothing.
func (st *Store) SetProfile(ctx context.Context, c RunProfile, lift bool) error {
	_, err := st.setProfile(ctx, c, func(was RunProfile) (bool, error) {
		if lift {
			return false, nil
		}
		return false, fmt.Errorf("%w: %s is limited to fleets (%s), and this save would let it reach every fleet; open it again, and choose every fleet there if that is meant", ErrLimited, was.Name, was.Limit())
	})
	return err
}

// RestoreProfile adds or replaces a run profile by a backup's. It lifts no
// limit: a profile that is limited to fleets here and reaches every fleet
// in the backup keeps the limit it has here, and kept says so.
func (st *Store) RestoreProfile(ctx context.Context, c RunProfile) (kept bool, err error) {
	return st.setProfile(ctx, c, func(RunProfile) (bool, error) { return true, nil })
}

// setProfile adds or replaces a run profile. When that would lift the
// limit of the profile as it is now, lifts says whether to keep the limit
// instead, or refuses.
func (st *Store) setProfile(ctx context.Context, c RunProfile, lifts func(was RunProfile) (keep bool, err error)) (kept bool, err error) {
	c.Fleets = slices.Clone(c.Fleets)
	if err := c.Validate(); err != nil {
		return false, err
	}
	c.Builtin = false
	err = change(ctx, st, ProfilesKey, maxProfilesBytes, func(rec *[]RunProfile) error {
		next := c
		kept = false
		for i, was := range *rec {
			if was.ID != c.ID {
				continue
			}
			if !was.EveryFleet() && next.EveryFleet() {
				keep, err := lifts(was)
				if err != nil {
					return err
				}
				if keep {
					next.Limited, next.Fleets, kept = true, slices.Clone(was.Fleets), true
				}
			}
			(*rec)[i] = next
			return nil
		}
		if len(*rec) >= maxProfiles {
			return fmt.Errorf("%w: at most %d run profiles", ErrFull, maxProfiles)
		}
		*rec = append(*rec, next)
		return nil
	})
	return kept && err == nil, err
}

// DeleteProfile removes a configuration; runs that used it keep its name.
func (st *Store) DeleteProfile(ctx context.Context, id string) error {
	return change(ctx, st, ProfilesKey, maxProfilesBytes, func(rec *[]RunProfile) error {
		for i := range *rec {
			if (*rec)[i].ID == id {
				*rec = append((*rec)[:i], (*rec)[i+1:]...)
				return nil
			}
		}
		return ErrNotFound
	})
}

// ForRun picks and checks the run profile of a run on a cluster's fleet:
// the one asked for, or the built-in that fits. A dry run on nodes always
// uses read-only. A run on nodes is refused when the profile gives less
// than the script declares, or more than the fleet allows; any run, when
// the profile is limited to fleets and this is not one of them.
func ForRun(list []RunProfile, id string, h Header, dryRun bool, cluster, fleet string, fp FleetVariables) (RunProfile, error) {
	find := func(id string) (RunProfile, bool) {
		for _, c := range list {
			if c.ID == id {
				return c, true
			}
		}
		return RunProfile{}, false
	}
	if h.Target == TargetKubernetes {
		if id == "" {
			id = ProfileLoginUser
		}
		c, ok := find(id)
		if !ok {
			return c, fmt.Errorf("%w: no run profile %q", ErrNotFound, id)
		}
		if c.Kind != ProfileKubernetes {
			return c, fmt.Errorf("%w: %s reaches nodes, and this script targets the cluster", ErrInvalid, c.Name)
		}
		if !c.Reaches(cluster, fleet) {
			return c, fmt.Errorf("%w: %s is limited to fleets (%s); a script on the whole cluster needs a run profile that reaches every fleet", ErrInvalid, c.Name, c.Limit())
		}
		return c, nil
	}
	if dryRun {
		c, _ := find(ProfileNobody)
		return c, nil
	}
	if id == "" {
		id = ProfileSSHPaired
		if h.Privilege == PrivilegeNobody {
			id = ProfileNobody
		}
	}
	c, ok := find(id)
	if !ok {
		return c, fmt.Errorf("%w: no run profile %q", ErrNotFound, id)
	}
	if c.Kind != ProfileSSH {
		return c, fmt.Errorf("%w: %s is for the cluster, and this script targets nodes", ErrInvalid, c.Name)
	}
	if !c.Reaches(cluster, fleet) {
		if fleet == fleetAllNodes {
			return c, fmt.Errorf("%w: %s is limited to fleets (%s); a run on all nodes needs a run profile that reaches every fleet", ErrInvalid, c.Name, c.Limit())
		}
		return c, fmt.Errorf("%w: %s does not reach fleet %s: it is limited to fleets (%s)", ErrInvalid, c.Name, FleetRef{Cluster: cluster, Fleet: fleet}, c.Limit())
	}
	if h.Privilege == PrivilegeElevated && c.Privilege != PrivilegeElevated {
		return c, fmt.Errorf("%w: the script declares privilege elevated, and %s gives only %s", ErrInvalid, c.Name, PrivilegeName(c.Privilege))
	}
	if !fp.Allows(c.Privilege) {
		return c, fmt.Errorf("%w: %s gives %s, more than this fleet allows (%s)", ErrInvalid, c.Name, PrivilegeName(c.Privilege), PrivilegeName(fp.CeilingOrDefault()))
	}
	return c, nil
}
