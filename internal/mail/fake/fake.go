// Package fake is an email provider that replays a scripted mailbox.
//
// It exists so that everything downstream of a provider, which is nearly the
// whole application, can be built, tested, and demonstrated without a real
// mailbox or any network. It behaves like a real incremental-sync service in
// the ways that matter: changes arrive in pages, a cursor marks the position,
// messages can be removed, new mail can arrive between syncs, and it can be
// told to fail.
package fake

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"strconv"
	"sync"
	"time"

	"github.com/Jrodd1203/outreach-hq/internal/mail"
)

// DefaultPageSize is how many changes one page holds unless a Mailbox says otherwise.
const DefaultPageSize = 50

// Mailbox is a scripted mailbox. It implements mail.Provider.
//
// Each folder is a log of changes in the order they happened: a message
// arriving, or a message being removed. Syncing walks the log, and the cursor
// is simply how far a caller has read.
type Mailbox struct {
	mu       sync.Mutex
	folders  []mail.Folder
	logs     map[string][]change // by folder ID
	pageSize int
	fail     []error // errors to return from the next calls, in order
	calls    int
}

type change struct {
	message *mail.Message // nil for a removal
	removed string        // provider ID, for a removal
}

var _ mail.Provider = (*Mailbox)(nil)

// New returns an empty mailbox with no folders.
func New() *Mailbox {
	return &Mailbox{logs: map[string][]change{}, pageSize: DefaultPageSize}
}

// AddFolder creates a folder. Adding one that exists does nothing.
func (m *Mailbox) AddFolder(id, displayName string) *Mailbox {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.logs[id]; !exists {
		m.folders = append(m.folders, mail.Folder{ID: id, DisplayName: displayName})
		m.logs[id] = nil
	}
	return m
}

// SetPageSize changes how many changes one page holds. It panics on a size
// below one: that is a mistake in the test, not a condition to handle.
func (m *Mailbox) SetPageSize(n int) *Mailbox {
	if n < 1 {
		panic("fake: page size must be at least 1")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pageSize = n
	return m
}

// Deliver records messages arriving in a folder, in order. A message whose
// ProviderID is already in the folder is a change to that message.
func (m *Mailbox) Deliver(folderID string, messages ...mail.Message) *Mailbox {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mustHaveFolder(folderID)
	for _, message := range messages {
		m.logs[folderID] = append(m.logs[folderID], change{message: &message})
	}
	return m
}

// Remove records messages leaving a folder: deleted, or moved elsewhere.
func (m *Mailbox) Remove(folderID string, providerIDs ...string) *Mailbox {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mustHaveFolder(folderID)
	for _, id := range providerIDs {
		m.logs[folderID] = append(m.logs[folderID], change{removed: id})
	}
	return m
}

// FailNext makes the following calls to the provider fail with the given
// errors, one per call, before it behaves normally again. Use it to script
// an outage, mail.ErrCursorInvalid, or mail.ErrReauthRequired.
func (m *Mailbox) FailNext(errs ...error) *Mailbox {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fail = append(m.fail, errs...)
	return m
}

// Calls reports how many provider calls have been made, including failed ones.
func (m *Mailbox) Calls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

func (m *Mailbox) mustHaveFolder(id string) {
	if _, ok := m.logs[id]; !ok {
		panic(fmt.Sprintf("fake: no folder %q; call AddFolder first", id))
	}
}

// nextFailure returns the next scripted error, if any. The caller holds m.mu.
func (m *Mailbox) nextFailure() error {
	m.calls++
	if len(m.fail) == 0 {
		return nil
	}
	err := m.fail[0]
	m.fail = m.fail[1:]
	return err
}

// ListFolders implements mail.Provider.
func (m *Mailbox) ListFolders(_ context.Context, creds mail.Credentials) ([]mail.Folder, mail.Credentials, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.nextFailure(); err != nil {
		return nil, creds, err
	}
	return append([]mail.Folder(nil), m.folders...), creds, nil
}

// FetchChanges implements mail.Provider.
//
// The cursor is the number of changes already read, written as a decimal
// string. Anything else, including a number beyond the end of the log, is
// refused with mail.ErrCursorInvalid, as a real service refuses a cursor it
// has discarded.
func (m *Mailbox) FetchChanges(_ context.Context, creds mail.Credentials, folderID, cursor string, since *time.Time) (mail.ChangePage, mail.Credentials, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.nextFailure(); err != nil {
		return mail.ChangePage{}, creds, err
	}

	log, ok := m.logs[folderID]
	if !ok {
		return mail.ChangePage{}, creds, fmt.Errorf("fake: no folder %q", folderID)
	}

	position := 0
	if cursor != "" {
		n, err := strconv.Atoi(cursor)
		if err != nil || n < 0 || n > len(log) || strconv.Itoa(n) != cursor {
			return mail.ChangePage{}, creds, mail.ErrCursorInvalid
		}
		position = n
	}
	// The cutoff applies only to an enumeration from scratch. Once a caller
	// holds a cursor, everything after it is new and is always returned.
	fromScratch := cursor == ""

	end := min(position+m.pageSize, len(log))
	page := mail.ChangePage{NextCursor: strconv.Itoa(end), More: end < len(log)}
	for _, c := range log[position:end] {
		switch {
		case c.message == nil:
			page.RemovedIDs = append(page.RemovedIDs, c.removed)
		case fromScratch && since != nil && c.message.ReceivedAt.Before(*since):
			// Older than the import cutoff: skipped.
		default:
			page.Messages = append(page.Messages, *c.message)
		}
	}
	return page, creds, nil
}

// fixture is the JSON form of a scripted mailbox.
type fixture struct {
	Folders []struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
		// Changes happen in the order written. Each has either "message" or "removed".
		Changes []struct {
			Message *fixtureMessage `json:"message"`
			Removed string          `json:"removed"`
		} `json:"changes"`
	} `json:"folders"`
}

