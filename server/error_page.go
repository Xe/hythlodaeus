package server

import (
	"embed"
	"encoding/base64"
	"html/template"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
)

//go:embed xess/error.html xess/error.css xess/*.woff2 xess/OFL.txt
var errorAssets embed.FS

// Inline Xess assets once. No path on a tenant's host is reserved for the proxy.
var errorPage = func() *template.Template {
	read := func(name string) []byte {
		data, err := errorAssets.ReadFile("xess/" + name)
		if err != nil {
			panic(err)
		}
		return data
	}
	css := string(read("error.css"))
	for _, font := range []string{"podkova", "schibsted-grotesk-latin", "iosevka-curly"} {
		name := font + ".woff2"
		css = strings.ReplaceAll(css, name, "data:font/woff2;base64,"+base64.StdEncoding.EncodeToString(read(name)))
	}
	css = strings.ReplaceAll(css, "OFL.txt", string(read("OFL.txt")))
	return template.Must(template.New("error.html").Funcs(template.FuncMap{
		"styles": func() template.CSS { return template.CSS(css) },
	}).ParseFS(errorAssets, "xess/error.html"))
}()

// Keep the plain text response for clients that do not explicitly request HTML.
func wantsHTML(r *http.Request) bool {
	var html, anyType float64
	// A missing range can inherit a wildcard quality. An explicit q=0 cannot.
	plain, anyText := -1.0, -1.0
	for _, line := range r.Header.Values("Accept") {
		for value := range strings.SplitSeq(line, ",") {
			media, params, err := mime.ParseMediaType(value)
			if err != nil {
				continue
			}
			q := 1.0
			if raw, ok := params["q"]; ok {
				q, err = strconv.ParseFloat(raw, 64)
				if err != nil || q < 0 || q > 1 {
					continue
				}
			}
			switch media {
			case "text/html":
				html = max(html, q)
			case "text/plain":
				plain = max(plain, q)
			case "text/*":
				anyText = max(anyText, q)
			case "*/*":
				anyType = max(anyType, q)
			}
		}
	}
	if plain < 0 {
		plain = anyText
	}
	if plain < 0 {
		plain = anyType
	}
	return html > 0 && html >= plain
}

func ingressError(w http.ResponseWriter, r *http.Request, status int, message string) {
	w.Header().Add("Vary", "Accept")
	if !wantsHTML(r) {
		http.Error(w, message, status)
		return
	}

	var id string
	if access := accessLogFrom(r); access != nil {
		id = access.reqID
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; font-src data:; base-uri 'none'")
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	err := errorPage.Execute(w, struct {
		Status                   int
		Title, Detail, RequestID string
	}{status, http.StatusText(status), errorDetails[status], id})
	if err != nil {
		slog.Warn("writing ingress error page", "err", err)
	}
}

var errorDetails = map[int]string{
	http.StatusUnauthorized:          "Sign in with your username and password to view this page.",
	http.StatusNotFound:              "No route matches this address. Check the hostname and path in the URL.",
	http.StatusRequestEntityTooLarge: "The request exceeds this site's size limit. Send less data or choose a smaller file.",
	http.StatusBadGateway:            "The gateway could not get a valid response from the site. Try again in a few minutes.",
	http.StatusServiceUnavailable:    "The gateway cannot serve this request right now. Please try again later.",
	http.StatusGatewayTimeout:        "The site took too long to respond. If you submitted a form, check whether it went through before you try again.",
}
