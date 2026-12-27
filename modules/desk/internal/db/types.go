package db

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrMissing  = errors.New("record not found")
	ErrConflict = errors.New("already exists")
	ErrInvalid  = errors.New("invalid request")
)

type Contact struct {
	ID      string    `json:"id"`
	Name    string    `json:"display_name"`
	Avatar  string    `json:"avatar_url"`
	Notes   string    `json:"notes"`
	Tags    []string  `json:"tags"`
	Created time.Time `json:"created_at"`
	Updated time.Time `json:"updated_at"`
}
type Identity struct {
	ID        string         `json:"id"`
	ContactID string         `json:"contact_id"`
	Channel   string         `json:"channel"`
	External  string         `json:"external_id"`
	Handle    string         `json:"display_handle"`
	Avatar    string         `json:"avatar_url"`
	Metadata  map[string]any `json:"metadata"`
	Created   time.Time      `json:"created_at"`
}
type Meta struct {
	Normalized     string   `json:"normalized_subject,omitempty"`
	Account        string   `json:"mail_account_id,omitempty"`
	Address        string   `json:"mail_account_addr,omitempty"`
	ReplyTo        string   `json:"reply_to,omitempty"`
	Sender         string   `json:"sender,omitempty"`
	CC             []string `json:"cc,omitempty"`
	References     []string `json:"references,omitempty"`
	Header         string   `json:"message_id_hdr,omitempty"`
	LastHeader     string   `json:"last_message_id_hdr,omitempty"`
	MailID         string   `json:"mail_last_msg_id,omitempty"`
	Guild          string   `json:"discord_guild_id,omitempty"`
	DiscordChannel string   `json:"discord_channel_id,omitempty"`
	DiscordUser    string   `json:"discord_user_id,omitempty"`
	Parent         string   `json:"discord_parent_channel_id,omitempty"`
	DM             bool     `json:"discord_is_dm,omitempty"`
	Jump           string   `json:"discord_jump_url,omitempty"`
	AutoReply      bool     `json:"auto_reply,omitempty"`
	AutoReplied    bool     `json:"auto_replied,omitempty"`
}
type Conversation struct {
	ID           string     `json:"id"`
	TicketNumber int64      `json:"ticket_number"`
	ContactID    string     `json:"contact_id"`
	Channel   string     `json:"channel"`
	Status    string     `json:"status"`
	Until     *time.Time `json:"snoozed_until"`
	Subject   string     `json:"subject"`
	Thread    string     `json:"channel_thread_id"`
	Meta      Meta       `json:"channel_meta"`
	Assignee  *string    `json:"assignee_user_id"`
	Tags      []string   `json:"tags"`
	Unread    int        `json:"unread_count"`
	Preview   string     `json:"last_message_preview"`
	Last      time.Time  `json:"last_message_at"`
	Created   time.Time  `json:"created_at"`
	Updated   time.Time  `json:"updated_at"`
	Name      string     `json:"display_name"`
}
type Message struct {
	ID             string       `json:"id"`
	ConversationID string       `json:"conversation_id"`
	Direction      string       `json:"direction"`
	Channel        string       `json:"channel"`
	Name           string       `json:"sender_name"`
	Handle         string       `json:"sender_handle"`
	Body           string       `json:"body_text"`
	Raw            string       `json:"body_raw"`
	HTML           string       `json:"body_html"`
	External       string       `json:"external_id"`
	Meta           Meta         `json:"channel_meta"`
	Created        time.Time    `json:"created_at"`
	Files          []Attachment `json:"attachments"`
}
type Attachment struct {
	ID          string    `json:"id"`
	MessageID   string    `json:"message_id"`
	Filename    string    `json:"filename"`
	ContentType string    `json:"content_type"`
	Size        int64     `json:"size_bytes"`
	SHA         string    `json:"blob_sha"`
	URL         string    `json:"external_url"`
	Created     time.Time `json:"created_at"`
}
type Rule struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind"`
	Value   string    `json:"value"`
	Enabled bool      `json:"enabled"`
	Notes   string    `json:"notes"`
	Tags    []string  `json:"tags"`
	Created time.Time `json:"created_at"`
}
type Canned struct {
	ID       string    `json:"id"`
	Shortcut string    `json:"shortcut"`
	Title    string    `json:"title"`
	Body     string    `json:"body"`
	Created  time.Time `json:"created_at"`
	Updated  time.Time `json:"updated_at"`
}
type Filter struct {
	Status, Channel, Tag, Query, Contact string
	TicketNumber                         int64
	Limit, Offset                        int
}
type Page struct {
	Conversations []Conversation `json:"conversations"`
	Counts        map[string]int `json:"counts"`
}

func Counts() map[string]int {
	return map[string]int{"open": 0, "waiting": 0, "snoozed": 0, "closed": 0}
}

// Store serializes short state transitions. All network and file I/O happens outside Update.
type Store interface {
	View(context.Context, func(Queries) error) error
	Update(context.Context, func(Queries) error) error
}
type Queries interface {
	Contact(string) (Contact, error)
	Contacts(string) ([]Contact, error)
	SaveContact(Contact) error
	Identities(string) ([]Identity, error)
	Identity(string, string) (Identity, error)
	Link(Identity) error
	UpdateIdentity(Identity) error
	Merge(target, source string) error
	Conversation(string) (Conversation, error)
	NextTicketNumber() (int64, error)
	List(Filter) (Page, error)
	Match(channel, contact, account string, ids []string, dm bool, subject string, ticketNum int64) (Conversation, error)
	Due(time.Time) ([]Conversation, error)
	SaveConversation(Conversation) error
	Messages(string) ([]Message, error)
	Message(string) (Message, error)
	External(string, string) (Message, error)
	AddMessage(Message) error
	Attachment(string) (Attachment, error)
	Rules() ([]Rule, error)
	SetRule(Rule) error
	DeleteRule(string) error
	Canned() ([]Canned, error)
	SaveCanned(Canned, bool) error
	DeleteCanned(string) error
	Config() (json.RawMessage, error)
	SaveConfig(json.RawMessage) error
}

func Read[T any](ctx context.Context, s Store, fn func(Queries) (T, error)) (v T, err error) {
	err = s.View(ctx, func(q Queries) error { var e error; v, e = fn(q); return e })
	return
}
