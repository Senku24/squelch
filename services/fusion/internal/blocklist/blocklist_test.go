package blocklist

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/squelch/squelch/services/fusion/internal/store"
)

func TestListBlocksByIcaoAndRegistration(t *testing.T) {
	var l List
	reg := "n617xy "
	if l.Loaded() || l.Blocked("a81c3e", &reg) {
		t.Fatal("empty list blocked something")
	}
	added := l.Replace(map[string]bool{"a81c3e": true}, map[string]bool{"N617XY": true})
	if !slices.Equal(added, []string{"a81c3e"}) {
		t.Fatalf("added %v", added)
	}
	if !l.Blocked("A81C3E", nil) || !l.Blocked("abcdef", &reg) || l.Blocked("abcdef", nil) {
		t.Fatal("block checks wrong")
	}
	added = l.Replace(map[string]bool{"a81c3e": true, "a00001": true}, nil)
	if !slices.Equal(added, []string{"a00001"}) || l.Len() != 2 {
		t.Fatalf("second replace added %v, len %d", added, l.Len())
	}
	if l.Blocked("abcdef", &reg) {
		t.Fatal("removed registration still blocked")
	}
}

func TestParseLADD(t *testing.T) {
	in := "\xef\xbb\xbfN_NUMBER,MODE_S_CODE_HEX,NAME\n" +
		"617XY,A81C3E,ignored\n" +
		"N12345,,\n" +
		",a00001,\n" +
		"617XY,A81C3E,duplicate\n" +
		"bad reg!,zzzzzz,\n"
	got, invalid, err := ParseLADD(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	want := []store.LADDEntry{{Icao24: "a81c3e", Registration: "N617XY"}, {Registration: "N12345"}, {Icao24: "a00001"}}
	if !slices.Equal(got, want) || invalid != 1 {
		t.Fatalf("got %+v invalid %d", got, invalid)
	}
	if _, _, err := ParseLADD(strings.NewReader("name,owner\nx,y\n")); err == nil {
		t.Fatal("file without usable columns accepted")
	}
}

func TestFetchURLAndNextRun(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("icao24\na81c3e\n"))
	}))
	defer srv.Close()
	rc, err := Fetch(context.Background(), srv.URL+"/ladd.csv")
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := ParseLADD(rc)
	_ = rc.Close()
	if err != nil || len(got) != 1 {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := Fetch(context.Background(), srv.URL+"/missing"); err == nil {
		t.Fatal("404 accepted")
	}
	now := time.Date(2026, 12, 11, 3, 30, 0, 0, time.UTC)
	if n := NextRun(now, 3, 30); !n.Equal(now.Add(24 * time.Hour)) {
		t.Fatalf("at the run time: %v", n)
	}
	if n := NextRun(now.Add(-time.Minute), 3, 30); !n.Equal(now) {
		t.Fatalf("a minute before: %v", n)
	}
}
