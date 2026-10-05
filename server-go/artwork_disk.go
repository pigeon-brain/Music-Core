package main

import (
	"io"
	"os"
	"sort"
	"strings"
	"time"
)

func (r *artworkRuntime) diskRead(key string) (artworkBytes, bool) {
	r.diskMu.Lock()
	defer r.diskMu.Unlock()
	if r.directory == nil {
		return artworkBytes{}, false
	}
	file, err := transcodeOpen(r.directory, artworkCacheName(key), os.O_RDONLY)
	if err != nil {
		return artworkBytes{}, false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() <= 0 || info.Size() > 8<<20 {
		return artworkBytes{}, false
	}
	data, err := io.ReadAll(io.LimitReader(file, (8<<20)+1))
	if err != nil || len(data) > 8<<20 || artworkImageType(data) != "image/webp" {
		return artworkBytes{}, false
	}
	if time.Since(info.ModTime()) > time.Minute {
		transcodeTouch(file, time.Now())
	}
	return artworkBytes{data: data, mime: "image/webp"}, true
}

func (r *artworkRuntime) diskWrite(key string, value artworkBytes) {
	if len(value.data) == 0 || int64(len(value.data)) > min(r.diskLimit, 8<<20) || value.mime != "image/webp" {
		return
	}
	r.diskMu.Lock()
	defer r.diskMu.Unlock()
	if r.directory == nil {
		return
	}
	name := artworkCacheName(key)
	var oldBytes int64
	oldExists := false
	if old, err := transcodeOpen(r.directory, name, os.O_RDONLY); err == nil {
		if info, err := old.Stat(); err == nil {
			oldBytes, oldExists = info.Size(), true
		}
		old.Close()
	}
	// Unique exclusive creation, followed by atomic publication beneath the held
	// directory. No original photo can enter this write path.
	temp := "." + name + "." + time.Now().UTC().Format("20060102150405.000000000") + ".tmp"
	file, err := transcodeOpen(r.directory, temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return
	}
	written, writeErr := file.Write(value.data)
	closeErr := file.Close()
	defer transcodeUnlink(r.directory, temp)
	if writeErr != nil || written != len(value.data) || closeErr != nil || artworkRename(r.directory, temp, name) != nil {
		return
	}
	r.diskBytes += int64(len(value.data)) - oldBytes
	if !oldExists {
		r.diskCount++
	}
	// A full directory walk per thumbnail makes warming quadratic. Track our
	// writes and periodically reconcile external deletions/older cache files.
	if r.diskChecked.IsZero() || r.diskBytes > r.diskLimit || r.diskCount > 4096 || time.Since(r.diskChecked) >= time.Minute {
		r.diskClean()
	}
}

func (r *artworkRuntime) diskClean() {
	// Writes are bounded and serialized. Ignore all unrelated files, links and
	// incomplete temporary names; cache errors never become source errors.
	entries, err := transcodeEntries(r.directory)
	if err != nil {
		return
	}
	type item struct {
		name     string
		bytes    int64
		modified time.Time
	}
	files := []item{}
	var total int64
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".webp") || !offlineHash.MatchString(strings.TrimSuffix(name, ".webp")) {
			continue
		}
		file, err := transcodeOpen(r.directory, name, os.O_RDONLY)
		if err != nil {
			continue
		}
		info, err := file.Stat()
		file.Close()
		if err != nil {
			continue
		}
		files = append(files, item{name: name, bytes: info.Size(), modified: info.ModTime()})
		total += info.Size()
	}
	sort.Slice(files, func(i, j int) bool { return files[i].modified.Before(files[j].modified) })
	count := len(files)
	for _, file := range files {
		if total <= r.diskLimit && count <= 4096 {
			break
		}
		if transcodeUnlink(r.directory, file.name) == nil {
			total -= file.bytes
			count--
		}
	}
	r.diskBytes, r.diskCount, r.diskChecked = total, count, time.Now()
}
