// Package urlsign signs and verifies live stream URLs (contracts/relay.md §4). The API signs;
// the relay origin verifies. Keys rotate: verification accepts the current or previous key.
package urlsign

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Renditions.
const (
	RT  = "rt"
	D60 = "d60"
)

const (
	sigLen = 32
	// TTL is how long a grant can start a session; SessionWindow is how long after exp a started
	// session may keep reloading and fetching media.
	TTL           = 300 * time.Second
	SessionWindow = time.Hour
)

// Errors.
var (
	ErrMalformed = errors.New("urlsign: malformed token")
	ErrSignature = errors.New("urlsign: bad signature")
	ErrExpired   = errors.New("urlsign: expired")
)

// Signer holds the signing keys.
type Signer struct {
	current, previous []byte
}

// New returns a signer. previous may be empty.
func New(current, previous string) (*Signer, error) {
	if len(current) < 16 {
		return nil, errors.New("urlsign: signing key shorter than 16 bytes")
	}
	s := &Signer{current: []byte(current)}
	if previous != "" {
		s.previous = []byte(previous)
	}
	return s, nil
}

func validRendition(r string) bool { return r == RT || r == D60 }

func sig(key []byte, feedID, rendition string, exp int64) string {
	k := hmac.New(sha256.New, key)
	k.Write([]byte("squelch-live/" + rendition))
	m := hmac.New(sha256.New, k.Sum(nil))
	fmt.Fprintf(m, "%s/%s/%d", feedID, rendition, exp)
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))[:sigLen]
}

// Token returns "{exp}.{sig}" for a grant expiring at exp.
func (s *Signer) Token(feedID, rendition string, exp time.Time) (string, error) {
	if !validRendition(rendition) {
		return "", fmt.Errorf("urlsign: unknown rendition %q", rendition)
	}
	e := exp.Unix()
	return strconv.FormatInt(e, 10) + "." + sig(s.current, feedID, rendition, e), nil
}

// Path returns the path of file under a signed stream root:
// /v1/live/{feed_id}/{rendition}/{token}/{file}.
func (s *Signer) Path(feedID, rendition string, exp time.Time, file string) (string, error) {
	tok, err := s.Token(feedID, rendition, exp)
	if err != nil {
		return "", err
	}
	return "/v1/live/" + feedID + "/" + rendition + "/" + tok + "/" + file, nil
}

// Verify checks token for feedID and rendition at now. starting is true for requests that start
// a session (master playlist, media playlist without _HLS_msn): they need now <= exp. Others are
// allowed until exp + SessionWindow.
func (s *Signer) Verify(feedID, rendition, token string, now time.Time, starting bool) error {
	if !validRendition(rendition) {
		return ErrMalformed
	}
	expStr, got, ok := strings.Cut(token, ".")
	if !ok || len(got) != sigLen {
		return ErrMalformed
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || exp <= 0 {
		return ErrMalformed
	}
	match := false
	for _, k := range [][]byte{s.current, s.previous} {
		if k != nil && hmac.Equal([]byte(got), []byte(sig(k, feedID, rendition, exp))) {
			match = true
		}
	}
	if !match {
		return ErrSignature
	}
	limit := time.Unix(exp, 0)
	if !starting {
		limit = limit.Add(SessionWindow)
	}
	if now.After(limit) {
		return ErrExpired
	}
	return nil
}
