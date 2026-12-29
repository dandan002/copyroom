package dns

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestPlan(t *testing.T) {
	spf := Record{Type: "TXT", Name: "a.example", Value: "v=spf1 include:amazonses.com ~all"}
	mx := Record{Type: "MX", Name: "a.example", Value: "10 mail.a.example"}
	proof := Record{Type: "TXT", Name: "_copyroom.a.example", Value: "copyroom-verify=new"}
	for name, c := range map[string]struct {
		want      Record
		there     []entry
		did, id   string
		value     string
		mentioned string
	}{
		"nothing there":          {mx, nil, "added", "", "mail.a.example", ""},
		"other TXT":              {spf, []entry{{"1", "TXT", "a.example", `"google-site-verification=x"`, 0}}, "added", "", spf.Value, ""},
		"SPF of another service": {spf, []entry{{"1", "TXT", "A.example", `"v=spf1 include:_spf.google.com" " -all"`, 0}}, "changed", "1", "v=spf1 include:_spf.google.com include:amazonses.com -all", ""},
		"SPF that redirects":     {spf, []entry{{"1", "TXT", "a.example", "v=spf1 redirect=b.example", 0}}, "changed", "1", "v=spf1 include:amazonses.com redirect=b.example", ""},
		"SPF that will do":       {spf, []entry{{"1", "TXT", "a.example", "v=spf1 mx include:amazonses.com -all", 0}}, "there", "", "", ""},
		"two SPF records":        {spf, []entry{{"1", "TXT", "a.example", "v=spf1 -all", 0}, {"2", "TXT", "a.example", "v=spf1 mx -all", 0}}, "left", "", "", "only one"},
		"mail elsewhere":         {mx, []entry{{"1", "MX", "a.example", "smtp.google.com", 1}}, "left", "", "", "smtp.google.com"},
		"mail here":              {mx, []entry{{"1", "MX", "a.example", "mail.a.example.", 5}}, "there", "", "", ""},
		"an old proof":           {proof, []entry{{"1", "TXT", "_copyroom.a.example", "copyroom-verify=old", 0}}, "changed", "1", proof.Value, ""},
		"a CNAME":                {spf, []entry{{"1", "CNAME", "a.example", "b.example", 0}}, "left", "", "", "CNAME"},
		"a server that moved":    {Record{Type: "A", Name: "a.example", Value: "203.0.113.9"}, []entry{{"1", "AAAA", "a.example", "2001:db8::1", 0}}, "left", "", "", "already points"},
	} {
		e, did, note := plan(c.want, c.there)
		if did != c.did || e.id != c.id || e.value != c.value || !strings.Contains(note, c.mentioned) || (note == "") != (c.mentioned == "") {
			t.Errorf("%s: %s %+v %q", name, did, e, note)
		}
	}
}

func TestQuote(t *testing.T) {
	long := strings.Repeat("x", 300)
	if q := Quote(long); len(q) != 305 || unquote(q) != long {
		t.Errorf("got %s", q)
	}
	if got := unquote(`"a \"b\" c" "d"`); got != `a "b" cd` {
		t.Errorf("got %s", got)
	}
}

// answers stands in for providers. Each request has an answer, or else it's 404.
type answers struct {
	t    *testing.T
	give map[string]string
	got  []string // what was written, and where
}

func (a *answers) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Header.Get("Authorization") != "Bearer tok" && r.Header.Get("X-Secret-API-Key") != "sec" {
		return &http.Response{StatusCode: 401, Status: "401", Body: io.NopCloser(strings.NewReader(`{"errors":[{"message":"Invalid API Token"}]}`))}, nil
	}
	key := r.Method + " " + r.URL.String()
	if r.Method != "GET" {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			a.t.Error(err)
		}
		raw, _ := json.Marshal(body)
		a.got = append(a.got, key+" "+string(raw))
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	}
	give, ok := a.give[key]
	if !ok {
		return &http.Response{StatusCode: 404, Status: "404 Not Found", Body: io.NopCloser(strings.NewReader(`{"error":{"message":"No such thing"}}`))}, nil
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(give))}, nil
}

