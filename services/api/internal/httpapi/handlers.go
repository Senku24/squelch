package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/packages/edgekit/urlsign"
	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/market"
	"github.com/squelch/squelch/services/api/internal/problem"
	"github.com/squelch/squelch/services/api/internal/store"
	"github.com/squelch/squelch/services/api/internal/telemetry"
)

func ptr[T any](v T) *T { return &v }

// ---- session

// PostSession creates a device session, signs in with Apple/Google, or refreshes.
func (s *Server) PostSession(w http.ResponseWriter, r *http.Request) {
	var body contracts.PostSessionJSONRequestBody
	if err := decode(r, &body); err != nil {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "body must be JSON")
		return
	}
	if len(body.DeviceId) < 8 || len(body.DeviceId) > 200 || strings.TrimSpace(body.Storefront) == "" {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "device_id (8-200 chars) and storefront are required")
		return
	}
	ctx := r.Context()
	mkt := market.Resolve(body.Storefront, r.Header.Get(s.d.CountryHeader))
	var (
		u       store.User
		refresh string
		err     error
		kind    = "device"
	)
	if body.RefreshToken != nil && *body.RefreshToken != "" {
		kind = "refresh"
		var userID string
		userID, refresh, err = s.d.Store.RotateRefresh(ctx, *body.RefreshToken, s.d.RefreshTTL)
		switch {
		case errors.Is(err, store.ErrTokenReused), errors.Is(err, store.ErrTokenInvalid):
			problem.Write(w, http.StatusUnauthorized, problem.Unauthorized, "refresh token invalid; start a new session")
			return
		case err != nil:
			s.internalError(w, r, err)
			return
		}
		if u, err = s.d.Store.User(ctx, userID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				problem.Write(w, http.StatusUnauthorized, problem.Unauthorized, "account deleted")
				return
			}
			s.internalError(w, r, err)
			return
		}
		if s.d.Reconcile != nil { // app foreground: catch up with the store (docs/BACKEND.md §4)
			go func(id string) {
				c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if err := s.d.Reconcile(c, id); err != nil {
					s.d.Log.Warn("reconcile on refresh failed", "err", err)
				}
			}(u.ID)
		}
	} else {
		if u, err = s.d.Store.DeviceUser(ctx, body.DeviceId, mkt); err != nil {
			s.internalError(w, r, err)
			return
		}
		if body.AccountToken != nil && *body.AccountToken != "" {
			kind = "account"
			id, err := s.d.Identity.Verify(ctx, *body.AccountToken)
			if err != nil {
				problem.Write(w, http.StatusUnauthorized, problem.Unauthorized, "sign-in token rejected")
				return
			}
			if u, err = s.d.Store.AccountUser(ctx, u, id.Subject, id.Email); err != nil {
				s.internalError(w, r, err)
				return
			}
		}
	}
	if body.RevenuecatAppUserId != nil {
		if err := s.d.Store.SetRevenueCatID(ctx, u.ID, *body.RevenuecatAppUserId); err != nil {
			s.d.Log.Warn("revenuecat id not recorded", "err", err)
		}
	}
	tier, err := s.d.Store.TierFor(ctx, u.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	claims := auth.Claims{Tier: "free", Product: tier.Product, Market: u.Market, Edition: mkt}
	if tier.Premium {
		claims.Tier = "premium"
	}
	if u.HomeFeedID != nil {
		claims.HomeFeedID = *u.HomeFeedID
	}
	access, err := s.d.Tokens.Mint(u.ID, claims)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if refresh == "" {
		if refresh, err = s.d.Store.NewRefresh(ctx, u.ID, s.d.RefreshTTL); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	telemetry.Sessions.WithLabelValues(kind).Inc()
	var out contracts.Session
	out.AccessToken, out.RefreshToken, out.ExpiresIn = access, refresh, int(s.d.Tokens.TTL().Seconds())
	uid := uuid.MustParse(u.ID)
	out.User.Id = &uid
	out.User.Tier = ptr(contracts.Tier(claims.Tier))
	out.User.Market = ptr(contracts.Market(u.Market))
	out.User.Edition = ptr(contracts.Market(mkt))
	if tier.Product != "" {
		out.User.Product = ptr(contracts.SessionUserProduct(tier.Product))
	}
	out.User.TrialEndsAt = tier.TrialEndsAt
	if u.HomeFeedID != nil {
		h := uuid.MustParse(*u.HomeFeedID)
		out.User.HomeFeedId = &h
	}
	writeJSON(w, http.StatusOK, out)
}

// ---- config

// GetConfig returns edition, tier limits, paywall copy and flags.
func (s *Server) GetConfig(w http.ResponseWriter, r *http.Request) {
	c := auth.FromContext(r.Context())
	flags, err := s.d.Store.Flags(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	var out contracts.Config
	out.Edition = ptr(contracts.Market(c.Edition))
	out.LocalAudioAvailable = ptr(market.LocalAudio(c.Edition))
	if n := market.Notice(c.Edition); n != "" {
		out.Notice = &n
	}
	out.FreeDelaySeconds, out.FreeReplaysPerDay, out.FollowFreeSeconds = ptr(FreeDelaySeconds), ptr(FreeReplaysPerDay), ptr(FollowFreeSeconds)
	out.Paywall = &struct {
		Headline           *string `json:"headline,omitempty"`
		OfferingId         *string `json:"offering_id,omitempty"`
		PreselectedProduct *string `json:"preselected_product,omitempty"`
	}{Headline: ptr("Hear it live, not a minute late"), OfferingId: ptr("default"), PreselectedProduct: ptr("annual")}
	out.Flags = &flags
	writeJSON(w, http.StatusOK, out)
}

// ---- feeds

func toFeed(f store.Feed) contracts.Feed {
	id := uuid.MustParse(f.ID)
	fid := uuid.MustParse(f.FacilityID)
	out := contracts.Feed{
		Id: id, Label: f.Label, Kind: contracts.FeedKind(f.Kind), Status: contracts.FeedStatus(f.State),
		FrequencyMhz: fmt.Sprintf("%d.%03d", f.FrequencyKHz/1000, f.FrequencyKHz%1000),
		AirportIcao:  f.AirportICAO,
		Facility:     &contracts.Facility{Id: &fid, Ident: &f.FacilityIdent, Name: &f.FacilityName, Kind: ptr(contracts.FacilityKind(f.FacilityKind))},
	}
	if f.DistanceKm != nil {
		d := float32(*f.DistanceKm)
		out.DistanceKm = &d
	}
	return out
}

// GetFeeds lists live feeds near a point, at an airport, or at the user's home airport.
func (s *Server) GetFeeds(w http.ResponseWriter, r *http.Request, params contracts.GetFeedsParams) {
	q := store.FeedQuery{Limit: 20}
	if params.Limit != nil {
		if *params.Limit < 1 || *params.Limit > 100 {
			problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "limit must be 1-100")
			return
		}
		q.Limit = *params.Limit
	}
	if params.Near != nil {
		lat, lon, ok := parseLatLon(*params.Near)
		if !ok {
			problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "near must be \"lat,lon\"")
			return
		}
		q.Near = &[2]float64{lat, lon}
	}
	if params.Airport != nil {
		q.Airport = strings.TrimSpace(*params.Airport)
	}
	if params.Pinned != nil && *params.Pinned {
		u, err := s.d.Store.User(r.Context(), auth.FromContext(r.Context()).UserID())
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			s.internalError(w, r, err)
			return
		}
		if u.HomeFeedID == nil {
			writeJSON(w, http.StatusOK, map[string]any{"feeds": []contracts.Feed{}})
			return
		}
		q.AirportOf = *u.HomeFeedID
	}
	feeds, err := s.d.Store.ListFeeds(r.Context(), q)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]contracts.Feed, 0, len(feeds))
	for _, f := range feeds {
		out = append(out, toFeed(f))
	}
	writeJSON(w, http.StatusOK, map[string]any{"feeds": out})
}

