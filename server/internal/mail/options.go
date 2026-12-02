package mail

import "github.com/ucesys/221b/server/internal/options"

// OptionGroup is Administration › Settings › General › Email (owner-40). The
// generation, the last test and who saved it stay in the document; the
// password is in the Secret.
var OptionGroup = &options.Group{ID: "email", Name: "Email", Scope: "email", State: []string{"gen", "updated", "updatedBy", "tested"}, Sets: []options.Set{{
	ID: "email.server", Name: "Email server", Page: "Administration › Settings › General › Email", Link: "#/admin/settings/general/email",
	Needs: "The password is entered in Administration › Settings › General › Email. A kept one goes only to the server, port and security it was typed for.",
	Warn:  "A change turns email off until a test email passes on its own page.",
	Options: []options.Option{
		{ID: "email.host", Name: "Server", Kind: options.Text, Default: "", MaxLen: 253, Path: "host", Description: "The SMTP server's host name; with no From address either, email is off."},
		{ID: "email.port", Name: "Port", Kind: options.Int, Default: DefaultPort(SecurityStartTLS), Bounded: true, Min: 1, Max: 65535, Path: "port", Unset: 0, Description: "The SMTP server's port: usually 587 for STARTTLS, 465 for TLS, 25 for none."},
		{ID: "email.security", Name: "Security", Kind: options.Choice, Default: SecurityStartTLS, Path: "security", Unset: "",
			Choices:     []options.ChoiceOf{{Value: SecurityStartTLS, Label: "STARTTLS"}, {Value: SecurityTLS, Label: "TLS"}, {Value: SecurityNone, Label: "None"}},
			Description: "How the connection is protected; none is for a relay that needs no sign-in."},
		{ID: "email.username", Name: "User name", Kind: options.Text, Default: "", MaxLen: 256, Path: "username", Description: "Who the console signs in to the server as."},
		{ID: "email.from", Name: "From address", Kind: options.Text, Default: "", MaxLen: 254, Path: "from", Description: "The address emails come from."},
	},
}}}
