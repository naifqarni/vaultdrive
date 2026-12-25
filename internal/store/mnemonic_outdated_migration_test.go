package store

import (
	"context"
	"testing"
)

// A recovery phrase whose key copies lack one of the user's keys is marked
// outdated; a phrase covering every key, and phrases in other states, stay.
func TestMnemonicOutdatedMigration(t *testing.T) {
	const version = 20261225140500
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := System(context.Background(), "test")
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`DELETE FROM schema_migrations WHERE version=20261225140500`,
		`INSERT INTO users(id,name,srp_salt,srp_verifier,key_salt,max_space,created) VALUES
			('a','a',X'00',X'00','s',1,1), ('b','b',X'00',X'00','s',1,1), ('c','c',X'00',X'00','s',1,1)`,
		// a: two keys, the phrase covers one. b: the phrase covers both. c: no phrase set.
		`INSERT INTO user_keys(id,user_id,private_key,is_primary) VALUES
			('a1','a','k',1), ('a2','a','k',0), ('b1','b','k',1), ('b2','b','k',0), ('c1','c','k',1)`,
		`INSERT INTO mnemonics(user_id,status) VALUES ('a',3), ('b',3), ('c',1)`,
		`INSERT INTO mnemonic_keys(key_id,user_id,private_key) VALUES ('a1','a','p'), ('b1','b','p'), ('b2','b','p')`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	conn.Close()
	s.Close()

	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, _ := s.Version(); v < version {
		t.Fatalf("version %d", v)
	}
	q := s.SystemQ("test")
	for user, want := range map[string]int{"a": 2, "b": 3, "c": 1} {
		var got int
		if err := q.QueryRow(`SELECT status FROM mnemonics WHERE user_id=?`, user).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s: status %d, want %d", user, got, want)
		}
	}
}
