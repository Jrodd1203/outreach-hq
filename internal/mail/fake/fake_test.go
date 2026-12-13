package fake_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Jrodd1203/outreach-hq/internal/mail"
	"github.com/Jrodd1203/outreach-hq/internal/mail/fake"
)

var (
	ctx   = context.Background()
	creds = mail.Credentials{RefreshToken: "unused-by-the-fake"}
	day1  = time.Date(2027, time.January, 11, 15, 0, 0, 0, time.UTC)
)

// message builds a message with the given ID, received n days after day1.
func message(id string, n int) mail.Message {
	at := day1.AddDate(0, 0, n)
	return mail.Message{
		ProviderID:        id,
		InternetMessageID: id + "@mail.example",
		Subject:           "Subject " + id,
		From:              mail.Address{Email: "lead@example.org", Name: "Sample Lead"},
		To:                []mail.Address{{Email: "contact@sponsor.example"}},
		SentAt:            at,
		ReceivedAt:        at,
	}
}

func ids(messages []mail.Message) string {
	parts := make([]string, len(messages))
	for i, m := range messages {
		parts[i] = m.ProviderID
	}
	return strings.Join(parts, " ")
}

// drain reads pages from cursor until the folder is up to date. It returns
// everything it saw and the cursor to resume from.
func drain(t *testing.T, m *fake.Mailbox, folder, cursor string, since *time.Time) (messages []mail.Message, removed []string, next string) {
	t.Helper()
	for pages := 0; ; pages++ {
		if pages > 100 {
			t.Fatal("the folder never reported being up to date")
		}
		page, _, err := m.FetchChanges(ctx, creds, folder, cursor, since)
		if err != nil {
			t.Fatalf("FetchChanges(%q) error = %v", cursor, err)
		}
		messages = append(messages, page.Messages...)
		removed = append(removed, page.RemovedIDs...)
		cursor = page.NextCursor
		if !page.More {
			return messages, removed, cursor
		}
	}
}

func TestFirstSyncEnumeratesTheFolderInPages(t *testing.T) {
	m := fake.New().AddFolder("inbox", "Inbox").SetPageSize(2)
	m.Deliver("inbox", message("a", 0), message("b", 1), message("c", 2), message("d", 3), message("e", 4))

	var sizes []int
	cursor := ""
	var all []mail.Message
	for {
		page, _, err := m.FetchChanges(ctx, creds, "inbox", cursor, nil)
		if err != nil {
			t.Fatalf("FetchChanges() error = %v", err)
		}
		sizes = append(sizes, len(page.Messages))
		all = append(all, page.Messages...)
		if page.NextCursor == cursor {
			t.Fatal("a page did not advance the cursor")
		}
		cursor = page.NextCursor
		if !page.More {
			break
		}
	}

	if got := ids(all); got != "a b c d e" {
		t.Errorf("messages = %q, want all five in order", got)
	}
	if fmt.Sprint(sizes) != "[2 2 1]" {
		t.Errorf("page sizes = %v, want [2 2 1]", sizes)
	}
}

func TestALaterSyncReturnsOnlyWhatChanged(t *testing.T) {
	m := fake.New().AddFolder("inbox", "Inbox").SetPageSize(10)
	m.Deliver("inbox", message("a", 0), message("b", 1))
	_, _, cursor := drain(t, m, "inbox", "", nil)

	t.Run("nothing new", func(t *testing.T) {
		page, _, err := m.FetchChanges(ctx, creds, "inbox", cursor, nil)
		if err != nil {
			t.Fatalf("FetchChanges() error = %v", err)
		}
		if len(page.Messages) != 0 || len(page.RemovedIDs) != 0 || page.More || page.NextCursor != cursor {
			t.Errorf("page = %+v, want empty with the same cursor", page)
		}
	})

	t.Run("new mail, a changed message, and a removal", func(t *testing.T) {
		changed := message("a", 0)
		changed.Subject = "Subject a, edited"
		m.Deliver("inbox", message("c", 2), changed)
		m.Remove("inbox", "b")

		messages, removed, next := drain(t, m, "inbox", cursor, nil)
		if got := ids(messages); got != "c a" {
			t.Errorf("messages = %q, want the new one and the changed one", got)
		}
		if messages[1].Subject != "Subject a, edited" {
			t.Errorf("changed message subject = %q, want the edit", messages[1].Subject)
		}
		if fmt.Sprint(removed) != "[b]" {
			t.Errorf("removed = %v, want [b]", removed)
		}
		if next == cursor {
			t.Error("the cursor did not advance past the new changes")
		}
	})
}

