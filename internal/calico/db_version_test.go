package calico

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What a new database looks like at dbSchemaVersion. Once this differs, raise that as it says there, then put the new
// hash here.
const dbSchemaHash = "c266079d7116"

func TestDBSchemaChangesRaiseTheVersion(t *testing.T) {
	t.Parallel()
	db, err := openDB(filepath.Join(t.TempDir(), "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT type, name, coalesce(sql,'') FROM sqlite_master ORDER BY type, name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	h := sha256.New()
	for rows.Next() {
		var typ, name, def string
		if err := rows.Scan(&typ, &name, &def); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintln(h, typ, name, strings.Join(strings.Fields(def), " "))
	}
	if got := fmt.Sprintf("%x", h.Sum(nil)[:6]); rows.Err() != nil || got != dbSchemaHash {
		t.Fatalf("the schema is now %s, was %s (%v): raise dbSchemaVersion", got, dbSchemaHash, rows.Err())
	}
}

// The way back the refusal tells of: a backup copied over the database, whose last Hub was killed.
func TestDBRefusedGivesWayToABackup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	live, newer, backup := filepath.Join(dir, "herd.db"), filepath.Join(dir, "newer.db"), filepath.Join(dir, "backup.db")
	make := func(path string, version int) *sql.DB {
		t.Helper()
		db, err := openDB(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(fmt.Sprintf(`INSERT INTO kv VALUES ('from', '%s'); PRAGMA user_version=%d`, filepath.Base(path), version)); err != nil {
			t.Fatal(err)
		}
		return db
	}
	copyFile := func(from, to string) {
		t.Helper()
		b, err := os.ReadFile(from)
		if err == nil {
			err = os.WriteFile(to, b, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	make(backup, dbSchemaVersion).Close()
	db := make(newer, dbSchemaVersion+1000)
	defer db.Close()
	copyFile(newer, live) // while it is open: what it wrote is in its log
	copyFile(newer+"-wal", live+"-wal")

	if db, err := openDB(live); err == nil {
		db.Close()
		t.Fatal("opened a newer Calico's database")
	}
	copyFile(backup, live)
	again, err := openDB(live)
	if err != nil {
		t.Fatalf("the backup in its place: %v", err)
	}
	defer again.Close()
	var from string
	if err := again.QueryRow(`SELECT v FROM kv WHERE k='from'`).Scan(&from); err != nil || from != "backup.db" {
		t.Fatalf("data of %q (%v), want the backup's", from, err)
	}
}

func TestDBVersion(t *testing.T) {
	t.Parallel()
	const thousand = dbSchemaVersion / 1000 * 1000
	for _, tc := range []struct {
		name         string
		found, after int
		refused      bool
	}{
		{"from before versions", 0, dbSchemaVersion, false},
		{"this one's", dbSchemaVersion, dbSchemaVersion, false},
		{"a newer one's, only added to", thousand + 999, thousand + 999, false},
		{"a newer one's, not for this one", thousand + 1000, thousand + 1000, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "herd.db")
			raw, err := sql.Open("sqlite", "file:"+path)
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			if _, err := raw.Exec(fmt.Sprintf(`CREATE TABLE kv (k TEXT PRIMARY KEY, v TEXT NOT NULL); PRAGMA user_version=%d`, tc.found)); err != nil {
				t.Fatal(err)
			}
			before, _ := os.ReadFile(path)
			db, err := openDB(path)
			if (err != nil) != tc.refused {
				t.Fatalf("openDB = %v, want refused %v", err, tc.refused)
			}
			if after, _ := os.ReadFile(path); tc.refused && !bytes.Equal(before, after) {
				t.Fatal("the file of a refused database was changed")
			}
			if db != nil {
				db.Close()
			}
			var version int
			if err := raw.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != tc.after {
				t.Fatalf("version %d (%v), want %d", version, err, tc.after)
			}
		})
	}
}
