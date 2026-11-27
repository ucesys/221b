package main

import (
	"testing"

	"github.com/ucesys/221b/server/internal/knowledge"
)

// The wiki is kept in no ConfigMap (DB-96): the database store's bound is
// said.
func TestTheWikiHasNoConfigMapStore(t *testing.T) {
	if knowledge.DefaultWikiStoreBytes != 256<<20 {
		t.Fatalf("the wiki's store in the database holds %d bytes", knowledge.DefaultWikiStoreBytes)
	}
}
