//go:build !windows

package app

func windowsDownloadsDir() (string, error) {
	return "", nil
}
