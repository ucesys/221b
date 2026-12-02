package apps

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/chart/common/util"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	chartutil "helm.sh/helm/v4/pkg/chart/v2/util"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	"helm.sh/helm/v4/pkg/storage/driver"
)

// --- What a chart's schemas may read: nothing (check-15) ---
//
// Helm checks a chart's values against its values.schema.json, and its
// subcharts' against theirs, with a loader of its own that cannot be
// replaced: it reads what a schema names ($ref, $schema) from any web
// address, redirects included, and from the console's files. Nor can it
// be let read a schema looked through before: the library takes a
// schema's parts in no fixed order, and where a reference leads can
// depend on it. So the console checks the values itself (CheckValues), as
// Helm does, with a loader that reads nothing, and every install and
// upgrade, a render's too, goes through Install and Upgrade: they make
// that check, and only then leave Helm's out.

// Install runs a Helm install, after CheckValues.
func Install(ctx context.Context, i *action.Install, ch *chart.Chart, vals map[string]any) (any, error) {
	if err := CheckValues(ch, vals); err != nil {
		return nil, err
	}
	i.SkipSchemaValidation = true
	return i.RunWithContext(ctx, ch, vals)
}

// Upgrade runs a Helm upgrade, made with cfg, after CheckValues. Given no
// values, it takes the release's, as Helm does; u asks for nothing else of
// them.
func Upgrade(ctx context.Context, cfg *action.Configuration, u *action.Upgrade, name string, ch *chart.Chart, vals map[string]any) (any, error) {
	if len(vals) == 0 {
		var err error
		if vals, err = releaseConfig(cfg, name, vals); err != nil {
			return nil, err
		}
	}
	if err := CheckValues(ch, vals); err != nil {
		return nil, err
	}
	// Helm takes the values that were checked, and no others.
	u.ResetValues, u.ReuseValues, u.ResetThenReuseValues = true, false, false
	u.SkipSchemaValidation = true
	return u.RunWithContext(ctx, name, ch, vals)
}

// releaseConfig is the values of the release Helm upgrades from
// (prepareUpgrade), or vals when it has none.
func releaseConfig(cfg *action.Configuration, name string, vals map[string]any) (map[string]any, error) {
	r, err := cfg.Releases.Last(name)
	if errors.Is(err, driver.ErrReleaseNotFound) {
		return nil, driver.NewErrNoDeployedReleases(name)
	}
	if err != nil {
		return nil, err
	}
	last, err := V1(r)
	if err != nil {
		return nil, err
	}
	from, status := last, last.Info.Status
	switch {
	case status.IsPending():
		return nil, errors.New("another operation (install/upgrade/rollback) is in progress")
	case status != rcommon.StatusDeployed:
		r, err := cfg.Releases.Deployed(name)
		if errors.Is(err, driver.ErrNoDeployedReleases) && (status == rcommon.StatusFailed || status == rcommon.StatusSuperseded) {
			break
		}
		if err != nil {
			return nil, err
		}
		if from, err = V1(r); err != nil {
			return nil, err
		}
	}
	if len(from.Config) > 0 {
		return from.Config, nil
	}
	return vals, nil
}

// CheckValues checks the values a chart would deploy with against its
// schema, and its enabled subcharts' against theirs, as Helm does. A
// schema that needs another from outside its chart is an error that names
// its address: nothing is read. ch is left as it is.
func CheckValues(ch *chart.Chart, vals map[string]any) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("the values could not be checked against the chart's schema: %v", r)
		}
	}()
	// Helm changes the chart as it works out which subcharts are on.
	c := copyForValues(ch)
	if err := chartutil.ProcessDependencies(c, vals); err != nil {
		return err
	}
	all, err := util.CoalesceValues(c, vals)
	if err != nil {
		return err
	}
	var said strings.Builder
	if err := checkSchemas(c, all, &said); err != nil {
		return err
	}
	if said.Len() > 0 {
		return fmt.Errorf("values don't meet the specifications of the schema(s) in the following chart(s):\n%s", said.String())
	}
	return nil
}