func parseLatLon(s string) (float64, float64, bool) {
	a, b, ok := strings.Cut(s, ",")
	if !ok {
		return 0, 0, false
	}
	lat, err1 := strconv.ParseFloat(strings.TrimSpace(a), 64)
	lon, err2 := strconv.ParseFloat(strings.TrimSpace(b), 64)
	return lat, lon, err1 == nil && err2 == nil && lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180
}

// liveFeed loads a feed visible to clients: legal_status live. Pending (Canada before sign-off)
// is not found; disabled (kill switch) is 403 feed_disabled.
func (s *Server) liveFeed(w http.ResponseWriter, r *http.Request, id string) (store.Feed, bool) {
	f, err := s.d.Store.Feed(r.Context(), id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		problem.Write(w, http.StatusNotFound, problem.NotFound, "no such feed")
		return f, false
	case err != nil:
		s.internalError(w, r, err)
		return f, false
	case f.LegalStatus == "disabled":
		problem.Write(w, http.StatusForbidden, problem.FeedDisabled, "this feed has been taken off air")
		return f, false
	case f.LegalStatus != "live":
		problem.Write(w, http.StatusNotFound, problem.NotFound, "no such feed")
		return f, false
	}
	return f, true
}

// GetFeedsFeedId returns one live feed. A disabled feed is hidden (404), like a pending one;
// only the stream endpoint explains a kill switch with 403 feed_disabled.
func (s *Server) GetFeedsFeedId(w http.ResponseWriter, r *http.Request, feedID contracts.FeedId) {
	f, err := s.d.Store.Feed(r.Context(), feedID.String())
	switch {
	case errors.Is(err, store.ErrNotFound) || (err == nil && f.LegalStatus != "live"):
		problem.Write(w, http.StatusNotFound, problem.NotFound, "no such feed")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toFeed(f))
}

