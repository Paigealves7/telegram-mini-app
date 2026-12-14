package service

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	backupName    = "sawmill_20060102T150405.000000000Z.sql.gz"
	backupHistory = "history.json"
	historyLimit  = 365
)

type BackupRecord struct {
	At         time.Time `json:"at"`
	Status     string    `json:"status"`
	SizeBytes  int64     `json:"size_bytes"`
	DurationMS int64     `json:"duration_ms"`
	Error      string    `json:"error,omitempty"`
}

type BackupSnapshot struct {
	Freshness string         `json:"freshness"`
	Running   bool           `json:"running"`
	Latest    *BackupRecord  `json:"latest"`
	History   []BackupRecord `json:"history"`
}

// One backend process owns the dedicated backup volume. Manual and scheduled
// jobs share the same lock, but snapshots and downloads never wait for pg_dump.
type BackupService struct {
	dir  string
	keep int
	dump func(context.Context, io.Writer) error

	mu      sync.Mutex
	ctx     context.Context
	wake    chan struct{}
	running bool
	history []BackupRecord
}

func NewBackupService(dir, databaseURL string, keep int) *BackupService {
	if keep < 1 {
		keep = 14
	}
	b := &BackupService{dir: dir, keep: min(keep, historyLimit), ctx: context.Background(), wake: make(chan struct{}, 1)}
	b.dump = func(ctx context.Context, w io.Writer) error { return dumpPostgres(ctx, databaseURL, w) }
	if data, err := os.ReadFile(filepath.Join(dir, backupHistory)); err == nil {
		if json.Unmarshal(data, &b.history) != nil {
			log.Print("Бэкапы: повреждена история запусков")
			b.history = nil
		}
	}
	// Recover a complete dump even if the process stopped before updating history.json.
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if !f.Type().IsRegular() {
			continue
		}
		name := f.Name()
		if matched, _ := filepath.Match(".sawmill-*.tmp", name); matched {
			_ = os.Remove(filepath.Join(dir, name))
			continue
		}
		at, err := time.Parse(backupName, name)
		if err != nil || at.Format(backupName) != name {
			continue
		}
		if !slices.ContainsFunc(b.history, func(r BackupRecord) bool { return r.At.Equal(at) }) {
			if info, err := f.Info(); err == nil && info.Size() > 0 {
				// Keep the journal's original order across clock changes.
				i := 0
				for i < len(b.history) && b.history[i].At.After(at) {
					i++
				}
				b.history = slices.Insert(b.history, i, BackupRecord{At: at, Status: "ok", SizeBytes: info.Size()})
			}
		}
	}
	b.rotate()
	return b
}

func (b *BackupService) available(r BackupRecord) bool {
	if r.Status != "ok" || r.SizeBytes <= 0 {
		return false
	}
	info, err := os.Lstat(filepath.Join(b.dir, r.At.UTC().Format(backupName)))
	return err == nil && info.Mode().IsRegular() && info.Size() == r.SizeBytes
}

func (b *BackupService) latest() *BackupRecord {
	for _, r := range b.history {
		if b.available(r) {
			return &r
		}
	}
	return nil
}

