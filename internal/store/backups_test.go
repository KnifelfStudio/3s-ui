package store

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/KnifelfStudio/cantabox/internal/backup"
)

func TestBackupScheduleRoundTrip(t *testing.T) {
	ctx := context.Background()
	repo := NewBackupSchedule(newTestDB(t))
	if _, ok, err := repo.Schedule(ctx); ok || err != nil {
		t.Fatalf("empty Schedule = %v %v", ok, err)
	}
	if st, err := repo.Status(ctx); err != nil || st != (backup.Status{}) {
		t.Fatalf("empty Status = %+v %v", st, err)
	}
	want := backup.Schedule{Enabled: true, EveryHours: 6, Keep: 3, Target: "webdav", Config: map[string]string{"url": "https://x/"}, Sealed: []byte{0, 1, 2}}
	if err := repo.SaveSchedule(ctx, want); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := repo.Schedule(ctx); err != nil || !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("Schedule = %+v %v %v", got, ok, err)
	}
	st := backup.Status{LastRunAt: time.Unix(1_800_000_000, 0).UTC(), LastError: "boom", LastFile: "f", LastSize: 9, Files: 2}
	if err := repo.SaveStatus(ctx, st); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.Status(ctx); err != nil || !got.LastRunAt.Equal(st.LastRunAt) || got.LastError != "boom" || got.Files != 2 {
		t.Errorf("Status = %+v %v", got, err)
	}
}
