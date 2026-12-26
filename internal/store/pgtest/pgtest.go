// Package pgtest gives each test a database of its own on the Postgres
// server VAULTDRIVE_TEST_POSTGRES names.
//
// The schema is built once per migration set, in a template database, and
// each test's database is a copy of it (CREATE DATABASE ... TEMPLATE), which
// takes a fraction of the time running every migration does. The role
// VAULTDRIVE_TEST_POSTGRES signs in as must be allowed to create
// databases. Each database is dropped when its test ends.
package pgtest

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Env is the variable naming the test server.
const Env = "VAULTDRIVE_TEST_POSTGRES"

var (
	once     sync.Once
	tmplName string
	tmplErr  error
)

// URL returns the URL of a new, empty, migrated database for this test, or
// fails the test when VAULTDRIVE_TEST_POSTGRES is not set.
func URL(t testing.TB) string {
	t.Helper()
	dsn := os.Getenv(Env)
	if dsn == "" {
		t.Fatalf("%s is not set: the tests need a Postgres server (make test-db starts one)", Env)
	}
	once.Do(func() { tmplName, tmplErr = template(dsn) })
	if tmplErr != nil {
		t.Fatal(tmplErr)
	}
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	var b [8]byte
	rand.Read(b[:])
	name := "vdt_" + hex.EncodeToString(b[:])
	// Copies of one template can't be made at the same moment; retry while
	// another test's copy holds it.
	for i := 0; ; i++ {
		_, err = admin.Exec(`CREATE DATABASE ` + name + ` TEMPLATE ` + tmplName + ` STRATEGY FILE_COPY`)
		if err == nil || i == 100 || !strings.Contains(err.Error(), "is being accessed by other users") {
			break
		}
		time.Sleep(time.Duration(10+i*5) * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("create the test database: %v", err)
	}
	t.Cleanup(func() {
		a, err := sql.Open("pgx", dsn)
		if err != nil {
			return
		}
		defer a.Close()
		a.Exec(`DROP DATABASE IF EXISTS ` + name + ` WITH (FORCE)`)
	})
	return withDatabase(t, dsn, name)
}

// Open opens a new database for this test, closed when it ends.
func Open(t testing.TB) *store.Store {
	t.Helper()
	st, err := store.OpenPostgres(URL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func withDatabase(t testing.TB, dsn, name string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}

// template makes the template database for this build's migrations, once
// for every test process: its name is the migrations' digest, so a
// process that finds it ready uses it as it is.
func template(dsn string) (string, error) {
	all, err := store.Migrations()
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, m := range all {
		fmt.Fprintf(h, "%d\x00%s\x00%s\x00", m.Version, m.Name, m.SQL)
	}
	name := "vdtpl_" + hex.EncodeToString(h.Sum(nil))[:16]
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		return "", err
	}
	defer admin.Close()
	ctx := context.Background()
	conn, err := admin.Conn(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	// One process builds it; the others wait for the lock, then find it.
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock(hashtext('vaultdrive pgtest template'))`); err != nil {
		return "", err
	}
	defer conn.ExecContext(ctx, `SELECT pg_advisory_unlock(hashtext('vaultdrive pgtest template'))`)
	var ready bool
	if err := conn.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname = $1 AND datistemplate)`, name).Scan(&ready); err != nil {
		return "", err
	}
	if ready {
		return name, nil
	}
	building := name + "_b"
	conn.ExecContext(ctx, `DROP DATABASE IF EXISTS `+building+` WITH (FORCE)`)
	if _, err := conn.ExecContext(ctx, `CREATE DATABASE `+building+` TEMPLATE template0`); err != nil {
		return "", fmt.Errorf("pgtest: create the template database (the role needs CREATEDB): %w", err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return "", err
	}
	u.Path = "/" + building
	st, err := store.OpenPostgres(u.String())
	if err != nil {
		return "", fmt.Errorf("pgtest: migrate the template database: %w", err)
	}
	st.Close()
	if _, err := conn.ExecContext(ctx, `ALTER DATABASE `+building+` RENAME TO `+name); err != nil {
		return "", err
	}
	if _, err := conn.ExecContext(ctx, `ALTER DATABASE `+name+` WITH IS_TEMPLATE true`); err != nil {
		return "", err
	}
	return name, nil
}
