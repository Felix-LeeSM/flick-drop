package flickcli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/Felix-LeeSM/flick-drop/internal/clientcrypto"
)

func newTestIdentity(t *testing.T) *age.HybridIdentity {
	t.Helper()
	id, err := clientcrypto.NewIdentity()
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	return id
}

func TestParseShareLinkModelB(t *testing.T) {
	withTimeout(t, time.Minute)
	id := newTestIdentity(t)
	raw := "https://flick.example.com/s/abc123#" + clientcrypto.EncodeKeyFragment(id)

	link, err := ParseShareLink(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if link.Origin != "https://flick.example.com" {
		t.Errorf("origin = %q", link.Origin)
	}
	if link.ID != "abc123" {
		t.Errorf("id = %q", link.ID)
	}
	if link.Identity == nil || link.Identity.String() != id.String() {
		t.Error("fragment identity did not survive parsing")
	}
}

func TestParseShareLinkModelACarriesNoKey(t *testing.T) {
	withTimeout(t, time.Minute)
	link, err := ParseShareLink("https://flick.example.com/s/abc123")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if link.Identity != nil {
		t.Error("a link without a fragment produced a key")
	}
}

func TestParseShareLinkBareID(t *testing.T) {
	withTimeout(t, time.Minute)
	link, err := ParseShareLink("  abc123  ")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if link.ID != "abc123" {
		t.Errorf("id = %q", link.ID)
	}
	if link.Origin != "" {
		t.Errorf("a bare ID produced origin %q", link.Origin)
	}
}

func TestParseShareLinkKeepsPathPrefix(t *testing.T) {
	withTimeout(t, time.Minute)
	link, err := ParseShareLink("https://example.com/flick/s/abc123")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if link.Origin != "https://example.com/flick" {
		t.Errorf("origin = %q, want https://example.com/flick", link.Origin)
	}
}

func TestParseShareLinkRejectsBadInput(t *testing.T) {
	withTimeout(t, time.Minute)
	for name, raw := range map[string]string{
		"empty":            "",
		"blank":            "   ",
		"no share path":    "https://flick.example.com/abc123",
		"no id":            "https://flick.example.com/s/",
		"extra segments":   "https://flick.example.com/s/abc123/raw",
		"no host":          "https:///s/abc123",
		"path but no host": "/s/abc123",
		"bad fragment":     "https://flick.example.com/s/abc123#key=!!!",
		"old raw key":      "https://flick.example.com/s/abc123#key=AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseShareLink(raw); err == nil {
				t.Errorf("accepted %q", raw)
			}
		})
	}
}

func TestBuildShareLinkRoundTrips(t *testing.T) {
	withTimeout(t, time.Minute)
	id := newTestIdentity(t)
	built := BuildShareLink("https://flick.example.com/", "abc123", id)

	if strings.Count(built, "//") != 1 {
		t.Errorf("link %q has a doubled slash", built)
	}
	link, err := ParseShareLink(built)
	if err != nil {
		t.Fatalf("re-parse: %v", err)
	}
	if link.ID != "abc123" || link.Identity == nil || link.Identity.String() != id.String() {
		t.Errorf("round trip lost data: %+v", link)
	}
}

func TestBuildShareLinkOmitsKeyForModelA(t *testing.T) {
	withTimeout(t, time.Minute)
	built := BuildShareLink("https://flick.example.com", "abc123", nil)
	if strings.Contains(built, "#") {
		t.Errorf("model A link %q carries a fragment", built)
	}
}

func TestClientRefusesARedirectToPlainHTTPOnARemoteHost(t *testing.T) {
	withTimeout(t, time.Minute)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://flick.invalid"+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	err := NewClient(origin.URL, origin.Client()).FinalizeSecret(context.Background(), "abc")
	if err == nil || !strings.Contains(err.Error(), `redirect to "http://flick.invalid" uses plain http://`) {
		t.Fatalf("err = %v, want the remote http:// redirect refused", err)
	}
}

// 잘못된 scheme은 고칠 방법을 말하고, 키가 든 fragment는 오류에 싣지 않는다.
func TestLinkSchemeErrorsNameTheFixAndHideTheFragment(t *testing.T) {
	withTimeout(t, time.Minute)
	const key = "AGE-SECRET-KEY-PQ-1SECRETPART"
	parsers := map[string]func(string) error{
		"share": func(raw string) error { _, err := ParseShareLink(raw); return err },
		"live": func(raw string) error {
			_, ok, err := ParseLiveLink(raw)
			if !ok {
				return nil
			}
			return err
		},
		"submission": func(raw string) error { _, err := ParseSubmissionLink(raw); return err },
		"retrieval":  func(raw string) error { _, err := ParseRetrievalLink(raw); return err },
	}
	for _, tc := range []struct {
		name, parser, raw string
		want              []string
	}{
		{"share without scheme", "share", "flick.example/s/abc123#key=" + key, []string{"no scheme", "https://flick.example/s/abc123"}},
		{"share with ftp", "share", "ftp://flick.example/s/abc123#key=" + key, []string{"ftp://", "https://", "http://"}},
		{"share without host", "share", "https:///s/abc123#key=" + key, []string{"no host"}},
		{"live without scheme", "live", "flick.example/#code=305817", []string{"no scheme", "https://flick.example/#code=305817"}},
		{"live with ftp", "live", "ftp://flick.example/#code=305817", []string{"ftp://", "https://"}},
		{"submission without scheme", "submission", "flick.example/r/req1#submit=" + key + "&fp=x", []string{"no scheme", "https://flick.example/r/req1"}},
		{"retrieval with ftp", "retrieval", "ftp://flick.example/r/req1/receive#receive=tok&key=" + key, []string{"ftp://", "https://"}},
		{"scheme only inside the query", "share", "flick.example/s/abc?next=https://x#key=" + key, []string{"no scheme"}},
		{"share with a bad escape", "share", "https://flick.example/s/abc%zz#key=" + key, []string{"not a valid URL"}},
		{"request link given to open", "share", "https://flick.example/r/req1#submit=" + key + "&fp=x", []string{"/s/<id>"}},
		{"share over remote http", "share", "http://flick.example/s/abc123#key=" + key, []string{"plain http://", "https://"}},
		{"live over remote http", "live", "http://192.168.0.10/#code=305817", []string{"plain http://"}},
		{"retrieval over remote http", "retrieval", "http://flick.example/r/req1/receive#receive=tok&key=" + key, []string{"plain http://"}},
		{"live code after a key", "live", "ftp://flick.example/s/abc#key=" + key + "#code=305817", []string{"ftp://"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := parsers[tc.parser](tc.raw)
			if err == nil {
				t.Fatalf("accepted %q", tc.raw)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not mention %q", err, want)
				}
			}
			if strings.Contains(err.Error(), key) {
				t.Errorf("error %q repeats the fragment key", err)
			}
		})
	}
}
