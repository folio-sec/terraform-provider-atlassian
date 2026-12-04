package space

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type fakeRoleAssignmentsService struct {
	current         map[Principal]string
	permissions     []PermissionAssignment
	permissionReads int
	reads           int
	actions         []string
	ignored         map[Principal]bool
	failOn          map[string]error
	applyThenFail   map[string]error
	readErrOn       map[int]error
	permissionErr   error
	duplicateRow    bool
}

func (f *fakeRoleAssignmentsService) GetSpaceRoleAssignments(context.Context, string, *Principal) ([]SpaceRoleAssignment, error) {
	f.reads++
	if err := f.readErrOn[f.reads]; err != nil {
		return nil, err
	}
	var rows []SpaceRoleAssignment
	for _, principal := range sortedPrincipals(f.current) {
		rows = append(rows, SpaceRoleAssignment{Principal: principal, RoleID: f.current[principal]})
	}
	if f.duplicateRow && len(rows) > 0 {
		rows = append(rows, SpaceRoleAssignment{Principal: rows[0].Principal, RoleID: "other-role"})
	}
	return rows, nil
}

func (f *fakeRoleAssignmentsService) GetSpacePermissionsAssignments(context.Context, string) ([]PermissionAssignment, error) {
	f.permissionReads++
	return f.permissions, f.permissionErr
}

func (f *fakeRoleAssignmentsService) SetSpaceRoleAssignment(_ context.Context, _ string, principal Principal, roleID *string) error {
	action := "remove " + principal.ID
	if roleID != nil {
		action = "set " + principal.ID + "=" + *roleID
	}
	f.actions = append(f.actions, action)
	if err := f.failOn[action]; err != nil {
		return err
	}
	if f.ignored[principal] {
		return nil
	}
	if roleID == nil {
		delete(f.current, principal)
	} else {
		f.current[principal] = *roleID
	}
	return f.applyThenFail[action]
}

func roles(t *testing.T, rows []SpaceRoleAssignment) map[Principal]string {
	t.Helper()
	result, err := assignmentMap(rows)
	if err != nil {
		t.Fatalf("assignmentMap() error = %v", err)
	}
	return result
}

var (
	ownerPrincipal  = Principal{Type: "USER", ID: "owner"}
	otherPrincipal  = Principal{Type: "USER", ID: "other"}
	licensedUsers   = Principal{Type: "ACCESS_CLASS", ID: "all-licensed-users"}
	productAdmins   = Principal{Type: "ACCESS_CLASS", ID: "all-product-admins"}
	newcomer        = Principal{Type: "USER", ID: "newcomer"}
	definiteRefusal = &confluence.HTTPError{StatusCode: http.StatusBadRequest}
)

func TestRoleAssignmentsReconcileChangesBeforeRemovals(t *testing.T) {
	t.Parallel()
	fake := &fakeRoleAssignmentsService{current: map[Principal]string{
		ownerPrincipal: "admin", otherPrincipal: "admin", licensedUsers: "collaborator", productAdmins: "admin",
	}}
	resource := &roleAssignmentsResource{client: fake}
	desired := map[Principal]string{ownerPrincipal: "editor", productAdmins: "admin"}

	observed, sent, err := resource.reconcile(context.Background(), "1", desired)
	if err != nil || !sent {
		t.Fatalf("reconcile() sent=%v err=%v, want sent and no error", sent, err)
	}
	wantActions := []string{"set owner=editor", "remove other", "remove all-licensed-users"}
	if !reflect.DeepEqual(fake.actions, wantActions) {
		t.Errorf("actions = %v, want %v", fake.actions, wantActions)
	}
	if !reflect.DeepEqual(roles(t, observed), desired) {
		t.Errorf("observed = %v, want %v", roles(t, observed), desired)
	}
	if fake.permissionReads != 0 {
		t.Errorf("permission reads = %d, want 0 when no user or group is added", fake.permissionReads)
	}
}

func TestRoleAssignmentsReconcileNoChangeSendsNothing(t *testing.T) {
	t.Parallel()
	fake := &fakeRoleAssignmentsService{current: map[Principal]string{ownerPrincipal: "editor", productAdmins: "admin"}}
	resource := &roleAssignmentsResource{client: fake}

	_, sent, err := resource.reconcile(context.Background(), "1", map[Principal]string{ownerPrincipal: "editor", productAdmins: "admin"})
	if err != nil || sent || len(fake.actions) != 0 {
		t.Fatalf("reconcile() sent=%v err=%v actions=%v, want nothing sent", sent, err, fake.actions)
	}
}

