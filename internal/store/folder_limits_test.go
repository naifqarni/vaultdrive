package store

import (
	"context"
	"testing"
)

func TestFolderLimits(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	// root -> a -> b -> f, plus a deleted child of root (state 2), which
	// counts nowhere.
	if _, err := q.ExecContext(ctx, `INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s0',1,0,0)`); err != nil {
		t.Fatal(err)
	}
	for _, l := range [][3]any{{"root", nil, 1}, {"a", "root", 1}, {"b", "a", 0}, {"f", "b", 1}, {"gone", "root", 2}} {
		if _, err := q.ExecContext(ctx, `INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified) VALUES(?, 'v1', ?, 1, ?, '', '', '', '', 0, 0)`, l[0], l[1], l[2]); err != nil {
			t.Fatalf("link %v: %v", l[0], err)
		}
	}
	for _, c := range []struct {
		name string
		got  func() (int, error)
		want int
	}{
		{"children of root", func() (int, error) { return FolderChildren(ctx, q, "v1", "root", "") }, 1},
		{"children of root, a moving", func() (int, error) { return FolderChildren(ctx, q, "v1", "root", "a") }, 0},
		{"depth of root", func() (int, error) { return LinkDepth(ctx, q, "v1", "root") }, 0},
		{"depth of f", func() (int, error) { return LinkDepth(ctx, q, "v1", "f") }, 3},
		{"height of root", func() (int, error) { return SubtreeHeight(ctx, q, "v1", "root") }, 3},
		{"height of f", func() (int, error) { return SubtreeHeight(ctx, q, "v1", "f") }, 0},
	} {
		n, err := c.got()
		if err != nil || n != c.want {
			t.Errorf("%s: %d %v, want %d", c.name, n, err, c.want)
		}
	}
}