// GetFeedsFeedIdStream issues a signed LL-HLS URL. Tier and home feed are re-read from the
// database (never trusted from the token) so a lapsed entitlement cannot mint rt URLs.
func (s *Server) GetFeedsFeedIdStream(w http.ResponseWriter, r *http.Request, feedID contracts.FeedId) {
	f, ok := s.liveFeed(w, r, feedID.String())
	if !ok {
		return
	}
	if f.State == "offline" {
		problem.New(http.StatusServiceUnavailable, problem.FeedOffline, "this feed is off air right now").WithRetryAfter(15 * time.Second).Write(w)
		return
	}
	ctx := r.Context()
	userID := auth.FromContext(ctx).UserID()
	u, err := s.d.Store.User(ctx, userID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			problem.Write(w, http.StatusUnauthorized, problem.Unauthorized, "account deleted")
			return
		}
		s.internalError(w, r, err)
		return
	}
	tier, err := s.d.Store.TierFor(ctx, userID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	rendition := Rendition(tier, u.HomeFeedID, f.ID)
	exp := s.d.Now().Add(urlsign.TTL).Truncate(time.Second)
	master, err := s.d.Signer.Path(f.ID, rendition, exp, "master.m3u8")
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	fallback := strings.TrimSuffix(master, "master.m3u8") + "aac.m3u8"
	g := contracts.StreamGrant{Url: s.d.RelayURL + master, Rendition: contracts.StreamGrantRendition(rendition), ExpiresAt: exp.UTC(),
		FallbackUrl: ptr(s.d.RelayURL + fallback)}
	delay := 0
	if rendition == urlsign.D60 {
		delay = FreeDelaySeconds
	}
	g.DelaySeconds = &delay
	telemetry.StreamGrants.WithLabelValues(rendition).Inc()
	writeJSON(w, http.StatusOK, g)
}