func TestStoringACursorAndResumingMissesNothing(t *testing.T) {
	m := fake.New().AddFolder("inbox", "Inbox").SetPageSize(2)
	m.Deliver("inbox", message("a", 0), message("b", 1), message("c", 2))

	// Read one page, then stop, as a worker that was interrupted would.
	first, _, err := m.FetchChanges(ctx, creds, "inbox", "", nil)
	if err != nil {
		t.Fatalf("FetchChanges() error = %v", err)
	}
	if !first.More {
		t.Fatal("first page should report more to come")
	}
	// More mail arrives before the worker resumes.
	m.Deliver("inbox", message("d", 3))

	rest, _, _ := drain(t, m, "inbox", first.NextCursor, nil)
	if got := ids(first.Messages) + " " + ids(rest); got != "a b c d" {
		t.Errorf("messages across the interruption = %q, want each exactly once", got)
	}

	t.Run("re-reading a page gives the same page", func(t *testing.T) {
		again, _, err := m.FetchChanges(ctx, creds, "inbox", "", nil)
		if err != nil {
			t.Fatalf("FetchChanges() error = %v", err)
		}
		if ids(again.Messages) != ids(first.Messages) || again.NextCursor != first.NextCursor {
			t.Errorf("replayed page = %q then %q, want it identical to the first read", ids(again.Messages), again.NextCursor)
		}
	})
}

func TestImportCutoffAppliesOnlyToAFreshEnumeration(t *testing.T) {
	m := fake.New().AddFolder("inbox", "Inbox")
	m.Deliver("inbox", message("old", 0), message("boundary", 5), message("new", 9))
	m.Remove("inbox", "old")
	cutoff := day1.AddDate(0, 0, 5)

	messages, removed, cursor := drain(t, m, "inbox", "", &cutoff)
	if got := ids(messages); got != "boundary new" {
		t.Errorf("messages = %q, want only those received at or after the cutoff", got)
	}
	// Removals are always reported: the caller may hold the message from before.
	if fmt.Sprint(removed) != "[old]" {
		t.Errorf("removed = %v, want [old]", removed)
	}

	t.Run("once a cursor exists, the cutoff no longer filters", func(t *testing.T) {
		// A message with an old date that only now reaches the folder.
		m.Deliver("inbox", message("late-arrival", 1))
		later, _, _ := drain(t, m, "inbox", cursor, &cutoff)
		if got := ids(later); got != "late-arrival" {
			t.Errorf("messages = %q, want the late arrival despite its old date", got)
		}
	})
}

func TestCursorsTheMailboxNeverIssuedAreRefused(t *testing.T) {
	m := fake.New().AddFolder("inbox", "Inbox")
	m.Deliver("inbox", message("a", 0), message("b", 1))

	for _, bad := range []string{"3", "-1", "abc", "1.5", " 1", "01", "1 "} {
		_, _, err := m.FetchChanges(ctx, creds, "inbox", bad, nil)
		if !errors.Is(err, mail.ErrCursorInvalid) {
			t.Errorf("FetchChanges(cursor %q) error = %v, want ErrCursorInvalid", bad, err)
		}
	}
	// The end of the log is a valid position: it is where a caller waits.
	if _, _, err := m.FetchChanges(ctx, creds, "inbox", "2", nil); err != nil {
		t.Errorf("FetchChanges(cursor at the end) error = %v, want nil", err)
	}

	t.Run("recovering by starting again from an empty cursor", func(t *testing.T) {
		messages, _, _ := drain(t, m, "inbox", "", nil)
		if got := ids(messages); got != "a b" {
			t.Errorf("messages = %q, want the whole folder again", got)
		}
	})
}

