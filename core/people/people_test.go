package people

import (
	"testing"

	"github.com/jose00735/koriot/core/grants"
)

// A phone's live stream starts with the permissions of that moment; Fresh
// must see the ones the owner saves afterwards, and a signed-out phone.
func TestFreshSeesNewPermissions(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	in, err := s.NewInvite("", "Jose Test", "member")
	if err != nil {
		t.Fatal(err)
	}
	p, ph, err := s.Join(in.Code, "Xiaomi", "")
	if err != nil {
		t.Fatal(err)
	}
	w, ok := s.ByToken(ph.Token)
	if !ok || len(w.Person.Grants) != 0 {
		t.Fatalf("joined with grants: %+v", w.Person)
	}
	gs := []grants.Grant{{Devices: []string{"motonena", "casayo-cuarto-a-y-b"}, Allow: []string{"switch.*"}}}
	if _, err := s.Update(p.ID, nil, nil, &gs); err != nil {
		t.Fatal(err)
	}
	if len(w.Person.Grants) != 0 {
		t.Fatal("the old copy changed: the test means nothing")
	}
	f, ok := s.Fresh(w)
	if !ok || len(f.Person.Grants) != 1 || len(f.Person.Grants[0].Devices) != 2 {
		t.Fatalf("fresh permissions: %+v %v", f.Person, ok)
	}
	if err := s.EndSessions(p.ID, ph.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Fresh(w); ok {
		t.Fatal("a signed-out phone still streams")
	}
}
