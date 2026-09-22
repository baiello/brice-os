package store

import (
	"errors"
	"strings"
	"testing"
)

// atCapEmail is exactly MaxEmailBytes long, with a local part exactly
// MaxEmailLocalBytes long; overLongEmail is the same address one byte past it.
var (
	capDomain     = strings.Repeat("d", 63) + "." + strings.Repeat("e", 63) + "." + strings.Repeat("f", 57) + ".com"
	atCapEmail    = strings.Repeat("a", MaxEmailLocalBytes) + "@" + capDomain
	overLongEmail = strings.Repeat("a", MaxEmailLocalBytes) + "@f" + capDomain
)

func TestNormalizeEmailCanonicalisesOneAddress(t *testing.T) {
	tests := map[string]string{
		"brice@example.com":                   "brice@example.com",
		"  Brice@Example.COM \t":              "brice@example.com",
		"BRICE+os@mail.example.co.uk":         "brice+os@mail.example.co.uk",
		"b.r.i.c.e@example.com":               "b.r.i.c.e@example.com",
		"brice!#$%&'*/=?^_`{|}~-@example.com": "brice!#$%&'*/=?^_`{|}~-@example.com",
		"brice@a-host.sub.example.travel":     "brice@a-host.sub.example.travel",
		"1@2.co":                              "1@2.co",
		"brice@example.xn--p1ai":              "brice@example.xn--p1ai",
		"BRICE@XN--E1AFMKFD.XN--P1AI":         "brice@xn--e1afmkfd.xn--p1ai",
		atCapEmail:                            atCapEmail,
	}

	for in, want := range tests {
		got, err := NormalizeEmail(in)
		if err != nil {
			t.Errorf("NormalizeEmail(%q) = %v, want %q", in, err, want)

			continue
		}
		if got != want {
			t.Errorf("NormalizeEmail(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeEmailRefusesAnythingElse(t *testing.T) {
	refused := []string{
		"",
		"   ",
		"brice",
		"brice@",
		"@example.com",
		"brice@localhost",
		"Brice <brice@example.com>",
		"<brice@example.com>",
		`"brice"@example.com`,
		"brice@example.com, other@example.com",
		"brice@example.com other@example.com",
		"brice@example.com;other@example.com",
		"bri ce@example.com",
		"brice@exa mple.com",
		"bri\nce@example.com",
		"bri\x00ce@example.com",
		"bri\tce@example.com",
		"brice@@example.com",
		"bri@ce@example.com",
		".brice@example.com",
		"brice.@example.com",
		"bri..ce@example.com",
		"brice@.example.com",
		"brice@example..com",
		"brice@example.com.",
		"brice@-example.com",
		"brice@example-.com",
		"brice@example.c",
		"brice@example.123",
		"briöce@example.com",
		"brice@exämple.com",
		// U+212A KELVIN SIGN lowercases to an ASCII k: refused as the
		// non-ASCII input it is, not folded into a different address.
		"briKce@example.com",
		"brice@exKample.com",
		overLongEmail,
		strings.Repeat("a", MaxEmailLocalBytes+1) + "@example.com",
	}

	for _, in := range refused {
		if got, err := NormalizeEmail(in); !errors.Is(err, ErrEmailInvalid) {
			t.Errorf("NormalizeEmail(%q) = %q, %v, want ErrEmailInvalid", in, got, err)
		}
	}
}

func TestNormalizeEmailBounds(t *testing.T) {
	if len(atCapEmail) != MaxEmailBytes {
		t.Fatalf("the at-cap fixture is %d bytes, want %d", len(atCapEmail), MaxEmailBytes)
	}
	if len(overLongEmail) != MaxEmailBytes+1 {
		t.Fatalf("the over-long fixture is %d bytes, want %d", len(overLongEmail), MaxEmailBytes+1)
	}
}
