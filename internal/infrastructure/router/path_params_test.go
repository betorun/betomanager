package router

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// tonic lit un uuid.UUID de chemin comme un tableau de 16 valeurs : la route
// répond 400 « parameter expect 16 values, got 1 » à chaque appel. Les
// paramètres de chemin sont des chaînes (validate:"uuid" si besoin), converties
// dans le handler.
func TestPathParamsAreNotArrays(t *testing.T) {
	bad := regexp.MustCompile("\\[\\d*\\]\\w+\\s+`[^`]*path:\"|uuid\\.UUID\\s+`[^`]*path:\"")
	var found []string
	err := filepath.WalkDir("../../..", func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "vendor" || d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".")) && p != "../../.." {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(b), "\n") {
			if bad.MatchString(line) {
				found = append(found, fmt.Sprintf("%s:%d", p, i+1))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) > 0 {
		t.Fatalf("paramètres de chemin de type tableau (illisibles par tonic) :\n%s", strings.Join(found, "\n"))
	}
}
