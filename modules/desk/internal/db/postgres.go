package db

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"log"
	"time"

	sdk "github.com/finalfactory/finalcloud/sdk/go"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

type Postgres struct{ Pool *pgxpool.Pool }

func (p Postgres) Migrate(ctx context.Context) error {
	if _, err := p.Pool.Exec(ctx, schema); err != nil {
		return err
	}
	if _, err := p.Pool.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS pg_trgm"); err != nil {
		log.Printf("pg_trgm installation unavailable: %v", err)
	}
	var installed bool
	if err := p.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT FROM pg_extension WHERE extname='pg_trgm')").Scan(&installed); err != nil || !installed {
		return err
	}
	_, err := p.Pool.Exec(ctx, `CREATE INDEX IF NOT EXISTS subjects_trgm ON desk.conversations USING gin(subject gin_trgm_ops);
 CREATE INDEX IF NOT EXISTS bodies_trgm ON desk.messages USING gin(body_text gin_trgm_ops);
 CREATE INDEX IF NOT EXISTS names_trgm ON desk.contacts USING gin(display_name gin_trgm_ops);
 CREATE INDEX IF NOT EXISTS external_trgm ON desk.contact_identities USING gin(external_id gin_trgm_ops);`)
	return err
}

type postgresQueries struct {
	ctx context.Context
	tx  pgx.Tx
}

func (p Postgres) View(ctx context.Context, fn func(Queries) error) error {
	return pgx.BeginTxFunc(ctx, p.Pool, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error { return fn(postgresQueries{ctx, tx}) })
}
func (p Postgres) Update(ctx context.Context, fn func(Queries) error) error {
	err := pgx.BeginFunc(ctx, p.Pool, func(tx pgx.Tx) error {
		// Also protects lookup-then-create for previously unseen threads across replicas.
		if _, e := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext('core.desk'))"); e != nil {
			return e
		}
		return fn(postgresQueries{ctx, tx})
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return ErrConflict
	}
	return err
}
func (q postgresQueries) exec(sql string, args ...any) error {
	tag, e := q.tx.Exec(q.ctx, sql, args...)
	if e == nil && tag.RowsAffected() == 0 {
		return ErrMissing
	}
	return e
}
func one[T any](q postgresQueries, sql string, args ...any) (v T, err error) {
	err = q.tx.QueryRow(q.ctx, sql, args...).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrMissing
	}
	return
}
func many[T any](q postgresQueries, sql string, args ...any) ([]T, error) {
	rows, err := q.tx.Query(q.ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[T])
	if err != nil {
		return nil, err
	}
	if out == nil {
		return []T{}, nil
	}
	return out, nil
}
func (q postgresQueries) Contact(id string) (Contact, error) {
	return one[Contact](q, "SELECT to_jsonb(c) FROM desk.contacts c WHERE id=$1", id)
}
func (q postgresQueries) Contacts(term string) ([]Contact, error) {
	return many[Contact](q, `SELECT to_jsonb(c) FROM desk.contacts c WHERE display_name ILIKE $1 OR id IN
 (SELECT contact_id FROM desk.contact_identities WHERE external_id ILIKE $1) ORDER BY display_name,id LIMIT 100`, sdk.LikePattern(term))
}
func (q postgresQueries) SaveContact(c Contact) error {
	return q.exec(`INSERT INTO desk.contacts SELECT * FROM jsonb_populate_record(null::desk.contacts,$1)
 ON CONFLICT(id) DO UPDATE SET display_name=excluded.display_name, notes=excluded.notes,tags=excluded.tags,updated_at=now()`, c)
}
func (q postgresQueries) Identities(id string) ([]Identity, error) {
	return many[Identity](q, "SELECT to_jsonb(i) FROM desk.contact_identities i WHERE contact_id=$1 ORDER BY created_at", id)
}
func (q postgresQueries) Identity(ch, id string) (Identity, error) {
	return one[Identity](q, "SELECT to_jsonb(i) FROM desk.contact_identities i WHERE channel=$1 AND external_id=$2", ch, id)
}
func (q postgresQueries) Link(i Identity) error {
	return q.exec(`INSERT INTO desk.contact_identities SELECT * FROM jsonb_populate_record(null::desk.contact_identities,$1)`, i)
}
func (q postgresQueries) UpdateIdentity(i Identity) error {
	return q.exec("UPDATE desk.contact_identities SET display_handle=$2,avatar_url=$3 WHERE id=$1", i.ID, i.Handle, i.Avatar)
}
func (q postgresQueries) Merge(target, source string) error {
	if target == source {
		return ErrInvalid
	}
	if _, err := q.Contact(source); err != nil {
		return err
	}
	err := q.exec(`UPDATE desk.contacts t SET notes=concat_ws(E'\n',nullif(t.notes,''),nullif(s.notes,'')),
 tags=ARRAY(SELECT DISTINCT unnest(t.tags||s.tags)),updated_at=now() FROM desk.contacts s WHERE t.id=$1 AND s.id=$2`, target, source)
	if err != nil {
		return err
	}
	for _, table := range []string{"contact_identities", "conversations"} {
		if _, err = q.tx.Exec(q.ctx, "UPDATE desk."+table+" SET contact_id=$1 WHERE contact_id=$2", target, source); err != nil {
			return err
		}
	}
	return q.exec("DELETE FROM desk.contacts WHERE id=$1", source)
}

