// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/glitchedmob/terraform-provider-outline/internal/client"
	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const teamTestID = "12345678-1234-4abc-9567-0123456789ab"

func teamTestConfigure(t *testing.T, url string, team any) provider.ConfigureResponse {
	t.Helper()
	p := New("test")()
	var response provider.ConfigureResponse
	p.Configure(t.Context(), provider.ConfigureRequest{Config: testProviderConfig(t, p, map[string]any{
		"base_url": url + "/tenant/api/", "api_key": groupTestKey, "expected_team_id": team,
	})}, &response)
	return response
}

func teamTestClient(t *testing.T, url string, team any) *apiClient {
	t.Helper()
	response := teamTestConfigure(t, url, team)
	if response.Diagnostics.HasError() {
		t.Fatal(response.Diagnostics)
	}
	api := response.ResourceData.(*apiClient)
	api.httpClient.Transport.(*bearerTransport).limiter = nil
	return api
}

func teamTestAuth(t *testing.T, w http.ResponseWriter, id string) {
	t.Helper()
	groupTestEncode(t, w, map[string]any{"ok": true, "status": 200, "data": map[string]any{
		"team": map[string]any{"id": id}, "user": userTestOwner(),
	}})
}

func TestTeamGuardEnvironment(t *testing.T) {
	for _, test := range []struct {
		env        string
		configured any
	}{
		{"", nil}, {"not-a-uuid", nil}, {teamTestID + " ", nil}, {strings.ToUpper(teamTestID), nil},
		{teamTestID, ""}, {teamTestID, tftypes.UnknownValue}, {teamTestID, uuid.Nil.String()},
	} {
		t.Setenv("OUTLINE_TEAM_ID", test.env)
		response := teamTestConfigure(t, "https://example.invalid", test.configured)
		if !response.Diagnostics.HasError() || response.ResourceData != nil || response.DataSourceData != nil {
			t.Fatalf("accepted invalid team configuration: %+v", test)
		}
	}
}

func TestTeamGuardAliasesAndRPCs(t *testing.T) {
	t.Setenv("OUTLINE_TEAM_ID", groupTestOtherID)
	var authCalls, objectCalls atomic.Int32
	var changed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost || req.Header.Get("Authorization") != "Bearer "+groupTestKey {
			t.Error("team and object requests must use the configured credentials")
		}
		w.Header().Set("Content-Type", "application/json")
		if req.URL.Path == "/tenant/api/auth.info" {
			authCalls.Add(1)
			if changed.Load() {
				teamTestAuth(t, w, groupTestOtherID)
			} else {
				teamTestAuth(t, w, teamTestID)
			}
			return
		}
		objectCalls.Add(1)
		switch req.URL.Path {
		case "/tenant/api/groups.list":
			groupTestEncode(t, w, groupTestList([]client.Group{*groupTestGroup()}, 0, 100, 1))
		case "/tenant/api/groups.info":
			groupTestEncode(t, w, groupTestEnvelope(groupTestGroup()))
		case "/tenant/api/collections.info":
			groupTestEncode(t, w, collectionTestEnvelope(collectionTestCollection()))
		default:
			t.Errorf("unexpected path %s", req.URL.Path)
		}
	}))
	defer server.Close()
	primary := teamTestClient(t, server.URL, teamTestID)
	alias := teamTestClient(t, server.URL, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, err := primary.findGroup(ctx, "Engineering"); err != nil || authCalls.Load() != 1 || objectCalls.Load() != 2 {
		t.Fatalf("group list and info need one team check: %v", err)
	}
	if _, err := alias.findGroup(ctx, "Engineering"); !errors.Is(err, errTeamMismatch) || objectCalls.Load() != 2 {
		t.Fatalf("alias reused primary's team check or ignored OUTLINE_TEAM_ID: %v", err)
	}
	cancel()
	if _, err := primary.readCollection(t.Context(), uuid.MustParse(collectionTestID)); err != nil || authCalls.Load() != 3 || objectCalls.Load() != 3 {
		t.Fatalf("the collection admin check should also verify the team: %v", err)
	}
	changed.Store(true)
	next, stop := context.WithCancel(t.Context())
	defer stop()
	if _, err := primary.readGroup(next, uuid.MustParse(groupTestID)); !errors.Is(err, errTeamMismatch) || objectCalls.Load() != 3 {
		t.Fatalf("a later RPC reached a different workspace: %v", err)
	}
	if _, err := primary.readCollection(t.Context(), uuid.MustParse(collectionTestID)); !errors.Is(err, errTeamMismatch) {
		t.Fatalf("explicit auth.info did not recheck the workspace: %v", err)
	}
	if _, err := primary.readGroup(t.Context(), uuid.MustParse(groupTestID)); !errors.Is(err, errTeamMismatch) || objectCalls.Load() != 3 {
		t.Fatalf("failed recheck left a stale team verification: %v", err)
	}
}

