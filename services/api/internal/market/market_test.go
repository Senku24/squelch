package market

import "testing"

func TestResolve(t *testing.T) {
	cases := []struct{ storefront, ip, want string }{
		{"US", "", US}, {"usa", "GB", US}, {"GB", "US", UK}, {"GBR", "", UK}, {"IND", "", IN},
		{"CA", "", CA}, {"FR", "GB", UK}, {"FR", "DE", US}, {"", "IN", IN}, {"", "", US},
	}
	for _, c := range cases {
		if got := Resolve(c.storefront, c.ip); got != c.want {
			t.Errorf("Resolve(%q, %q) = %s, want %s", c.storefront, c.ip, got, c.want)
		}
	}
	if !LocalAudio(US) || !LocalAudio(CA) || LocalAudio(UK) || LocalAudio(IN) {
		t.Fatal("local audio is USA and Canada only")
	}
	if Notice(US) != "" || Notice(UK) == "" || Notice(IN) == "" {
		t.Fatal("notice is shown for UK and India only")
	}
}