func (b *BackupService) Snapshot() BackupSnapshot {
	s := BackupSnapshot{Freshness: "red", History: []BackupRecord{}}
	if b == nil {
		return s
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	s.Running = b.running
	s.Latest = b.latest()
	s.History = append(s.History, b.history...)
	if s.Latest != nil && s.Latest.At.Equal(s.History[0].At) {
		age := time.Since(s.Latest.At)
		switch {
		case age < 0:
			s.Freshness = "yellow"
		case age < 26*time.Hour:
			s.Freshness = "green"
		case age < 48*time.Hour:
			s.Freshness = "yellow"
		}
	}
	return s
}

func (b *BackupService) OpenLatest() (*os.File, error) {
	if b == nil {
		return nil, os.ErrNotExist
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.latest()
	if r == nil {
		return nil, os.ErrNotExist
	}
	return os.Open(filepath.Join(b.dir, r.At.UTC().Format(backupName)))
}

// Never drop a retained archive from the index during a long run of errors.
func (b *BackupService) rotate() {
	count := 0
	kept := b.history[:0]
	for i, r := range b.history {
		if b.available(r) {
			count++
			if count <= b.keep {
				kept = append(kept, r)
				continue
			}
			if err := os.Remove(filepath.Join(b.dir, r.At.UTC().Format(backupName))); err != nil {
				log.Print("Бэкапы: не удалось удалить старую копию")
			}
		}
		if i < historyLimit {
			kept = append(kept, r)
		}
	}
	b.history = kept
}

func (b *BackupService) Run(ctx context.Context) {
	b.mu.Lock()
	b.ctx = ctx
	b.mu.Unlock()
	for ctx.Err() == nil {
		s := b.Snapshot()
		var wait <-chan time.Time
		if !s.Running {
			var delay time.Duration
			if len(s.History) > 0 {
				last := s.History[0]
				if last.Status == "error" {
					delay = time.Until(last.At.Add(time.Hour))
				} else if s.Latest != nil && s.Latest.At.Equal(last.At) {
					delay = time.Until(last.At.Add(24 * time.Hour))
				}
			}
			// A clock rollback must not trigger immediate repeated dumps.
			if delay > 24*time.Hour {
				delay = time.Hour
			}
			if delay <= 0 {
				b.Start()
				continue
			}
			wait = time.After(delay)
		}
		select {
		case <-ctx.Done():
			return
		case <-b.wake:
		case <-wait:
			b.Start()
		}
	}
}

func (b *BackupService) Start() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.running || b.ctx.Err() != nil {
		return false
	}
	b.running = true
	go b.runOnce(b.ctx)
	return true
}

func (b *BackupService) runOnce(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	defer cancel()
	started := time.Now()
	r := BackupRecord{Status: "ok"}
	err := b.writeAtomic(func(f *os.File) (string, error) {
		gz := gzip.NewWriter(f)
		if err := b.dump(ctx, gz); err != nil {
			return "", err
		}
		if err := gz.Close(); err != nil {
			return "", err
		}
		info, err := f.Stat()
		if err != nil {
			return "", err
		}
		r.SizeBytes = info.Size()
		r.At = time.Now().UTC()
		return r.At.Format(backupName), nil
	})
	if err != nil {
		r.At = time.Now().UTC()
		r.Status = "error"
		r.SizeBytes = 0
		r.Error = "Не удалось записать копию. Проверьте права и свободное место."
		if ctx.Err() != nil {
			r.Error = "Создание копии прервано или превышено время ожидания."
		} else if errors.Is(err, errDump) {
			r.Error = errDump.Error()
		}
		log.Print("Бэкапы: ", r.Error)
	}
	r.DurationMS = time.Since(started).Milliseconds()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.history = append([]BackupRecord{r}, b.history...)
	b.rotate()
	if err := b.writeAtomic(func(f *os.File) (string, error) { return backupHistory, json.NewEncoder(f).Encode(b.history) }); err != nil {
		log.Print("Бэкапы: не удалось сохранить историю запусков")
	}
	b.running = false
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

func (b *BackupService) writeAtomic(write func(*os.File) (string, error)) error {
	if err := os.MkdirAll(b.dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(b.dir, ".sawmill-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	name, err := write(f)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), filepath.Join(b.dir, name)); err != nil {
		return err
	}
	if runtime.GOOS == "linux" {
		dir, err := os.Open(b.dir)
		if err != nil {
			return err
		}
		defer dir.Close()
		return dir.Sync()
	}
	return nil
}

var errDump = errors.New("Ошибка pg_dump. Проверьте подключение к БД и версию клиента PostgreSQL.")

func dumpPostgres(ctx context.Context, databaseURL string, w io.Writer) error {
	cfg, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return errDump
	}
	// Keep the password out of process arguments, logs and API responses.
	ssl := "disable"
	if cfg.TLSConfig != nil {
		ssl = "require"
		if u, e := url.Parse(databaseURL); e == nil && u.Scheme != "" && u.Query().Get("sslmode") != "" {
			ssl = u.Query().Get("sslmode")
		}
	}
	cmd := exec.CommandContext(ctx, "pg_dump", "--no-password", "--format=plain", "--no-owner", "--no-privileges")
	cmd.Env = []string{
		"PGHOST=" + cfg.Host,
		"PGPORT=" + strconv.Itoa(int(cfg.Port)),
		"PGUSER=" + cfg.User,
		"PGDATABASE=" + cfg.Database,
		"PGPASSWORD=" + cfg.Password,
		"PGSSLMODE=" + ssl,
		"PGCONNECT_TIMEOUT=15",
	}
	cmd.Stdout = w
	if err := cmd.Run(); err != nil {
		return errDump
	}
	return nil
}
