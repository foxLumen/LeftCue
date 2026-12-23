package local

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"leftcue/internal/collect"
)

// RecordDirectoryMove links previously observed directories without changing
// the receipts. The source path can be reused from the cutoff onward.
func (s *Store) RecordDirectoryMove(ctx context.Context, from, to string, before int64) error {
	return s.recordDirectoryMove(ctx, from, to, before, false)
}

// RecordDirectoryRename requires explicit confirmation when the basename changes.
func (s *Store) RecordDirectoryRename(ctx context.Context, from, to string, before int64) error {
	return s.recordDirectoryMove(ctx, from, to, before, true)
}

func (s *Store) recordDirectoryMove(ctx context.Context, from, to string, before int64, allowRename bool) error {
	from, to = strings.TrimRight(from, "/"), strings.TrimRight(to, "/")
	for _, path := range []string{from, to} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
			return errors.New("请提供规范的绝对目录路径")
		}
	}
	oldName, oldID := directoryIdentity(from)
	newName, newID := directoryIdentity(to)
	if oldID == collect.Hash("") || newID == collect.Hash("") {
		return errors.New("无法登记空目录的搬迁")
	}
	if before <= 0 || oldID == newID {
		return errors.New("请指定有效的截止时间和两个不同目录")
	}
	if !allowRename && (oldName != newName || filepath.Base(from) != filepath.Base(to)) {
		return errors.New("两个目录名称不同，已确认改名时请加 -allow-directory-rename")
	}
	tx, changes, err := s.beginUsage(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Keep every mapping a direct, unambiguous link to its destination.
	var recorded, conflict bool
	err = tx.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM directory_moves WHERE old_id=?1 AND new_id=?2 AND before_ts=?3),
		EXISTS(SELECT 1 FROM directory_moves WHERE old_id IN (?1,?2) OR new_id=?1)`,
		oldID, newID, before).Scan(&recorded, &conflict)
	if err != nil {
		return err
	}
	if recorded {
		s.rememberPaths(from, to)
		return nil
	}
	if conflict {
		return errors.New("目录与已有搬迁记录冲突")
	}
	var known bool
	err = tx.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM events WHERE dir_id=? AND ts<? AND input+output+unsplit>0)
		AND EXISTS(SELECT 1 FROM events WHERE dir_id=? AND input+output+unsplit>0)`,
		oldID, before, newID).Scan(&known)
	if err != nil {
		return err
	}
	if !known {
		return errors.New("未找到截止时间前的旧目录用量或新目录用量")
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO directory_moves(old_id,new_id,before_ts,new_name) VALUES(?,?,?,?)", oldID, newID, before, newName); err != nil {
		return err
	}
	if err := commitUsage(ctx, tx, changes); err != nil {
		return err
	}
	s.rememberPaths(from, to)
	return nil
}
