package testkit

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/ZachFara/curia/internal/store"
)

var (
	templateOnce sync.Once
	templateDB   *sql.DB
)

// SeedDB makes path a copy of a fully migrated store, built once per test
// binary: migrating from scratch costs about 250 ms under -race, which was
// most of the per-test cost. store.Open on the copy only checks the
// migrations. A path that already exists is left alone.
func SeedDB(t *testing.T, path string) {
	t.Helper()
	templateOnce.Do(func() {
		p := filepath.Join(os.TempDir(), fmt.Sprintf("curia-testkit-template-%d.db", os.Getpid()))
		s, err := store.Open(p)
		if err == nil {
			err = s.Close()
		}
		if err == nil {
			templateDB, err = sql.Open("sqlite", p)
		}
		if err != nil {
			panic(err)
		}
	})
	if _, err := os.Stat(path); err == nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := templateDB.Exec(`VACUUM INTO ?`, path); err != nil {
		t.Fatalf("seed %s: %v", path, err)
	}
}
