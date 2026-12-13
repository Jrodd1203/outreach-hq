package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode body: %v\n%s", err, rec.Body.String())
	}
	return v
}

const validCampaignBody = `{
	"name": "Example Hackathon 2027",
	"timezone": "America/New_York",
	"starts_on": "2026-10-01",
	"ends_on": "2027-02-19",
	"event_starts_on": "2027-02-20",
	"event_ends_on": "2027-02-21"
}`

func TestCreateCampaignEndpoint(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	rec := o.do(t, http.MethodPost, "/api/v1/campaigns", validCampaignBody, nil, o.admin)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusCreated, rec.Body.String())
	}
	created := decode[apigen.Campaign](t, rec)
	if created.Name != "Example Hackathon 2027" || created.Timezone != "America/New_York" ||
		created.Access != apigen.CampaignAccessAdmin || created.Archived {
		t.Errorf("created = %+v", created)
	}
	// Dates are calendar dates on the wire, with no time or zone attached.
	for _, want := range []string{
		`"starts_on":"2026-10-01"`, `"ends_on":"2027-02-19"`,
		`"event_starts_on":"2027-02-20"`, `"event_ends_on":"2027-02-21"`,
	} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("body = %s, want it to contain %s", rec.Body.String(), want)
		}
	}

	t.Run("it can then be fetched", func(t *testing.T) {
		rec := o.do(t, http.MethodGet, "/api/v1/campaigns/"+created.Id.String(), "", nil, o.admin)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}
		if got := decode[apigen.Campaign](t, rec); got.Id != created.Id || got.Name != created.Name {
			t.Errorf("fetched = %+v, want the created campaign", got)
		}
	})

	t.Run("optional dates come back as explicit nulls", func(t *testing.T) {
		rec := o.do(t, http.MethodPost, "/api/v1/campaigns",
			`{"name":"Minimal","timezone":"UTC","starts_on":"2026-10-01"}`, nil, o.admin)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusCreated, rec.Body.String())
		}
		for _, want := range []string{`"ends_on":null`, `"event_starts_on":null`, `"event_ends_on":null`} {
			if !strings.Contains(rec.Body.String(), want) {
				t.Errorf("body = %s, want it to contain %s", rec.Body.String(), want)
			}
		}
	})
}

func TestCreateCampaignEndpointRejections(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	t.Run("invalid fields are named in a 422", func(t *testing.T) {
		rec := o.do(t, http.MethodPost, "/api/v1/campaigns",
			`{"name":"  ","timezone":"Eastern","starts_on":"2026-10-01","ends_on":"2026-09-01"}`, nil, o.admin)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusUnprocessableEntity, rec.Body.String())
		}
		problem := decodeProblem(t, rec)
		if problem.Errors == nil {
			t.Fatalf("problem has no errors list: %s", rec.Body.String())
		}
		got := map[string]bool{}
		for _, e := range *problem.Errors {
			got[e.Field] = true
		}
		for _, field := range []string{"name", "timezone", "ends_on"} {
			if !got[field] {
				t.Errorf("errors = %+v, want one for %s", *problem.Errors, field)
			}
		}
	})

	t.Run("a name already in use is a 422 on name", func(t *testing.T) {
		rec := o.do(t, http.MethodPost, "/api/v1/campaigns",
			`{"name":"Campaign A","timezone":"UTC","starts_on":"2026-10-01"}`, nil, o.admin)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusUnprocessableEntity, rec.Body.String())
		}
		problem := decodeProblem(t, rec)
		if problem.Errors == nil || len(*problem.Errors) != 1 || (*problem.Errors)[0].Field != "name" {
			t.Errorf("errors = %+v, want exactly one, on name", problem.Errors)
		}
	})

	malformed := map[string]string{
		"not JSON":               `name=Example`,
		"a date that is not one": `{"name":"X","timezone":"UTC","starts_on":"October 1st"}`,
		"a date with a time":     `{"name":"X","timezone":"UTC","starts_on":"2026-10-01T00:00:00Z"}`,
	}
	for name, body := range malformed {
		t.Run(name+" is a 400", func(t *testing.T) {
			rec := o.do(t, http.MethodPost, "/api/v1/campaigns", body, nil, o.admin)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusBadRequest, rec.Body.String())
			}
			decodeProblem(t, rec)
		})
	}

	t.Run("a chair cannot create a campaign, whatever they send", func(t *testing.T) {
		for _, body := range []string{validCampaignBody, `not json`} {
			rec := o.do(t, http.MethodPost, "/api/v1/campaigns", body, nil, o.chairA)
			if rec.Code != http.StatusForbidden {
				t.Errorf("status = %d, want %d", rec.Code, http.StatusForbidden)
			}
		}
	})
}

