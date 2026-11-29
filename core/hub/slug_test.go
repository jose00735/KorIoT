package hub

import "testing"

func TestSlugAccents(t *testing.T) {
	for in, want := range map[string]string{"Lámpara": "lampara", "Baño principal": "bano-principal", "Desk lamp": "desk-lamp"} {
		if got := Slug(in); got != want {
			t.Fatalf("%s = %s", in, got)
		}
	}
}
