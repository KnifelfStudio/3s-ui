package store

import (
	"context"

	"github.com/KnifelfStudio/cantabox/internal/backup"
)

var _ backup.ScheduleStore = (*BackupSchedule)(nil)

// BackupSchedule 实现 backup.ScheduleStore：定时备份的计划与最近一次的结果是 settings 表里的两个 JSON 值。
type BackupSchedule struct {
	q Querier
}

func NewBackupSchedule(q Querier) *BackupSchedule { return &BackupSchedule{q: q} }

func (s *BackupSchedule) Schedule(ctx context.Context) (backup.Schedule, bool, error) {
	var v backup.Schedule
	ok, err := getJSON(ctx, s.q, backup.ScheduleKey, &v)
	return v, ok, err
}

func (s *BackupSchedule) SaveSchedule(ctx context.Context, v backup.Schedule) error {
	return setJSON(ctx, s.q, backup.ScheduleKey, v)
}

func (s *BackupSchedule) Status(ctx context.Context) (backup.Status, error) {
	var v backup.Status
	_, err := getJSON(ctx, s.q, backup.StatusKey, &v)
	return v, err
}

func (s *BackupSchedule) SaveStatus(ctx context.Context, v backup.Status) error {
	return setJSON(ctx, s.q, backup.StatusKey, v)
}
