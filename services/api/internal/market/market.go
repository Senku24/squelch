// Package market resolves a session's market and edition from the store storefront and the
// IP country. The storefront wins (it decides prices and the legal market of the purchase);
// the IP country is the fallback. Edition only changes the UI (docs/MARKETS_AND_LEGAL.md).
package market

import "strings"

// Markets.
const (
	US = "US"
	CA = "CA"
	UK = "UK"
	IN = "IN"
)

// Normalize maps an ISO 3166 alpha-2/alpha-3 country (or our market code) to a market; ok is
// false outside the four markets.
func Normalize(country string) (string, bool) {
	switch strings.ToUpper(strings.TrimSpace(country)) {
	case "US", "USA":
		return US, true
	case "CA", "CAN":
		return CA, true
	case "GB", "GBR", "UK":
		return UK, true
	case "IN", "IND":
		return IN, true
	}
	return "", false
}

// Resolve picks the market: storefront, then IP country, then US.
func Resolve(storefront, ipCountry string) string {
	if m, ok := Normalize(storefront); ok {
		return m
	}
	if m, ok := Normalize(ipCountry); ok {
		return m
	}
	return US
}

// LocalAudio reports whether the edition has local live audio (USA and Canada only).
func LocalAudio(m string) bool { return m == US || m == CA }

// Notice is the home-screen edition notice for UK and India.
func Notice(m string) string {
	switch m {
	case UK:
		return "Heads up… UK law restricts receiving ATC radio, so there is no live UK audio. You still get live traffic, airport maps and lessons."
	case IN:
		return "Heads up… Indian law restricts receiving ATC radio, so there is no live Indian audio. You still get live traffic, airport maps and lessons."
	}
	return ""
}
