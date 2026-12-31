package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var localUpload sync.Mutex

func uploadLocalUpdate(w http.ResponseWriter, r *http.Request) {
	const limit = 256 << 20
	if r.ContentLength > limit {
		http.Error(w, "升级包超过 256 MiB", 413)
		return
	}
	// Admit only one package without holding the status lock during I/O.
	if !localUpload.TryLock() {
		http.Error(w, "已有升级包正在上传", http.StatusConflict)
		return
	}
	defer localUpload.Unlock()
	updateControl.Lock()
	busy := updateBusy(updateState())
	updateControl.Unlock()
	if busy {
		http.Error(w, "已有更新任务正在执行", http.StatusConflict)
		return
	}
	if err := os.MkdirAll(updateDirectory, 0755); err != nil {
		http.Error(w, "无法创建上传目录", 500)
		return
	}
	id, err := randomHex(16)
	if err != nil {
		http.Error(w, "无法创建上传标识", 500)
		return
	}
	path := filepath.Join(updateDirectory, "upload-"+id+".tar.gz")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		http.Error(w, "无法创建上传文件", 500)
		return
	}
	keep := false
	defer func() {
		if !keep {
			os.Remove(path)
		}
	}()
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	n, err := io.Copy(f, r.Body)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil || n == 0 {
		http.Error(w, "上传失败，文件为空、过大或传输中断", 400)
		return
	}
	data, _ := json.Marshal(map[string]string{"id": id, "action": "import", "source": "local"})
	updateControl.Lock()
	defer updateControl.Unlock()
	if updateBusy(updateState()) {
		http.Error(w, "已有更新任务正在执行", 409)
		return
	}
	if err = writeBytesAtomic(filepath.Join(updateDirectory, "request.json"), data, 0644); err != nil {
		http.Error(w, "无法保存更新请求", 500)
		return
	}
	if err = updateStarter(); err != nil {
		_ = os.Remove(filepath.Join(updateDirectory, "request.json"))
		http.Error(w, err.Error(), 503)
		return
	}
	keep = true
	updateControl.pendingID, updateControl.queuedAt = id, time.Now()
	jsonReply(w, map[string]any{"id": id, "accepted": true, "status": "queued"})
}
