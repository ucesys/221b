-- The options kept in the documents of settings are rows of options (owner-40,
-- DB-102). Each is copied with who saved its document last and when. What else the
-- documents hold (counters, flags, notes and records) stays where it is, and so does
-- every field this list does not name.
--
-- During a rolling update a replica of the release before still reads and saves whole
-- documents. So the options' values stay in them too, which it reads, and the console
-- writes them there as it saves an option; nothing of the console reads them there. A
-- save of such a replica is carried to options by a trigger: only what it changed, so
-- that what it read before somebody else's save undoes nothing. A step of a later
-- release drops the trigger and the functions, and takes the copies out.

-- Where each option is in the documents. unset is a value that means the default, and
-- is no row; left_out is what a document that has the object the option is in, and not
-- the option, says, where that is not the default.
CREATE FUNCTION moved_options() RETURNS TABLE (option_id text, scope text, path text[], unset jsonb, left_out jsonb)
LANGUAGE sql IMMUTABLE AS $$ VALUES
    ('backup.bucket', 'backup', '{bucket}'::text[], NULL::jsonb, NULL::jsonb),
    ('backup.ca_pem', 'backup', '{caPem}'::text[], NULL::jsonb, NULL::jsonb),
    ('backup.credentials', 'backup', '{credentials}'::text[], '""'::jsonb, NULL::jsonb),
    ('backup.enabled', 'backup', '{enabled}'::text[], NULL::jsonb, NULL::jsonb),
    ('backup.encrypt', 'backup', '{encrypt}'::text[], NULL::jsonb, NULL::jsonb),
    ('backup.endpoint', 'backup', '{endpoint}'::text[], NULL::jsonb, NULL::jsonb),
    ('backup.kms_key_id', 'backup', '{kmsKeyId}'::text[], NULL::jsonb, NULL::jsonb),
    ('backup.optional', 'backup', '{optional}'::text[], NULL::jsonb, NULL::jsonb),
    ('backup.path_style', 'backup', '{pathStyle}'::text[], NULL::jsonb, NULL::jsonb),
    ('backup.prefix', 'backup', '{prefix}'::text[], '""'::jsonb, NULL::jsonb),
    ('backup.region', 'backup', '{region}'::text[], '""'::jsonb, NULL::jsonb),
    ('backup.retention_count', 'backup', '{retention,count}'::text[], '0'::jsonb, NULL::jsonb),
    ('backup.retention_days', 'backup', '{retention,days}'::text[], NULL::jsonb, NULL::jsonb),
    ('backup.retention_mode', 'backup', '{retention,mode}'::text[], NULL::jsonb, NULL::jsonb),
    ('backup.schedule_at', 'backup', '{schedule,at}'::text[], '""'::jsonb, NULL::jsonb),
    ('backup.schedule_cron', 'backup', '{schedule,cron}'::text[], NULL::jsonb, NULL::jsonb),
    ('backup.schedule_days', 'backup', '{schedule,days}'::text[], NULL::jsonb, NULL::jsonb),
    ('backup.schedule_every', 'backup', '{schedule,every}'::text[], NULL::jsonb, NULL::jsonb),
    ('backup.schedule_kind', 'backup', '{schedule,kind}'::text[], NULL::jsonb, NULL::jsonb),
    ('backup.schedule_time_zone', 'backup', '{schedule,timeZone}'::text[], '""'::jsonb, NULL::jsonb),
    ('backup.sse', 'backup', '{sse}'::text[], NULL::jsonb, '""'::jsonb),
    ('cases.critical_alert_minutes', 'cases', '{settings,criticalAlertMinutes}'::text[], NULL::jsonb, NULL::jsonb),
    ('cases.exception_stale_days', 'cases', '{settings,exceptionStaleDays}'::text[], '0'::jsonb, NULL::jsonb),
    ('cases.exceptions_per_agent', 'cases', '{settings,exceptionsPerAgent}'::text[], '0'::jsonb, NULL::jsonb),
    ('cases.keep_agent_closed_days', 'cases', '{settings,keepAgentClosedDays}'::text[], '0'::jsonb, NULL::jsonb),
    ('cases.look_back_days', 'cases', '{settings,lookBackDays}'::text[], '0'::jsonb, NULL::jsonb),
    ('cases.new_cases_per_run', 'cases', '{settings,newCasesPerRun}'::text[], '0'::jsonb, NULL::jsonb),
    ('email.from', 'email', '{from}'::text[], NULL::jsonb, NULL::jsonb),
    ('email.host', 'email', '{host}'::text[], NULL::jsonb, NULL::jsonb),
    ('email.port', 'email', '{port}'::text[], '0'::jsonb, NULL::jsonb),
    ('email.security', 'email', '{security}'::text[], '""'::jsonb, NULL::jsonb),
    ('email.username', 'email', '{username}'::text[], NULL::jsonb, NULL::jsonb),
    ('general.alert_banners', 'general', '{alertBanners}'::text[], NULL::jsonb, NULL::jsonb),
    ('general.clock', 'general', '{timeFormat,clock}'::text[], NULL::jsonb, NULL::jsonb),
    ('general.date_format', 'general', '{timeFormat,date}'::text[], NULL::jsonb, NULL::jsonb),
    ('general.fleets_page', 'general', '{fleetsPage}'::text[], NULL::jsonb, NULL::jsonb),
    ('general.hide_costs', 'general', '{hideCosts}'::text[], NULL::jsonb, NULL::jsonb),
    ('general.image_checks', 'general', '{imageChecks}'::text[], NULL::jsonb, NULL::jsonb),
    ('general.pending_grace_seconds', 'general', '{pendingGraceSeconds}'::text[], NULL::jsonb, NULL::jsonb),
    ('general.refresh_seconds', 'general', '{refreshSeconds}'::text[], '0'::jsonb, NULL::jsonb),
    ('issues.bump_p1_at', 'issues', '{settings,bumpP1At}'::text[], NULL::jsonb, '0'::jsonb),
    ('issues.bump_p2_at', 'issues', '{settings,bumpP2At}'::text[], NULL::jsonb, '0'::jsonb),
    ('issues.company', 'issues', '{settings,company}'::text[], NULL::jsonb, NULL::jsonb),
    ('issues.duplicate_hours', 'issues', '{settings,duplicateHours}'::text[], '0'::jsonb, NULL::jsonb),
    ('issues.fixed_days', 'issues', '{settings,fixedDays}'::text[], '0'::jsonb, NULL::jsonb),
    ('issues.match_threshold', 'issues', '{settings,matchThreshold}'::text[], '0'::jsonb, NULL::jsonb),
    ('issues.need_info_days', 'issues', '{settings,needInfoDays}'::text[], '0'::jsonb, NULL::jsonb),
    ('issues.p0_resolve_minutes', 'issues', '{settings,targets,0,resolveMinutes}'::text[], NULL::jsonb, NULL::jsonb),
    ('issues.p0_response_minutes', 'issues', '{settings,targets,0,responseMinutes}'::text[], NULL::jsonb, NULL::jsonb),
    ('issues.p1_resolve_minutes', 'issues', '{settings,targets,1,resolveMinutes}'::text[], NULL::jsonb, NULL::jsonb),
    ('issues.p1_response_minutes', 'issues', '{settings,targets,1,responseMinutes}'::text[], NULL::jsonb, NULL::jsonb),
    ('issues.p2_resolve_minutes', 'issues', '{settings,targets,2,resolveMinutes}'::text[], NULL::jsonb, NULL::jsonb),
    ('issues.p2_response_minutes', 'issues', '{settings,targets,2,responseMinutes}'::text[], NULL::jsonb, NULL::jsonb),
    ('issues.p3_resolve_minutes', 'issues', '{settings,targets,3,resolveMinutes}'::text[], NULL::jsonb, NULL::jsonb),
    ('issues.p3_response_minutes', 'issues', '{settings,targets,3,responseMinutes}'::text[], NULL::jsonb, NULL::jsonb),
    ('issues.p4_resolve_minutes', 'issues', '{settings,targets,4,resolveMinutes}'::text[], NULL::jsonb, NULL::jsonb),
    ('issues.p4_response_minutes', 'issues', '{settings,targets,4,responseMinutes}'::text[], NULL::jsonb, NULL::jsonb),
    ('issues.rate_per_hour', 'issues', '{settings,ratePerHour}'::text[], '0'::jsonb, NULL::jsonb),
    ('issues.reopen_days', 'issues', '{settings,reopenDays}'::text[], '0'::jsonb, NULL::jsonb),
    ('issues.retention_days', 'issues', '{settings,retentionDays}'::text[], '0'::jsonb, NULL::jsonb),
    ('jobs.editors', 'jobs', '{settings,editors}'::text[], NULL::jsonb, NULL::jsonb),
    ('jobs.reader_group', 'jobs', '{settings,readerGroup}'::text[], NULL::jsonb, NULL::jsonb),
    ('jobs.reader_role', 'jobs', '{settings,readerRole}'::text[], '""'::jsonb, NULL::jsonb),
    ('knowledge.embeddings_model', 'knowledge', '{embeddings,model}'::text[], NULL::jsonb, NULL::jsonb),
    ('knowledge.embeddings_provider', 'knowledge', '{embeddings,provider}'::text[], NULL::jsonb, NULL::jsonb),
    ('knowledge.stale_days', 'knowledge', '{staleDays}'::text[], '0'::jsonb, NULL::jsonb),
    ('knowledge.store_branch', 'knowledge', '{store,branch}'::text[], NULL::jsonb, NULL::jsonb),
    ('knowledge.store_bucket', 'knowledge', '{store,bucket}'::text[], NULL::jsonb, NULL::jsonb),
    ('knowledge.store_ca_pem', 'knowledge', '{store,caPEM}'::text[], NULL::jsonb, NULL::jsonb),
    ('knowledge.store_credentials', 'knowledge', '{store,credentials}'::text[], NULL::jsonb, NULL::jsonb),
    ('knowledge.store_endpoint', 'knowledge', '{store,endpoint}'::text[], NULL::jsonb, NULL::jsonb),
    ('knowledge.store_kind', 'knowledge', '{store,kind}'::text[], '"configmap"'::jsonb, NULL::jsonb),
    ('knowledge.store_kms_key_id', 'knowledge', '{store,kmsKeyId}'::text[], NULL::jsonb, NULL::jsonb),
    ('knowledge.store_path_style', 'knowledge', '{store,pathStyle}'::text[], NULL::jsonb, NULL::jsonb),
    ('knowledge.store_prefix', 'knowledge', '{store,prefix}'::text[], NULL::jsonb, NULL::jsonb),
    ('knowledge.store_refresh_minutes', 'knowledge', '{store,refreshMinutes}'::text[], NULL::jsonb, NULL::jsonb),
    ('knowledge.store_region', 'knowledge', '{store,region}'::text[], NULL::jsonb, NULL::jsonb),
    ('knowledge.store_sse', 'knowledge', '{store,sse}'::text[], NULL::jsonb, NULL::jsonb),
    ('knowledge.store_url', 'knowledge', '{store,url}'::text[], NULL::jsonb, NULL::jsonb),
    ('knowledge.store_username', 'knowledge', '{store,username}'::text[], NULL::jsonb, NULL::jsonb),
    ('notifications.link', 'notifications', '{link}'::text[], NULL::jsonb, NULL::jsonb),
    ('sherlock.clusters', 'sherlock', '{clusters}'::text[], NULL::jsonb, NULL::jsonb),
    ('sherlock.daily_usd', 'sherlock', '{dailyUSD}'::text[], NULL::jsonb, '0'::jsonb),
    ('sherlock.monthly_usd', 'sherlock', '{monthlyUSD}'::text[], NULL::jsonb, '0'::jsonb),
    ('sherlock.view_control', 'sherlock', '{viewControl}'::text[], NULL::jsonb, NULL::jsonb),
    ('watson.approve_all_minutes', 'watson', '{approveAllMinutes}'::text[], NULL::jsonb, NULL::jsonb),
    ('watson.two_person', 'watson', '{twoPerson}'::text[], NULL::jsonb, NULL::jsonb),
    ('watson.waiting_run_minutes', 'watson', '{waitingRunMinutes}'::text[], '0'::jsonb, NULL::jsonb)
