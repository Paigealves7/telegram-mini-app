package http

import (
	"errors"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"telegram-mini-app/internal/service"
)

func backupStatus(backups *service.BackupService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		status := http.StatusOK
		if r.Method == http.MethodPost {
			if backups == nil {
				http.Error(w, "Каталог бэкапов не настроен", http.StatusServiceUnavailable)
				return
			}
			if !backups.Start() {
				http.Error(w, "Бэкап уже выполняется", http.StatusConflict)
				return
			}
			status = http.StatusAccepted
		}
		pdfWriteJSON(w, status, backups.Snapshot())
	}
}

func downloadBackup(backups *service.BackupService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		f, err := backups.OpenLatest()
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "Доступных бэкапов пока нет", http.StatusNotFound)
			return
		}
		if err != nil {
			serverError(w, r, "не удалось открыть бэкап", err)
			return
		}
		defer f.Close()
		name := filepath.Base(f.Name())
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(30 * time.Minute))
		http.ServeContent(w, r, name, time.Time{}, f)
	}
}
