package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
)

// downloadRoot is the user's chosen folder, or the operating system's
// Downloads known folder when no custom location is configured.
func (a *app) downloadRoot() (string, error) {
	if dir := strings.TrimSpace(a.downloadDir); dir != "" {
		return filepath.Clean(dir), nil
	}
	if runtime.GOOS == "windows" {
		if dir, err := windowsDownloadsDir(); err == nil && dir != "" {
			return dir, nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Downloads"), nil
}

func (a *app) pickDownloadDir() {
	if a.win == nil {
		return
	}
	parent := a.win
	current := a.downloadDir
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:            parent,
			Title:             "选择视频下载文件夹",
			DefaultPath:       current,
			Directory:         true,
			CreateDirectories: true,
		})
		if err != nil {
			a.post(func() { a.toast = "无法选择下载文件夹：" + err.Error() })
			return
		}
		if len(paths) == 0 {
			return
		}
		dir := filepath.Clean(paths[0])
		if info, statErr := os.Stat(dir); statErr != nil || !info.IsDir() {
			a.post(func() { a.toast = "所选路径不是文件夹" })
			return
		}
		a.post(func() {
			a.downloadDir = dir
			a.toast = "下载位置已设为：" + dir
		})
	}()
}
