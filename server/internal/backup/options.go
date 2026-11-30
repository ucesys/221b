package backup

import (
	"github.com/ucesys/221b/server/internal/options"
	"github.com/ucesys/221b/server/internal/s3"
	"github.com/ucesys/221b/server/internal/schedule"
)

const (
	backupPage = "Administration › Backup"
	backupLink = "#/admin/backup"
	needsKeys  = "The access key and the encryption passphrase are entered in Administration › Backup."
)

// enabledKeep is why a restore leaves the scheduled backups on or off as
// they are: turned on by a file, this console could write to another's
// bucket and delete its old backups.
const enabledKeep = "whether the scheduled backups are on stays as it is here: turn them on once you have checked where they go, so that this console does not write to another's bucket or delete its old backups"

// OptionGroup are the scheduled backups' settings (owner-40). When the
// schedule counts from and who set it stay in the document; the keys and
// the passphrase are in the Secret.
var OptionGroup = &options.Group{ID: "backup", Name: "Backups to S3", Scope: settingsScope, State: []string{"since", "by"}, Sets: []options.Set{
	// Until owner-33 a job's editors pause the backups in their job.
	{ID: "backup.enabled", Page: backupPage, Link: backupLink, Needs: needsKeys, Keep: enabledKeep, Editors: true, Options: []options.Option{{
		ID: "backup.enabled", Name: "Scheduled backups", Kind: options.Bool, Default: false, Path: "enabled",
		Description: "Whether the backups run on their schedule (Pause and Resume of the job Backup to S3)."}}},
	{ID: "backup.destination", Name: "Where backups go", Page: backupPage, Link: backupLink, Needs: needsKeys, Options: []options.Option{
		{ID: "backup.bucket", Name: "Bucket", Kind: options.Text, Default: "", Path: "bucket", Description: "The bucket's name; none is no backups, and can be saved only while they are off."},
		{ID: "backup.prefix", Name: "Prefix", Kind: options.Text, Default: DefaultSettings().Prefix, Path: "prefix", Unset: "", Description: "Put before each file's name."},
		{ID: "backup.region", Name: "Region", Kind: options.Text, Default: DefaultSettings().Region, Path: "region", Unset: "", Description: "The bucket's region."},
		{ID: "backup.endpoint", Name: "Endpoint", Kind: options.Text, Default: "", Path: "endpoint", Description: "An S3-compatible store's address; none is AWS."},
		{ID: "backup.path_style", Name: "Path-style addresses", Kind: options.Bool, Default: false, Path: "pathStyle", Description: "Put the bucket in the path, as most S3-compatible stores want."},
		{ID: "backup.ca_pem", Name: "Private CA", Kind: options.Lines, Default: "", MaxLen: 12 << 10, Path: "caPem", Description: "A PEM certificate to trust for the endpoint."},
		{ID: "backup.credentials", Name: "Credentials", Kind: options.Choice, Default: DefaultSettings().Credentials, Path: "credentials", Unset: "",
			Choices: []options.ChoiceOf{{Value: CredentialsKeys, Label: "An access key"}, {Value: CredentialsIdentity, Label: "The pod's identity"}}, Description: "How the console signs in to the bucket."},
		{ID: "backup.sse", Name: "Server-side encryption", Kind: options.Choice, Default: DefaultSettings().SSE, Path: "sse", LeftOut: "",
			Choices: []options.ChoiceOf{{Value: "", Label: "The bucket's default"}, {Value: s3.SSES3, Label: "SSE-S3"}, {Value: s3.SSEKMS, Label: "SSE-KMS"}}, Description: "The encryption asked of the bucket."},
		{ID: "backup.kms_key_id", Name: "KMS key", Kind: options.Text, Default: "", Path: "kmsKeyId", Description: "For SSE-KMS: the key's id; none is the account's default key."},
	}},
	{ID: "backup.schedule", Name: "Backup schedule", Page: "AIOps › Jobs › Backup to S3", Link: "#/aiops/jobs/backup-s3", Options: []options.Option{
		{ID: "backup.schedule_kind", Name: "Runs", Kind: options.Choice, Default: DefaultSettings().Schedule.Kind, Path: "schedule.kind", Choices: scheduleKinds, Description: "How the schedule is given."},
		{ID: "backup.schedule_at", Name: "At", Kind: options.Text, Default: DefaultSettings().Schedule.At, Path: "schedule.at", Unset: "", Description: "The time of day, HH:MM."},
		{ID: "backup.schedule_days", Name: "Days", Kind: options.Choices, Default: []string{}, Path: "schedule.days", Choices: scheduleDays, Description: "For weekly: the days."},
		{ID: "backup.schedule_every", Name: "Every", Kind: options.Int, Default: 0, Path: "schedule.every", Unit: "hours", Description: "For every so many hours: how many."},
		{ID: "backup.schedule_cron", Name: "Cron expression", Kind: options.Text, Default: "", Path: "schedule.cron", Description: "For cron: five fields."},
		{ID: "backup.schedule_time_zone", Name: "Time zone", Kind: options.Text, Default: DefaultSettings().Schedule.TimeZone, Path: "schedule.timeZone", Unset: "", Description: "The schedule's IANA time zone, such as Europe/Berlin; none is UTC."},
	}},
	{ID: "backup.retention", Name: "Old backups", Page: backupPage, Link: backupLink, Warn: "Backups beyond what is kept are deleted from the bucket after the next one.", Options: []options.Option{
		{ID: "backup.retention_mode", Name: "Keep by", Kind: options.Choice, Default: DefaultSettings().Retention.Mode, Path: "retention.mode",
			Choices: []options.ChoiceOf{{Value: KeepCount, Label: "A number of backups"}, {Value: KeepDays, Label: "A number of days"}, {Value: KeepLifecycle, Label: "The bucket's lifecycle"}}, Description: "Which old backups the console deletes."},
		{ID: "backup.retention_count", Name: "Backups kept", Kind: options.Int, Default: DefaultSettings().Retention.Count, Path: "retention.count", Unset: 0, Bounded: true, Min: 0, Max: 1000, Description: "How many backups are kept."},
		{ID: "backup.retention_days", Name: "Days kept", Kind: options.Int, Default: 0, Path: "retention.days", Bounded: true, Min: 0, Max: 3650, Unit: "days", Description: "How many days backups are kept."},
	}},
	{ID: "backup.encrypt", Page: backupPage, Link: backupLink, Needs: needsKeys, Options: []options.Option{{
		ID: "backup.encrypt", Name: "Encrypt on the console", Kind: options.Bool, Default: false, Path: "encrypt", Description: "Seal each file with the passphrase before it leaves the console."}}},
	{ID: "backup.optional", Page: backupPage, Link: backupLink, Options: []options.Option{{
		ID: "backup.optional", Name: "Optional parts", Kind: options.Bool, Default: false, Path: "optional", Description: "Take the optional parts too, such as chat conversations."}}},
}}

var (
	scheduleKinds = []options.ChoiceOf{{Value: schedule.Daily, Label: "Every day"}, {Value: schedule.Weekdays, Label: "Weekdays"}, {Value: schedule.Weekly, Label: "Weekly"},
		{Value: schedule.Hours, Label: "Every few hours"}, {Value: schedule.Cron, Label: "A cron expression"}}
	scheduleDays = []options.ChoiceOf{{Value: "mon", Label: "Monday"}, {Value: "tue", Label: "Tuesday"}, {Value: "wed", Label: "Wednesday"}, {Value: "thu", Label: "Thursday"},
		{Value: "fri", Label: "Friday"}, {Value: "sat", Label: "Saturday"}, {Value: "sun", Label: "Sunday"}}
)
