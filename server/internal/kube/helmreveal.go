package kube

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// One masked Helm value, uncovered for a person who asks (owner-53). It is
// found by its place in the values as they are read then, never in what
// the cache keeps. A place is a JSON pointer (RFC 6901): keys may hold
// dots and slashes, so the paths MaskValues lists do not tell them apart.

const (
	// MaxPlace is the longest place, and maxDepth the most parts of one.
	MaxPlace = 1 << 10
	maxDepth = 64
	// MaxRevealed is the longest value uncovered: no Secret holds more.
	MaxRevealed = 1 << 20
)

var (
	// ErrNotMasked is a place where nothing is masked for people, or
	// where there is nothing.
	ErrNotMasked = errors.New("nothing is masked there")
	// ErrTooLong is a value, or values, past what is shown.
	ErrTooLong = errors.New("it is too long to show")
)

// MaskedPlaces are the places of the masked values in values that are
// masked already, in order, as many as MaskValues lists paths.
func MaskedPlaces(masked any) []string {
	var out []string
	var walk func(v any, at string, depth int)
	walk = func(v any, at string, depth int) {
		if len(out) >= maxMasked || len(at) > MaxPlace || depth > maxDepth {
			return
		}
		switch x := v.(type) {
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				walk(x[k], at+"/"+strings.NewReplacer("~", "~0", "/", "~1").Replace(k), depth+1)
			}
		case []any:
			for i, e := range x {
				walk(e, at+"/"+strconv.Itoa(i), depth+1)
			}
		case string:
			if x == MaskedValue && at != "" {
				out = append(out, at)
			}
		}
	}
	walk(masked, "", 0)
	return out
}

// PlaceParts are the parts of a place, or an error.
func PlaceParts(place string) ([]string, error) {
	if len(place) > MaxPlace || !strings.HasPrefix(place, "/") {
		return nil, errors.New("name the masked value by its path")
	}
	parts := strings.Split(place[1:], "/")
	if len(parts) > maxDepth {
		return nil, errors.New("name the masked value by its path")
	}
	for i, p := range parts {
		plain := strings.NewReplacer("~0", "", "~1", "").Replace(p)
		if strings.Contains(plain, "~") {
			return nil, errors.New("name the masked value by its path")
		}
		parts[i] = strings.NewReplacer("~1", "/", "~0", "~").Replace(p)
	}
	return parts, nil
}

// Reveal is what people see masked at a place of values: a text as it is,
// anything else as JSON. Values the console does not show for their size
// have no masked value.
func Reveal(values map[string]any, place string) (string, error) {
	parts, err := PlaceParts(place)
	if err != nil {
		return "", err
	}
	var paths []string
	masked := ShowValues(values, "", &paths)
	if b, err := json.Marshal(masked); err != nil || len(b) > maxValues {
		return "", ErrTooLong
	}
	var real any = values
	for _, part := range parts {
		var ok bool
		if masked, ok = step(masked, part); !ok {
			return "", ErrNotMasked
		}
		if real, ok = step(real, part); !ok {
			return "", ErrNotMasked
		}
	}
	if s, ok := masked.(string); !ok || s != MaskedValue || real == any(MaskedValue) {
		return "", ErrNotMasked
	}
	text, ok := real.(string)
	if !ok {
		b, err := json.Marshal(real)
		if err != nil {
			return "", ErrNotMasked
		}
		text = string(b)
	}
	if len(text) > MaxRevealed {
		return "", ErrTooLong
	}
	return text, nil
}

// step is a part of a map or a list.
func step(v any, part string) (any, bool) {
	switch x := v.(type) {
	case map[string]any:
		e, ok := x[part]
		return e, ok
	case []any:
		i, err := strconv.Atoi(part)
		if err != nil || i < 0 || i >= len(x) || strconv.Itoa(i) != part {
			return nil, false
		}
		return x[i], true
	}
	return nil, false
}

// RecordValues are what a release's record was installed with, as it was
// written (a long number keeps its digits), with what it is a record of.
// Its error says nothing of what it holds.
func RecordValues(data []byte) (rec HelmRecord, err error) {
	defer func() {
		if recover() != nil {
			rec, err = HelmRecord{}, errors.New("the release's record cannot be read")
		}
	}()
	raw, err := inflateRecord(data)
	if err == nil {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		err = dec.Decode(&rec)
	}
	if err != nil {
		return HelmRecord{}, errors.New("the release's record cannot be read")
	}
	return rec, nil
}

// NewestRelease reads the record of a release's newest revision, live, as
// the person. Like GetSecret, it is for one value a person asks to see.
func (c *Cluster) NewestRelease(ctx context.Context, p Person, namespace, name string) (*corev1.Secret, error) {
	ctx = context.WithValue(ctx, unsaid{}, true)
	cs, err := c.as(p)
	if err != nil {
		return nil, err
	}
	list, err := cs.CoreV1().Secrets(namespace).List(ctx, metav1.ListOptions{LabelSelector: labels.Set{"owner": "helm", "name": name}.String()})
	if err != nil {
		return nil, fmt.Errorf("reading the release: %w", err)
	}
	if sec := NewestRecord(list.Items); sec != nil {
		return sec, nil
	}
	return nil, apierrors.NewNotFound(schema.GroupResource{Resource: "releases"}, name)
}

// NewestRecord is the record of the newest revision among a release's
// Secrets; the values of the others are cleared.
func NewestRecord(items []corev1.Secret) *corev1.Secret {
	newest, at := 0, -1
	for i := range items {
		if v, err := strconv.Atoi(items[i].Labels["version"]); err == nil && v > newest && items[i].Type == HelmSecretType {
			newest, at = v, i
		}
	}
	for i := range items {
		if i != at {
			forget(&items[i])
		}
	}
	if at < 0 {
		return nil
	}
	return &items[at]
}
