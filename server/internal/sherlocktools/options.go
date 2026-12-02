package sherlocktools

import "github.com/ucesys/221b/server/internal/options"

// HideHelmOption hides from Sherlock and the agents the settings that
// people see in Helm values and notes, and that were masked for everyone
// before (kube.ShowValues; owner-52). On, and while it cannot be read,
// they are hidden.
const HideHelmOption = "sherlock.hide_helm_settings"

// OptionGroup is the options of what the tools read, in All options.
var OptionGroup = &options.Group{ID: "sherlock-reads", Name: "What Sherlock and the agents read", Sets: []options.Set{{
	ID: HideHelmOption,
	Options: []options.Option{{
		ID: HideHelmOption, Name: "Hide Helm settings from AI", Kind: options.Bool, Default: true,
		Description: "People see the sign-in settings in Helm values and release notes: what is under auth and is clearly a setting, and the name in existingSecret. On, they are hidden from Sherlock and every agent. Off, agents can read them in the output of helm get values and helm status in Watson, with the rights of the person asking, and they are sent to the AI provider: the sign-in mode, the directory's address, bind DN, base DNs, search filters and attribute names, group names, the sign-in provider's address, the proxies' network ranges, and the names of existing Secrets. Passwords, tokens, keys and everything else that is masked for people stay hidden from AI either way. A change holds from the next read, also for what Watson already shows.",
	}},
}}}