const selectConversation = `SELECT to_jsonb(c)||jsonb_build_object('display_name',p.display_name) FROM desk.conversations c JOIN desk.contacts p ON p.id=c.contact_id `

func (q postgresQueries) Conversation(id string) (Conversation, error) {
	return one[Conversation](q, selectConversation+"WHERE c.id=$1", id)
}
func (q postgresQueries) NextTicketNumber() (int64, error) {
	return one[int64](q, "SELECT nextval('desk.ticket_seq')")
}
func (q postgresQueries) List(f Filter) (Page, error) {
	const where = ` WHERE ($1='' OR c.channel=$1) AND ($2='' OR $2=ANY(c.tags)) AND ($3='' OR c.contact_id=$3)
 AND ($4='%%' OR c.subject ILIKE $4 OR ($5::bigint>0 AND c.ticket_number=$5) OR ('#'||c.ticket_number::text) ILIKE $4
 OR c.contact_id IN (SELECT id FROM desk.contacts WHERE display_name ILIKE $4
 UNION SELECT contact_id FROM desk.contact_identities WHERE external_id ILIKE $4)
 OR c.id IN (SELECT conversation_id FROM desk.messages WHERE body_text ILIKE $4)) `
	args := []any{f.Channel, f.Tag, f.Contact, sdk.LikePattern(f.Query), f.TicketNumber}
	page := Page{Counts: Counts()}
	rows, e := q.tx.Query(q.ctx, "SELECT status,count(*) FROM desk.conversations c"+where+" GROUP BY status", args...)
	if e != nil {
		return page, e
	}
	var status string
	var count int
	if _, e = pgx.ForEachRow(rows, []any{&status, &count}, func() error { page.Counts[status] = count; return nil }); e != nil {
		return page, e
	}
	page.Conversations, e = many[Conversation](q, selectConversation+where+" AND ($6='' OR c.status=$6) ORDER BY c.last_message_at DESC,c.id LIMIT $7 OFFSET $8", append(args, f.Status, f.Limit, f.Offset)...)
	return page, e
}
func (q postgresQueries) Match(ch, contact, account string, ids []string, dm bool, subject string, ticketNum int64) (Conversation, error) {
	if ch == "discord" {
		return one[Conversation](q, selectConversation+`WHERE c.channel='discord' AND
  (($5::bigint>0 AND c.contact_id=$3 AND c.ticket_number=$5) OR (NOT $1 AND c.channel_thread_id=ANY($2)) OR ($1 AND c.contact_id=$3 AND c.channel_meta->>'discord_user_id'=$4 AND c.channel_meta->>'discord_is_dm'='true' AND c.status<>'closed'))
  ORDER BY (CASE WHEN $5::bigint>0 AND c.ticket_number=$5 THEN 0 ELSE 1 END), c.last_message_at DESC LIMIT 1`, dm, ids, contact, account, ticketNum)
	}
	// Only match within the same customer and mailbox. A forged References
	// header or guessed ticket number must never redirect replies or expose an unrelated conversation.
	return one[Conversation](q, selectConversation+`WHERE c.channel='email' AND c.contact_id=$1 AND c.channel_meta->>'mail_account_id'=$2
 AND (($5::bigint>0 AND c.ticket_number=$5) OR c.channel_thread_id=ANY($3) OR c.id IN (SELECT conversation_id FROM desk.messages WHERE channel_meta->>'message_id_hdr'=ANY($3))
 OR ($4<>'' AND c.last_message_at>=now()-interval '30 days' AND c.channel_meta->>'normalized_subject'=$4))
 ORDER BY (CASE WHEN $5::bigint>0 AND c.ticket_number=$5 THEN 0 ELSE 1 END),
 coalesce((SELECT min(array_position($3,m.channel_meta->>'message_id_hdr')) FROM desk.messages m WHERE m.conversation_id=c.id),
 array_position($3,c.channel_thread_id)) NULLS LAST,c.last_message_at DESC LIMIT 1`, contact, account, ids, subject, ticketNum)
}
func (q postgresQueries) Due(t time.Time) ([]Conversation, error) {
	return many[Conversation](q, selectConversation+"WHERE c.status='snoozed' AND c.snoozed_until<=$1", t)
}
func (q postgresQueries) SaveConversation(c Conversation) error {
	return q.exec(`INSERT INTO desk.conversations SELECT * FROM jsonb_populate_record(null::desk.conversations,$1)
 ON CONFLICT(id) DO UPDATE SET status=excluded.status,snoozed_until=excluded.snoozed_until,subject=excluded.subject,channel_meta=excluded.channel_meta,
 assignee_user_id=excluded.assignee_user_id,tags=excluded.tags,unread_count=excluded.unread_count,last_message_preview=excluded.last_message_preview,last_message_at=excluded.last_message_at,updated_at=now()`, c)
}
func (q postgresQueries) Messages(id string) ([]Message, error) {
	return many[Message](q, `SELECT to_jsonb(m)||jsonb_build_object('attachments',coalesce((SELECT jsonb_agg(a ORDER BY a.filename)
 FROM desk.attachments a WHERE a.message_id=m.id),'[]')) FROM desk.messages m WHERE conversation_id=$1 ORDER BY created_at,id`, id)
}
func (q postgresQueries) Message(id string) (Message, error) {
	return one[Message](q, "SELECT to_jsonb(m) FROM desk.messages m WHERE id=$1", id)
}
func (q postgresQueries) External(ch, id string) (Message, error) {
	return one[Message](q, "SELECT to_jsonb(m) FROM desk.messages m WHERE channel=$1 AND external_id=$2 AND external_id<>''", ch, id)
}
func (q postgresQueries) AddMessage(m Message) error {
	if e := q.exec("INSERT INTO desk.messages SELECT * FROM jsonb_populate_record(null::desk.messages,$1)", m); e != nil {
		return e
	}
	for _, a := range m.Files {
		if e := q.exec("INSERT INTO desk.attachments SELECT * FROM jsonb_populate_record(null::desk.attachments,$1)", a); e != nil {
			return e
		}
	}
	return nil
}
func (q postgresQueries) Attachment(id string) (Attachment, error) {
	return one[Attachment](q, "SELECT to_jsonb(a) FROM desk.attachments a WHERE id=$1", id)
}
func (q postgresQueries) Rules() ([]Rule, error) {
	return many[Rule](q, "SELECT to_jsonb(r) FROM desk.intake_rules r ORDER BY kind,value")
}
func (q postgresQueries) SetRule(r Rule) error {
	tags := r.Tags
	if tags == nil {
		tags = []string{}
	}
	return q.exec(`INSERT INTO desk.intake_rules(id,kind,value,enabled,notes,tags) VALUES($1,$2,$3,$4,$5,$6)
 ON CONFLICT(kind,value) DO UPDATE SET enabled=excluded.enabled,notes=excluded.notes,tags=excluded.tags`, r.ID, r.Kind, r.Value, r.Enabled, r.Notes, tags)
}
func (q postgresQueries) DeleteRule(id string) error {
	return q.exec("DELETE FROM desk.intake_rules WHERE id=$1", id)
}
func (q postgresQueries) Canned() ([]Canned, error) {
	return many[Canned](q, "SELECT to_jsonb(c) FROM desk.canned_responses c ORDER BY shortcut")
}
func (q postgresQueries) SaveCanned(c Canned, create bool) error {
	sql := "UPDATE desk.canned_responses SET shortcut=$2,title=$3,body=$4,updated_at=now() WHERE id=$1"
	if create {
		sql = "INSERT INTO desk.canned_responses(id,shortcut,title,body) VALUES($1,$2,$3,$4)"
	}
	return q.exec(sql, c.ID, c.Shortcut, c.Title, c.Body)
}
func (q postgresQueries) DeleteCanned(id string) error {
	return q.exec("DELETE FROM desk.canned_responses WHERE id=$1", id)
}
func (q postgresQueries) Config() (json.RawMessage, error) {
	return one[json.RawMessage](q, "SELECT config FROM desk.settings")
}
func (q postgresQueries) SaveConfig(v json.RawMessage) error {
	return q.exec("UPDATE desk.settings SET config=$1,updated_at=now()", v)
}