// checkSchemas is Helm's ValidateAgainstSchema: what the values do not
// meet is written to said.
func checkSchemas(ch *chart.Chart, vals map[string]any, said *strings.Builder) error {
	if ch.Schema != nil {
		err := checkSchema(ch.Schema, vals)
		var out schemaOutside
		if errors.As(err, &out) {
			out.chart = ch.Name()
			return out
		}
		if err != nil {
			fmt.Fprintf(said, "%s:\n%s", ch.Name(), err)
		}
	}
	for _, sub := range ch.Dependencies() {
		raw := vals[sub.Name()]
		if raw == nil {
			continue
		}
		subVals, ok := raw.(map[string]any)
		if !ok {
			fmt.Fprintf(said, "%s:\ninvalid type for values: expected object (map), got %T\n", sub.Name(), raw)
			continue
		}
		if err := checkSchemas(sub, subVals, said); err != nil {
			return err
		}
	}
	return nil
}

// checkSchema is Helm's ValidateAgainstSingleSchema, with nothing read.
func checkSchema(schema []byte, vals map[string]any) (err error) {
	l := &closedLoader{}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("unable to validate schema: %v", r)
		}
		// The library's own error has the whole address.
		if l.refused != "" {
			err = schemaOutside{address: l.refused}
		}
	}()
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schema))
	if err != nil {
		return err
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(l)
	const name = "file:///values.schema.json"
	if err := c.AddResource(name, doc); err != nil {
		return err
	}
	s, err := c.Compile(name)
	if err != nil {
		return err
	}
	if err := s.Validate(common.Values(vals).AsMap()); err != nil {
		return errors.New(strings.TrimPrefix(err.Error(), "jsonschema validation failed with '"+name+"#'\n") + "\n")
	}
	return nil
}

// schemaOutside says a chart's schema needs one that is not in the chart.
type schemaOutside struct{ chart, address string }

func (s schemaOutside) Error() string {
	return fmt.Sprintf("the values cannot be checked: the values.schema.json of chart %s needs the schema at %s, and 221B reads no schema from outside a chart. The chart needs that schema inside its values.schema.json", s.chart, s.address)
}

// closedLoader reads no schema. One with a urn: allows anything, as Helm
// has it when nothing resolves it.
type closedLoader struct{ refused string }

func (l *closedLoader) Load(address string) (any, error) {
	if u, err := url.Parse(address); err == nil && u.Scheme == "urn" {
		return true, nil
	}
	if l.refused == "" {
		l.refused = bareAddress(address)
	}
	return nil, schemaOutside{address: l.refused}
}

// bareAddress is an address without the parts that can hold a credential.
func bareAddress(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return "an address that cannot be read"
	}
	u.User, u.RawQuery, u.Fragment = nil, "", ""
	return u.String()
}

// copyForValues is a copy of what Helm works a chart's values out from,
// and may change.
func copyForValues(ch *chart.Chart) *chart.Chart {
	out := &chart.Chart{Schema: ch.Schema}
	if ch.Values != nil {
		out.Values = copyValue(ch.Values).(map[string]any)
	}
	if ch.Metadata != nil {
		md := *ch.Metadata
		if md.Dependencies != nil {
			md.Dependencies = make([]*chart.Dependency, len(ch.Metadata.Dependencies))
			for i, d := range ch.Metadata.Dependencies {
				if d != nil {
					dep := *d
					md.Dependencies[i] = &dep
				}
			}
		}
		out.Metadata = &md
	}
	for _, d := range ch.Dependencies() {
		out.AddDependency(copyForValues(d))
	}
	return out
}

func copyValue(v any) any {
	switch v := v.(type) {
	case map[string]any:
		if v == nil {
			return v
		}
		out := make(map[string]any, len(v))
		for k, x := range v {
			out[k] = copyValue(x)
		}
		return out
	case []any:
		if v == nil {
			return v
		}
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = copyValue(x)
		}
		return out
	}
	return v
}
