package flickcli

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"filippo.io/age"

	"github.com/Felix-LeeSM/flick-drop/internal/clientcrypto"
)

const SharePath = "/s/"

// Identity is nil for Model A links.
type ShareLink struct {
	// Also the API base URL when deployed (deploy/base/ingress.yaml); a split dev setup needs -server.
	Origin   string
	ID       string
	Identity *age.HybridIdentity
}

// The fragment identity is the Model B key; never put it in a request.
func ParseShareLink(raw string) (ShareLink, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ShareLink{}, errors.New("a share link or secret ID is required")
	}

	// A bare ID has no scheme, host, or fragment; anything else is a link and must be a full one.
	if !strings.Contains(trimmed, "://") && !strings.ContainsAny(trimmed, "/#?") {
		return ShareLink{ID: trimmed}, nil
	}
	shown := withoutFragment(trimmed)
	parsed, err := parseLinkURL(trimmed, shown, "share link")
	if err != nil {
		return ShareLink{}, err
	}

	prefix, id, found := strings.Cut(parsed.Path, SharePath)
	if !found || id == "" {
		return ShareLink{}, fmt.Errorf("share link %q does not contain a %s<id> path", shown, SharePath)
	}
	if strings.Contains(id, "/") {
		return ShareLink{}, fmt.Errorf("share link %q has extra path segments after the secret ID", shown)
	}
	id, err = url.PathUnescape(id)
	if err != nil {
		return ShareLink{}, fmt.Errorf("secret ID in %q is not valid", shown)
	}

	link := ShareLink{
		Origin: strings.TrimRight(parsed.Scheme+"://"+parsed.Host+prefix, "/"),
		ID:     id,
	}
	if parsed.Fragment != "" {
		// The identity is uppercase bech32, so Fragment and RawFragment both parse; prefer the raw one.
		fragment := parsed.RawFragment
		if fragment == "" {
			fragment = parsed.Fragment
		}
		identity, err := clientcrypto.DecodeKeyFragment(fragment)
		if err != nil {
			return ShareLink{}, err
		}
		link.Identity = identity
	}
	return link, nil
}

// parseLinkURL parses a full Flick link of the named kind; errors quote shown, which
// for a share or request link is withoutFragment(raw) because that fragment holds a key.
func parseLinkURL(raw, shown, kind string) (*url.URL, error) {
	if !strings.Contains(raw, "://") {
		return nil, fmt.Errorf("%s %q has no scheme; write it in full, like https://%s", kind, shown, strings.TrimPrefix(shown, "//"))
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s %q is not a valid URL", kind, shown)
	}
	if parsed.Scheme == "" {
		return nil, fmt.Errorf("%s %q has no scheme; write it in full, starting with https://", kind, shown)
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return nil, fmt.Errorf("%s %q starts with %s://; a Flick link starts with https:// or http://", kind, shown, parsed.Scheme)
	}
	if parsed.Host == "" {
		return nil, fmt.Errorf("%s %q has no host; it should look like https://flick.example/…", kind, shown)
	}
	if err := RequireSecureTransport(parsed, shown, kind); err != nil {
		return nil, err
	}
	return parsed, nil
}

// RequireSecureTransport refuses plain HTTP to a remote host, mirroring the browser's
// secure-context rule that keeps crypto.subtle off http:// pages other than loopback.
func RequireSecureTransport(parsed *url.URL, shown, kind string) error {
	if parsed.Scheme != "http" || isLoopbackHost(parsed.Hostname()) {
		return nil
	}
	return fmt.Errorf("%s %q uses plain http:// to a remote host; use https:// (http:// works only for localhost)", kind, shown)
}

func isLoopbackHost(host string) bool {
	host = strings.ToLower(host)
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func withoutFragment(raw string) string {
	before, _, _ := strings.Cut(raw, "#")
	return before
}

func BuildShareLink(origin, id string, identity *age.HybridIdentity) string {
	link := strings.TrimRight(origin, "/") + SharePath + url.PathEscape(id)
	if identity != nil {
		link += "#" + clientcrypto.EncodeKeyFragment(identity)
	}
	return link
}
