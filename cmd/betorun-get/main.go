// Command betorun-get sert get.<domaine> : le script d'installation et les
// binaires de la CLI betorun (image docker/get.Dockerfile).
//
//	/              → install.sh (curl -fsSL https://get.<domaine> | sh)
//	/install.sh    → même script
//	/cli/latest    → dernière version publiée (texte)
//	/cli/<version>/betorun_<version>_<os>_<arch>[.exe], SHA256SUMS
//
// Fichiers statiques seulement, sans liste de dossiers ; derrière le Caddy de
// prod (TLS, HSTS, compression), d'où du HTTP simple ici. Bibliothèque
// standard uniquement : l'image finale ne contient que ce binaire et les
// fichiers servis.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path"
	"strings"
	"syscall"
	"time"
)

func main() {
	addr := flag.String("addr", ":8080", "adresse d'écoute")
	root := flag.String("root", "/srv", "dossier servi")
	health := flag.Bool("healthcheck", false, "interroge le serveur local puis quitte (0 si sain)")
	flag.Parse()

	if *health {
		os.Exit(healthcheck(*addr))
	}

	dir, err := os.OpenRoot(*root)
	if err != nil {
		log.Fatalf("betorun-get : %v", err)
	}
	srv := &http.Server{
		Addr:              *addr,
		Handler:           handler(dir.FS()),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		// Un binaire fait ~10 Mo : de la marge pour une connexion lente.
		WriteTimeout:   10 * time.Minute,
		IdleTimeout:    2 * time.Minute,
		MaxHeaderBytes: 16 << 10,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shut)
	}()
	log.Printf("betorun-get : %s sur %s", *root, *addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("betorun-get : %v", err)
	}
}

// handler sert les fichiers de root selon les règles de get.<domaine>.
func handler(root fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			h.Set("Allow", "GET, HEAD")
			http.Error(w, "méthode non autorisée", http.StatusMethodNotAllowed)
			return
		}

		p := path.Clean("/" + r.URL.Path)
		var name, ctype, cache string
		switch {
		case p == "/" || p == "/install.sh":
			name, ctype, cache = "install.sh", "text/plain; charset=utf-8", "public, max-age=300"
		case p == "/cli/latest":
			name, ctype, cache = "cli/latest", "text/plain; charset=utf-8", "public, max-age=60"
		case strings.HasPrefix(p, "/cli/v") && strings.Count(p, "/") == 3:
			// Une version publiée ne change jamais.
			name, cache = strings.TrimPrefix(p, "/"), "public, max-age=31536000, immutable"
			if path.Base(p) == "SHA256SUMS" {
				ctype = "text/plain; charset=utf-8"
			} else {
				ctype = "application/octet-stream"
			}
		default:
			http.NotFound(w, r)
			return
		}

		f, err := root.Open(name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		rs, ok := f.(interface {
			Read([]byte) (int, error)
			Seek(int64, int) (int64, error)
		})
		if !ok {
			http.Error(w, "fichier illisible", http.StatusInternalServerError)
			return
		}
		h.Set("Content-Type", ctype)
		h.Set("Cache-Control", cache)
		http.ServeContent(w, r, path.Base(name), st.ModTime(), rs)
	})
}

// healthcheck : l'image n'a ni shell ni wget, le binaire se contrôle lui-même.
func healthcheck(addr string) int {
	port := addr
	if _, after, ok := strings.CutLast(addr, ":"); ok {
		port = after
	}
	c := &http.Client{Timeout: 5 * time.Second}
	res, err := c.Get("http://127.0.0.1:" + port + "/cli/latest")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, res.Status)
		return 1
	}
	return 0
}
