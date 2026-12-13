package httpapi

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

const organizationPath = "/api/v1/organization"

func TestOrganizationSettingsEndpoints(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	rec := o.do(t, http.MethodGet, organizationPath, "", nil, o.admin)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if got := decode[apigen.Organization](t, rec); got.Id != o.orgID || got.Name != "Example Org" {
		t.Errorf("organization = %+v, want Example Org", got)
	}
	if !strings.Contains(rec.Body.String(), `"internal_domains":[]`) {
		t.Errorf("body = %s, want an explicit empty list", rec.Body.String())
	}

	rec = o.do(t, http.MethodPatch, organizationPath,
		`{"name":"Renamed Org","internal_domains":["GDG.Example.org","@club.example.org"]}`, nil, o.admin)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	updated := decode[apigen.Organization](t, rec)
	if updated.Name != "Renamed Org" || !slices.Equal(updated.InternalDomains, []string{"club.example.org", "gdg.example.org"}) {
		t.Errorf("updated = %+v, want the new name and normalized, sorted domains", updated)
	}

	t.Run("the new name shows up for members", func(t *testing.T) {
		me := decode[apigen.Me](t, o.do(t, http.MethodGet, "/api/v1/me", "", nil, o.leadA))
		if me.Organization == nil || me.Organization.Name != "Renamed Org" {
			t.Errorf("me.organization = %+v, want the new name", me.Organization)
		}
	})

	t.Run("a field that is left out is not changed", func(t *testing.T) {
		rec := o.do(t, http.MethodPatch, organizationPath, `{"name":"Renamed Again"}`, nil, o.admin)
		if got := decode[apigen.Organization](t, rec); got.Name != "Renamed Again" || len(got.InternalDomains) != 2 {
			t.Errorf("organization = %+v, want the name changed and the domains kept", got)
		}
	})

	t.Run("an empty list clears the domains", func(t *testing.T) {
		rec := o.do(t, http.MethodPatch, organizationPath, `{"internal_domains":[]}`, nil, o.admin)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"internal_domains":[]`) {
			t.Errorf("status = %d, body = %s; want the list cleared", rec.Code, rec.Body.String())
		}
	})
}

func TestOrganizationSettingsRefusals(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	t.Run("a chair can neither read nor change the settings", func(t *testing.T) {
		if rec := o.do(t, http.MethodGet, organizationPath, "", nil, o.chairA); rec.Code != http.StatusForbidden {
			t.Errorf("get status = %d, want %d", rec.Code, http.StatusForbidden)
		}
		if rec := o.do(t, http.MethodPatch, organizationPath, `{"name":"Taken Over"}`, nil, o.chairA); rec.Code != http.StatusForbidden {
			t.Errorf("patch status = %d, want %d", rec.Code, http.StatusForbidden)
		}
	})

	tests := []struct {
		name, body string
		want       int
		wantField  string
	}{
		{"a blank name", `{"name":"  "}`, http.StatusUnprocessableEntity, "name"},
		{"an address where a domain belongs", `{"internal_domains":["someone@example.org"]}`, http.StatusUnprocessableEntity, "internal_domains"},
		{"a URL where a domain belongs", `{"internal_domains":["https://example.org"]}`, http.StatusUnprocessableEntity, "internal_domains"},
		{"domains that are not a list", `{"internal_domains":"example.org"}`, http.StatusBadRequest, ""},
		{"a body that is not JSON", `name=x`, http.StatusBadRequest, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := o.do(t, http.MethodPatch, organizationPath, tt.body, nil, o.admin)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tt.want, rec.Body.String())
			}
			problem := decodeProblem(t, rec)
			if tt.wantField != "" && (problem.Errors == nil || len(*problem.Errors) != 1 || (*problem.Errors)[0].Field != tt.wantField) {
				t.Errorf("errors = %+v, want exactly one, on %s", problem.Errors, tt.wantField)
			}
		})
	}

	t.Run("nothing above changed the organization", func(t *testing.T) {
		got := decode[apigen.Organization](t, o.do(t, http.MethodGet, organizationPath, "", nil, o.admin))
		if got.Name != "Example Org" || len(got.InternalDomains) != 0 {
			t.Errorf("organization = %+v, want it untouched", got)
		}
	})
}
