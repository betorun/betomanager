package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestHandler(t *testing.T) {
	root := fstest.MapFS{
		"install.sh":                                  {Data: []byte("#!/bin/sh\n")},
		"cli/latest":                                  {Data: []byte("v1.0.0\n")},
		"cli/v1.0.0/SHA256SUMS":                       {Data: []byte("abc  betorun_v1.0.0_linux_amd64\n")},
		"cli/v1.0.0/betorun_v1.0.0_linux_amd64":       {Data: []byte("ELF")},
		"cli/v1.0.0/betorun_v1.0.0_windows_amd64.exe": {Data: []byte("MZ")},
	}
	h := handler(root)

	cases := []struct {
		method, path string
		code         int
		ctype, cache string
		body         string
	}{
		{"GET", "/", 200, "text/plain; charset=utf-8", "public, max-age=300", "#!/bin/sh\n"},
		{"GET", "/install.sh", 200, "text/plain; charset=utf-8", "public, max-age=300", "#!/bin/sh\n"},
		{"HEAD", "/", 200, "text/plain; charset=utf-8", "public, max-age=300", ""},
		{"GET", "/cli/latest", 200, "text/plain; charset=utf-8", "public, max-age=60", "v1.0.0\n"},
		{"GET", "/cli/v1.0.0/SHA256SUMS", 200, "text/plain; charset=utf-8", "public, max-age=31536000, immutable", ""},
		{"GET", "/cli/v1.0.0/betorun_v1.0.0_linux_amd64", 200, "application/octet-stream", "public, max-age=31536000, immutable", "ELF"},
		{"GET", "/cli/v1.0.0/betorun_v1.0.0_windows_amd64.exe", 200, "application/octet-stream", "public, max-age=31536000, immutable", "MZ"},
		// Pas de liste de dossiers, rien hors des chemins prévus.
		{"GET", "/cli/v1.0.0/", 404, "", "", ""},
		{"GET", "/cli/", 404, "", "", ""},
		{"GET", "/cli/v1.0.0/absent", 404, "", "", ""},
		{"GET", "/cli/v1.0.0/../../install.sh", 200, "text/plain; charset=utf-8", "public, max-age=300", "#!/bin/sh\n"},
		{"GET", "/../etc/passwd", 404, "", "", ""},
		{"GET", "/cli/x/../../../etc/passwd", 404, "", "", ""},
		{"POST", "/", 405, "", "", ""},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))
		if rec.Code != c.code {
			t.Errorf("%s %s : code %d, attendu %d", c.method, c.path, rec.Code, c.code)
			continue
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s %s : nosniff absent", c.method, c.path)
		}
		if c.code != 200 {
			continue
		}
		if got := rec.Header().Get("Content-Type"); got != c.ctype {
			t.Errorf("%s %s : Content-Type %q", c.method, c.path, got)
		}
		if got := rec.Header().Get("Cache-Control"); got != c.cache {
			t.Errorf("%s %s : Cache-Control %q", c.method, c.path, got)
		}
		if c.body != "" && rec.Body.String() != c.body {
			t.Errorf("%s %s : corps %q", c.method, c.path, rec.Body.String())
		}
	}

	// Reprise de téléchargement (Range) gérée par ServeContent.
	req := httptest.NewRequest(http.MethodGet, "/cli/v1.0.0/betorun_v1.0.0_linux_amd64", nil)
	req.Header.Set("Range", "bytes=1-")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "LF" {
		t.Errorf("Range : %d %q", rec.Code, rec.Body.String())
	}
}