func TestRoleAssignmentsReconcileRefusesCustomAccess(t *testing.T) {
	t.Parallel()
	fake := &fakeRoleAssignmentsService{
		current: map[Principal]string{ownerPrincipal: "admin"},
		permissions: []PermissionAssignment{{
			ID: "9", Principal: Principal{Type: "user", ID: newcomer.ID}, Operation: PermissionOperation{Key: "read", TargetType: "space"},
		}},
	}
	resource := &roleAssignmentsResource{client: fake}

	_, sent, err := resource.reconcile(context.Background(), "1", map[Principal]string{ownerPrincipal: "admin", newcomer: "viewer"})
	if err == nil || sent || len(fake.actions) != 0 {
		t.Fatalf("reconcile() sent=%v err=%v actions=%v, want a refusal before any request", sent, err, fake.actions)
	}
	if !strings.Contains(err.Error(), "Custom access") {
		t.Errorf("error = %v, want it to name Custom access", err)
	}
}

func TestRoleAssignmentsReconcileAccessClassSkipsPermissionRead(t *testing.T) {
	t.Parallel()
	fake := &fakeRoleAssignmentsService{current: map[Principal]string{ownerPrincipal: "admin"}}
	resource := &roleAssignmentsResource{client: fake}

	if _, _, err := resource.reconcile(context.Background(), "1", map[Principal]string{ownerPrincipal: "admin", productAdmins: "admin"}); err != nil {
		t.Fatalf("reconcile() error = %v", err)
	}
	if fake.permissionReads != 0 {
		t.Errorf("permission reads = %d, want 0 for an access class", fake.permissionReads)
	}
}

func TestRoleAssignmentsReconcileDefiniteRefusalIsNotSent(t *testing.T) {
	t.Parallel()
	fake := &fakeRoleAssignmentsService{
		current: map[Principal]string{ownerPrincipal: "admin", otherPrincipal: "admin"},
		failOn:  map[string]error{"set owner=editor": definiteRefusal},
	}
	resource := &roleAssignmentsResource{client: fake}

	observed, sent, err := resource.reconcile(context.Background(), "1", map[Principal]string{ownerPrincipal: "editor"})
	if err == nil || sent || observed != nil {
		t.Fatalf("reconcile() observed=%v sent=%v err=%v, want an unsent error", observed, sent, err)
	}
	if want := []string{"set owner=editor"}; !reflect.DeepEqual(fake.actions, want) {
		t.Errorf("actions = %v, want %v: removals must not run after a failed change", fake.actions, want)
	}
}

func TestRoleAssignmentsReconcileFailureAfterChangeReportsObserved(t *testing.T) {
	t.Parallel()
	fake := &fakeRoleAssignmentsService{
		current: map[Principal]string{ownerPrincipal: "admin", otherPrincipal: "admin"},
		failOn:  map[string]error{"remove other": definiteRefusal},
	}
	resource := &roleAssignmentsResource{client: fake}

	observed, sent, err := resource.reconcile(context.Background(), "1", map[Principal]string{ownerPrincipal: "editor"})
	if err == nil || !sent {
		t.Fatalf("reconcile() sent=%v err=%v, want a sent error", sent, err)
	}
	want := map[Principal]string{ownerPrincipal: "editor", otherPrincipal: "admin"}
	if !reflect.DeepEqual(roles(t, observed), want) {
		t.Errorf("observed = %v, want %v", roles(t, observed), want)
	}
}

func TestRoleAssignmentsReconcileAmbiguousFailureContinuesAndReadsBack(t *testing.T) {
	t.Parallel()
	fake := &fakeRoleAssignmentsService{
		current: map[Principal]string{ownerPrincipal: "admin", otherPrincipal: "admin"},
		failOn:  map[string]error{"set owner=editor": errors.New("connection reset")},
	}
	resource := &roleAssignmentsResource{client: fake}

	observed, sent, err := resource.reconcile(context.Background(), "1", map[Principal]string{ownerPrincipal: "editor"})
	if err == nil || !sent || observed == nil {
		t.Fatalf("reconcile() observed=%v sent=%v err=%v, want a read-back after an ambiguous failure", observed, sent, err)
	}
	if want := []string{"set owner=editor", "remove other"}; !reflect.DeepEqual(fake.actions, want) {
		t.Errorf("actions = %v, want %v: an ambiguous failure must not stop the remaining requests", fake.actions, want)
	}
}

