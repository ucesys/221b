package jobs

import "github.com/ucesys/221b/server/internal/options"

const (
	jobsPage = "Administration › AI › Jobs"
	jobsLink = "#/admin/ai/jobs"
)

// OptionGroup is the jobs' own settings (owner-40). Who set them and when,
// and the counter of the jobs added, stay in the document.
var OptionGroup = &options.Group{ID: "jobs", Name: "Jobs", Scope: jobsScope, Prefix: "settings.", State: []string{"settings.setBy", "settings.setAt", "next"}, Sets: []options.Set{
	{ID: "jobs.editors", Page: jobsPage, Link: jobsLink, Options: []options.Option{{
		ID: "jobs.editors", Name: "Who may edit jobs", Kind: options.Choices, Default: []string{}, Path: "editors",
		Choices:     []options.ChoiceOf{{Value: "admin", Label: "Admin"}, {Value: "superViewer", Label: "SuperViewer"}, {Value: "viewer", Label: "Viewer"}},
		Description: "The roles that may edit jobs besides the SuperAdmins, who always may."}}},
	{ID: "jobs.reader", Name: "What agents on their own read as", Page: jobsPage, Link: jobsLink, Options: []options.Option{
		{ID: "jobs.reader_role", Name: "Role", Kind: options.Choice, Default: ReaderViewer, Path: "readerRole", Unset: "",
			Choices:     []options.ChoiceOf{{Value: ReaderViewer, Label: "Viewer"}, {Value: ReaderSuperViewer, Label: "SuperViewer"}},
			Description: "The read-only role agents on their own read the clusters with."},
		{ID: "jobs.reader_group", Name: "Group", Kind: options.Text, Default: "", MaxLen: 256, Path: "readerGroup",
			Description: "For a Viewer: the group whose namespaces they read. A SuperViewer has none."},
	}},
}}
