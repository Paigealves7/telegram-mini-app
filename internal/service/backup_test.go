package service

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func waitBackup(t *testing.T, b *BackupService) BackupSnapshot {
	t.Helper()
	until := time.Now().Add(5 * time.Second)
	for time.Now().Before(until) {
		if s := b.Snapshot(); len(s.History) > 0 && !s.Running {
			return s
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("backup timeout")
	return BackupSnapshot{}
}

func TestBackupLifecycle(t *testing.T) {
	dir := t.TempDir()
	b := NewBackupService(dir, "", 2)
	if s := b.Snapshot(); s.Freshness != "red" || s.Latest != nil {
		t.Fatal(s)
	}
	gate := make(chan struct{})
	b.dump = func(ctx context.Context, w io.Writer) error {
		<-gate
		_, err := io.WriteString(w, "SELECT 1;")
		return err
	}
	go b.Run(t.Context())
	deadline := time.Now().Add(3 * time.Second)
	for !b.Snapshot().Running && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if b.Start() {
		t.Fatal("parallel job accepted")
	}
	close(gate)
	waitBackup(t, b)
	for i := 0; i < 2; i++ {
		if !b.Start() {
			t.Fatal("manual job rejected")
		}
		waitBackup(t, b)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.sql.gz"))
	if len(files) != 2 {
		t.Fatal(files)
	}
	if s := b.Snapshot(); s.Freshness != "green" || len(s.History) != 3 {
		t.Fatal(s)
	}
	b.dump = func(_ context.Context, w io.Writer) error {
		io.WriteString(w, "partial")
		return errors.New("secret")
	}
	b.Start()
	waitBackup(t, b)
	restored := NewBackupService(dir, "", 2)
	s := restored.Snapshot()
	if len(s.History) != 4 || s.Freshness != "red" || s.History[0].Status != "error" || strings.Contains(s.History[0].Error, "secret") {
		t.Fatal(s)
	}
	f, err := restored.OpenLatest()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	sql, err := io.ReadAll(gz)
	if err != nil || string(sql) != "SELECT 1;" {
		t.Fatal(string(sql), err)
	}
}

func TestBackupRecoveryAndFreshness(t *testing.T) {
	for age, want := range map[time.Duration]string{25 * time.Hour: "green", 26 * time.Hour: "yellow", 48 * time.Hour: "red"} {
		dir := t.TempDir()
		path := filepath.Join(dir, time.Now().UTC().Add(-age).Format(backupName))
		if err := os.WriteFile(path, []byte("archive"), 0600); err != nil {
			t.Fatal(err)
		}
		b := NewBackupService(dir, "", 2)
		if s := b.Snapshot(); s.Freshness != want || s.Latest == nil {
			t.Fatal(age, s)
		}
		if err := os.Truncate(path, 0); err != nil {
			t.Fatal(err)
		}
		if s := b.Snapshot(); s.Freshness != "red" || s.Latest != nil {
			t.Fatal(s)
		}
	}
}

func TestBackupClockRollback(t *testing.T) {
	dir := t.TempDir()
	future := time.Now().UTC().Add(72 * time.Hour)
	if err := os.WriteFile(filepath.Join(dir, future.Format(backupName)), []byte("archive"), 0600); err != nil {
		t.Fatal(err)
	}
	b := NewBackupService(dir, "", 2)
	b.dump = func(_ context.Context, w io.Writer) error { _, err := io.WriteString(w, "SELECT 1;"); return err }
	b.Start()
	waitBackup(t, b)
	s := NewBackupService(dir, "", 2).Snapshot()
	if s.Latest == nil || s.Latest.At.Equal(future) || s.Freshness != "green" {
		t.Fatal(s)
	}
}