$$;

-- An option's value in a document, or NULL for its default.
CREATE FUNCTION moved_option_value(doc jsonb, path text[], unset jsonb, left_out jsonb) RETURNS jsonb
LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE
        WHEN doc #> path IS NULL OR doc #> path = 'null'::jsonb THEN
            CASE WHEN left_out IS NOT NULL AND jsonb_typeof(doc #> path[1:array_length(path, 1) - 1]) = 'object' THEN left_out END
        WHEN doc #> path = unset THEN NULL
        ELSE doc #> path
    END
$$;

CREATE FUNCTION carry_moved_options() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    m record;
    was jsonb;
    now_is jsonb;
    doc_scope text := CASE WHEN TG_OP = 'DELETE' THEN OLD.scope ELSE NEW.scope END;
    doc_by text := CASE WHEN TG_OP = 'DELETE' THEN '' ELSE NEW.updated_by END;
BEGIN
    -- A save of this release, whose options are in their rows.
    IF current_setting('b221.options_kept', true) = 'yes' THEN
        RETURN NULL;
    END IF;
    FOR m IN SELECT * FROM moved_options() o WHERE o.scope = doc_scope ORDER BY o.option_id LOOP
        was := CASE WHEN TG_OP = 'INSERT' THEN NULL ELSE moved_option_value(OLD.value, m.path, m.unset, m.left_out) END;
        now_is := CASE WHEN TG_OP = 'DELETE' THEN NULL ELSE moved_option_value(NEW.value, m.path, m.unset, m.left_out) END;
        IF now_is IS DISTINCT FROM was THEN
            INSERT INTO options AS o (option_id, value, version, updated_by, updated_at) VALUES (m.option_id, now_is, 1, doc_by, now())
                ON CONFLICT (option_id) DO UPDATE SET value = excluded.value, version = o.version + 1,
                    updated_by = excluded.updated_by, updated_at = excluded.updated_at;
        END IF;
    END LOOP;
    RETURN NULL;
END $$;

-- The trigger first: it takes the lock that keeps a replica of the release before from
-- saving between the copy and the trigger.
CREATE TRIGGER settings_moved_options AFTER INSERT OR UPDATE OR DELETE ON settings
    FOR EACH ROW EXECUTE FUNCTION carry_moved_options();

INSERT INTO options (option_id, value, version, updated_by, updated_at)
    SELECT m.option_id, moved_option_value(s.value, m.path, m.unset, m.left_out), 1, s.updated_by, coalesce(s.updated_at, now())
    FROM settings s JOIN moved_options() m ON m.scope = s.scope
    WHERE moved_option_value(s.value, m.path, m.unset, m.left_out) IS NOT NULL
    ON CONFLICT (option_id) DO NOTHING;
