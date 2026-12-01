package cards

import "github.com/ucesys/221b/server/internal/options"

// OptionGroup is the console's address the notifications' and the emails'
// links start with (owner-40). The channels are rows, and their addresses
// are in the Secret.
var OptionGroup = &options.Group{ID: "notifications", Name: "Notifications", Scope: notifyScope, Sets: []options.Set{{
	ID: "notifications.link", Page: "Administration › Settings › Watson › Notifications", Link: "#/admin/settings/watson", Options: []options.Option{{
		ID: "notifications.link", Name: "The console's address", Kind: options.Text, Default: "", Path: "link", Clean: plainLink,
		Description: "The address the links in notifications and emails start with, such as https://221b.example.com, with no user or password in it."}},
}}}
