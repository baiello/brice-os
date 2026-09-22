package store

import (
	"fmt"
	"strings"
)

const (
	// MaxEmailBytes and MaxEmailLocalBytes are the SMTP bounds. Anything longer
	// could not be delivered, so it is not worth storing or looking up.
	MaxEmailBytes      = 254
	MaxEmailLocalBytes = 64

	maxDomainBytes = 253
	maxLabelBytes  = 63

	// atext, minus the alphanumerics the switch already covers.
	localPunctuation = "!#$%&'*+-/=?^_`{|}~"
)

// ErrEmailInvalid is the single answer to anything that is not one address in
// the canonical form: the sign-in and the command line read it the same way.
var ErrEmailInvalid = fmt.Errorf("the email address must be a single address of at most %d bytes, like brice@example.com", MaxEmailBytes)

// NormalizeEmail trims, lowercases and validates one address. It is the only
// canonical form: what it returns is what is stored and what is looked up.
// Nothing is resolved or verified — no DNS, no mail is sent.
func NormalizeEmail(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > MaxEmailBytes {
		return "", ErrEmailInvalid
	}

	// Refused before lowercasing: U+212A KELVIN SIGN and friends fold to plain
	// ASCII, so a later check would accept an address nobody typed.
	for i := range len(trimmed) {
		if trimmed[i] > 0x7f {
			return "", ErrEmailInvalid
		}
	}

	email := strings.ToLower(trimmed)

	// The last @ splits it: an earlier one leaves a character the local part
	// does not allow, so a second address or a display name is refused here.
	at := strings.LastIndexByte(email, '@')
	if at < 0 {
		return "", ErrEmailInvalid
	}

	if !validLocal(email[:at]) || !validDomain(email[at+1:]) {
		return "", ErrEmailInvalid
	}

	return email, nil
}

// validLocal accepts the dot-atom form: atoms of atext, separated by single
// dots, with no dot at either end.
func validLocal(local string) bool {
	if local == "" || len(local) > MaxEmailLocalBytes {
		return false
	}

	for _, atom := range strings.Split(local, ".") {
		if atom == "" {
			return false
		}
		for i := range len(atom) {
			if !atext(atom[i]) {
				return false
			}
		}
	}

	return true
}

func atext(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		return true
	}

	return strings.IndexByte(localPunctuation, c) >= 0
}

// validDomain accepts dotted letter-digit-hyphen labels — punycode included —
// with at least two of them and a top level that is not all digits, which rules
// out a bare host, a trailing dot and an address literal.
func validDomain(domain string) bool {
	if domain == "" || len(domain) > maxDomainBytes {
		return false
	}

	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return false
	}

	for _, label := range labels {
		if label == "" || len(label) > maxLabelBytes || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := range len(label) {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}

	// An all-digit last label would be the tail of an address literal, not a
	// name: the labels themselves are already letter-digit-hyphen above.
	top := labels[len(labels)-1]
	if len(top) < 2 {
		return false
	}
	for i := range len(top) {
		if top[i] < '0' || top[i] > '9' {
			return true
		}
	}

	return false
}
