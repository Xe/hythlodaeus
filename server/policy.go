package server

import (
	"bytes"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/Xe/hythlodaeus/watcher"
	"github.com/tg123/go-htpasswd"
)

const policyAnnotation = "nginx.ingress.kubernetes.io/"

// Validate modular crypt encodings before installing them. The library's bcrypt
// and MD5 parsers recognize their prefixes even when the digest is incomplete.
var (
	bcryptRecord   = regexp.MustCompile(`^\$2[abxy]\$(0[4-9]|[12][0-9]|3[01])\$[./A-Za-z0-9]{53}$`)
	md5Record      = regexp.MustCompile(`^\$(apr1|1)\$[./A-Za-z0-9]{0,8}\$[./A-Za-z0-9]{22}$`)
	errInvalidHash = errors.New("invalid password hash")
)

func acceptCryptHash(encoded string) (htpasswd.EncodedPasswd, error) {
	switch {
	case bcryptRecord.MatchString(encoded):
		return htpasswd.AcceptBcrypt(encoded)
	case md5Record.MatchString(encoded):
		return htpasswd.AcceptMd5(encoded)
	default:
		return nil, errInvalidHash
	}
}

type routePolicy struct {
	redirect bool
	tlsHosts map[string]bool
	realm    string
	users    *htpasswd.File
}

func newRoutePolicy(payload watcher.IngressPayload) routePolicy {
	ing := payload.Ingress
	annotations := ing.Annotations
	p := routePolicy{}
	switch strings.ToLower(annotations[policyAnnotation+"ssl-redirect"]) {
	case "true":
		p.redirect = true
	case "false":
	default:
		p.tlsHosts = make(map[string]bool)
		for _, tls := range ing.Spec.TLS {
			for _, host := range tls.Hosts {
				p.tlsHosts[normalizeHost(host)] = true
			}
		}
	}

	authType, hasType := annotations[policyAnnotation+"auth-type"]
	secret, hasSecret := annotations[watcher.AuthSecretAnnotation]
	realm, hasRealm := annotations[policyAnnotation+"auth-realm"]
	if !hasType && !hasSecret && !hasRealm {
		return p
	}
	if realm == "" {
		realm = "Authentication Required"
	}
	p.realm = realm
	if authType != "basic" || secret == "" || len(bytes.TrimSpace(payload.AuthFile)) == 0 {
		return p
	}

	// The default parsers fall back to plaintext for unknown hash formats.
	parsers := []htpasswd.PasswdParser{htpasswd.AcceptSha, htpasswd.AcceptSsha, acceptCryptHash}
	var badLine bool
	users, err := htpasswd.NewFromReader(bytes.NewReader(payload.AuthFile), parsers, func(error) { badLine = true })
	if err != nil || badLine {
		// Parser errors can contain password hashes.
		slog.Error("invalid auth file", "namespace", ing.Namespace, "secret", secret)
		return p
	}
	p.users = users
	return p
}

func (p routePolicy) allow(w http.ResponseWriter, r *http.Request) bool {
	if r.TLS == nil {
		host := r.Host
		if hostname, _, err := net.SplitHostPort(host); err == nil {
			host = hostname
			if strings.Contains(host, ":") {
				host = "[" + host + "]"
			}
		}
		name := normalizeHost(host)
		wildcard := wildcardHost(name)
		if p.redirect || p.tlsHosts[name] || (wildcard != "" && p.tlsHosts[wildcard]) {
			target := url.URL{Scheme: "https", Host: host, Path: r.URL.Path, RawPath: r.URL.RawPath, RawQuery: r.URL.RawQuery, ForceQuery: r.URL.ForceQuery}
			http.Redirect(w, r, target.String(), http.StatusPermanentRedirect)
			return false
		}
	}
	if p.realm == "" {
		return true
	}
	if p.users == nil {
		ingressError(w, r, http.StatusServiceUnavailable, "authentication unavailable")
		return false
	}
	user, password, ok := r.BasicAuth()
	if ok && p.users.Match(user, password) {
		return true
	}
	w.Header().Set("WWW-Authenticate", "Basic realm="+strconv.Quote(p.realm))
	ingressError(w, r, http.StatusUnauthorized, "Unauthorized")
	return false
}
