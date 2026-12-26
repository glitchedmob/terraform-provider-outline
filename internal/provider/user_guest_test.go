// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"net/http"
	"reflect"
	"testing"

	"github.com/glitchedmob/terraform-provider-outline/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestUserGuestWorkspaceRestrictionsBeforeWrites(t *testing.T) {
	t.Parallel()
	guests := groupTestPointer([]client.PlanFeature{client.Guests})
	for _, tc := range []struct {
		name string
		team *client.Team
		want string
	}{
		{"no team", nil, "cannot verify the guests entitlement"},
		{"missing entitlements", &client.Team{}, "cannot verify the guests entitlement"},
		{"community", &client.Team{Entitlements: groupTestPointer([]client.PlanFeature{}), GuestSignin: groupTestPointer(true)}, "Outline Community"},
		{"missing domains", &client.Team{Entitlements: guests}, "cannot verify workspace domains"},
		{"workspace email", &client.Team{Entitlements: guests, AllowedDomains: groupTestPointer([]string{"other.com", "ExAmPle.COM"})}, "email on a workspace domain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			current := userTestUser()
			current.IsSuspended = groupTestPointer(true)
			r := &userResource{api: userTestClient(t, func(w http.ResponseWriter, req *http.Request) {
				switch req.URL.Path {
				case "/api/auth.info":
					groupTestEncode(t, w, map[string]any{"ok": true, "status": 200, "data": client.Auth{User: userTestOwner(), Team: tc.team}})
				case "/api/users.info":
					groupTestEncode(t, w, userTestEnvelope(current))
				default:
					t.Errorf("unsupported guest role triggered %s", req.URL.Path)
				}
			})}
			plan := userTestModel()
			plan.Role = types.StringValue("guest")
			plan.Suspended = types.BoolValue(true)
			plan.AllowTemporaryActivationForRoleChange = types.BoolValue(true)
			create := userTestCreate(t, r, plan)
			groupTestDiagnostics(t, create.Diagnostics, tc.want)
			if create.State.Raw.IsKnown() && !create.State.Raw.IsNull() {
				t.Fatal("refused invitation claimed a user")
			}
			update := userTestUpdate(t, r, plan, true)
			groupTestDiagnostics(t, update.Diagnostics, tc.want)
			got := userTestStateModel(t, update.State)
			if !got.Suspended.ValueBool() || got.Role.ValueString() != "member" {
				t.Fatalf("guest refusal lost the observed account: %+v", got)
			}
		})
	}
}

func TestUserGuestTransitionProtectsGroupsBeforeActivation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status int
		page   any
		want   string
	}{
		{"member of groups", 200, groupTestList([]client.Group{*groupTestGroup()}, 0, 1, 2), "would remove all group memberships"},
		{"denied", 403, map[string]any{"error": "authorization_error"}, "cannot verify group memberships"},
		{"missing groups", 200, groupTestList(nil, 0, 1, 0), "missing groups"},
		{"missing pagination", 200, map[string]any{"ok": true, "data": map[string]any{"groups": []client.Group{}}}, "malformed pagination"},
		{"incomplete", 200, groupTestList([]client.Group{}, 0, 1, 1), "pagination stopped"},
		{"unsuccessful", 200, map[string]any{"ok": false, "data": map[string]any{"groups": []client.Group{}}}, "groups.list"},
		{"no groups", 200, groupTestList([]client.Group{}, 0, 1, 0), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			current := userTestUser()
			current.IsSuspended = groupTestPointer(true)
			var calls []string
			r := &userResource{api: userTestClient(t, func(w http.ResponseWriter, req *http.Request) {
				calls = append(calls, req.URL.Path)
				switch req.URL.Path {
				case "/api/auth.info":
					groupTestEncode(t, w, userTestGuestAuth())
					return
				case "/api/users.info":
				case "/api/groups.list":
					memberTestBody(t, w, req, map[string]any{"userId": userTestID, "limit": float64(1), "offset": float64(0)})
					w.WriteHeader(tc.status)
					groupTestEncode(t, w, tc.page)
					return
				case "/api/users.activate":
					current.IsSuspended = groupTestPointer(false)
				case "/api/users.update_role":
					memberTestBody(t, w, req, map[string]any{"id": userTestID, "role": "guest"})
					current.Role = groupTestPointer(client.UserRoleGuest)
				case "/api/users.suspend":
					current.IsSuspended = groupTestPointer(true)
				default:
					t.Errorf("unexpected request: %s", req.URL.Path)
				}
				groupTestEncode(t, w, userTestEnvelope(current))
			})}
			plan := userTestModel()
			plan.Role = types.StringValue("guest")
			plan.Suspended = types.BoolValue(true)
			plan.AllowTemporaryActivationForRoleChange = types.BoolValue(true)
			response := userTestUpdate(t, r, plan, true)
			want := []string{"/api/auth.info", "/api/users.info", "/api/groups.list"}
			if tc.want != "" {
				groupTestDiagnostics(t, response.Diagnostics, tc.want)
			} else {
				if response.Diagnostics.HasError() {
					t.Fatal(response.Diagnostics)
				}
				want = append(want, "/api/users.activate", "/api/users.update_role", "/api/users.suspend")
			}
			got := userTestStateModel(t, response.State)
			if !reflect.DeepEqual(calls, want) || !got.Suspended.ValueBool() || got.Role.ValueString() != string(*current.Role) {
				t.Fatalf("guest transition: state=%+v calls=%v want=%v", got, calls, want)
			}
		})
	}
}

