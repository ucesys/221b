package kube

import (
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Secret editing (Phase 10, SE-01 to SE-06): the only reads of a Secret's
// values the console makes, live and on request, as the person who looks
// or whose card is approved (a waiting card's version is read with the
// console's account, and its values cleared at once);
// nothing of them enters the cache, a log or an export. The server hands
// a value to a browser only where the chart turned revealing on.

// unsaid marks a request whose warnings are not logged (quietWarnings).
type unsaid struct{}

// GetSecret reads a Secret with its values, as the person.
func (c *Cluster) GetSecret(ctx context.Context, p Person, namespace, name string) (*corev1.Secret, error) {
	ctx = context.WithValue(ctx, unsaid{}, true)
	cs, err := c.as(p)
	if err != nil {
		return nil, err
	}
	sec, err := cs.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("reading the Secret: %w", err)
	}
	return sec, nil
}

// UpdateSecret writes a Secret back, as the person, or with dry has
// Kubernetes try it. The resourceVersion it carries must be the one read,
// so an edit never overwrites another. Only an approved card writes one
// (owner-45). Kubernetes answers with the values, which are cleared.
func (c *Cluster) UpdateSecret(ctx context.Context, p Person, sec *corev1.Secret, dry bool) error {
	if sec.ResourceVersion == "" {
		return errors.New("writing the Secret: it carries no version")
	}
	ctx = context.WithValue(ctx, unsaid{}, true)
	cs, err := c.as(p)
	if err != nil {
		return err
	}
	out, err := cs.CoreV1().Secrets(sec.Namespace).Update(ctx, sec, metav1.UpdateOptions{FieldManager: "221b", DryRun: dryRun(dry)})
	forget(out)
	if err != nil {
		return fmt.Errorf("writing the Secret: %w", err)
	}
	return nil
}

// CreateSecret makes a Secret, as the person, as UpdateSecret writes one.
func (c *Cluster) CreateSecret(ctx context.Context, p Person, sec *corev1.Secret, dry bool) error {
	ctx = context.WithValue(ctx, unsaid{}, true)
	cs, err := c.as(p)
	if err != nil {
		return err
	}
	out, err := cs.CoreV1().Secrets(sec.Namespace).Create(ctx, sec, metav1.CreateOptions{FieldManager: "221b", DryRun: dryRun(dry)})
	forget(out)
	if err != nil {
		return fmt.Errorf("creating the Secret: %w", err)
	}
	return nil
}

// forget clears the values of what Kubernetes answered.
func forget(sec *corev1.Secret) {
	if sec == nil {
		return
	}
	for _, v := range sec.Data {
		clear(v)
	}
	sec.Data = nil
}