func TestTeamGuardRejectsOperations(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/tenant/api/auth.info" {
			t.Errorf("team mismatch allowed %s", req.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		teamTestAuth(t, w, groupTestOtherID)
	}))
	defer server.Close()
	api := teamTestClient(t, server.URL, teamTestID)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if !errors.Is(err, errTeamMismatch) || errors.Is(err, errNotFound) || !strings.Contains(err.Error(), "expected_team_id") {
			t.Fatalf("expected a team mismatch, got %v", err)
		}
	}
	_, err := api.GroupsCreateWithResponse(ctx, client.GroupsCreateJSONRequestBody{Name: "Blocked"})
	check(err)
	_, err = api.findCollection(ctx, "Engineering")
	check(err)
	_, _, err = api.createCollection(ctx, client.CollectionsCreateJSONRequestBody{Name: "Blocked"})
	check(err)
	_, err = api.readUser(ctx, uuid.MustParse(userTestID))
	check(err)
	check(api.removeGroupMember(ctx, uuid.MustParse(groupTestID), uuid.MustParse(userTestID)))
	check(api.removeCollectionGroup(ctx, uuid.MustParse(collectionTestID), uuid.MustParse(groupTestID)))
	check(api.removeCollectionUser(ctx, uuid.MustParse(collectionTestID), uuid.MustParse(userTestID)))
}

func TestTeamGuardRetainsState(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		status int
		body   string
	}{
		"not found":    {404, `{"ok":false,"status":404,"error":"not_found"}`},
		"forbidden":    {403, `{"message":"` + groupTestKey + `"}`},
		"malformed":    {200, `{`},
		"unsuccessful": {200, `{"ok":false,"data":{"team":{"id":"` + teamTestID + `"}}}`},
		"wrong status": {200, `{"ok":true,"status":404,"data":{"team":{"id":"` + teamTestID + `"}}}`},
		"missing team": {200, `{"ok":true,"data":{}}`},
		"missing ID":   {200, `{"ok":true,"data":{"team":{}}}`},
		"malformed ID": {200, `{"ok":true,"data":{"team":{"id":"` + groupTestKey + `"}}}`},
		"wrong team":   {200, `{"ok":true,"data":{"team":{"id":"` + groupTestOtherID + `"}}}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path != "/tenant/api/auth.info" {
					t.Errorf("unverified workspace received %s", req.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(test.status)
				groupTestWrite(t, w, test.body)
			}))
			defer server.Close()
			api := teamTestClient(t, server.URL, teamTestID)
			group, collection := &groupResource{api: api}, &collectionResource{api: api}
			for r, state := range map[resource.Resource]tfsdk.State{
				group:      tfsdk.State(groupTestPlan(t, group, groupTestModel())),
				collection: tfsdk.State(collectionTestPlan(t, collection, collectionTestModel())),
			} {
				response := resource.ReadResponse{State: state}
				r.Read(t.Context(), resource.ReadRequest{State: state}, &response)
				if !response.Diagnostics.HasError() || !response.State.Raw.Equal(state.Raw) {
					t.Fatalf("%T lost state or suppressed auth.info error", r)
				}
				detail := response.Diagnostics[0].Detail()
				if !strings.Contains(detail, "expected_team_id") || strings.Contains(detail, groupTestKey) {
					t.Fatalf("%T returned an unsafe or unclear diagnostic", r)
				}
			}
		})
	}
}
