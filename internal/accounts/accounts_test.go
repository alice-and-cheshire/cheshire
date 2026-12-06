package accounts

import "testing"

func TestRoleValid(t *testing.T) {
	for r, want := range map[Role]bool{RoleAdmin: true, RoleMember: true, "": false, "root": false} {
		if r.Valid() != want {
			t.Errorf("%q: %v", r, !want)
		}
	}
}
