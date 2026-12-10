package urlsign

import (
	"errors"
	"strings"
	"testing"
	"time"
)

const feed = "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b"

func TestSignVerify(t *testing.T) {
	old, _ := New("previous-key-0123456789", "")
	s, err := New("current-key-0123456789", "previous-key-0123456789")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	exp := now.Add(TTL)
	tok, _ := s.Token(feed, RT, exp)

	cases := []struct {
		name      string
		rendition string
		token     string
		at        time.Time
		starting  bool
		want      error
	}{
		{"fresh start", RT, tok, now, true, nil},
		{"start after exp", RT, tok, exp.Add(time.Second), true, ErrExpired},
		{"continue after exp", RT, tok, exp.Add(30 * time.Minute), false, nil},
		{"continue past window", RT, tok, exp.Add(SessionWindow + time.Second), false, ErrExpired},
		{"rt token on d60", D60, tok, now, true, ErrSignature},
		{"tampered exp", RT, "1900000000" + tok[strings.Index(tok, "."):], now, true, ErrSignature},
		{"garbage", RT, "abc", now, true, ErrMalformed},
		{"unknown rendition", "hd", tok, now, true, ErrMalformed},
	}
	for _, c := range cases {
		if err := s.Verify(feed, c.rendition, c.token, c.at, c.starting); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
	// Rotation: a token from the previous key still verifies; other feeds do not.
	oldTok, _ := old.Token(feed, D60, exp)
	if err := s.Verify(feed, D60, oldTok, now, true); err != nil {
		t.Fatalf("previous key: %v", err)
	}
	if err := s.Verify("30000000-0000-7000-8000-000000000002", D60, oldTok, now, true); !errors.Is(err, ErrSignature) {
		t.Fatalf("other feed: %v", err)
	}
	p, _ := s.Path(feed, RT, exp, "opus.m3u8")
	if want := "/v1/live/" + feed + "/rt/" + tok + "/opus.m3u8"; p != want {
		t.Fatalf("path %s", p)
	}
	if _, err := New("short", ""); err == nil {
		t.Fatal("short key accepted")
	}
}