// What each provider is asked, in its own words, for one new MX record and one SPF record to change.
func TestProviders(t *testing.T) {
	want := []Record{{Type: "MX", Name: "agents.a.example", Value: "10 mail.a.example"}, {Type: "TXT", Name: "agents.a.example", Value: "v=spf1 include:x.example ~all"}}
	for id, c := range map[string]struct {
		give map[string]string
		want []string
	}{
		"cloudflare": {map[string]string{
			"GET https://api.cloudflare.com/client/v4/zones?name=a.example":                                          `{"success":true,"result":[{"id":"z1"}]}`,
			"GET https://api.cloudflare.com/client/v4/zones/z1/dns_records?per_page=100&name.exact=agents.a.example": `{"result":[{"id":"r1","type":"TXT","name":"agents.a.example","content":"\"v=spf1 -all\""}]}`,
		}, []string{
			`POST https://api.cloudflare.com/client/v4/zones/z1/dns_records {"content":"mail.a.example","name":"agents.a.example","priority":10,"ttl":1,"type":"MX"}`,
			`PATCH https://api.cloudflare.com/client/v4/zones/z1/dns_records/r1 {"content":"\"v=spf1 include:x.example -all\"","name":"agents.a.example","type":"TXT"}`,
		}},
		// The domain is in the second team, and its records come in two pages.
		"vercel": {map[string]string{
			"GET https://api.vercel.com/v2/teams?limit=100":                                                   `{"teams":[{"id":"t1"},{"id":"t2"}]}`,
			"GET https://api.vercel.com/v5/domains/a.example?teamId=t2":                                       `{"domain":{}}`,
			"GET https://api.vercel.com/v5/domains/a.example/records?limit=100&teamId=t2":                     `{"records":[{"id":"r0","type":"MX","name":"","value":"1 smtp.google.com","mxPriority":1}],"pagination":{"next":1700000000000}}`,
			"GET https://api.vercel.com/v5/domains/a.example/records?limit=100&teamId=t2&until=1700000000000": `{"records":[{"id":"r1","type":"TXT","name":"agents","value":"v=spf1 -all"}],"pagination":{"next":null}}`,
		}, []string{
			`POST https://api.vercel.com/v2/domains/a.example/records?teamId=t2 {"mxPriority":10,"name":"agents","type":"MX","value":"mail.a.example"}`,
			`PATCH https://api.vercel.com/v1/domains/records/r1?teamId=t2 {"name":"agents","type":"TXT","value":"v=spf1 include:x.example -all"}`,
		}},
		"digitalocean": {map[string]string{
			"GET https://api.digitalocean.com/v2/domains/a.example/records?per_page=200&name=agents.a.example": `{"domain_records":[{"id":7,"type":"TXT","name":"agents","data":"v=spf1 -all","priority":null}]}`,
		}, []string{
			`POST https://api.digitalocean.com/v2/domains/a.example/records {"data":"mail.a.example.","name":"agents","priority":10,"ttl":300,"type":"MX"}`,
			`PATCH https://api.digitalocean.com/v2/domains/a.example/records/7 {"data":"v=spf1 include:x.example -all","name":"agents","type":"TXT"}`,
		}},
		"porkbun": {map[string]string{
			"GET https://api.porkbun.com/api/json/v3/dns/retrieve/a.example": `{"status":"SUCCESS","records":[{"id":"7","type":"TXT","name":"agents.a.example","content":"v=spf1 -all","prio":null}]}`,
		}, []string{
			`POST https://api.porkbun.com/api/json/v3/dns/create/a.example {"apikey":"tok","content":"mail.a.example","name":"agents","prio":10,"secretapikey":"sec","ttl":600,"type":"MX"}`,
			`POST https://api.porkbun.com/api/json/v3/dns/edit/a.example/7 {"apikey":"tok","content":"v=spf1 include:x.example -all","name":"agents","secretapikey":"sec","type":"TXT"}`,
		}},
	} {
		for _, h := range Hosts {
			if h.ID != id {
				continue
			}
			a := &answers{t: t, give: c.give}
			client := &http.Client{Transport: a}
			secret := map[bool]string{true: "sec"}[h.Secret != ""]
			got, err := h.Add(context.Background(), client, "tok", secret, "a.example", want)
			if err != nil || len(got) != 2 || got[0].Did != "added" || got[1].Did != "changed" {
				t.Errorf("%s: %+v, %v", id, got, err)
			}
			if strings.Join(a.got, "\n") != strings.Join(c.want, "\n") {
				t.Errorf("%s was asked:\n%s", id, strings.Join(a.got, "\n"))
			}
			a.got = nil
			if _, err := h.Add(context.Background(), client, "wrong", secret+"x", "a.example", want); err == nil || !strings.Contains(err.Error(), "doesn't accept that key: Invalid API Token") || len(a.got) > 0 {
				t.Errorf("%s, with the wrong token: %v", id, err)
			}
			if _, err := h.Add(context.Background(), client, "tok", secret, "b.example", want); err == nil {
				t.Errorf("%s added records to a domain it doesn't have", id)
			}
		}
	}
}
