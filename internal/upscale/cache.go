package upscale

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
)

func (e *Engine) schedulePrune() {
	if e.cacheWrites.Load() < 20 || !e.pruning.CompareAndSwap(false, true) {
		return
	}
	go func() {
		for e.cacheWrites.Load() >= 20 {
			e.cacheWrites.Swap(0)
			if err := e.pruneCache(int64(e.settings.CacheMaxMB) << 20); err != nil {
				e.warn("cache prune")
			}
		}
		e.pruning.Store(false)
		// Pick up writes that arrived while releasing the prune slot.
		e.schedulePrune()
	}()
}

func (e *Engine) pruneCache(limit int64) error {
	type entry struct {
		path string
		info fs.FileInfo
	}
	root := filepath.Join(e.cache, "pages-upscaled")
	var files []entry
	var dirs []string
	var total int64
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if filepath.Dir(path) == root && d.IsDir() {
			dirs = append(dirs, path)
		}
		if filepath.Ext(path) != ".webp" || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		files = append(files, entry{path, info})
		total += info.Size()
		return nil
	})
	if err != nil || total <= limit {
		return err
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].info.ModTime().Before(files[j].info.ModTime()) })
	target := limit/100*85 + limit%100*85/100
	for _, file := range files {
		if total <= target {
			break
		}
		e.cacheMu.Lock()
		current, err := os.Lstat(file.path)
		if err == nil && os.SameFile(file.info, current) && file.info.ModTime().Equal(current.ModTime()) {
			err = os.Remove(file.path)
			if err == nil {
				total -= current.Size()
			}
		}
		e.cacheMu.Unlock()
		if err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	for _, dir := range dirs {
		e.cacheMu.Lock()
		// Remove succeeds only for empty directories.
		_ = os.Remove(dir)
		e.cacheMu.Unlock()
	}
	return nil
}