func TestRoleAssignmentsReconcileAmbiguousFailureThatAppliedSucceeds(t *testing.T) {
	t.Parallel()
	fake := &fakeRoleAssignmentsService{
		current:       map[Principal]string{ownerPrincipal: "admin"},
		applyThenFail: map[string]error{"set owner=editor": &confluence.HTTPError{StatusCode: http.StatusBadGateway}},
	}
	resource := &roleAssignmentsResource{client: fake}

	observed, sent, err := resource.reconcile(context.Background(), "1", map[Principal]string{ownerPrincipal: "editor"})
	if err != nil || !sent {
		t.Fatalf("reconcile() sent=%v err=%v, want success once the read confirms the change", sent, err)
	}
	if want := map[Principal]string{ownerPrincipal: "editor"}; !reflect.DeepEqual(roles(t, observed), want) {
		t.Errorf("observed = %v, want %v", roles(t, observed), want)
	}
}

func TestRoleAssignmentsReconcileFailedReadBackReportsPriorSet(t *testing.T) {
	t.Parallel()
	fake := &fakeRoleAssignmentsService{
		current:   map[Principal]string{ownerPrincipal: "admin", otherPrincipal: "admin"},
		readErrOn: map[int]error{2: errors.New("connection reset")},
	}
	resource := &roleAssignmentsResource{client: fake}

	observed, sent, err := resource.reconcile(context.Background(), "1", map[Principal]string{ownerPrincipal: "editor"})
	if err == nil || !sent {
		t.Fatalf("reconcile() sent=%v err=%v, want a sent error", sent, err)
	}
	want := map[Principal]string{ownerPrincipal: "admin", otherPrincipal: "admin"}
	if !reflect.DeepEqual(roles(t, observed), want) {
		t.Errorf("observed = %v, want the set read before the requests %v", roles(t, observed), want)
	}
}

func TestRoleAssignmentsReconcileReadFailuresSendNothing(t *testing.T) {
	t.Parallel()
	for name, fake := range map[string]*fakeRoleAssignmentsService{
		"role read":       {current: map[Principal]string{ownerPrincipal: "admin"}, readErrOn: map[int]error{1: errors.New("boom")}},
		"permission read": {current: map[Principal]string{ownerPrincipal: "admin"}, permissionErr: errors.New("boom")},
		"duplicate rows":  {current: map[Principal]string{ownerPrincipal: "admin"}, duplicateRow: true},
	} {
		resource := &roleAssignmentsResource{client: fake}
		_, sent, err := resource.reconcile(context.Background(), "1", map[Principal]string{ownerPrincipal: "admin", newcomer: "viewer"})
		if err == nil || sent || len(fake.actions) != 0 {
			t.Errorf("%s: reconcile() sent=%v err=%v actions=%v, want an unsent error", name, sent, err, fake.actions)
		}
	}
}

func TestRoleAssignmentsReconcileDetectsIgnoredRemoval(t *testing.T) {
	t.Parallel()
	fake := &fakeRoleAssignmentsService{
		current: map[Principal]string{ownerPrincipal: "admin", licensedUsers: "collaborator"},
		ignored: map[Principal]bool{licensedUsers: true},
	}
	resource := &roleAssignmentsResource{client: fake}

	observed, sent, err := resource.reconcile(context.Background(), "1", map[Principal]string{ownerPrincipal: "admin"})
	if err == nil || !sent || observed == nil {
		t.Fatalf("reconcile() observed=%v sent=%v err=%v, want a verification error", observed, sent, err)
	}
	if !strings.Contains(err.Error(), "ACCESS_CLASS all-licensed-users is still assigned collaborator") {
		t.Errorf("error = %v, want it to name the remaining assignment", err)
	}
}

func TestDesiredAssignmentsRejectsDuplicatePrincipal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	element := func(principalID, roleID string) attr.Value {
		principal, _ := principalValue(ctx, Principal{Type: "USER", ID: principalID})
		value, _ := types.ObjectValue(roleAssignmentAttributeTypes(), map[string]attr.Value{"principal": principal, "role_id": types.StringValue(roleID)})
		return value
	}
	set, diags := types.SetValue(types.ObjectType{AttrTypes: roleAssignmentAttributeTypes()}, []attr.Value{element("owner", "admin"), element("owner", "editor")})
	if diags.HasError() {
		t.Fatalf("SetValue() = %v", diags)
	}
	_, diags = desiredAssignments(ctx, set, false)
	if !diags.HasError() || !strings.Contains(diags.Errors()[0].Summary(), "Duplicate principal") {
		t.Fatalf("desiredAssignments() diags = %v, want a duplicate principal error", diags)
	}
}
