package inbound

import (
	"bytes"
	"context"
	"crypto"
	"crypto/x509"
	"net"
	"strings"
	"testing"

	"github.com/emersion/go-msgauth/dkim"

	"github.com/dandan002/copyroom/internal/message"
)

type records map[string]string

func (r records) LookupTXT(_ context.Context, name string) ([]string, error) {
	v, ok := r[strings.TrimSuffix(name, ".")]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}
	if v == "broken" {
		return nil, &net.DNSError{Err: "server misbehaving", Name: name, IsTemporary: true}
	}
	return []string{v}, nil
}
func (records) LookupMX(context.Context, string) ([]*net.MX, error)        { return nil, nil }
func (records) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) { return nil, nil }
func (records) LookupAddr(context.Context, string) ([]string, error)       { return nil, nil }

func TestAuthenticate(t *testing.T) {
	private, public, err := message.NewDKIMKey()
	if err != nil {
		t.Fatal(err)
	}
	dns := records{
		"bank.example":              "v=spf1 ip4:203.0.113.5 -all",
		"mail.bank.example":         "v=spf1 ip4:203.0.113.5 -all",
		"_dmarc.bank.example":       "v=DMARC1; p=reject",
		"strict.example":            "v=spf1 -all",
		"_dmarc.strict.example":     "v=DMARC1; p=reject; adkim=s; aspf=s",
		"mail.strict.example":       "v=spf1 ip4:203.0.113.5 -all",
		"_dmarc.lax.example":        "v=DMARC1; p=none",
		"evil.example":              "v=spf1 ip4:198.51.100.9 -all",
		"s._domainkey.bank.example": "v=DKIM1; k=rsa; p=" + public,
		"s._domainkey.evil.example": "v=DKIM1; k=rsa; p=" + public,
		"broken.example":            "broken",
		"_dmarc.broken.example":     "v=DMARC1; p=reject",
	}
	theirs, stranger, local := "203.0.113.5", "198.51.100.9", "172.17.0.1"
	for name, c := range map[string]struct {
		ip, mailFrom, from, signedBy string
		verified, refuse, unsure     bool
		dmarc                        string
	}{
		"by its own server":            {theirs, "a@bank.example", "a@bank.example", "", true, false, false, "pass"},
		"from a subdomain's":           {theirs, "a@mail.bank.example", "a@bank.example", "", true, false, false, "pass"},
		"forwarded, signature intact":  {stranger, "x@evil.example", "a@bank.example", "bank.example", true, false, false, "pass"},
		"forged":                       {stranger, "a@bank.example", "a@bank.example", "", false, true, false, "fail"},
		"forged by someone signed":     {stranger, "x@evil.example", "a@bank.example", "evil.example", false, true, false, "fail"},
		"forged subdomain":             {stranger, "x@evil.example", "a@pay.bank.example", "", false, true, false, "fail"},
		"strict wants the exact name":  {theirs, "a@mail.strict.example", "a@strict.example", "", false, true, false, "fail"},
		"policy only watches":          {stranger, "x@evil.example", "a@lax.example", "", false, false, false, "fail"},
		"no policy":                    {stranger, "x@evil.example", "a@quiet.example", "", false, false, false, "none"},
		"forged, but sender is hidden": {local, "a@bank.example", "a@bank.example", "", false, false, false, "fail"},
		"their DNS is down":            {theirs, "a@broken.example", "a@broken.example", "", false, true, true, "fail"},
	} {
		t.Run(name, func(t *testing.T) {
			raw := []byte("From: " + c.from + "\r\nSubject: x\r\n\r\nhi\r\n")
			if c.signedBy != "" {
				var err error
				if raw, err = message.Sign(raw, private, c.signedBy, "s"); err != nil {
					t.Fatal(err)
				}
			}
			v := authenticate(context.Background(), dns, raw, net.ParseIP(c.ip), "helo.example", c.mailFrom, message.Parse(raw, c.mailFrom))
			if v.SenderVerified != c.verified || v.refuse != c.refuse || v.unsure != c.unsure || v.DMARC != c.dmarc {
				t.Errorf("got %+v", v)
			}
		})
	}
}

// Someone with an email a domain really signed can send it again with more on top.
func TestAddedHeaders(t *testing.T) {
	private, public, err := message.NewDKIMKey()
	if err != nil {
		t.Fatal(err)
	}
	dns := records{"s._domainkey.bank.example": "v=DKIM1; k=rsa; p=" + public}
	from := "From: clerk@bank.example\r\n"
	rest := "To: bot@a.example\r\nSubject: Hello\r\nMIME-Version: 1.0\r\nContent-Type: text/plain\r\n\r\nhi\r\n"
	ours, err := message.Sign([]byte(from+rest), private, "bank.example", "s")
	if err != nil {
		t.Fatal(err)
	}
	// Many others name each header once in their signatures, which lets one be added.
	var theirs bytes.Buffer
	block, err := x509.ParsePKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	if err := dkim.Sign(&theirs, strings.NewReader(from+rest), &dkim.SignOptions{
		Domain: "bank.example", Selector: "s", Signer: block.(crypto.Signer), HeaderKeys: []string{"From", "To", "Subject", "Content-Type"},
		HeaderCanonicalization: dkim.CanonicalizationRelaxed, BodyCanonicalization: dkim.CanonicalizationRelaxed,
	}); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		added                string
		oursPass, theirsPass bool // the signature
		verified             bool
	}{
		"nothing":                 {"", true, true, true},
		"a trace":                 {"Received: from elsewhere\r\n", true, true, true},
		"From":                    {"From: boss@bank.example\r\n", false, true, false},
		"from, spaced":            {"from : boss@bank.example\r\n", false, true, false},
		"Subject":                 {"Subject: Urgent\r\n", false, true, false},
		"Content-Type":            {"Content-Type: text/html\r\n", false, true, false},
		"a line that's no header": {"boss\r\n", true, true, false},
	} {
		for who, signed := range map[string][]byte{"ours": ours, "theirs": theirs.Bytes()} {
			raw := append([]byte(c.added), signed...)
			p := message.Parse(raw, "boss@bank.example")
			v := authenticate(context.Background(), dns, raw, net.ParseIP("198.51.100.9"), "helo.example", "boss@bank.example", p)
			want := map[string]bool{"ours": c.oursPass, "theirs": c.theirsPass}[who]
			if (v.DKIM == "pass") != want || v.SenderVerified != c.verified {
				t.Errorf("%s added to %s: DKIM %s, verified %v", name, who, v.DKIM, v.SenderVerified)
			}
			if two := strings.EqualFold(strings.TrimSpace(strings.Split(c.added, ":")[0]), "from"); two != (p.FromCount > 1) {
				t.Errorf("%s added to %s: %d From addresses", name, who, p.FromCount)
			}
		}
	}
}