type fixtureMessage struct {
	ProviderID        string           `json:"provider_id"`
	ProviderThreadID  string           `json:"provider_thread_id"`
	InternetMessageID string           `json:"internet_message_id"`
	InReplyTo         string           `json:"in_reply_to"`
	References        []string         `json:"references"`
	Subject           string           `json:"subject"`
	From              fixtureAddress   `json:"from"`
	To                []fixtureAddress `json:"to"`
	Cc                []fixtureAddress `json:"cc"`
	SentAt            time.Time        `json:"sent_at"`
	// ReceivedAt defaults to SentAt when left out.
	ReceivedAt     *time.Time `json:"received_at"`
	AutoGenerated  bool       `json:"auto_generated"`
	DeliveryReport bool       `json:"delivery_report"`
}

type fixtureAddress struct {
	Email string `json:"email"`
	Name  string `json:"name"`
}

// Load builds a mailbox from a JSON fixture file. Unknown fields are refused,
// so a typo in a fixture is an error and not a silently ignored line.
func Load(fsys fs.FS, name string) (*Mailbox, error) {
	file, err := fsys.Open(name)
	if err != nil {
		return nil, fmt.Errorf("open mailbox fixture: %w", err)
	}
	defer file.Close()

	var f fixture
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&f); err != nil {
		return nil, fmt.Errorf("read mailbox fixture %s: %w", name, err)
	}

	mailbox := New()
	for _, folder := range f.Folders {
		if folder.ID == "" {
			return nil, fmt.Errorf("mailbox fixture %s: a folder has no id", name)
		}
		mailbox.AddFolder(folder.ID, folder.DisplayName)
		for i, c := range folder.Changes {
			switch {
			case c.Message != nil && c.Removed != "":
				return nil, fmt.Errorf("mailbox fixture %s: folder %s change %d has both a message and a removal", name, folder.ID, i)
			case c.Message != nil:
				if c.Message.ProviderID == "" {
					return nil, fmt.Errorf("mailbox fixture %s: folder %s change %d: message has no provider_id", name, folder.ID, i)
				}
				mailbox.Deliver(folder.ID, c.Message.toMessage())
			case c.Removed != "":
				mailbox.Remove(folder.ID, c.Removed)
			default:
				return nil, fmt.Errorf("mailbox fixture %s: folder %s change %d is empty", name, folder.ID, i)
			}
		}
	}
	return mailbox, nil
}

func (f fixtureMessage) toMessage() mail.Message {
	received := f.SentAt
	if f.ReceivedAt != nil {
		received = *f.ReceivedAt
	}
	return mail.Message{
		ProviderID:        f.ProviderID,
		ProviderThreadID:  f.ProviderThreadID,
		InternetMessageID: f.InternetMessageID,
		InReplyTo:         f.InReplyTo,
		References:        f.References,
		Subject:           f.Subject,
		From:              mail.Address(f.From),
		To:                toAddresses(f.To),
		Cc:                toAddresses(f.Cc),
		SentAt:            f.SentAt,
		ReceivedAt:        received,
		AutoGenerated:     f.AutoGenerated,
		DeliveryReport:    f.DeliveryReport,
	}
}

func toAddresses(in []fixtureAddress) []mail.Address {
	out := make([]mail.Address, 0, len(in))
	for _, a := range in {
		out = append(out, mail.Address(a))
	}
	return out
}
