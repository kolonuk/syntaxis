// SPDX-License-Identifier: GPL-2.0-or-later

package server

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kolonuk/syntaxis/internal/config"
)

func TestSecretsInAddressesAreNotLogged(t *testing.T) {
	var buf bytes.Buffer
	a := &App{Cfg: &config.Config{}, Log: slog.New(slog.NewTextHandler(&buf, nil))}
	h := a.logRequests(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	const secret = "s3cr3t-T0ken"
	for _, p := range []string{"/hooks/abc/" + secret, "/hooks/abc/" + secret + "/", "//hooks/abc/" + secret, "/hooks/abc/" + secret + "/x",
		"/api/shared/" + secret, "/s/" + secret, "/s/" + secret + "/more", "/hooks/abc/%73" + secret} {
		buf.Reset()
		r := httptest.NewRequest("POST", "http://x.example.com"+p, nil)
		h.ServeHTTP(httptest.NewRecorder(), r)
		if line := buf.String(); strings.Contains(line, secret) || !strings.Contains(line, "[hidden]") {
			t.Errorf("%s was logged as %s", p, line)
		}
	}
	for _, p := range []string{"/", "/api/sessions/s1/messages", "/api/hooks", "/api/users/3/hooks", "/api/shares/abc", "/assets/index.js"} {
		if got := logPath(p); got != p {
			t.Errorf("%s was logged as %s", p, got)
		}
	}
}
