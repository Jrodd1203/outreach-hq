package httpapi

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

func (o org) aliasesPath(userID uuid.UUID) string {
	return o.membersPath() + "/" + userID.String() + "/aliases"
}

// aliasesOf returns the addresses the chair sees registered to userID.
func (o org) aliasesOf(t *testing.T, userID uuid.UUID) map[string]uuid.UUID {
	t.Helper()
	for _, m := range o.members(t, o.chairA) {
		if m.UserId == userID {
			found := map[string]uuid.UUID{}
			for _, a := range m.Details.Aliases {
				found[a.Address] = a.Id
			}
			return found
		}
	}
	t.Fatalf("user %s is not in the member list", userID)
	return nil
}

func TestChairAddsAndRemovesASenderAddress(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	rec := o.do(t, http.MethodPost, o.aliasesPath(o.leadAID), `{"address":"  Lead.A@Personal.Example "}`, nil, o.chairA)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add status = %d, want %d; body: %s", rec.Code, http.StatusCreated, rec.Body.String())
	}
	alias := decode[apigen.EmailAlias](t, rec)
	if alias.Address != "lead.a@personal.example" || alias.Id == uuid.Nil {
		t.Errorf("alias = %+v, want the normalized address with an ID", alias)
	}
	if got := o.aliasesOf(t, o.leadAID); got["lead.a@personal.example"] != alias.Id {
		t.Errorf("member aliases = %v, want the new one listed", got)
	}

	t.Run("removing it", func(t *testing.T) {
		path := o.aliasesPath(o.leadAID) + "/" + alias.Id.String()
		if rec := o.do(t, http.MethodDelete, path, "", nil, o.chairA); rec.Code != http.StatusNoContent {
			t.Fatalf("remove status = %d, want %d; body: %s", rec.Code, http.StatusNoContent, rec.Body.String())
		}
		if _, still := o.aliasesOf(t, o.leadAID)["lead.a@personal.example"]; still {
			t.Error("the alias is still listed after removal")
		}
		if rec := o.do(t, http.MethodDelete, path, "", nil, o.chairA); rec.Code != http.StatusNotFound {
			t.Errorf("second remove status = %d, want %d", rec.Code, http.StatusNotFound)
		}
	})
}

func TestAliasEndpointRefusals(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	// lead-a's own address, as a second member's address would be.
	if rec := o.do(t, http.MethodPost, o.aliasesPath(o.leadAID), `{"address":"lead-a-alt@example.org"}`, nil, o.chairA); rec.Code != http.StatusCreated {
		t.Fatalf("setup add status = %d", rec.Code)
	}
	leadAAlias := o.aliasesOf(t, o.leadAID)["lead-a-alt@example.org"]

	tests := []struct {
		name   string
		cookie *http.Cookie
		userID uuid.UUID
		body   string
		want   int
	}{
		{"a lead cannot register an address, even their own", o.leadA, o.leadAID, `{"address":"mine@example.org"}`, http.StatusForbidden},
		{"an address the member already has", o.chairA, o.leadAID, `{"address":"LEAD-A-ALT@example.org"}`, http.StatusConflict},
		{"an address another member has", o.chairA, o.chairAID, `{"address":"lead-a-alt@example.org"}`, http.StatusConflict},
		{"something that is not an address", o.chairA, o.leadAID, `{"address":"nope"}`, http.StatusUnprocessableEntity},
		{"no address", o.chairA, o.leadAID, `{}`, http.StatusUnprocessableEntity},
		{"a member of another campaign", o.chairA, o.leadBID, `{"address":"lead-b-alt@example.org"}`, http.StatusNotFound},
		{"someone who does not exist", o.chairA, uuid.New(), `{"address":"ghost@example.org"}`, http.StatusNotFound},
		{"a body that is not JSON", o.chairA, o.leadAID, `address=x@example.org`, http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := o.do(t, http.MethodPost, o.aliasesPath(tt.userID), tt.body, nil, tt.cookie)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tt.want, rec.Body.String())
			}
			decodeProblem(t, rec)
		})
	}

	t.Run("a conflict does not say who holds the address", func(t *testing.T) {
		rec := o.do(t, http.MethodPost, o.aliasesPath(o.chairAID), `{"address":"lead-a-alt@example.org"}`, nil, o.chairA)
		for _, leak := range []string{"lead-a", o.leadAID.String()} {
			if strings.Contains(rec.Body.String(), leak) {
				t.Errorf("the conflict response names the holder (%q): %s", leak, rec.Body.String())
			}
		}
	})

	t.Run("an alias cannot be removed through a different member", func(t *testing.T) {
		rec := o.do(t, http.MethodDelete, o.aliasesPath(o.chairAID)+"/"+leadAAlias.String(), "", nil, o.chairA)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
		}
		if _, still := o.aliasesOf(t, o.leadAID)["lead-a-alt@example.org"]; !still {
			t.Error("the alias was removed through the wrong member")
		}
	})

	t.Run("a lead cannot remove an address", func(t *testing.T) {
		rec := o.do(t, http.MethodDelete, o.aliasesPath(o.leadAID)+"/"+leadAAlias.String(), "", nil, o.leadA)
		if rec.Code != http.StatusForbidden {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusForbidden)
		}
	})

	t.Run("campaign A's member cannot be reached through campaign B", func(t *testing.T) {
		path := "/api/v1/campaigns/" + o.campaignB.String() + "/members/" + o.leadAID.String() + "/aliases"
		if rec := o.do(t, http.MethodPost, path, `{"address":"sneaky@example.org"}`, nil, o.admin); rec.Code != http.StatusNotFound {
			t.Errorf("add status = %d, want %d", rec.Code, http.StatusNotFound)
		}
		if rec := o.do(t, http.MethodDelete, path+"/"+leadAAlias.String(), "", nil, o.admin); rec.Code != http.StatusNotFound {
			t.Errorf("remove status = %d, want %d", rec.Code, http.StatusNotFound)
		}
	})
}