func TestListCampaignsEndpoint(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	list := func(cookie *http.Cookie) string {
		t.Helper()
		rec := o.do(t, http.MethodGet, "/api/v1/campaigns", "", nil, cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
		}
		body := decode[struct {
			Campaigns []apigen.Campaign `json:"campaigns"`
		}](t, rec)
		parts := make([]string, len(body.Campaigns))
		for i, c := range body.Campaigns {
			parts[i] = c.Name + ":" + string(c.Access)
		}
		return strings.Join(parts, ", ")
	}

	tests := []struct {
		who    string
		cookie *http.Cookie
		want   string
	}{
		{"an admin sees every campaign, newest first", o.admin, "Campaign A:admin, Campaign B:admin"},
		{"a chair sees their campaign", o.chairA, "Campaign A:chair"},
		{"a lead sees their campaign", o.leadA, "Campaign A:lead"},
		{"a lead of the other campaign sees only that one", o.leadB, "Campaign B:lead"},
		{"an outsider sees none", o.outsider, ""},
		{"a removed lead sees none", o.removedLeadA, ""},
		{"a deactivated organization member sees none", o.formerMember, ""},
	}
	for _, tt := range tests {
		t.Run(tt.who, func(t *testing.T) {
			if got := list(tt.cookie); got != tt.want {
				t.Errorf("campaigns = %q, want %q", got, tt.want)
			}
		})
	}

	t.Run("an empty list is [], not null", func(t *testing.T) {
		rec := o.do(t, http.MethodGet, "/api/v1/campaigns", "", nil, o.outsider)
		if !strings.Contains(rec.Body.String(), `"campaigns":[]`) {
			t.Errorf("body = %s, want an explicit empty list", rec.Body.String())
		}
	})
}

func TestGetCampaignReportsTheCallersAccess(t *testing.T) {
	t.Parallel()
	o := newOrg(t)

	for who, tt := range map[string]struct {
		cookie *http.Cookie
		want   apigen.CampaignAccess
	}{
		"lead":  {o.leadA, apigen.CampaignAccessLead},
		"chair": {o.chairA, apigen.CampaignAccessChair},
		"admin": {o.admin, apigen.CampaignAccessAdmin},
	} {
		rec := o.do(t, http.MethodGet, "/api/v1/campaigns/"+o.campaignA.String(), "", nil, tt.cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("as %s: status = %d, want %d", who, rec.Code, http.StatusOK)
		}
		got := decode[apigen.Campaign](t, rec)
		if got.Access != tt.want || got.Id != o.campaignA || got.Name != "Campaign A" {
			t.Errorf("as %s: campaign = %+v, want Campaign A with access %s", who, got, tt.want)
		}
	}
}

func TestUpdateCampaignEndpoint(t *testing.T) {
	t.Parallel()
	o := newOrg(t)
	path := "/api/v1/campaigns/" + o.campaignA.String()

	const settings = `{
		"name": "Campaign A, Renamed",
		"timezone": "America/Chicago",
		"starts_on": "2026-10-01",
		"event_starts_on": "2027-03-06",
		"event_ends_on": "2027-03-07"
	}`

	rec := o.do(t, http.MethodPut, path, settings, nil, o.chairA)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	updated := decode[apigen.Campaign](t, rec)
	if updated.Id != o.campaignA || updated.Name != "Campaign A, Renamed" || updated.Timezone != "America/Chicago" ||
		updated.Access != apigen.CampaignAccessChair {
		t.Errorf("updated = %+v, want the same campaign with new settings, seen as a chair", updated)
	}
	// ends_on was left out, so it is cleared: PUT replaces everything.
	for _, want := range []string{`"starts_on":"2026-10-01"`, `"ends_on":null`, `"event_starts_on":"2027-03-06"`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("body = %s, want it to contain %s", rec.Body.String(), want)
		}
	}

	t.Run("everyone on the campaign sees the new settings", func(t *testing.T) {
		got := decode[apigen.Campaign](t, o.do(t, http.MethodGet, path, "", nil, o.leadA))
		if got.Name != "Campaign A, Renamed" || got.Timezone != "America/Chicago" {
			t.Errorf("campaign = %+v, want the new settings", got)
		}
	})

	t.Run("an admin can update it too", func(t *testing.T) {
		rec := o.do(t, http.MethodPut, path, `{"name":"Campaign A","timezone":"UTC","starts_on":"2026-09-01"}`, nil, o.admin)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
		}
	})

	t.Run("a lead cannot, whatever they send", func(t *testing.T) {
		for _, body := range []string{settings, `not json`} {
			if rec := o.do(t, http.MethodPut, path, body, nil, o.leadA); rec.Code != http.StatusForbidden {
				t.Errorf("status = %d, want %d", rec.Code, http.StatusForbidden)
			}
		}
	})

	t.Run("a chair cannot update a campaign they are not in", func(t *testing.T) {
		rec := o.do(t, http.MethodPut, "/api/v1/campaigns/"+o.campaignB.String(), settings, nil, o.chairA)
		if rec.Code != http.StatusNotFound {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusNotFound)
		}
	})

	rejections := []struct {
		name, body string
		want       int
		wantField  string
	}{
		{"a name another campaign has", `{"name":"Campaign B","timezone":"UTC","starts_on":"2026-09-01"}`, http.StatusUnprocessableEntity, "name"},
		{"an invalid time zone", `{"name":"Campaign A","timezone":"Eastern","starts_on":"2026-09-01"}`, http.StatusUnprocessableEntity, "timezone"},
		{"an end before the start", `{"name":"Campaign A","timezone":"UTC","starts_on":"2026-09-01","ends_on":"2026-08-01"}`, http.StatusUnprocessableEntity, "ends_on"},
		{"a date that is not a date", `{"name":"Campaign A","timezone":"UTC","starts_on":"soon"}`, http.StatusBadRequest, ""},
	}
	for _, tt := range rejections {
		t.Run(tt.name, func(t *testing.T) {
			rec := o.do(t, http.MethodPut, path, tt.body, nil, o.chairA)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tt.want, rec.Body.String())
			}
			problem := decodeProblem(t, rec)
			if tt.wantField != "" && (problem.Errors == nil || len(*problem.Errors) != 1 || (*problem.Errors)[0].Field != tt.wantField) {
				t.Errorf("errors = %+v, want exactly one, on %s", problem.Errors, tt.wantField)
			}
		})
	}
}
