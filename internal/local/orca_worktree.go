package local

import (
	"context"
	"maps"
)

// SetOrcaWorktrees replaces the last verified snapshot. Keep inferred roots
// separate from receipts so archived files need no replay and a path can
// revert to its own identity if the checkout is reused.
func (s *Store) SetOrcaWorktrees(ctx context.Context, roots map[string]string) error {
	type target struct{ id, name string }
	next := make(map[string]target, len(roots))
	paths := make([]string, 0, 2*len(roots))
	for tree, root := range roots {
		paths = append(paths, tree, root)
		_, key := directoryIdentity(tree)
		name, id := directoryIdentity(root)
		next[key] = target{id, name}
	}
	tx, changes, err := s.beginUsage(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT tree_id,root_id,root_name FROM orca_worktrees")
	if err != nil {
		return err
	}
	defer rows.Close()
	prev := make(map[string]target)
	for rows.Next() {
		var key string
		var v target
		if err := rows.Scan(&key, &v.id, &v.name); err != nil {
			return err
		}
		prev[key] = v
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.rememberPaths(paths...)
	if maps.Equal(prev, next) {
		return nil
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM orca_worktrees"); err != nil {
		return err
	}
	for key, v := range next {
		if _, err = tx.ExecContext(ctx, "INSERT INTO orca_worktrees(tree_id,root_id,root_name) VALUES(?,?,?)", key, v.id, v.name); err != nil {
			return err
		}
	}
	return commitUsage(ctx, tx, changes)
}