func TestFoldersAreIndependent(t *testing.T) {
	m := fake.New().AddFolder("inbox", "Inbox").AddFolder("outreach", "Outreach").AddFolder("inbox", "Duplicate")
	m.Deliver("inbox", message("i1", 0))
	m.Deliver("outreach", message("o1", 0), message("o2", 1))

	folders, _, err := m.ListFolders(ctx, creds)
	if err != nil {
		t.Fatalf("ListFolders() error = %v", err)
	}
	if len(folders) != 2 || folders[0] != (mail.Folder{ID: "inbox", DisplayName: "Inbox"}) || folders[1].ID != "outreach" {
		t.Errorf("folders = %+v, want inbox and outreach, in the order added, once each", folders)
	}

	inbox, _, _ := drain(t, m, "inbox", "", nil)
	outreach, _, _ := drain(t, m, "outreach", "", nil)
	if ids(inbox) != "i1" || ids(outreach) != "o1 o2" {
		t.Errorf("inbox = %q, outreach = %q; want each folder's own messages", ids(inbox), ids(outreach))
	}

	if _, _, err := m.FetchChanges(ctx, creds, "no-such-folder", "", nil); err == nil {
		t.Error("FetchChanges(unknown folder) error = nil, want an error")
	}

	t.Run("the caller cannot alter the mailbox through the returned list", func(t *testing.T) {
		folders[0].DisplayName = "Tampered"
		again, _, _ := m.ListFolders(ctx, creds)
		if again[0].DisplayName != "Inbox" {
			t.Errorf("folder name = %q, want it unaffected by the caller's change", again[0].DisplayName)
		}
	})
}

func TestScriptedFailures(t *testing.T) {
	m := fake.New().AddFolder("inbox", "Inbox")
	m.Deliver("inbox", message("a", 0))
	outage := errors.New("connection reset")
	m.FailNext(outage, mail.ErrReauthRequired)

	if _, _, err := m.FetchChanges(ctx, creds, "inbox", "", nil); !errors.Is(err, outage) {
		t.Errorf("first call error = %v, want the scripted outage", err)
	}
	if _, _, err := m.ListFolders(ctx, creds); !errors.Is(err, mail.ErrReauthRequired) {
		t.Errorf("second call error = %v, want ErrReauthRequired", err)
	}
	// Then it works again, and nothing was lost while it was failing.
	messages, _, _ := drain(t, m, "inbox", "", nil)
	if got := ids(messages); got != "a" {
		t.Errorf("messages after the failures = %q, want a", got)
	}
	if m.Calls() != 3 {
		t.Errorf("Calls() = %d, want 3: failed calls count", m.Calls())
	}
}

func TestCredentialsComeBackEvenWhenACallFails(t *testing.T) {
	m := fake.New().AddFolder("inbox", "Inbox").FailNext(errors.New("boom"))

	_, got, err := m.FetchChanges(ctx, creds, "inbox", "", nil)
	if err == nil {
		t.Fatal("FetchChanges() error = nil, want the scripted failure")
	}
	if got != creds {
		t.Errorf("credentials = %+v, want them returned unchanged so the caller never loses them", got)
	}
}

const fixtureJSON = `{
  "folders": [
    {
      "id": "outreach",
      "display_name": "Outreach",
      "changes": [
        {"message": {
          "provider_id": "m1",
          "provider_thread_id": "t1",
          "internet_message_id": "m1@mail.example",
          "subject": "Sponsorship opportunity",
          "from": {"email": "lead@example.org", "name": "Sample Lead"},
          "to": [{"email": "contact@sponsor.example", "name": "Sample Contact"}],
          "cc": [{"email": "tracking@example.org"}],
          "sent_at": "2027-01-11T15:00:00Z"
        }},
        {"message": {
          "provider_id": "m2",
          "provider_thread_id": "t1",
          "internet_message_id": "m2@mail.example",
          "in_reply_to": "m1@mail.example",
          "references": ["m1@mail.example"],
          "subject": "Automatic reply: Sponsorship opportunity",
          "from": {"email": "contact@sponsor.example"},
          "to": [{"email": "lead@example.org"}],
          "sent_at": "2027-01-11T15:00:05Z",
          "received_at": "2027-01-11T15:00:09Z",
          "auto_generated": true
        }},
        {"removed": "m2"}
      ]
    },
    {"id": "empty", "display_name": "Empty", "changes": []}
  ]
}`