func TestUserGuestRejectionAfterActivationRestoresSuspension(t *testing.T) {
	t.Parallel()
	current := userTestUser()
	current.IsSuspended = groupTestPointer(true)
	var mutations []string
	r := &userResource{api: userTestClient(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/auth.info":
			groupTestEncode(t, w, userTestGuestAuth())
			return
		case "/api/users.info":
			groupTestEncode(t, w, userTestEnvelope(current))
			return
		case "/api/groups.list":
			groupTestEncode(t, w, groupTestList([]client.Group{}, 0, 1, 0))
			return
		}
		mutations = append(mutations, req.URL.Path)
		switch req.URL.Path {
		case "/api/users.activate":
			current.IsSuspended = groupTestPointer(false)
		case "/api/users.update_role":
			w.WriteHeader(http.StatusForbidden)
			groupTestWrite(t, w, `{"error":"authorization_error"}`)
			return
		case "/api/users.suspend":
			current.IsSuspended = groupTestPointer(true)
		default:
			t.Errorf("unexpected request: %s", req.URL.Path)
		}
		groupTestEncode(t, w, userTestEnvelope(current))
	})}
	plan := userTestModel()
	plan.Role = types.StringValue("guest")
	response := userTestUpdate(t, r, plan, true)
	groupTestDiagnostics(t, response.Diagnostics, "HTTP 403")
	groupTestDiagnostics(t, response.Diagnostics, "attempted to restore suspension")
	got := userTestStateModel(t, response.State)
	if !got.Suspended.ValueBool() || got.Role.ValueString() != "member" || !reflect.DeepEqual(mutations, []string{"/api/users.activate", "/api/users.update_role", "/api/users.suspend"}) {
		t.Fatalf("guest rejection left the user active with a higher role: state=%+v mutations=%v", got, mutations)
	}
}

func TestUserExistingGuestCanBeSuspendedWithoutEntitlement(t *testing.T) {
	t.Parallel()
	current := userTestUser()
	current.Role = groupTestPointer(client.UserRoleGuest)
	r := &userResource{api: userTestAdminClient(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/users.info":
		case "/api/users.suspend":
			current.IsSuspended = groupTestPointer(true)
		default:
			t.Errorf("unexpected request: %s", req.URL.Path)
		}
		groupTestEncode(t, w, userTestEnvelope(current))
	})}
	plan := userTestModel()
	plan.Role = types.StringValue("guest")
	plan.Suspended = types.BoolValue(true)
	response := userTestUpdate(t, r, plan, true)
	if response.Diagnostics.HasError() || !*current.IsSuspended {
		t.Fatalf("existing guest could not be suspended: %v", response.Diagnostics)
	}
}
