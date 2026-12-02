package modules

import (
	"context"
	"slices"
	"testing"
)

func TestUnapprovedManifestPermissionIsRefused(t *testing.T) {
	m := Module{Manifest: Manifest{Permissions: []string{"service:create"}}}
	if m.Has("service:create") {
		t.Fatal("manifest granted service:create without admin approval")
	}
}

type approvalsByName map[string][]string

func (a approvalsByName) GetModuleApproval(_ context.Context, name string) ([]string, error) {
	return a[name], nil
}

func TestEffectiveModulePermissions(t *testing.T) {
	const read, create = "service:read", "service:create"
	for _, tc := range []struct {
		name                       string
		requested, stored, catalog []string
		approved, pending, allowed []string
	}{
		{name: "nothing approved", requested: []string{read}, pending: []string{read}},
		{name: "all approved", requested: []string{read, create}, stored: []string{create, read}, approved: []string{create, read}, allowed: []string{create, read}},
		{name: "manifest adds one", requested: []string{read, create}, stored: []string{read}, approved: []string{read}, pending: []string{create}, allowed: []string{read}},
		{name: "manifest drops one", requested: []string{read}, stored: []string{create, read}, approved: []string{create, read}, allowed: []string{read}},
		{name: "catalog uses the pinned approval", requested: []string{read}, stored: []string{create}, catalog: []string{read}, approved: []string{read}, allowed: []string{read}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := NewRegistry(nil, "secret", approvalsByName{"builder": tc.stored})
			m := Module{Name: "Builder", Manifest: Manifest{Permissions: tc.requested}}
			if tc.catalog != nil {
				m.approval = &catalogApproval{Permissions: tc.catalog}
			}
			r.Pin(m)
			m, ok := r.Get(t.Context(), m.Name)
			if !ok {
				t.Fatal("module was not discovered")
			}
			if !slices.Equal(m.Requested, slices.Sorted(slices.Values(tc.requested))) ||
				!slices.Equal(m.Approved, tc.approved) || !slices.Equal(m.Pending, tc.pending) {
				t.Errorf("requested = %v, approved = %v, pending = %v", m.Requested, m.Approved, m.Pending)
			}
			for _, perm := range []string{read, create} {
				if want := slices.Contains(tc.allowed, perm); m.Has(perm) != want {
					t.Errorf("Has(%q) = %t, want %t", perm, m.Has(perm), want)
				}
			}
		})
	}
}
