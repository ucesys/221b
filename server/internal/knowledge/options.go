package knowledge

import (
	"github.com/ucesys/221b/server/internal/options"
	"github.com/ucesys/221b/server/internal/s3"
)

const (
	knowledgePage = "Administration › AI › Knowledge"
	knowledgeLink = "#/admin/ai/knowledge"
)

// maxRefreshMinutes is a day; maxStaleDays a year.
const (
	maxRefreshMinutes = 24 * 60
	maxStaleDays      = 365
)

// OptionGroup is where the wiki is kept, when its pages are stale, and the
// search's embedding model (owner-40). The store's pinned certificate, who
// saved it and the migrations done stay in the document; its credentials
// are in the Secret, and the sources are rows of their own.
var OptionGroup = &options.Group{ID: "knowledge", Name: "Knowledge", Scope: knowledgeScope,
	State: []string{"store.pinnedCert", "store.savedBy", "store.savedAt", "migrated"}, Sets: []options.Set{
		{ID: "knowledge.store", Name: "Where the wiki is kept", Page: knowledgePage, Link: knowledgeLink,
			Needs: "The store's token or access key is entered in Administration › AI › Knowledge, where the pages can be moved too (Move).",
			Warn:  "The wiki is read from the new store; the pages are not moved. Use Move in Administration › AI › Knowledge to take them along.",
			Options: []options.Option{
				// The name of before of the database store is kept as none,
				// which is that store.
				{ID: "knowledge.store_kind", Name: "Kept in", Kind: options.Choice, Default: "", Path: "store.kind", Unset: StoreConfigMap,
					Choices:     []options.ChoiceOf{{Value: "", Label: "The default: the console's database"}, {Value: StoreDatabase, Label: "The console's database"}, {Value: StoreGit, Label: "Git"}, {Value: StoreS3, Label: "S3"}},
					Description: "Where Mycroft's wiki is kept."},
				{ID: "knowledge.store_url", Name: "Repository", Kind: options.Text, Default: "", Path: "store.url", Description: "For Git: the repository's HTTPS address."},
				{ID: "knowledge.store_branch", Name: "Branch", Kind: options.Text, Default: "", Path: "store.branch", Description: "For Git: the branch; none is main."},
				{ID: "knowledge.store_username", Name: "User name", Kind: options.Text, Default: "", Path: "store.username", Description: "For Git: the user its token goes with."},
				{ID: "knowledge.store_endpoint", Name: "Endpoint", Kind: options.Text, Default: "", Path: "store.endpoint", Description: "For S3: an S3-compatible store's address; none is AWS."},
				{ID: "knowledge.store_region", Name: "Region", Kind: options.Text, Default: "", Path: "store.region", Description: "For S3: the bucket's region."},
				{ID: "knowledge.store_bucket", Name: "Bucket", Kind: options.Text, Default: "", Path: "store.bucket", Description: "For S3: the bucket's name."},
				{ID: "knowledge.store_prefix", Name: "Prefix", Kind: options.Text, Default: "", Path: "store.prefix", Description: "For S3: put before each file's name."},
				{ID: "knowledge.store_path_style", Name: "Path-style addresses", Kind: options.Bool, Default: false, Path: "store.pathStyle", Description: "For S3: put the bucket in the path."},
				{ID: "knowledge.store_credentials", Name: "Credentials", Kind: options.Choice, Default: "", Path: "store.credentials",
					Choices:     []options.ChoiceOf{{Value: "", Label: "None chosen"}, {Value: CredentialsKeys, Label: "An access key"}, {Value: CredentialsIdentity, Label: "The pod's identity"}},
					Description: "For S3: how the console signs in."},
				{ID: "knowledge.store_sse", Name: "Server-side encryption", Kind: options.Choice, Default: "", Path: "store.sse",
					Choices:     []options.ChoiceOf{{Value: "", Label: "The bucket's default"}, {Value: s3.SSES3, Label: "SSE-S3"}, {Value: s3.SSEKMS, Label: "SSE-KMS"}},
					Description: "For S3: the encryption asked of the bucket."},
				{ID: "knowledge.store_kms_key_id", Name: "KMS key", Kind: options.Text, Default: "", Path: "store.kmsKeyId", Description: "For SSE-KMS: the key's id."},
				{ID: "knowledge.store_ca_pem", Name: "Private CA", Kind: options.Lines, Default: "", MaxLen: 12 << 10, Path: "store.caPEM", Description: "A PEM certificate to trust for the store."},
				{ID: "knowledge.store_refresh_minutes", Name: "Read again every", Kind: options.Int, Default: 0, Bounded: true, Min: 0, Max: maxRefreshMinutes, Unit: "minutes", Path: "store.refreshMinutes", Description: "How often the local copy is read again; 0 is 15 for Git and 5 for S3."},
			}},
		{ID: "knowledge.stale_days", Page: knowledgePage, Link: knowledgeLink, Options: []options.Option{{
			ID: "knowledge.stale_days", Name: "A page is stale after", Kind: options.Int, Default: DefaultStaleDays, Bounded: true, Min: 1, Max: maxStaleDays, Unit: "days", Path: "staleDays", Unset: 0,
			Description: "How long a page's sources may go unseen before it is marked stale."}}},
		{ID: "knowledge.embeddings", Name: "Embedding model", Page: knowledgePage, Link: knowledgeLink,
			Warn: "Another model embeds every passage of the knowledge index again: long, and paid for where the provider is.",
			Options: []options.Option{
				{ID: "knowledge.embeddings_provider", Name: "Provider", Kind: options.Choice, Default: "", From: "embeddingProviders", Path: "embeddings.provider", Description: "The OpenAI-compatible provider that embeds the search's passages; none turns semantic search off."},
				{ID: "knowledge.embeddings_model", Name: "Model", Kind: options.Text, Default: "", Path: "embeddings.model", Description: "The embedding model, as the provider's endpoint knows it."},
			}},
	}}