// PutMeHomeFeed sets the home airport feed (changeable once per 7 days).
func (s *Server) PutMeHomeFeed(w http.ResponseWriter, r *http.Request) {
	var body contracts.PutMeHomeFeedJSONBody
	if err := decode(r, &body); err != nil || body.FeedId == uuid.Nil {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "feed_id is required")
		return
	}
	err := s.d.Store.SetHomeFeed(r.Context(), auth.FromContext(r.Context()).UserID(), body.FeedId.String(), HomeFeedInterval)
	switch {
	case errors.Is(err, store.ErrNotFound):
		problem.Write(w, http.StatusNotFound, problem.NotFound, "no such live feed")
	case errors.Is(err, store.ErrLocked):
		problem.Write(w, http.StatusConflict, problem.HomeFeedLocked, "your home airport can change once every 7 days")
	case err != nil:
		s.internalError(w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// ---- history

// GetFeedsFeedIdHistory returns transmissions in [from, to) with transcripts, attributions and
// signed audio URLs. Free: last 24 h, 3 per day, nothing newer than the 60 s delay.
// Monthly/flight pass: 24 h. Annual: 30 days.
func (s *Server) GetFeedsFeedIdHistory(w http.ResponseWriter, r *http.Request, feedID contracts.FeedId, params contracts.GetFeedsFeedIdHistoryParams) {
	f, ok := s.liveFeed(w, r, feedID.String())
	if !ok {
		return
	}
	now := s.d.Now()
	from, to := params.From, params.To
	if !to.After(from) || to.Sub(from) > MaxHistorySpan {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "to must be after from, at most 60 minutes later")
		return
	}
	ctx := r.Context()
	userID := auth.FromContext(ctx).UserID()
	tier, err := s.d.Store.TierFor(ctx, userID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if from.Before(now.Add(-ReplayWindow(tier))) {
		telemetry.Replays.WithLabelValues("tier_window").Inc()
		problem.New(http.StatusPaymentRequired, problem.TierWindow, "this replay is older than your plan keeps").WithUpgrade(WindowUpgrade(tier)).Write(w)
		return
	}
	var left *int
	if !tier.Premium {
		if lim := now.Add(-FreeDelaySeconds * time.Second); to.After(lim) {
			to = lim // free listening is 60 s behind; history never runs ahead of it
		}
		n, ok, err := s.d.Store.UseReplay(ctx, userID, now.UTC(), FreeReplaysPerDay)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if !ok {
			telemetry.Replays.WithLabelValues("replay_quota").Inc()
			problem.New(http.StatusPaymentRequired, problem.ReplayQuota, "free replays reset at midnight UTC").WithUpgrade(QuotaUpgrade).Write(w)
			return
		}
		left = &n
	}
	var txs []store.Transmission
	if to.After(from) {
		if txs, err = s.d.Store.History(ctx, f.ID, from, to, historyLimit); err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	out := make([]contracts.Transmission, 0, len(txs))
	for _, t := range txs {
		out = append(out, s.toTransmission(ctx, t))
	}
	telemetry.Replays.WithLabelValues("ok").Inc()
	writeJSON(w, http.StatusOK, map[string]any{"transmissions": out, "replays_left_today": left})
}

func (s *Server) toTransmission(ctx context.Context, t store.Transmission) contracts.Transmission {
	out := contracts.Transmission{Id: t.ID, FeedId: uuid.MustParse(t.FeedID), StartTs: t.StartTs.UTC(), EndTs: t.EndTs}
	if t.AudioURI != nil {
		if u := s.audioURL(ctx, *t.AudioURI); u != "" {
			out.AudioUrl = &u
		}
	}
	if t.HasTranscript {
		words := make([]contracts.Word, len(t.Words))
		for i, w := range t.Words {
			words[i] = contracts.Word{W: ptr(w.W), T0Ms: ptr(w.T0Ms), T1Ms: ptr(w.T1Ms), Conf: ptr(w.Conf)}
		}
		role := contracts.TransmissionTranscriptSpeakerRole(t.SpeakerRole)
		out.Transcript = &struct {
			Callsigns    *[]string                                    `json:"callsigns,omitempty"`
			ModelVersion *string                                      `json:"model_version,omitempty"`
			SpeakerRole  *contracts.TransmissionTranscriptSpeakerRole `json:"speaker_role,omitempty"`
			Text         *string                                      `json:"text,omitempty"`
			Words        *[]contracts.Word                            `json:"words,omitempty"`
		}{Callsigns: &t.Callsigns, ModelVersion: &t.ModelVersion, SpeakerRole: &role, Text: &t.Text, Words: &words}
	}
	if t.HasAttribution {
		out.Attribution = &struct {
			Icao24 *string  `json:"icao24"`
			Score  *float32 `json:"score,omitempty"`
		}{Icao24: t.Icao24, Score: ptr(t.Score)}
	}
	return out
}

// audioURL presigns s3://bucket/key for GET.
func (s *Server) audioURL(ctx context.Context, uri string) string {
	if s.d.S3 == nil {
		return ""
	}
	rest, ok := strings.CutPrefix(uri, "s3://")
	if !ok {
		return ""
	}
	bucket, key, ok := strings.Cut(rest, "/")
	if !ok || bucket != s.d.S3Bucket {
		return ""
	}
	u, err := s.d.S3.PresignedGetObject(ctx, bucket, key, s.d.AudioTTL, url.Values{})
	if err != nil {
		s.d.Log.Warn("audio presign failed", "err", err)
		return ""
	}
	return u.String()
}

// PostWebhooksRevenuecat hands the request to the entitlements service.
func (s *Server) PostWebhooksRevenuecat(w http.ResponseWriter, r *http.Request) {
	if s.d.Webhook == nil {
		problem.Write(w, http.StatusServiceUnavailable, problem.Unavailable, "billing not configured")
		return
	}
	s.d.Webhook.ServeHTTP(w, r)
}