func TestLoadFixture(t *testing.T) {
	fsys := fstest.MapFS{"mailbox.json": {Data: []byte(fixtureJSON)}}
	m, err := fake.Load(fsys, "mailbox.json")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	folders, _, _ := m.ListFolders(ctx, creds)
	if len(folders) != 2 || folders[0].DisplayName != "Outreach" {
		t.Fatalf("folders = %+v, want Outreach and Empty", folders)
	}

	messages, removed, _ := drain(t, m, "outreach", "", nil)
	if len(messages) != 2 || fmt.Sprint(removed) != "[m2]" {
		t.Fatalf("messages = %q, removed = %v; want two messages and one removal", ids(messages), removed)
	}

	first, reply := messages[0], messages[1]
	if first.From.Name != "Sample Lead" || first.To[0].Email != "contact@sponsor.example" || first.Cc[0].Email != "tracking@example.org" {
		t.Errorf("first = %+v, want its sender and recipients", first)
	}
	if !first.ReceivedAt.Equal(first.SentAt) {
		t.Errorf("received_at = %v, want it to default to sent_at %v", first.ReceivedAt, first.SentAt)
	}
	if first.AutoGenerated || first.DeliveryReport {
		t.Errorf("first = %+v, want neither flag set by default", first)
	}
	if reply.InReplyTo != "m1@mail.example" || len(reply.References) != 1 || !reply.AutoGenerated || reply.ProviderThreadID != "t1" {
		t.Errorf("reply = %+v, want its threading headers and the auto-generated flag", reply)
	}
	if !reply.ReceivedAt.Equal(time.Date(2027, time.January, 11, 15, 0, 9, 0, time.UTC)) {
		t.Errorf("reply received_at = %v, want the explicit value", reply.ReceivedAt)
	}
}

func TestLoadRejectsBrokenFixtures(t *testing.T) {
	tests := map[string]string{
		"not JSON":                       `folders: []`,
		"a misspelled field":             `{"folders":[{"id":"f","changes":[{"message":{"provider_id":"m","subjectt":"x","sent_at":"2027-01-11T15:00:00Z"}}]}]}`,
		"a folder with no id":            `{"folders":[{"display_name":"Nameless","changes":[]}]}`,
		"a message with no provider id":  `{"folders":[{"id":"f","changes":[{"message":{"subject":"x","sent_at":"2027-01-11T15:00:00Z"}}]}]}`,
		"a change that is both":          `{"folders":[{"id":"f","changes":[{"message":{"provider_id":"m","sent_at":"2027-01-11T15:00:00Z"},"removed":"m"}]}]}`,
		"a change that is neither":       `{"folders":[{"id":"f","changes":[{}]}]}`,
		"a date that is not a timestamp": `{"folders":[{"id":"f","changes":[{"message":{"provider_id":"m","sent_at":"yesterday"}}]}]}`,
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := fake.Load(fstest.MapFS{"mailbox.json": {Data: []byte(body)}}, "mailbox.json"); err == nil {
				t.Error("Load() error = nil, want an error")
			}
		})
	}

	t.Run("a file that does not exist", func(t *testing.T) {
		if _, err := fake.Load(fstest.MapFS{}, "missing.json"); err == nil {
			t.Error("Load() error = nil, want an error")
		}
	})
}

func TestMisusingTheScriptPanics(t *testing.T) {
	for name, misuse := range map[string]func(){
		"delivering to a folder that was never added": func() { fake.New().Deliver("nowhere", message("a", 0)) },
		"removing from a folder that was never added": func() { fake.New().Remove("nowhere", "a") },
		"a page size of zero":                         func() { fake.New().SetPageSize(0) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("no panic; a mistake in a test's setup must not pass silently")
				}
			}()
			misuse()
		})
	}
}
