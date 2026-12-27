CREATE SCHEMA IF NOT EXISTS desk;
CREATE TABLE IF NOT EXISTS desk.contacts (
 id text PRIMARY KEY, display_name text NOT NULL, avatar_url text NOT NULL DEFAULT '', notes text NOT NULL DEFAULT '',
 tags text[] NOT NULL DEFAULT '{}', created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS desk.contact_identities (
 id text PRIMARY KEY, contact_id text NOT NULL REFERENCES desk.contacts ON DELETE CASCADE,
 channel text NOT NULL, external_id text NOT NULL, display_handle text NOT NULL, avatar_url text NOT NULL DEFAULT '',
 metadata jsonb NOT NULL DEFAULT '{}', created_at timestamptz NOT NULL DEFAULT now(), UNIQUE(channel,external_id)
);
CREATE INDEX IF NOT EXISTS identities_owner ON desk.contact_identities(contact_id);
CREATE SEQUENCE IF NOT EXISTS desk.ticket_seq START WITH 1001;
CREATE TABLE IF NOT EXISTS desk.conversations (
 id text PRIMARY KEY, ticket_number bigint NOT NULL DEFAULT nextval('desk.ticket_seq'),
 contact_id text NOT NULL REFERENCES desk.contacts, channel text NOT NULL CHECK(channel IN ('email','discord')),
 status text NOT NULL CHECK(status IN ('open','waiting','snoozed','closed')), snoozed_until timestamptz,
 subject text NOT NULL, channel_thread_id text NOT NULL, channel_meta jsonb NOT NULL DEFAULT '{}', assignee_user_id text,
 tags text[] NOT NULL DEFAULT '{}', unread_count integer NOT NULL DEFAULT 0 CHECK(unread_count>=0),
 last_message_preview text NOT NULL DEFAULT '', last_message_at timestamptz NOT NULL DEFAULT now(),
 created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
 CHECK((status='snoozed') = (snoozed_until IS NOT NULL))
);
ALTER TABLE desk.conversations ADD COLUMN IF NOT EXISTS ticket_number bigint;
ALTER TABLE desk.conversations ALTER COLUMN ticket_number SET DEFAULT nextval('desk.ticket_seq');
UPDATE desk.conversations SET ticket_number = nextval('desk.ticket_seq') WHERE ticket_number IS NULL OR ticket_number <= 0;
ALTER TABLE desk.conversations ALTER COLUMN ticket_number SET NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS conversations_ticket_number ON desk.conversations(ticket_number);
CREATE INDEX IF NOT EXISTS thread_lookup ON desk.conversations(channel,channel_thread_id);
CREATE INDEX IF NOT EXISTS recent_contact ON desk.conversations(contact_id,last_message_at DESC);
CREATE INDEX IF NOT EXISTS inbox ON desk.conversations(status,last_message_at DESC);
CREATE INDEX IF NOT EXISTS reminders ON desk.conversations(snoozed_until) WHERE status='snoozed';
CREATE TABLE IF NOT EXISTS desk.messages (
 id text PRIMARY KEY, conversation_id text NOT NULL REFERENCES desk.conversations ON DELETE CASCADE,
 direction text NOT NULL CHECK(direction IN ('inbound','outbound','note')), channel text NOT NULL CHECK(channel IN ('email','discord','internal')),
 sender_name text NOT NULL, sender_handle text NOT NULL, body_text text NOT NULL, body_raw text NOT NULL,
 body_html text NOT NULL DEFAULT '', external_id text NOT NULL DEFAULT '', channel_meta jsonb NOT NULL DEFAULT '{}',
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS dedup ON desk.messages(channel,external_id) WHERE external_id<>'';
CREATE INDEX IF NOT EXISTS timeline ON desk.messages(conversation_id,created_at);
CREATE INDEX IF NOT EXISTS rfc_id ON desk.messages((channel_meta->>'message_id_hdr'));
CREATE TABLE IF NOT EXISTS desk.attachments (
 id text PRIMARY KEY, message_id text NOT NULL REFERENCES desk.messages ON DELETE CASCADE, filename text NOT NULL,
 content_type text NOT NULL, size_bytes bigint NOT NULL, blob_sha text NOT NULL, external_url text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS message_files ON desk.attachments(message_id);
CREATE TABLE IF NOT EXISTS desk.intake_rules (
 id text PRIMARY KEY, kind text NOT NULL CHECK(kind IN ('email_mailbox','email_alias','email_label','email_blocklist_sender','email_blocklist_domain','discord_channel')),
 value text NOT NULL, enabled boolean NOT NULL DEFAULT true, notes text NOT NULL DEFAULT '', tags text[] NOT NULL DEFAULT '{}', created_at timestamptz NOT NULL DEFAULT now(), UNIQUE(kind,value)
);
ALTER TABLE desk.intake_rules ADD COLUMN IF NOT EXISTS tags text[] NOT NULL DEFAULT '{}';
CREATE TABLE IF NOT EXISTS desk.canned_responses (
 id text PRIMARY KEY, shortcut text NOT NULL UNIQUE, title text NOT NULL, body text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS desk.settings (
 singleton boolean PRIMARY KEY CHECK(singleton), config jsonb NOT NULL, updated_at timestamptz NOT NULL DEFAULT now()
);
WITH first_boot AS (INSERT INTO desk.settings VALUES(true,'{}',now()) ON CONFLICT DO NOTHING RETURNING singleton)
INSERT INTO desk.canned_responses(id,shortcut,title,body)
SELECT * FROM (VALUES
 ('thanks','/thanks','Thank you','Thanks for reaching out! We’re looking into this and will get back to you soon.'),
 ('moreinfo','/moreinfo','Request details','Could you share the steps to reproduce this and your app version?'),
 ('fixed','/fixed','Issue fixed','We’ve released a fix. Could you try again and let us know if that solved it?')
) seeds WHERE EXISTS(SELECT FROM first_boot) AND NOT EXISTS(SELECT FROM desk.canned_responses);
